// Package document implements the Grove-owned document model: the versioned
// snapshot envelope, the supported node and mark types, and stable node IDs.
//
// Grove defines its own schema. The browser editor may map these nodes onto a
// ProseMirror/Tiptap substrate, but this package is the authoritative contract
// that the Go service executes and hashes.
package document

// Schema identifiers for the Grove document envelope.
const (
	SchemaName    = "grove.document"
	SchemaVersion = 1
)

// Supported block and inline node types.
const (
	TypeDoc       = "doc"
	TypeParagraph = "paragraph"
	TypeHeading   = "heading"
	TypeText      = "text"
)

// Supported mark types.
const (
	MarkBold   = "bold"
	MarkItalic = "italic"
	MarkCode   = "code"
	MarkLink   = "link"
)

// Mark is an inline formatting mark applied to a text node. Link marks carry an
// href attribute; the other marks carry no attributes.
type Mark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

// Node is a single editor node. Block nodes (paragraph, heading) carry a stable
// ID in Attrs["id"] and a Content slice of inline nodes. Text nodes carry Text
// and optional Marks. The doc node carries the top-level block Content.
type Node struct {
	Type    string         `json:"type"`
	Text    string         `json:"text,omitempty"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Marks   []Mark         `json:"marks,omitempty"`
	Content []*Node        `json:"content,omitempty"`
}

// Envelope is the versioned Grove snapshot persisted by the service.
type Envelope struct {
	Schema        string         `json:"schema"`
	SchemaVersion int            `json:"schemaVersion"`
	Content       *Node          `json:"content"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// NewEnvelope returns an empty document envelope at the current schema version.
func NewEnvelope() *Envelope {
	return &Envelope{
		Schema:        SchemaName,
		SchemaVersion: SchemaVersion,
		Content:       &Node{Type: TypeDoc, Content: []*Node{}},
	}
}

// NewParagraph returns a paragraph block with the given stable ID.
func NewParagraph(id string) *Node {
	return &Node{
		Type:    TypeParagraph,
		Attrs:   map[string]any{"id": id},
		Content: []*Node{},
	}
}

// NewHeading returns a heading block with the given stable ID and level (1-6).
func NewHeading(id string, level int) *Node {
	return &Node{
		Type:    TypeHeading,
		Attrs:   map[string]any{"id": id, "level": level},
		Content: []*Node{},
	}
}

// NewText returns a text node with the given content and marks.
func NewText(text string, marks ...Mark) *Node {
	return &Node{Type: TypeText, Text: text, Marks: marks}
}

// ID returns the stable block ID, or "" for nodes without one.
func (n *Node) ID() string {
	if n == nil || n.Attrs == nil {
		return ""
	}
	if id, ok := n.Attrs["id"].(string); ok {
		return id
	}
	return ""
}

// Level returns the heading level, or 0 for non-headings.
func (n *Node) Level() int {
	if n == nil || n.Attrs == nil {
		return 0
	}
	switch v := n.Attrs["level"].(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return 0
}

// IsBlock reports whether the node is a supported block node.
func (n *Node) IsBlock() bool {
	return n != nil && (n.Type == TypeParagraph || n.Type == TypeHeading)
}

// TextRunes returns the concatenated text of a block's inline text nodes as a
// rune slice. Command offsets are code-point offsets into this sequence.
func (n *Node) TextRunes() []rune {
	var out []rune
	if n == nil {
		return out
	}
	for _, child := range n.Content {
		if child != nil && child.Type == TypeText {
			out = append(out, []rune(child.Text)...)
		}
	}
	return out
}

// FindBlock returns the block node with the given stable ID, or nil.
func (e *Envelope) FindBlock(id string) *Node {
	if e == nil || e.Content == nil {
		return nil
	}
	for _, block := range e.Content.Content {
		if block.IsBlock() && block.ID() == id {
			return block
		}
	}
	return nil
}

// Clone returns a deep copy of the envelope so commands never mutate their input.
func (e *Envelope) Clone() *Envelope {
	if e == nil {
		return nil
	}
	out := &Envelope{
		Schema:        e.Schema,
		SchemaVersion: e.SchemaVersion,
		Content:       e.Content.clone(),
	}
	if e.Metadata != nil {
		out.Metadata = cloneAttrs(e.Metadata)
	}
	return out
}

func (n *Node) clone() *Node {
	if n == nil {
		return nil
	}
	out := &Node{Type: n.Type, Text: n.Text}
	if n.Attrs != nil {
		out.Attrs = cloneAttrs(n.Attrs)
	}
	if n.Marks != nil {
		out.Marks = make([]Mark, len(n.Marks))
		for i, m := range n.Marks {
			out.Marks[i] = Mark{Type: m.Type, Attrs: cloneAttrs(m.Attrs)}
		}
	}
	if n.Content != nil {
		out.Content = make([]*Node, len(n.Content))
		for i, c := range n.Content {
			out.Content[i] = c.clone()
		}
	}
	return out
}

func cloneAttrs(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}