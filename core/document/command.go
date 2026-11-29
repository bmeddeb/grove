package document

// Command types understood by the Go core.
const (
	CmdRead              = "document.read"
	CmdInsertText        = "document.insertText"
	CmdReplaceText       = "document.replaceText"
	CmdFormatRange       = "document.formatRange"
	CmdSetLink           = "document.setLink"
	CmdRemoveLink        = "document.removeLink"
	CmdSetBlockType      = "document.setBlockType"
	CmdSplitBlock        = "document.splitBlock"
	CmdMergeWithPrevious = "document.mergeWithPrevious"
	CmdToggleList        = "document.toggleList"
	CmdInsertTable       = "document.insertTable"
	CmdRemoveTable       = "document.removeTable"
	CmdInsertImage       = "document.insertImage"
	CmdRemoveImage       = "document.removeImage"
	CmdSetPageSetup      = "document.setPageSetup"
)

// Format actions for document.formatRange.
const (
	FormatAdd    = "add"
	FormatRemove = "remove"
	FormatToggle = "toggle"
)

// Target addresses a code-point range within a block's text. Offsets are Unicode
// code-point offsets into the concatenation of the block's text nodes. Insertions
// use From == To.
type Target struct {
	NodeID string `json:"nodeId"`
	From   int    `json:"from"`
	To     int    `json:"to"`
}

// Command is an intent-only Grove command. The service executes it against a base
// snapshot; clients never submit resulting snapshots. Optional fields carry the
// parameters of specific command types and are omitted otherwise.
type Command struct {
	Type      string     `json:"type"`
	Target    Target     `json:"target"`
	Text      string     `json:"text,omitempty"`
	Mark      string     `json:"mark,omitempty"`      // formatRange: bold|italic|code
	Action    string     `json:"action,omitempty"`    // formatRange: add|remove|toggle
	Href      string     `json:"href,omitempty"`      // setLink
	BlockType string     `json:"blockType,omitempty"` // setBlockType: paragraph|heading
	Level     int        `json:"level,omitempty"`     // setBlockType heading level
	NewID     string     `json:"newId,omitempty"`     // stable ID of the new block, table, or image
	ListType  string     `json:"listType,omitempty"`  // toggleList: bulletList|orderedList
	Rows      int        `json:"rows,omitempty"`      // insertTable: row count
	Cols      int        `json:"cols,omitempty"`      // insertTable: column count
	AssetID   string     `json:"assetId,omitempty"`   // insertImage: opaque stored asset ID
	Alt       string     `json:"alt,omitempty"`       // insertImage: alternative text
	PageSetup *PageSetup `json:"pageSetup,omitempty"` // setPageSetup: nil resets the page setup
}

// Apply validates the base envelope, executes the command on a copy, normalizes
// the result, and returns it. The input envelope is never mutated.
func Apply(e *Envelope, cmd Command) (*Envelope, error) {
	if err := Validate(e); err != nil {
		return nil, err
	}
	out := e.Clone()

	switch cmd.Type {
	case CmdRead:
		Normalize(out)
		return out, nil
	case CmdInsertText:
		if cmd.Target.From != cmd.Target.To {
			return nil, errf(CodeInvalidCommand, "insertText requires from == to")
		}
		if err := editText(out, cmd); err != nil {
			return nil, err
		}
	case CmdReplaceText:
		if err := editText(out, cmd); err != nil {
			return nil, err
		}
	case CmdFormatRange, CmdSetLink, CmdRemoveLink:
		if err := editMarks(out, cmd); err != nil {
			return nil, err
		}
	case CmdSetBlockType:
		if err := setBlockType(out, cmd); err != nil {
			return nil, err
		}
	case CmdSplitBlock:
		if err := splitBlock(out, cmd); err != nil {
			return nil, err
		}
	case CmdMergeWithPrevious:
		if err := mergeWithPrevious(out, cmd); err != nil {
			return nil, err
		}
	case CmdToggleList:
		if err := toggleList(out, cmd); err != nil {
			return nil, err
		}
	case CmdInsertTable:
		if err := insertTable(out, cmd); err != nil {
			return nil, err
		}
	case CmdRemoveTable:
		if err := removeTable(out, cmd); err != nil {
			return nil, err
		}
	case CmdInsertImage:
		if err := insertImage(out, cmd); err != nil {
			return nil, err
		}
	case CmdRemoveImage:
		if err := removeImage(out, cmd); err != nil {
			return nil, err
		}
	case CmdSetPageSetup:
		out.PageSetup = nil
		if cmd.PageSetup != nil {
			if err := validatePageSetup(cmd.PageSetup, CodeInvalidCommand); err != nil {
				return nil, err
			}
			setup := *cmd.PageSetup
			out.PageSetup = &setup
			out.SchemaVersion = max(out.SchemaVersion, PageSetupSchemaVersion)
		}
	default:
		return nil, errf(CodeInvalidCommand, "unknown command %q", cmd.Type)
	}

	Normalize(out)
	return out, nil
}

func editText(e *Envelope, cmd Command) error {
	block := e.FindBlock(cmd.Target.NodeID)
	if block == nil {
		return errf(CodeNodeNotFound, "no block with id %q", cmd.Target.NodeID)
	}
	segs := blockSegments(block)
	total := 0
	for _, s := range segs {
		total += len(s.runes)
	}
	from, to := cmd.Target.From, cmd.Target.To
	if from < 0 || to < from || to > total {
		return errf(CodeInvalidOffset, "range [%d,%d) out of bounds for %d code points", from, to, total)
	}

	var result []segment
	result = append(result, sliceSegments(segs, 0, from)...)
	if text := NormalizeString(cmd.Text); text != "" {
		result = append(result, segment{marks: inheritedMarks(segs, from, total), runes: []rune(text)})
	}
	result = append(result, sliceSegments(segs, to, total)...)

	nodes := make([]*Node, 0, len(result))
	for _, s := range result {
		nodes = append(nodes, NewText(string(s.runes), s.marks...))
	}
	block.Content = nodes
	return nil
}

type segment struct {
	marks []Mark
	runes []rune
}

func blockSegments(n *Node) []segment {
	var segs []segment
	for _, c := range n.Content {
		if c != nil && c.Type == TypeText {
			segs = append(segs, segment{marks: c.Marks, runes: []rune(c.Text)})
		}
	}
	return segs
}

func sliceSegments(segs []segment, start, end int) []segment {
	var out []segment
	pos := 0
	for _, s := range segs {
		segStart, segEnd := pos, pos+len(s.runes)
		lo, hi := max(start, segStart), min(end, segEnd)
		if lo < hi {
			out = append(out, segment{marks: s.marks, runes: s.runes[lo-segStart : hi-segStart]})
		}
		pos = segEnd
	}
	return out
}

// inheritedMarks defines the marks applied to inserted/replacement text: the
// marks of the character immediately left of the insertion offset; at offset 0,
// the marks of the first character; in an empty block, no marks.
func inheritedMarks(segs []segment, from, total int) []Mark {
	if total == 0 {
		return nil
	}
	idx := from - 1
	if from == 0 {
		idx = 0
	}
	pos := 0
	for _, s := range segs {
		if idx < pos+len(s.runes) {
			return s.marks
		}
		pos += len(s.runes)
	}
	return nil
}
