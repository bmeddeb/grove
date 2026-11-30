package collaboration

import (
	"slices"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/document"
)

// normRunes returns the NFC form of a rune slice. document.Apply normalizes
// every accepted edit, so an anchor must be mapped against the normalized
// result, not the raw splice (GROVE-156).
func normRunes(text []rune) []rune {
	return []rune(document.NormalizeString(string(text)))
}

// normLen is the code-point length of the NFC form of text. A prefix of an
// NFC string is NFC, so for a normalized block this equals len(text); it only
// differs when normalization composes characters at a splice or join boundary.
func normLen(text []rune) int {
	return utf8.RuneCountInString(document.NormalizeString(string(text)))
}

func joinRunes(segs ...[]rune) []rune {
	var out []rune
	for _, s := range segs {
		out = append(out, s...)
	}
	return out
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

	if cmd.Target.NodeID == anchor.NodeID {
		switch {
		case isTextCommand(cmd.Type):
			if after == nil {
				return anchor, false, conflict("accepted text edit removed its block")
			}
			return transformAnchorThroughText(anchor, oldText, readInline(after).text, transition)
		case isMarkCommand(cmd.Type):
			if after == nil {
				return anchor, false, conflict("formatting also changed text offsets")
			}
			newText := readInline(after).text
			if slices.Equal(oldText, newText) {
				return anchor, false, nil
			}
			// Removing a mark can merge adjacent equal-mark runs and compose
			// text at the join (e.g. "Cafe" + bold acute -> "Café").
			if slices.Equal(normRunes(oldText), newText) {
				next, orphaned := remapWholeBlock(anchor, oldText)
				return next, orphaned, nil
			}
			return anchor, false, conflict("formatting also changed text offsets")
		case cmd.Type == document.CmdSplitBlock:
			return transformAnchorThroughSplit(anchor, oldText, after, cmd)
		case cmd.Type == document.CmdMergeWithPrevious:
			return transformAnchorThroughMerge(anchor, oldText, transition)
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
	// appended source text may compose with the destination tail. The anchor
	// stays in the original destination prefix, whose length is preserved.
	if cmd.Type == document.CmdMergeWithPrevious {
		src, ambiguous := findBlock(transition.Before, cmd.Target.NodeID)
		if !ambiguous && src != nil {
			if parent, idx := blockParent(transition.Before, cmd.Target.NodeID); parent != nil {
				if dest := mergeDestination(parent, idx); dest != nil && dest.ID() == anchor.NodeID {
					if slices.Equal(normRunes(joinRunes(oldText, readInline(src).text)), newText) {
						return anchor, false, nil
					}
				}
			}
		}
	}
	// Pure normalization of a non-canonical block rewrites its text in place.
	if slices.Equal(normRunes(oldText), newText) {
		next, orphaned := remapWholeBlock(anchor, oldText)
		return next, orphaned, nil
	}
	return anchor, true, nil
}

// remapWholeBlock maps an anchor through a whole-block normalization (no
// splice): each endpoint moves to the normalized length of the prefix before
// it. A non-collapsed range whose text fully composes away orphans.
func remapWholeBlock(anchor Anchor, oldText []rune) (Anchor, bool) {
	from := normLen(oldText[:anchor.From])
	to := normLen(oldText[:anchor.To])
	if anchor.From < anchor.To && from >= to {
		return anchor, true
	}
	anchor.From, anchor.To = from, to
	return anchor, false
}

func runePrefix(text, prefix []rune) bool {
	return len(text) >= len(prefix) && slices.Equal(text[:len(prefix)], prefix)
}

// transformAnchorThroughText verifies the recorded splice modulo NFC and maps
// the anchor instead of conflicting on overlap. When normalization is a no-op
// the raw splice holds exactly and the strict arithmetic applies; when the
// accepted text is the NFC form of the splice, endpoints map by normalized
// prefix length. A per-mark-run result that matches neither is accepted only
// if it equals what document.Apply produces, so a valid edit never conflicts.
func transformAnchorThroughText(anchor Anchor, before, after []rune, transition Transition) (Anchor, bool, error) {
	cmd := transition.Command
	start, end := cmd.Target.From, cmd.Target.To
	replacement := []rune(document.NormalizeString(cmd.Text))
	if start < 0 || end < start || end > len(before) {
		return anchor, false, conflict("committed text range is invalid")
	}
	if cmd.Type == document.CmdInsertText && start != end {
		return anchor, false, conflict("committed insertion is not collapsed")
	}
	spliced := joinRunes(before[:start], replacement, before[end:])
	if slices.Equal(spliced, after) {
		if start == end && len(replacement) == 0 {
			return anchor, false, nil
		}
		next, orphaned := mapAnchorStrict(anchor, start, end, len(replacement))
		return next, orphaned, nil
	}
	if !slices.Equal(normRunes(spliced), after) {
		// Whole-block NFC can differ from the executor's per-mark-run
		// normalization at cross-mark boundaries. Fall back to the executor.
		expected, err := document.Apply(transition.Before, cmd)
		if err != nil {
			return anchor, false, conflict("committed text change does not match its recorded splice")
		}
		block, ambiguous := findBlock(expected, anchor.NodeID)
		if ambiguous || block == nil || !slices.Equal(readInline(block).text, after) {
			return anchor, false, conflict("committed text change does not match its recorded splice")
		}
	}
	next, orphaned := mapAnchorNormalized(anchor, before, start, end, replacement)
	return next, orphaned, nil
}

// mapAnchorStrict is the original splice arithmetic, exact when the accepted
// text equals the raw splice. Endpoints inside the replaced range clamp to its
// nearest surviving edge; an interior replacement is spanned when the anchor
// covers both sides.
func mapAnchorStrict(anchor Anchor, start, end, replLen int) (Anchor, bool) {
	delta := replLen - (end - start)
	if anchor.From == anchor.To {
		switch {
		case anchor.From >= end:
			anchor.From += delta
			anchor.To += delta
		case anchor.From > start:
			anchor.From = start + replLen
			anchor.To = anchor.From
		}
		return anchor, false
	}
	from, to := anchor.From, anchor.To
	switch {
	case from < start:
	case from >= end:
		from += delta
	default:
		from = start + replLen
	}
	switch {
	case to <= start:
	case to > end:
		to += delta
	default:
		to = start
	}
	if from >= to {
		return anchor, true
	}
	anchor.From, anchor.To = from, to
	return anchor, false
}

// mapAnchorNormalized maps endpoints by the normalized length of the prefix
// preceding them, so a combining mark inserted at a composition boundary keeps
// the anchor on the surviving original text. It reduces to mapAnchorStrict
// when normalization changes no lengths.
func mapAnchorNormalized(anchor Anchor, before []rune, start, end int, replacement []rune) (Anchor, bool) {
	mapOffset := func(k int) int {
		if k <= start {
			return normLen(before[:k])
		}
		return normLen(joinRunes(before[:start], replacement, before[end:k]))
	}
	if anchor.From == anchor.To {
		switch {
		case anchor.From >= end:
			anchor.From = mapOffset(anchor.From)
		case anchor.From > start:
			anchor.From = mapOffset(end)
		default:
			anchor.From = mapOffset(anchor.From)
		}
		anchor.To = anchor.From
		return anchor, false
	}
	from, to := anchor.From, anchor.To
	if from >= start && from < end {
		from = mapOffset(end)
	} else {
		from = mapOffset(from)
	}
	if to > start && to <= end {
		to = mapOffset(start)
	} else {
		to = mapOffset(to)
	}
	if from >= to {
		return anchor, true
	}
	anchor.From, anchor.To = from, to
	return anchor, false
}

func transformAnchorThroughSplit(anchor Anchor, oldText []rune, after *document.Node, cmd document.Command) (Anchor, bool, error) {
	split := cmd.Target.From
	if split < 0 || split > len(oldText) || after == nil {
		return anchor, false, conflict("committed split does not match its recorded offset")
	}
	if !slices.Equal(normRunes(oldText[:split]), readInline(after).text) {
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
	from := normLen(oldText[:anchor.From])
	newTo := normLen(oldText[:to])
	if anchor.From < anchor.To && from >= newTo {
		return anchor, true, nil
	}
	anchor.From, anchor.To = from, newTo
	return anchor, false, nil
}

func transformAnchorThroughMerge(anchor Anchor, oldText []rune, transition Transition) (Anchor, bool, error) {
	parent, idx := blockParent(transition.Before, anchor.NodeID)
	if parent == nil {
		return anchor, false, conflict("merge target has no parent container")
	}
	dest := mergeDestination(parent, idx)
	if dest == nil {
		return anchor, false, conflict("merge has no destination block")
	}
	destText := readInline(dest).text
	merged, ambiguous := findBlock(transition.After, dest.ID())
	if ambiguous || merged == nil {
		return anchor, false, conflict("merge destination missing after acceptance")
	}
	newText := readInline(merged).text
	if !slices.Equal(normRunes(joinRunes(destText, oldText)), newText) {
		return anchor, false, conflict("merged block does not match the recorded append")
	}
	// The anchor follows the source text into the destination; the join may
	// compose, so map by the normalized prefix length of destination+source.
	from := normLen(joinRunes(destText, oldText[:anchor.From]))
	to := normLen(joinRunes(destText, oldText[:anchor.To]))
	if anchor.From < anchor.To && from >= to {
		return anchor, true, nil
	}
	anchor.NodeID = dest.ID()
	anchor.From, anchor.To = from, to
	return anchor, false, nil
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
