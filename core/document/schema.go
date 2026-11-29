package document

// Validate checks that the envelope conforms to the Grove document schema:
// schema identifiers, supported node and mark types, stable block IDs, heading
// levels, link hrefs, and list structure. It returns a typed Error on the first
// violation.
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
	if err := validateContainer(e.Content); err != nil {
		return err
	}
	return checkDuplicateIDs(e.Content)
}

// checkDuplicateIDs rejects a document in which two blocks share a stable ID.
// Stable IDs must uniquely address a block; a duplicate (e.g. from a native split
// that copied its source ID) would make commands target the wrong block.
func checkDuplicateIDs(n *Node) error {
	seen := map[string]bool{}
	var walk func(*Node) error
	walk = func(node *Node) error {
		for _, child := range node.Content {
			if child == nil {
				continue
			}
			if child.IsBlock() {
				id := child.ID()
				if seen[id] {
					return errf(CodeInvalidSchema, "duplicate block id %q", id)
				}
				seen[id] = true
			}
			if IsList(child.Type) || child.Type == TypeListItem {
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(n)
}

// validateContainer validates the children of a doc or listItem node: blocks and
// lists are allowed.
func validateContainer(n *Node) error {
	for _, child := range n.Content {
		if child == nil {
			return errf(CodeUnknownNode, "nil child node")
		}
		switch {
		case child.IsBlock():
			if err := validateBlock(child); err != nil {
				return err
			}
		case IsList(child.Type):
			if err := validateList(child); err != nil {
				return err
			}
		default:
			return errf(CodeUnknownNode, "unsupported node type %q in container", child.Type)
		}
	}
	return nil
}

func validateBlock(n *Node) error {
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

func validateList(n *Node) error {
	if len(n.Content) == 0 {
		return errf(CodeInvalidSchema, "%s must contain at least one listItem", n.Type)
	}
	if n.Type == TypeOrderedList && n.Attrs != nil {
		if start, ok := n.Attrs["start"]; ok {
			switch v := start.(type) {
			case int:
				if v < 0 {
					return errf(CodeInvalidSchema, "orderedList start must be >= 0")
				}
			case float64:
				if v < 0 || v != float64(int(v)) {
					return errf(CodeInvalidSchema, "orderedList start must be a non-negative integer")
				}
			default:
				return errf(CodeInvalidSchema, "orderedList start must be an integer")
			}
		}
	}
	for _, li := range n.Content {
		if li == nil || li.Type != TypeListItem {
			return errf(CodeUnknownNode, "%s children must be listItem", n.Type)
		}
		if err := validateContainer(li); err != nil {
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