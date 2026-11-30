package collaboration

import (
	"slices"

	"github.com/bmeddeb/grove/core/document"
)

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
			return transformAnchorThroughText(anchor, oldText, readInline(after).text, cmd)
		case isMarkCommand(cmd.Type):
			if after == nil || !slices.Equal(oldText, readInline(after).text) {
				return anchor, false, conflict("formatting also changed text offsets")
			}
			return anchor, false, nil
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
	return anchor, true, nil
}

func runePrefix(text, prefix []rune) bool {
	return len(text) >= len(prefix) && slices.Equal(text[:len(prefix)], prefix)
}

// transformAnchorThroughText verifies the recorded splice exactly as
// transformThroughText does for Rebase, then maps the anchor instead of
// conflicting on overlap. Keep the verification in sync with rebase.go.
func transformAnchorThroughText(anchor Anchor, before, after []rune, accepted document.Command) (Anchor, bool, error) {
	start, end := accepted.Target.From, accepted.Target.To
	replacement := []rune(document.NormalizeString(accepted.Text))
	if start < 0 || end < start || end > len(before) {
		return anchor, false, conflict("committed text range is invalid")
	}
	if accepted.Type == document.CmdInsertText && start != end {
		return anchor, false, conflict("committed insertion is not collapsed")
	}
	delta := len(replacement) - (end - start)
	if len(before)+delta != len(after) ||
		!slices.Equal(before[:start], after[:start]) ||
		!slices.Equal(replacement, after[start:start+len(replacement)]) ||
		!slices.Equal(before[end:], after[start+len(replacement):]) {
		return anchor, false, conflict("committed text change does not match its recorded splice")
	}
	if start == end && len(replacement) == 0 {
		return anchor, false, nil
	}

	if anchor.From == anchor.To {
		// A collapsed insertion point moves as a unit: the committed insertion
		// at the same offset comes first, and a point inside a replaced range
		// clamps to the end of the replacement.
		switch {
		case anchor.From >= end:
			anchor.From += delta
			anchor.To += delta
		case anchor.From > start:
			anchor.From = start + len(replacement)
			anchor.To = anchor.From
		}
		return anchor, false, nil
	}

	// Map each endpoint to the surviving original text. Endpoints inside the
	// replaced range clamp to its nearest surviving edge; the replacement text
	// itself is excluded at the edges but spanned when the anchor covers both
	// sides of an interior replacement.
	from, to := anchor.From, anchor.To
	switch {
	case from < start:
	case from >= end:
		from += delta
	default:
		from = start + len(replacement)
	}
	switch {
	case to <= start:
	case to > end:
		to += delta
	default:
		to = start
	}
	if from >= to {
		return anchor, true, nil
	}
	anchor.From, anchor.To = from, to
	return anchor, false, nil
}

func transformAnchorThroughSplit(anchor Anchor, oldText []rune, after *document.Node, cmd document.Command) (Anchor, bool, error) {
	split := cmd.Target.From
	if split < 0 || split > len(oldText) || after == nil {
		return anchor, false, conflict("committed split does not match its recorded offset")
	}
	if !slices.Equal(oldText[:split], readInline(after).text) {
		return anchor, false, conflict("retained block does not match the split prefix")
	}
	// The portion after the split does not follow (v1 limitation); an anchor
	// at or past the split, or an empty remainder, orphans.
	if anchor.From >= split {
		return anchor, true, nil
	}
	if anchor.To > split {
		anchor.To = split
	}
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
	if len(newText) != len(destText)+len(oldText) || !runePrefix(newText, destText) {
		return anchor, false, conflict("merged block does not match the recorded append")
	}
	anchor.NodeID = dest.ID()
	anchor.From += len(destText)
	anchor.To += len(destText)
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
