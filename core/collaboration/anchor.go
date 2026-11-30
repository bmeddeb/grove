package collaboration

import (
	"slices"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/document"
)

// normRunes returns the NFC form of a rune slice.
func normRunes(text []rune) []rune {
	return []rune(document.NormalizeString(string(text)))
}

// normLen is the code-point length of the NFC form of text.
func normLen(text []rune) int {
	return utf8.RuneCountInString(document.NormalizeString(string(text)))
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
// excluded, overlapping replacements clamp to the surviving original text, a
// split clamps to the retained block, a merge follows the text into the
// previous sibling, and a removed block orphans the anchor. The second result
// reports orphaning; an orphaned anchor freezes at its last valid range and
// ignores the remaining transitions. Unlike Rebase, overlapping edits never
// conflict — the annotation stays readable. Errors are reserved for
// inconsistent transitions (a recorded command that does not match its
// snapshots) or an anchor that is invalid at the base revision, and the
// original anchor is returned unchanged with them.
//
// Offsets are mapped against the executor's per-mark-run normalization, not a
// whole-block NFC: document.Normalize composes text only within equal-mark runs
// (and across joins that become equal-mark), so a composing sequence spanning
// different marks is preserved. Mapping whole-block NFC would both false-
// conflict on those preserved boundaries and misplace offsets (GROVE-159/160).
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
			if after == nil {
				return anchor, false, conflict("formatting also changed text offsets")
			}
			return transformAnchorThroughMark(anchor, oldText, after)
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
					accepted, offsets := normalizeRuns(concatRuns(blockRuns(dest), blockRuns(src)))
					if slices.Equal(accepted, newText) {
						return remapByOffsets(anchor, offsets)
					}
				}
			}
		}
	}
	// Pure normalization of a non-canonical block rewrites its text in place.
	if beforeBlock != nil {
		accepted, offsets := normalizeRuns(blockRuns(beforeBlock))
		if slices.Equal(accepted, newText) {
			return remapByOffsets(anchor, offsets)
		}
	}
	return anchor, true, nil
}

func runePrefix(text, prefix []rune) bool {
	return len(text) >= len(prefix) && slices.Equal(text[:len(prefix)], prefix)
}

// remapByOffsets maps both endpoints through a raw->accepted offset table. A
// non-collapsed range whose text fully composes away orphans.
func remapByOffsets(anchor Anchor, offsets []int) (Anchor, bool, error) {
	from, to := offsets[anchor.From], offsets[anchor.To]
	if anchor.From < anchor.To && from >= to {
		return anchor, true, nil
	}
	anchor.From, anchor.To = from, to
	return anchor, false, nil
}

// transformAnchorThroughText rebuilds the executor's splice at mark-run
// granularity, verifies it against the accepted block, and maps the anchor
// through the resulting per-run normalization. Range starts and collapsed
// points take the boundary AFTER an insertion at their offset; range ends take
// the boundary BEFORE it (GROVE-161). When normalization changes no lengths the
// mapping reduces to the raw splice arithmetic.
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
	accepted, offsets := normalizeRuns(splice)
	if !slices.Equal(accepted, readInline(after).text) {
		return anchor, false, conflict("committed text change does not match its recorded splice")
	}
	if start == end && len(replacement) == 0 {
		return anchor, false, nil
	}
	replLen := len(replacement)
	// rawPos translates an original offset to its position in the raw splice.
	mapStart := func(k int) int {
		switch {
		case k < start:
			return offsets[k]
		case k <= end:
			return offsets[start+replLen]
		default:
			return offsets[start+replLen+(k-end)]
		}
	}
	mapEnd := func(k int) int {
		switch {
		case k <= start:
			return offsets[k]
		case k <= end:
			return offsets[start]
		default:
			return offsets[start+replLen+(k-end)]
		}
	}
	if anchor.From == anchor.To {
		p := mapStart(anchor.From)
		anchor.From, anchor.To = p, p
		return anchor, false, nil
	}
	from, to := mapStart(anchor.From), mapEnd(anchor.To)
	if from >= to {
		return anchor, true, nil
	}
	anchor.From, anchor.To = from, to
	return anchor, false, nil
}

// transformAnchorThroughMark maps an anchor through a formatting command. A
// mark edit leaves the code points intact but can merge adjacent equal-mark
// runs and compose text at the join. The accepted block's runs partition the
// original text into those groups; recovering each group's raw span by NFC
// prefix matching yields the offset map without re-implementing mark logic.
func transformAnchorThroughMark(anchor Anchor, oldText []rune, after *document.Node) (Anchor, bool, error) {
	if slices.Equal(oldText, readInline(after).text) {
		return anchor, false, nil
	}
	offsets, ok := markOffsets(oldText, after)
	if !ok {
		return anchor, false, conflict("formatting also changed text offsets")
	}
	return remapByOffsets(anchor, offsets)
}

// markOffsets recovers a raw->accepted offset table for a mark edit by walking
// the accepted block's runs and matching each run's NFC text against the
// shortest consuming span of the original text. It fails if the accepted text
// is not a per-run composition of the original (an inconsistent transition).
func markOffsets(oldText []rune, after *document.Node) ([]int, bool) {
	offsets := make([]int, len(oldText)+1)
	rawStart, accStart := 0, 0
	for _, run := range blockRuns(after) {
		acc := run.text
		rawEnd := rawStart
		for rawEnd <= len(oldText) && !slices.Equal(normRunes(oldText[rawStart:rawEnd]), acc) {
			rawEnd++
		}
		if rawEnd > len(oldText) {
			return nil, false
		}
		for k := rawStart; k <= rawEnd; k++ {
			offsets[k] = accStart + normLen(oldText[rawStart:k])
		}
		accStart += len(acc)
		rawStart = rawEnd
	}
	if rawStart != len(oldText) {
		return nil, false
	}
	offsets[len(oldText)] = accStart
	return offsets, true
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
	retained, offsets := normalizeRuns(sliceRuns(runs, 0, split))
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
	from, newTo := offsets[anchor.From], offsets[to]
	if anchor.From < anchor.To && from >= newTo {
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
	accepted, offsets := normalizeRuns(concatRuns(destRuns, blockRuns(beforeBlock)))
	if !slices.Equal(accepted, readInline(merged).text) {
		return anchor, false, conflict("merged block does not match the recorded append")
	}
	// The anchor follows the source text into the destination; the join may
	// compose within equal-mark runs, so map by the normalized prefix length.
	destLen := runsLen(destRuns)
	from, to := offsets[destLen+anchor.From], offsets[destLen+anchor.To]
	if anchor.From < anchor.To && from >= to {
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

// normalizeRuns mirrors document.normalizeInline: NFC each run, drop empties,
// and merge adjacent equal-mark runs with re-NFC of the joined text. It returns
// the accepted text and a table mapping every raw input boundary (indexing the
// concatenation of the input run texts) to its accepted code-point offset.
// Composition happens only within an equal-mark group, so a prefix of a group
// maps by its own NFC length while different-mark boundaries stay intact.
func normalizeRuns(runs []runSegment) ([]rune, []int) {
	var nonEmpty []runSegment
	total := 0
	for _, r := range runs {
		if len(r.text) > 0 {
			nonEmpty = append(nonEmpty, r)
			total += len(r.text)
		}
	}
	offsets := make([]int, total+1)
	var out []rune
	rawPos := 0
	for i := 0; i < len(nonEmpty); {
		j := i
		var groupRaw []rune
		for j < len(nonEmpty) && sameMarks(nonEmpty[i].marks, nonEmpty[j].marks) {
			groupRaw = append(groupRaw, nonEmpty[j].text...)
			j++
		}
		for p := 0; p <= len(groupRaw); p++ {
			offsets[rawPos+p] = len(out) + normLen(groupRaw[:p])
		}
		out = append(out, normRunes(groupRaw)...)
		rawPos += len(groupRaw)
		i = j
	}
	return out, offsets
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