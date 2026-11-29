// Package collaboration transforms pending Grove commands against the
// authoritative order of accepted document commands.
package collaboration

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/document"
)

// ErrConflict means the pending command needs a new target or user review.
var ErrConflict = errors.New("collaboration conflict")

// Transition describes one accepted command and its actual effect. Rebase
// takes a contiguous sequence of transitions, oldest first.
type Transition struct {
	Before, After *document.Envelope
	Command       document.Command
}

// ValidateTarget rejects ambiguous IDs in existing snapshots, including when
// there are no intervening revisions. document.Apply validates command payloads,
// offset bounds, and missing targets.
func ValidateTarget(cmd document.Command, base *document.Envelope) error {
	if cmd.Type == document.CmdRead || cmd.Type == document.CmdSetPageSetup || cmd.Target.NodeID == "" {
		return nil
	}
	if _, ambiguous := findBlock(base, cmd.Target.NodeID); ambiguous {
		return conflict("target ID is ambiguous")
	}
	return nil
}

// Rebase shifts inline commands through non-overlapping committed operations.
// The committed insertion comes first when both users insert at the same
// offset. Range endpoints exclude concurrent insertions at their boundaries.
// A structural command needs a fresh revision. Conflicts leave the command
// intact for the client to resolve.
func Rebase(cmd document.Command, transitions []Transition) (document.Command, error) {
	if len(transitions) == 0 || cmd.Type == document.CmdRead {
		return cmd, nil
	}
	if !isTextCommand(cmd.Type) && !isMarkCommand(cmd.Type) {
		switch cmd.Type {
		case document.CmdSetBlockType, document.CmdSplitBlock, document.CmdMergeWithPrevious, document.CmdToggleList,
			document.CmdInsertTable, document.CmdRemoveTable, document.CmdInsertImage, document.CmdRemoveImage,
			document.CmdSetPageSetup:
			return cmd, conflict("structural command needs a current revision")
		default:
			return cmd, &document.Error{Code: document.CodeInvalidCommand, Message: "unknown command"}
		}
	}

	original := cmd
	before, err := targetBlock(transitions[0].Before, cmd.Target.NodeID, true)
	if err != nil {
		return original, err
	}
	oldText := readInline(before)
	if err := validateRange(cmd, len(oldText.text)); err != nil {
		return original, err
	}

	for _, transition := range transitions {
		after, err := targetBlock(transition.After, cmd.Target.NodeID, false)
		if err != nil {
			return original, err
		}
		if before.Type != after.Type || !reflect.DeepEqual(before.Attrs, after.Attrs) {
			return original, conflict("target block changed type or attributes")
		}

		newText := readInline(after)
		target, err := transformTarget(cmd, oldText, newText, transition.Command)
		if err != nil {
			return original, err
		}
		cmd.Target = target
		before, oldText = after, newText
	}
	return cmd, nil
}

func validateRange(cmd document.Command, size int) error {
	from, to := cmd.Target.From, cmd.Target.To
	if cmd.Type == document.CmdInsertText && from != to {
		return &document.Error{Code: document.CodeInvalidCommand, Message: "insertText requires from == to"}
	}
	if from < 0 || to < from || to > size || (from == to && isMarkCommand(cmd.Type)) {
		return &document.Error{Code: document.CodeInvalidOffset, Message: "target range is invalid at the base revision"}
	}
	return nil
}

func targetBlock(snapshot *document.Envelope, id string, initial bool) (*document.Node, error) {
	block, ambiguous := findBlock(snapshot, id)
	if ambiguous {
		return nil, conflict("target ID is ambiguous")
	}
	if block != nil {
		return block, nil
	}
	if initial {
		return nil, &document.Error{Code: document.CodeNodeNotFound, Message: "target block does not exist at the base revision"}
	}
	return nil, conflict("target block no longer exists")
}

func findBlock(snapshot *document.Envelope, id string) (*document.Node, bool) {
	if snapshot == nil || id == "" {
		return nil, false
	}
	var found *document.Node
	var walk func(*document.Node) bool
	walk = func(node *document.Node) bool {
		if node == nil {
			return false
		}
		if node.IsBlock() {
			if node.ID() == id {
				if found != nil {
					return true
				}
				found = node
			}
			return false
		}
		for _, child := range node.Content {
			if walk(child) {
				return true
			}
		}
		return false
	}
	ambiguous := walk(snapshot.Content)
	return found, ambiguous
}

func transformTarget(pending document.Command, before, after inline, accepted document.Command) (document.Target, error) {
	target := pending.Target
	// Commands aimed elsewhere can still modify this block, for example a merge
	// with the preceding block or normalization of a noncanonical snapshot.
	if accepted.Target.NodeID != target.NodeID || accepted.Type == document.CmdRead ||
		accepted.Type == document.CmdInsertTable || accepted.Type == document.CmdInsertImage || accepted.Type == document.CmdSetPageSetup {
		if !slices.Equal(before.text, after.text) || !equalMarks(before, 0, after, 0, len(before.text)) {
			return target, conflict("another command changed the target block")
		}
		return target, nil
	}

	switch {
	case isTextCommand(accepted.Type):
		var err error
		target, err = transformThroughText(target, before.text, after.text, accepted)
		if err != nil {
			return target, err
		}
	case isMarkCommand(accepted.Type):
		from, to := accepted.Target.From, accepted.Target.To
		if from < 0 || to <= from || to > len(before.text) || !slices.Equal(before.text, after.text) {
			return target, conflict("formatting also changed text offsets")
		}
		if target.From < target.To && target.From < to && target.To > from {
			return target, conflict("operations touch the same range")
		}
	default:
		return target, conflict("target block was structurally edited")
	}

	priorTarget := pending.Target
	if !equalMarks(before, priorTarget.From, after, target.From, priorTarget.To-priorTarget.From) {
		return target, conflict("formatting changed within the target range")
	}
	if isTextCommand(pending.Type) && pending.Text != "" &&
		!sameMarks(before.inheritedMarks(priorTarget.From), after.inheritedMarks(target.From)) {
		return target, conflict("formatting inherited by the inserted text changed")
	}
	return target, nil
}

func transformThroughText(target document.Target, before, after []rune, accepted document.Command) (document.Target, error) {
	start, end := accepted.Target.From, accepted.Target.To
	replacement := []rune(document.NormalizeString(accepted.Text))
	if start < 0 || end < start || end > len(before) {
		return target, conflict("committed text range is invalid")
	}
	if accepted.Type == document.CmdInsertText && start != end {
		return target, conflict("committed insertion is not collapsed")
	}
	delta := len(replacement) - (end - start)
	if len(before)+delta != len(after) ||
		!slices.Equal(before[:start], after[:start]) ||
		!slices.Equal(replacement, after[start:start+len(replacement)]) ||
		!slices.Equal(before[end:], after[start+len(replacement):]) {
		return target, conflict("committed text change does not match its recorded splice")
	}

	switch {
	case start == end && len(replacement) == 0:
		// An empty insertion occupies no range.
	case target.From >= end:
		target.From += delta
		target.To += delta
	case target.To <= start:
		// The range ends before the committed change.
	default:
		return target, conflict("text operations overlap")
	}
	return target, nil
}

func isTextCommand(kind string) bool {
	return kind == document.CmdInsertText || kind == document.CmdReplaceText
}

func isMarkCommand(kind string) bool {
	return kind == document.CmdFormatRange || kind == document.CmdSetLink || kind == document.CmdRemoveLink
}

func conflict(reason string) error {
	return fmt.Errorf("%w: %s", ErrConflict, reason)
}

type inline struct {
	text []rune
	runs []markRun
}

type markRun struct {
	end   int
	marks []document.Mark
}

func readInline(block *document.Node) inline {
	if len(block.Content) == 1 {
		node := block.Content[0]
		if node != nil && node.Type == document.TypeText && len(node.Marks) == 0 {
			return inline{text: []rune(node.Text)}
		}
	}
	text := block.TextRunes()
	out := inline{text: text}
	end := 0
	for _, node := range block.Content {
		if node == nil || node.Type != document.TypeText || node.Text == "" {
			continue
		}
		end += utf8.RuneCountInString(node.Text)
		last := len(out.runs) - 1
		if last >= 0 && sameMarks(out.runs[last].marks, node.Marks) {
			out.runs[last].end = end
		} else {
			out.runs = append(out.runs, markRun{end: end, marks: node.Marks})
		}
	}
	if len(out.runs) == 1 && len(out.runs[0].marks) == 0 {
		out.runs = nil
	}
	return out
}

func (text inline) inheritedMarks(offset int) []document.Mark {
	if len(text.runs) == 0 {
		return nil
	}
	index := max(0, offset-1)
	for _, run := range text.runs {
		if index < run.end {
			return run.marks
		}
	}
	return nil
}

func equalMarks(a inline, ai int, b inline, bi, length int) bool {
	if len(a.runs) == 0 && len(b.runs) == 0 {
		return true
	}
	var ar, br int
	for length > 0 {
		am, ae := runAt(a.runs, &ar, ai, ai+length)
		bm, be := runAt(b.runs, &br, bi, bi+length)
		if !sameMarks(am, bm) {
			return false
		}
		step := min(ae-ai, be-bi, length)
		length -= step
		ai += step
		bi += step
	}
	return true
}

func runAt(runs []markRun, index *int, offset, end int) ([]document.Mark, int) {
	for *index < len(runs) {
		if run := runs[*index]; run.end > offset {
			return run.marks, run.end
		}
		(*index)++
	}
	return nil, end
}

func sameMarks(a, b []document.Mark) bool {
	return slices.EqualFunc(a, b, func(left, right document.Mark) bool {
		return left.Type == right.Type && reflect.DeepEqual(left.Attrs, right.Attrs)
	})
}
