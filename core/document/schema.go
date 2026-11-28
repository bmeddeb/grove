package document

// Validate checks that the envelope conforms to the Grove document schema:
// schema identifiers, supported node and mark types, stable block IDs, heading
// levels, and link hrefs. It returns a typed Error on the first violation.
func Validate(e *Envelope) error {
	if e == nil {
		return errf(CodeInvalidSchema, "nil envelope")
	}
	if e.Schema != SchemaName {
		return errf(CodeInvalidSchema, "schema must be %q, got %q", SchemaName, e.Schema)
	}
	if e.SchemaVersion != SchemaVersion {
		return errf(CodeInvalidSchema, "unsupported schemaVersion %d", e.SchemaVersion)
	}
	if e.Content == nil || e.Content.Type != TypeDoc {
		return errf(CodeInvalidSchema, "content must be a doc node")
	}
	for _, block := range e.Content.Content {
		if err := validateBlock(block); err != nil {
			return err
		}
	}
	return nil
}

func validateBlock(n *Node) error {
	if n == nil {
		return errf(CodeUnknownNode, "nil block node")
	}
	switch n.Type {
	case TypeParagraph, TypeHeading:
	default:
		return errf(CodeUnknownNode, "unsupported block type %q", n.Type)
	}
	if n.ID() == "" {
		return errf(CodeInvalidSchema, "block %q missing stable id", n.Type)
	}
	if n.Type == TypeHeading {
		level := n.Level()
		if level < 1 || level > 6 {
			return errf(CodeInvalidSchema, "heading level must be 1-6, got %d", level)
		}
	}
	for _, child := range n.Content {
		if err := validateInline(child); err != nil {
			return err
		}
	}
	return nil
}

func validateInline(n *Node) error {
	if n == nil {
		return errf(CodeUnknownNode, "nil inline node")
	}
	if n.Type != TypeText {
		return errf(CodeUnknownNode, "unsupported inline type %q", n.Type)
	}
	for _, m := range n.Marks {
		if err := validateMark(m); err != nil {
			return err
		}
	}
	return nil
}

func validateMark(m Mark) error {
	switch m.Type {
	case MarkBold, MarkItalic, MarkCode:
		return nil
	case MarkLink:
		href, ok := m.Attrs["href"].(string)
		if !ok || href == "" {
			return errf(CodeUnknownMark, "link mark requires a non-empty href")
		}
		return nil
	default:
		return errf(CodeUnknownMark, "unsupported mark %q", m.Type)
	}
}