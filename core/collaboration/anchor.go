package collaboration

import (
	"slices"
	"sort"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/bmeddeb/grove/core/document"
)

// normRunes returns the NFC form of a rune slice.
func normRunes(text []rune) []rune {
	return []rune(document.NormalizeString(string(text)))
}

// Anchor locates an annotation within one text block, using the command
// addressing contract: a stable block ID and code-point offsets with an
// exclusive end. A collapsed anchor (From == To) marks an insertion point,
// which is what a suggestion derived from insertText carries.
type Anchor struct {
	NodeID string `json:"nodeId"`
	From   int    `json:"from"`
	To     int    `json:"to"`
}

// ValidateAnchor checks an annotation anchor against a snapshot: the block
// must exist unambiguously and the range must lie within its text. Collapsed
// ranges are allowed for insertion-point anchors.
func ValidateAnchor(anchor Anchor, base *document.Envelope) error {
	if anchor.NodeID == "" {
		return &document.Error{Code: document.CodeInvalidCommand, Message: "anchor requires a nodeId"}
	}
	block, err := targetBlock(base, anchor.NodeID, true)
	if err != nil {
		return err
	}
	size := len(readInline(block).text)
	if anchor.From < 0 || anchor.To < anchor.From || anchor.To > size {
		return &document.Error{Code: document.CodeInvalidOffset, Message: "anchor range is outside the block text"}
	}
	return nil
}

// TransformAnchor follows an anchor through accepted content transitions,
// oldest first, applying the GROVE-41 anchor rules: insertions strictly inside
// grow the range, an insertion at From shifts it right, an insertion at To is
// excluded, a collapsed point at the start of a replacement stays before it,
// overlapping replacements clamp to the surviving original text, a split clamps
// to the retained block, a merge follows the text into the previous sibling,
// and a removed block orphans the anchor. The second result reports orphaning;
// an orphaned anchor freezes at its last valid range and ignores the remaining
// transitions. Unlike Rebase, overlapping edits never conflict — the annotation
// stays readable. Errors are reserved for inconsistent transitions (a recorded
// command that does not match its snapshots) or an anchor that is invalid at the
// base revision, and the original anchor is returned unchanged with them.
//
// Offsets are mapped against the executor's per-mark-run normalization, not a
// whole-block NFC: document.Normalize composes text only within equal-mark runs
// (and across joins that become equal-mark), so a composing sequence spanning
// different marks is preserved. Mapping whole-block NFC would both false-
// conflict on those preserved boundaries and misplace offsets (GROVE-159/160).
// The mapping tracks each original code point's surviving identity rather than
// prefix lengths, so canonical reordering of combining marks keeps the anchor on
// its original text (GROVE-165), and it is computed in linear time over NFC
// segments instead of re-normalizing every prefix (GROVE-162).
func TransformAnchor(anchor Anchor, transitions []Transition) (Anchor, bool, error) {
	original := anchor
	if len(transitions) == 0 {
		return anchor, false, nil
	}
	if err := ValidateAnchor(anchor, transitions[0].Before); err != nil {
		return original, false, err
	}
	before, err := targetBlock(transitions[0].Before, anchor.NodeID, true)
	if err != nil {
		return original, false, err
	}
	oldText := readInline(before).text

	for _, transition := range transitions {
		next, orphaned, err := transformAnchorStep(anchor, oldText, transition)
		if err != nil {
			return original, false, err
		}
		if orphaned {
			return anchor, true, nil
		}
		anchor = next
		block, ambiguous := findBlock(transition.After, anchor.NodeID)
		if ambiguous || block == nil {
			return original, false, conflict("anchor block lost after transform")
		}
		oldText = readInline(block).text
	}
	return anchor, false, nil
}

func transformAnchorStep(anchor Anchor, oldText []rune, transition Transition) (Anchor, bool, error) {
	cmd := transition.Command
	after, ambiguous := findBlock(transition.After, anchor.NodeID)
	if ambiguous {
		return anchor, false, conflict("anchor ID is ambiguous")
	}
	beforeBlock, ambiguous := findBlock(transition.Before, anchor.NodeID)
	if ambiguous {
		return anchor, false, conflict("anchor ID is ambiguous")
	}

	if cmd.Target.NodeID == anchor.NodeID {
		switch {
		case isTextCommand(cmd.Type):
			if after == nil || beforeBlock == nil {
				return anchor, false, conflict("accepted text edit removed its block")
			}
			return transformAnchorThroughText(anchor, beforeBlock, after, transition)
		case isMarkCommand(cmd.Type):
			if after == nil || beforeBlock == nil {
				return anchor, false, conflict("formatting also changed text offsets")
			}
			return transformAnchorThroughMark(anchor, beforeBlock, after, transition)
		case cmd.Type == document.CmdSplitBlock:
			return transformAnchorThroughSplit(anchor, beforeBlock, after, cmd)
		case cmd.Type == document.CmdMergeWithPrevious:
			return transformAnchorThroughMerge(anchor, beforeBlock, transition)
		}
	}

	// Commands aimed elsewhere: the anchor block may be untouched, appended to
	// (a merge destination), normalized, or removed. Offsets survive equality
	// and pure appends; anything else orphans conservatively.
	if after == nil {
		return anchor, true, nil
	}
	newText := readInline(after).text
	if slices.Equal(oldText, newText) || runePrefix(newText, oldText) {
		return anchor, false, nil
	}
	// This block is the destination of a merge aimed at the next sibling: the
	// appended source text may compose with the destination tail. Map the anchor
	// through the normalized destination+source join, preserving mark boundaries.
	if cmd.Type == document.CmdMergeWithPrevious {
		src, ambiguous := findBlock(transition.Before, cmd.Target.NodeID)
		if !ambiguous && src != nil && beforeBlock != nil {
			if parent, idx := blockParent(transition.Before, cmd.Target.NodeID); parent != nil {
				if dest := mergeDestination(parent, idx); dest != nil && dest.ID() == anchor.NodeID {
					accepted, startBounds, endBounds := normalizeRuns(concatRuns(blockRuns(dest), blockRuns(src)))
					if slices.Equal(accepted, newText) {
						return remapByOffsets(anchor, startBounds, endBounds)
					}
				}
			}
		}
	}
	// Pure normalization of a non-canonical block rewrites its text in place.
	if beforeBlock != nil {
		accepted, startBounds, endBounds := normalizeRuns(blockRuns(beforeBlock))
		if slices.Equal(accepted, newText) {
			return remapByOffsets(anchor, startBounds, endBounds)
		}
	}
	// A restore (or any edit aimed elsewhere) may truncate this block to a
	// surviving prefix. Anchors wholly inside the prefix stay live; a range
	// overlapping the removed suffix keeps its surviving part; anything wholly
	// past the prefix orphans at its frozen range (GROVE-179).
	if runePrefix(oldText, newText) {
		clamped, orphaned := clampAnchorToPrefix(anchor, len(newText))
		return clamped, orphaned, nil
	}
	return anchor, true, nil
}

// clampAnchorToPrefix maps an anchor through a truncation of its block text to
// the surviving prefix of length n. A collapsed point at or before the boundary
// survives; a point past it orphans. A range starting at or past the boundary
// orphans; a range overlapping the boundary keeps [From,n); a range wholly inside
// the prefix is unchanged (GROVE-179).
func clampAnchorToPrefix(anchor Anchor, n int) (Anchor, bool) {
	if anchor.From == anchor.To {
		if anchor.From > n {
			return anchor, true
		}
		return anchor, false
	}
	if anchor.From >= n {
		return anchor, true
	}
	if anchor.To > n {
		anchor.To = n
	}
	return anchor, false
}

func runePrefix(text, prefix []rune) bool {
	return len(text) >= len(prefix) && slices.Equal(text[:len(prefix)], prefix)
}

// remapByOffsets maps an anchor through a raw->accepted boundary table. A
// collapsed point takes the accepted left edge of its code point and stays
// collapsed. A non-collapsed range becomes the smallest contiguous accepted span
// covering every surviving original code point, so marks that reorder past an
// original endpoint keep the range live rather than inverting it (GROVE-167).
func remapByOffsets(anchor Anchor, startBounds, endBounds []int) (Anchor, bool, error) {
	if anchor.From == anchor.To {
		p := startBounds[anchor.From]
		anchor.From, anchor.To = p, p
		return anchor, false, nil
	}
	from, to, orphaned := coverRange(anchor.From, anchor.To, startBounds, endBounds)
	if orphaned {
		return anchor, true, nil
	}
	anchor.From, anchor.To = from, to
	return anchor, false, nil
}

// coverRange returns the smallest contiguous accepted range covering the
// original code points [from,to): the minimum accepted left edge and maximum
// accepted right edge across them. Taking every code point, not just the
// endpoints, keeps a range live when canonical reordering swaps its endpoints
// (GROVE-167). It reports orphaning when no code point survives (an empty span).
func coverRange(from, to int, startBounds, endBounds []int) (int, int, bool) {
	lo, hi := -1, -1
	for k := from; k < to; k++ {
		s, e := startBounds[k], endBounds[k+1]
		if lo < 0 || s < lo {
			lo = s
		}
		if e > hi {
			hi = e
		}
	}
	if lo < 0 || lo >= hi {
		return 0, 0, true
	}
	return lo, hi, false
}

// transformAnchorThroughText rebuilds the executor's splice at mark-run
// granularity, verifies it against the accepted block, and maps the anchor
// through the resulting per-run normalization. Range starts and collapsed
// points take the boundary AFTER an insertion at their offset; range ends take
// the boundary BEFORE it (GROVE-161). A collapsed point at the start of a
// non-empty replacement stays immediately before it (GROVE-163). When
// normalization changes no lengths the mapping reduces to the raw splice
// arithmetic.
func transformAnchorThroughText(anchor Anchor, beforeBlock, after *document.Node, transition Transition) (Anchor, bool, error) {
	cmd := transition.Command
	start, end := cmd.Target.From, cmd.Target.To
	runs := blockRuns(beforeBlock)
	total := runsLen(runs)
	if start < 0 || end < start || end > total {
		return anchor, false, conflict("committed text range is invalid")
	}
	if cmd.Type == document.CmdInsertText && start != end {
		return anchor, false, conflict("committed insertion is not collapsed")
	}
	replacement := []rune(document.NormalizeString(cmd.Text))
	splice := sliceRuns(runs, 0, start)
	if len(replacement) > 0 {
		splice = append(splice, runSegment{marks: inheritedRunMarks(runs, start, total), text: replacement})
	}
	splice = append(splice, sliceRuns(runs, end, total)...)
	accepted, startBounds, endBounds := normalizeRuns(splice)
	if !slices.Equal(accepted, readInline(after).text) {
		return anchor, false, conflict("committed text change does not match its recorded splice")
	}
	if start == end && len(replacement) == 0 {
		return anchor, false, nil
	}
	replLen := len(replacement)
	if anchor.From == anchor.To {
		k := anchor.From
		var p int
		switch {
		case k < start:
			p = startBounds[k]
		case k == start && start == end:
			// Pure insertion at the point: follow after the inserted text.
			p = startBounds[start+replLen]
		case k == start:
			// A replacement begins here: stay immediately before it.
			p = endBounds[k]
		case k <= end:
			// Strictly inside the replacement: clamp to its end.
			p = startBounds[start+replLen]
		default:
			p = startBounds[start+replLen+(k-end)]
		}
		anchor.From, anchor.To = p, p
		return anchor, false, nil
	}
	// A non-collapsed range becomes the smallest contiguous accepted span
	// covering its surviving original code points. Offsets strictly inside the
	// replaced range [start,end) are deleted and skipped; the rest map through
	// the splice. Taking every survivor (not just the endpoints) keeps the range
	// live when normalization reorders marks past an endpoint (GROVE-167), and
	// reproduces the head/tail/interior clamp and full-delete orphan rules.
	lo, hi := -1, -1
	for k := anchor.From; k < anchor.To; k++ {
		if k >= start && k < end {
			continue
		}
		p := k
		if k >= end {
			p = start + replLen + (k - end)
		}
		s, e := startBounds[p], endBounds[p+1]
		if lo < 0 || s < lo {
			lo = s
		}
		if e > hi {
			hi = e
		}
	}
	if lo < 0 || lo >= hi {
		return anchor, true, nil
	}
	anchor.From, anchor.To = lo, hi
	return anchor, false, nil
}

// transformAnchorThroughMark mirrors the executor's mark edit at mark-run
// granularity, verifies the normalized result against the accepted block, and
// maps the anchor through the per-run normalization. A mark edit leaves the code
// points intact but can merge adjacent equal-mark runs and compose text at the
// join; rebuilding the edit (rather than scanning progressively longer prefixes
// of the accepted runs) keeps the mapping linear and faithful (GROVE-162/164).
func transformAnchorThroughMark(anchor Anchor, beforeBlock, after *document.Node, transition Transition) (Anchor, bool, error) {
	if slices.Equal(readInline(beforeBlock).text, readInline(after).text) {
		return anchor, false, nil
	}
	edited, err := markEditRuns(blockRuns(beforeBlock), transition.Command)
	if err != nil {
		return anchor, false, err
	}
	accepted, startBounds, endBounds := normalizeRuns(edited)
	if !slices.Equal(accepted, readInline(after).text) {
		return anchor, false, conflict("formatting also changed text offsets")
	}
	return remapByOffsets(anchor, startBounds, endBounds)
}

// markEditRuns mirrors document.editMarks: split the target range out, transform
// its marks, and reassemble. Normalization (in normalizeRuns) then merges
// adjacent equal-mark runs.
func markEditRuns(runs []runSegment, cmd document.Command) ([]runSegment, error) {
	total := runsLen(runs)
	from, to := cmd.Target.From, cmd.Target.To
	if from < 0 || to > total || from >= to {
		return nil, conflict("committed mark range is invalid")
	}
	mid := sliceRuns(runs, from, to)
	transform, err := markRunTransform(cmd, mid)
	if err != nil {
		return nil, err
	}
	for i := range mid {
		mid[i].marks = transform(mid[i].marks)
	}
	var out []runSegment
	out = append(out, sliceRuns(runs, 0, from)...)
	out = append(out, mid...)
	out = append(out, sliceRuns(runs, to, total)...)
	return out, nil
}

// markRunTransform mirrors document.markTransform, resolving toggle against the
// current range content. Failures indicate an inconsistent committed transition.
func markRunTransform(cmd document.Command, mid []runSegment) (func([]document.Mark) []document.Mark, error) {
	switch cmd.Type {
	case document.CmdFormatRange:
		switch cmd.Mark {
		case document.MarkBold, document.MarkItalic, document.MarkCode:
		default:
			return nil, conflict("committed formatRange mark is invalid")
		}
		action := cmd.Action
		switch action {
		case document.FormatAdd, document.FormatRemove:
		case document.FormatToggle:
			all := true
			for _, s := range mid {
				if !hasRunMarkType(s.marks, cmd.Mark) {
					all = false
					break
				}
			}
			if all {
				action = document.FormatRemove
			} else {
				action = document.FormatAdd
			}
		default:
			return nil, conflict("committed formatRange action is invalid")
		}
		if action == document.FormatAdd {
			return func(m []document.Mark) []document.Mark { return addRunMarkType(m, cmd.Mark) }, nil
		}
		return func(m []document.Mark) []document.Mark { return removeRunMarkType(m, cmd.Mark) }, nil

	case document.CmdSetLink:
		if !document.ValidLinkHref(cmd.Href) {
			return nil, conflict("committed setLink href is invalid")
		}
		href := cmd.Href
		return func(m []document.Mark) []document.Mark {
			m = removeRunMarkType(m, document.MarkLink)
			return append(m, document.Mark{Type: document.MarkLink, Attrs: map[string]any{"href": href}})
		}, nil

	case document.CmdRemoveLink:
		return func(m []document.Mark) []document.Mark { return removeRunMarkType(m, document.MarkLink) }, nil
	}
	return nil, conflict("not a mark command")
}

func hasRunMarkType(marks []document.Mark, t string) bool {
	for _, m := range marks {
		if m.Type == t {
			return true
		}
	}
	return false
}

func addRunMarkType(marks []document.Mark, t string) []document.Mark {
	if hasRunMarkType(marks, t) {
		return marks
	}
	return append(marks, document.Mark{Type: t})
}

func removeRunMarkType(marks []document.Mark, t string) []document.Mark {
	var out []document.Mark
	for _, m := range marks {
		if m.Type != t {
			out = append(out, m)
		}
	}
	return out
}

func transformAnchorThroughSplit(anchor Anchor, beforeBlock, after *document.Node, cmd document.Command) (Anchor, bool, error) {
	split := cmd.Target.From
	if beforeBlock == nil || after == nil {
		return anchor, false, conflict("committed split does not match its recorded offset")
	}
	runs := blockRuns(beforeBlock)
	if split < 0 || split > runsLen(runs) {
		return anchor, false, conflict("committed split does not match its recorded offset")
	}
	retained, startBounds, endBounds := normalizeRuns(sliceRuns(runs, 0, split))
	if !slices.Equal(retained, readInline(after).text) {
		return anchor, false, conflict("retained block does not match the split prefix")
	}
	// The portion after the split does not follow (v1 limitation); an anchor
	// at or past the split, or an empty remainder, orphans.
	if anchor.From >= split {
		return anchor, true, nil
	}
	to := anchor.To
	if to > split {
		to = split
	}
	if anchor.From == anchor.To {
		p := startBounds[anchor.From]
		anchor.From, anchor.To = p, p
		return anchor, false, nil
	}
	from, newTo, orphaned := coverRange(anchor.From, to, startBounds, endBounds)
	if orphaned {
		return anchor, true, nil
	}
	anchor.From, anchor.To = from, newTo
	return anchor, false, nil
}

func transformAnchorThroughMerge(anchor Anchor, beforeBlock *document.Node, transition Transition) (Anchor, bool, error) {
	if beforeBlock == nil {
		return anchor, false, conflict("merge target has no parent container")
	}
	parent, idx := blockParent(transition.Before, anchor.NodeID)
	if parent == nil {
		return anchor, false, conflict("merge target has no parent container")
	}
	dest := mergeDestination(parent, idx)
	if dest == nil {
		return anchor, false, conflict("merge has no destination block")
	}
	merged, ambiguous := findBlock(transition.After, dest.ID())
	if ambiguous || merged == nil {
		return anchor, false, conflict("merge destination missing after acceptance")
	}
	destRuns := blockRuns(dest)
	accepted, startBounds, endBounds := normalizeRuns(concatRuns(destRuns, blockRuns(beforeBlock)))
	if !slices.Equal(accepted, readInline(merged).text) {
		return anchor, false, conflict("merged block does not match the recorded append")
	}
	// The anchor follows the source text into the destination; the join may
	// compose within equal-mark runs, so map by the normalized boundary table.
	destLen := runsLen(destRuns)
	fi, ti := destLen+anchor.From, destLen+anchor.To
	if anchor.From == anchor.To {
		p := startBounds[fi]
		anchor.NodeID = dest.ID()
		anchor.From, anchor.To = p, p
		return anchor, false, nil
	}
	from, to, orphaned := coverRange(fi, ti, startBounds, endBounds)
	if orphaned {
		return anchor, true, nil
	}
	anchor.NodeID = dest.ID()
	anchor.From, anchor.To = from, to
	return anchor, false, nil
}

// runSegment is one text run with its marks, mirroring document.segment. The
// helpers below reproduce the executor's inline normalization at run
// granularity so anchor mapping never drifts from document.Apply.
type runSegment struct {
	marks []document.Mark
	text  []rune
}

func blockRuns(block *document.Node) []runSegment {
	var runs []runSegment
	for _, c := range block.Content {
		if c != nil && c.Type == document.TypeText {
			runs = append(runs, runSegment{marks: c.Marks, text: []rune(c.Text)})
		}
	}
	return runs
}

func runsLen(runs []runSegment) int {
	total := 0
	for _, r := range runs {
		total += len(r.text)
	}
	return total
}

func concatRuns(a, b []runSegment) []runSegment {
	out := make([]runSegment, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

// sliceRuns mirrors document.sliceSegments: the runs overlapping [start,end).
func sliceRuns(runs []runSegment, start, end int) []runSegment {
	var out []runSegment
	pos := 0
	for _, r := range runs {
		segStart, segEnd := pos, pos+len(r.text)
		lo, hi := max(start, segStart), min(end, segEnd)
		if lo < hi {
			out = append(out, runSegment{marks: r.marks, text: r.text[lo-segStart : hi-segStart]})
		}
		pos = segEnd
	}
	return out
}

// inheritedRunMarks mirrors document.inheritedMarks: the marks of the character
// left of the insertion offset; at offset 0 the first character's marks; none
// in an empty block.
func inheritedRunMarks(runs []runSegment, from, total int) []document.Mark {
	if total == 0 {
		return nil
	}
	idx := from - 1
	if from == 0 {
		idx = 0
	}
	pos := 0
	for _, r := range runs {
		if idx < pos+len(r.text) {
			return r.marks
		}
		pos += len(r.text)
	}
	return nil
}

// canonicalMarks mirrors document.sortMarks (type, then href) so runs whose
// marks are the same set in a different order — as historical decoded snapshots
// preserve — compare equal and compose, exactly as the executor does after it
// sorts (GROVE-164).
func canonicalMarks(marks []document.Mark) []document.Mark {
	if len(marks) < 2 {
		return marks
	}
	out := make([]document.Mark, len(marks))
	copy(out, marks)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		ah, _ := out[i].Attrs["href"].(string)
		bh, _ := out[j].Attrs["href"].(string)
		return ah < bh
	})
	return out
}

// normalizeRuns mirrors document.normalizeInline: NFC each run, drop empties,
// and merge adjacent equal-mark runs (compared in canonical sort order) with
// re-NFC of the joined text. It returns the accepted text plus two boundary
// tables indexing the concatenation of the input run texts: startBounds[k] is
// the accepted left edge of code point k (startBounds[n] is the accepted
// length), and endBounds[k] is the accepted right edge of code point k-1
// (endBounds[0] is 0). Composition happens only within an equal-mark group, so
// different-mark boundaries stay intact. The tables are built from per-code-point
// identity spans, not prefix lengths, in linear time (GROVE-162/165).
func normalizeRuns(runs []runSegment) ([]rune, []int, []int) {
	var nonEmpty []runSegment
	total := 0
	for _, r := range runs {
		if len(r.text) > 0 {
			nonEmpty = append(nonEmpty, r)
			total += len(r.text)
		}
	}
	canon := make([][]document.Mark, len(nonEmpty))
	for i, r := range nonEmpty {
		canon[i] = canonicalMarks(r.marks)
	}
	startBounds := make([]int, total+1)
	endBounds := make([]int, total+1)
	var out []rune
	rawPos := 0
	for i := 0; i < len(nonEmpty); {
		j := i
		var group []runSegment
		groupLen := 0
		for j < len(nonEmpty) && sameMarks(canon[i], canon[j]) {
			group = append(group, nonEmpty[j])
			groupLen += len(nonEmpty[j].text)
			j++
		}
		acc, spans := normalizeGroup(group)
		sb, eb := boundsFromSpans(spans, len(acc))
		for k := 0; k <= groupLen; k++ {
			startBounds[rawPos+k] = len(out) + sb[k]
			endBounds[rawPos+k] = len(out) + eb[k]
		}
		out = append(out, acc...)
		rawPos += groupLen
		i = j
	}
	return out, startBounds, endBounds
}

// normalizeGroup reproduces document.normalizeInline within one equal-mark
// group: each run is NFC-normalized individually, then folded left-to-right by
// re-NFC-ing the accumulated prefix joined with the next normalized run. The
// executor normalizes incrementally this way, and stream-safe NFC is not
// confluent between a single whole-group pass and that pairwise fold once
// combining grapheme joiners (U+034F) are generated: a long combining run split
// across runs gains a joiner per fragment, so a single pass would place fewer
// joiners than the accepted snapshot and the splice verify would falsely
// conflict (GROVE-170). The returned spans map each input code point (the
// concatenation of the group's raw run texts) to its accepted [start,end) span,
// composed through every fold step so anchor offsets stay faithful.
//
// The fold is incremental: NFC segments normalize independently and the
// stream-safe joiner count resets at every segmentation boundary (a starter,
// norm.Properties.BoundaryBefore), so joining the next run can only change the
// last open segment of the accumulated prefix. Everything before tailStart is
// finalized — its accepted text and spans are carried over untouched, never
// cloned, re-normalized, or remapped (GROVE-177). Only the open tail is joined
// with the new run and re-NFC-ed, and only the spans landing in that tail are
// remapped, so a mark removal over many short runs stays linear in the text
// rather than quadratic in the number of runs. The result is byte-identical to
// the whole-prefix pairwise fold because the finalized prefix maps identically
// through every join.
func normalizeGroup(group []runSegment) ([]rune, [][2]int) {
	var acc []rune
	var spans [][2]int
	// tailStart: accepted index where the last open NFC segment begins.
	// tailInput: input-code-point index where that segment's source begins;
	// spans[:tailInput] are finalized. Both advance monotonically.
	tailStart, tailInput := 0, 0
	for gi, r := range group {
		rn, rs := nfcSpan(r.text)
		if gi == 0 {
			// Own the accumulator buffer: nfcSpan may return r.text itself for
			// already-NFC runs, and run texts alias the caller's backing arrays
			// (sliceRuns sub-slices). The in-place tail append below must only
			// ever touch private memory, never a shared input run (GROVE-177).
			acc, spans = slices.Clone(rn), rs
			tailStart = lastSegmentStart(acc)
			for tailInput < len(spans) && spans[tailInput][1] <= tailStart {
				tailInput++
			}
			continue
		}
		oldAccLen := len(acc)
		// Re-normalize only the open tail joined with the new run; clone just the
		// tail, not the finalized prefix.
		tailRaw := append(slices.Clone(acc[tailStart:]), rn...)
		newTail, jt := nfcSpan(tailRaw)
		newAccLen := tailStart + len(newTail)
		// Remap the spans landing in the open tail. A single input rune can
		// decompose into several NFC segments (Tibetan U+0F43 -> U+0F42 U+0FB7,
		// both starters), so its span may straddle tailStart: map each edge on
		// demand rather than shifting the whole span by -tailStart, which would
		// index jt negatively for the prefix side (GROVE-182). Edges below
		// tailStart sit in the finalized prefix and map identically.
		for k := tailInput; k < len(spans); k++ {
			spans[k] = remapSpanJoin(spans[k], tailStart, jt, newAccLen)
		}
		for _, sp := range rs {
			shifted := [2]int{sp[0] + oldAccLen, sp[1] + oldAccLen}
			spans = append(spans, remapSpanJoin(shifted, tailStart, jt, newAccLen))
		}
		acc = append(acc[:tailStart], newTail...)
		tailStart += lastSegmentStart(newTail)
		for tailInput < len(spans) && spans[tailInput][1] <= tailStart {
			tailInput++
		}
	}
	return acc, spans
}

// lastSegmentStart returns the accepted index where the last NFC segment of rs
// begins: the greatest position p > 0 that is a segmentation starter
// (norm.Properties.BoundaryBefore), or 0 when rs is a single segment. Text
// before this index is finalized and cannot interact with appended runs.
func lastSegmentStart(rs []rune) int {
	for p := len(rs) - 1; p > 0; p-- {
		if streamSafeStarter(rs[p]) {
			return p
		}
	}
	return 0
}

// remapSpanJoin maps an accepted [start,end) span through an open-tail join.
// Positions below tailStart lie in the finalized prefix and are unchanged;
// positions at or above it are tail-relative indices into the join's per-position
// spans jt, lifted back by tailStart. A span may straddle tailStart when one
// input rune decomposes into multiple NFC segments, so each edge is mapped
// independently (GROVE-182). newAccLen is the accepted length after the join.
func remapSpanJoin(span [2]int, tailStart int, jt [][2]int, newAccLen int) [2]int {
	s, e := span[0], span[1]
	if s == e {
		ns := joinLeft(s, tailStart, jt, newAccLen)
		return [2]int{ns, ns}
	}
	return [2]int{joinLeft(s, tailStart, jt, newAccLen), joinRight(e-1, tailStart, jt, newAccLen)}
}

// joinLeft maps a range-start boundary at accepted position p through the join.
func joinLeft(p, tailStart int, jt [][2]int, newAccLen int) int {
	if p < tailStart {
		return p
	}
	q := p - tailStart
	if q >= len(jt) {
		return newAccLen
	}
	return tailStart + jt[q][0]
}

// joinRight maps a range-end boundary given the accepted position p of its last
// covered code point (span end - 1) through the join.
func joinRight(p, tailStart int, jt [][2]int, newAccLen int) int {
	if p < tailStart {
		return p + 1
	}
	q := p - tailStart
	if q >= len(jt) {
		return newAccLen
	}
	return tailStart + jt[q][1]
}

// remapSpan composes one input code point's [start,end) span (relative to a
// segment beginning at offset within the joined text) through the join's
// per-position spans js. An empty span collapses to the accepted boundary at
// its position; the terminal boundary maps to the accepted length.
func remapSpan(span [2]int, js [][2]int, offset, accLen int) [2]int {
	s, e := span[0]+offset, span[1]+offset
	if s == e {
		if s >= len(js) {
			return [2]int{accLen, accLen}
		}
		ns := js[s][0]
		return [2]int{ns, ns}
	}
	return [2]int{js[s][0], js[e-1][1]}
}

// boundsFromSpans derives the start/end boundary tables from per-code-point
// accepted spans. A range start takes its code point's left edge; a range end
// takes the preceding code point's right edge.
func boundsFromSpans(spans [][2]int, accLen int) ([]int, []int) {
	n := len(spans)
	sb := make([]int, n+1)
	eb := make([]int, n+1)
	for k := 0; k <= n; k++ {
		if k == n {
			sb[k] = accLen
		} else {
			sb[k] = spans[k][0]
		}
		if k == 0 {
			eb[k] = 0
		} else {
			eb[k] = spans[k-1][1]
		}
	}
	return sb, eb
}

// nfcSpan normalizes raw to NFC and returns, for each input code point, the
// [start,end) span of accepted positions it maps to. It splits raw into NFC
// segments at canonical boundaries (norm.BoundaryBefore), so each segment
// normalizes independently; this is linear for plain text, where every starter
// is its own segment, and avoids re-normalizing every prefix (GROVE-162).
//
// Within a segment, each input code point maps to the accepted span its
// canonical-decomposition atoms land in, tracking identity through decomposition,
// reordering, and recomposition (GROVE-165/168) rather than matching by value.
func nfcSpan(raw []rune) ([]rune, [][2]int) {
	spans := make([][2]int, len(raw))
	// Already-NFC text is unchanged: every code point keeps its identity.
	if norm.NFC.IsNormalString(string(raw)) {
		for i := range raw {
			spans[i] = [2]int{i, i + 1}
		}
		return raw, spans
	}
	accepted := make([]rune, 0, len(raw))
	var buf [4]byte
	segStart := 0
	flush := func(end int) {
		seg := raw[segStart:end]
		if len(seg) == 0 {
			return
		}
		base := len(accepted)
		if len(seg) == 1 {
			acc := normRunes(seg)
			spans[segStart] = [2]int{base, base + len(acc)}
			accepted = append(accepted, acc...)
			segStart = end
			return
		}
		acc := normRunes(seg)
		// Track provenance through canonical decomposition: expand each side to
		// NFD atoms tagged with its source index and put BOTH sides into canonical
		// order (GROVE-169). A precomposed accepted rune can contribute an atom that
		// belongs after a following mark, so ordering only the input would misalign
		// the positional zip. Canonically equivalent atoms then match in value and
		// order; each input rune's span is the accepted range its atoms land in. A
		// precomposed rune's components and a standalone mark of the same value keep
		// distinct identities (GROVE-168), and a precomposed rune whose components
		// spread across several accepted runes spans them all.
		rawAtoms := insertCGJFences(decomposeAtoms(seg))
		orderAtoms(rawAtoms)
		accAtoms := decomposeAtoms(acc)
		orderAtoms(accAtoms)
		minAcc := make([]int, len(seg))
		maxAcc := make([]int, len(seg))
		for i := range minAcc {
			minAcc[i], maxAcc[i] = len(acc), -1
		}
		// Align the two canonically ordered atom sequences by value, verifying each
		// match before assigning provenance. Stream-safe NFC inserts combining
		// grapheme joiners (U+034F) after every 30 non-starters; those generated
		// joiners have no source counterpart, so skip them on the accepted side
		// rather than collapsing the segment. A joiner already present in the input
		// matches by value and keeps its ownership (GROVE-170). The source side carries
		// matching generated fences (src < 0) so canonical ordering cannot move a mark
		// across a joiner boundary; skip those fences here (GROVE-171).
		ri, ai := 0, 0
		for ri < len(rawAtoms) && ai < len(accAtoms) {
			if rawAtoms[ri].src < 0 {
				ri++
				continue
			}
			switch {
			case rawAtoms[ri].r == accAtoms[ai].r:
				aj := accAtoms[ai].src
				src := rawAtoms[ri].src
				if aj < minAcc[src] {
					minAcc[src] = aj
				}
				if aj > maxAcc[src] {
					maxAcc[src] = aj
				}
				ri++
				ai++
			case accAtoms[ai].r == cgj:
				ai++
			default:
				// Canonically equivalent sequences must align; if they ever do not,
				// leave the remaining source runes to the conservative fallback.
				ri = len(rawAtoms)
			}
		}
		for i := range seg {
			if maxAcc[i] < 0 {
				spans[segStart+i] = [2]int{base, base + 1}
			} else {
				spans[segStart+i] = [2]int{base + minAcc[i], base + maxAcc[i] + 1}
			}
		}
		accepted = append(accepted, acc...)
		segStart = end
	}
	for i, r := range raw {
		if i > 0 {
			n := utf8.EncodeRune(buf[:], r)
			if norm.NFC.Properties(buf[:n]).BoundaryBefore() {
				flush(i)
			}
		}
	}
	flush(len(raw))
	return accepted, spans
}

// atom is one canonical-decomposition (NFD) rune tagged with the index of the
// source rune it came from and its canonical combining class.
type atom struct {
	r   rune
	src int
	ccc int
}

// cgj is the combining grapheme joiner (U+034F) that stream-safe NFC inserts
// after every 30 non-starters to bound lookahead. It has canonical combining
// class 0 and no source counterpart when normalization generates it.
const cgj rune = 0x034F

// streamSafeMaxNonStarters mirrors norm.maxNonStarters: the executor inserts a
// CGJ once a segment would exceed this many consecutive non-starters.
const streamSafeMaxNonStarters = 30

// insertCGJFences mirrors the executor's stream-safe segmentation on the source
// atoms: it inserts a generated CGJ fence (src = -1) after every 30 consecutive
// non-starters, resetting the count at any segmentation starter. Canonical ordering
// then cannot move a mark across a fence, exactly as the accepted text keeps marks
// on their own side of a generated joiner; without this, a lower-class mark inserted
// after a long same-class run reorders across the joiner on the source side only,
// the atom sequences diverge, and the fallback misattaches the anchor (GROVE-171).
// Counting decomposed atoms reproduces norm.streamSafe's per-rune leading/trailing
// non-starter counts, including the trailing marks of precomposed starters, and is
// linear in the atom count.
//
// The reset test is the executor's segmentation boundary (norm.Properties.
// BoundaryBefore), NOT ccc == 0: Hangul Jamo V (U+1161–U+11A7) and T (U+11A8–U+11FF)
// have canonical combining class 0 yet combine backward, so norm.streamSafe counts
// them as non-starters (nLead > 0) and a long Jamo run overflows into a generated
// joiner just like a combining-mark run. Resetting on ccc == 0 alone missed those
// fences and diverged from the accepted text (GROVE-180).
func insertCGJFences(atoms []atom) []atom {
	out := make([]atom, 0, len(atoms))
	count := 0
	for _, a := range atoms {
		if streamSafeStarter(a.r) {
			count = 0
			out = append(out, a)
			continue
		}
		count++
		if count > streamSafeMaxNonStarters {
			out = append(out, atom{r: cgj, src: -1, ccc: 0})
			count = 1
		}
		out = append(out, a)
	}
	return out
}

// streamSafeStarter reports whether r begins a new stream-safe segment, matching
// the executor's segmentation (norm.Properties.BoundaryBefore: ccc == 0 and not
// combining backward). It is the reset condition for fence counting; canonical
// ordering still uses ccc, so a ccc-0 non-starter such as a Hangul Jamo V/T stays
// in place while counting toward the joiner overflow (GROVE-180).
func streamSafeStarter(r rune) bool {
	var buf [4]byte
	n := utf8.EncodeRune(buf[:], r)
	return norm.NFC.Properties(buf[:n]).BoundaryBefore()
}

// decomposeAtoms expands rs to NFD atoms, tagging each with its source index.
func decomposeAtoms(rs []rune) []atom {
	var atoms []atom
	for i, r := range rs {
		for _, a := range []rune(norm.NFD.String(string(r))) {
			atoms = append(atoms, atom{r: a, src: i, ccc: runeCCC(a)})
		}
	}
	return atoms
}

// orderAtoms puts atoms into canonical order: combining marks (ccc > 0) are
// stably sorted by class within each starter-delimited run, leaving starters
// (ccc == 0) in place. This mirrors the canonical ordering step of NFC/NFD. A
// run that is already non-decreasing (the common case of a long sequence of
// same-class marks) is left untouched, keeping the work linear as combining
// runs grow (GROVE-170).
func orderAtoms(atoms []atom) {
	i := 0
	for i < len(atoms) {
		if atoms[i].ccc == 0 {
			i++
			continue
		}
		j := i
		ordered := true
		for j < len(atoms) && atoms[j].ccc > 0 {
			if j > i && atoms[j].ccc < atoms[j-1].ccc {
				ordered = false
			}
			j++
		}
		if !ordered {
			sort.SliceStable(atoms[i:j], func(a, b int) bool { return atoms[i+a].ccc < atoms[i+b].ccc })
		}
		i = j
	}
}

func runeCCC(r rune) int {
	var buf [4]byte
	n := utf8.EncodeRune(buf[:], r)
	return int(norm.NFC.Properties(buf[:n]).CCC())
}

// blockParent finds the container holding the block with the given ID and the
// block's index within it, mirroring how mergeWithPrevious locates siblings.
func blockParent(snapshot *document.Envelope, id string) (*document.Node, int) {
	var parent *document.Node
	var idx int
	var walk func(*document.Node) bool
	walk = func(node *document.Node) bool {
		if node == nil {
			return false
		}
		for i, child := range node.Content {
			if child == nil {
				continue
			}
			if child.IsBlock() {
				if child.ID() == id {
					parent, idx = node, i
					return true
				}
				continue
			}
			if walk(child) {
				return true
			}
		}
		return false
	}
	walk(snapshot.Content)
	return parent, idx
}

// mergeDestination resolves the previous sibling a merge appends into,
// following list boundaries to the deepest last block like document.lastBlock.
func mergeDestination(parent *document.Node, idx int) *document.Node {
	if idx == 0 {
		return nil
	}
	prev := parent.Content[idx-1]
	for prev != nil && !prev.IsBlock() {
		if !(document.IsList(prev.Type) || prev.Type == document.TypeListItem) || len(prev.Content) == 0 {
			return nil
		}
		prev = prev.Content[len(prev.Content)-1]
	}
	return prev
}
