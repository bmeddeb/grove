package document

import "strings"

// ValidLinkHref reports whether Grove can author or render href. Use explicit
// HTTP and HTTPS prefixes to avoid resolving a scheme-only value against the
// browser's base URL.
func ValidLinkHref(href string) bool {
	if !(hasLinkPrefix(href, "http://") || hasLinkPrefix(href, "https://") || hasLinkPrefix(href, "mailto:")) {
		return false
	}
	return strings.IndexFunc(href, func(r rune) bool { return r < ' ' || r == 0x7f }) < 0
}

func hasLinkPrefix(href, prefix string) bool {
	return len(href) >= len(prefix) && strings.EqualFold(href[:len(prefix)], prefix)
}

// Preserve validation of links already stored under the original v1 contract.
func validStoredLinkHref(href string) bool {
	lower := strings.ToLower(href)
	return strings.HasPrefix(lower, "http:") ||
		strings.HasPrefix(lower, "https:") ||
		strings.HasPrefix(lower, "mailto:")
}

// Validate checks that the envelope conforms to the Grove document schema:
// schema identifiers, supported node and mark types, stable block IDs, heading
// levels, link hrefs, block structure, and page setup. It returns a typed Error on
// the first violation.
func Validate(e *Envelope) error {
	if e == nil {
		return errf(CodeInvalidSchema, "nil envelope")
	}
	if e.Schema != SchemaName {
		return errf(CodeInvalidSchema, "schema must be %q, got %q", SchemaName, e.Schema)
	}
	if e.SchemaVersion < SchemaVersion || e.SchemaVersion > PageSetupSchemaVersion {
		return errf(CodeInvalidSchema, "unsupported schemaVersion %d", e.SchemaVersion)
	}
	if e.Content == nil || e.Content.Type != TypeDoc {
		return errf(CodeInvalidSchema, "content must be a doc node")
	}
	if e.PageSetup != nil {
		if e.SchemaVersion < PageSetupSchemaVersion {
			return errf(CodeInvalidSchema, "page setup requires schemaVersion %d", PageSetupSchemaVersion)
		}
		if err := ValidatePageSetup(e.PageSetup); err != nil {
			return err
		}
	}
	if err := validateContainer(e.Content, e.SchemaVersion); err != nil {
		return err
	}
	return checkDuplicateIDs(e.Content)
}

// checkDuplicateIDs requires unique stable IDs across addressable nodes.
func checkDuplicateIDs(n *Node) error {
	seen := map[string]bool{}
	var duplicate string
	if !walkAddressableNodes(n, func(node *Node) bool {
		id := node.ID()
		if seen[id] {
			duplicate = id
			return false
		}
		seen[id] = true
		return true
	}) {
		return errf(CodeInvalidSchema, "duplicate block id %q", duplicate)
	}
	return nil
}

// Text blocks and lists can appear in each container. Tables and images require
// a document root and their respective schema versions.
func validateContainer(n *Node, version int) error {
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
		case n.Type == TypeDoc && version >= TableSchemaVersion && child.Type == TypeTable:
			if err := validateTable(child); err != nil {
				return err
			}
		case n.Type == TypeDoc && version >= ImageSchemaVersion && child.Type == TypeImage:
			if err := validateImage(child); err != nil {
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
		if !validHeadingLevel(n.Attrs["level"]) {
			return errf(CodeInvalidSchema, "heading level must be an integer 1-6")
		}
	}
	for _, child := range n.Content {
		if err := validateInline(child); err != nil {
			return err
		}
	}
	return nil
}

// validHeadingLevel reports whether a raw heading level attribute is an integer
// in 1-6. JSON snapshots decode numbers as float64, so a fractional level such as
// 1.5 must be rejected rather than truncated to 1 (matching the TypeScript core).
func validHeadingLevel(v any) bool {
	switch x := v.(type) {
	case int:
		return x >= 1 && x <= 6
	case float64:
		return x >= 1 && x <= 6 && x == float64(int(x))
	default:
		return false
	}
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
		if err := validateContainer(li, SchemaVersion); err != nil {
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
		href, _ := m.Attrs["href"].(string)
		if !validStoredLinkHref(href) {
			return errf(CodeUnknownMark, "link mark requires an http, https, or mailto href")
		}
		return nil
	default:
		return errf(CodeUnknownMark, "unsupported mark %q", m.Type)
	}
}

// validateAuthoredNode restricts attributes and fields on new content after
// Validate has checked the tree. Existing revisions may contain opaque fields.
func validateAuthoredNode(n *Node) error {
	for key := range n.Attrs {
		if !allowedNodeAttribute(n.Type, key) {
			return errf(CodeInvalidSchema, "attribute %q is unsupported on %s", key, n.Type)
		}
	}
	if n.Type == TypeText {
		if len(n.Content) != 0 {
			return errf(CodeInvalidSchema, "text nodes cannot contain child nodes")
		}
		for _, mark := range n.Marks {
			for key := range mark.Attrs {
				if mark.Type != MarkLink || key != "href" {
					return errf(CodeInvalidSchema, "attribute %q is unsupported on %s marks", key, mark.Type)
				}
			}
			if mark.Type == MarkLink {
				href, _ := mark.Attrs["href"].(string)
				if !ValidLinkHref(href) {
					return errf(CodeUnknownMark, "link mark requires an http://, https://, or mailto: href without ASCII control characters")
				}
			}
		}
		return nil
	}
	if n.Text != "" || len(n.Marks) != 0 {
		return errf(CodeInvalidSchema, "only text nodes can carry text and marks")
	}
	for _, child := range n.Content {
		if err := validateAuthoredNode(child); err != nil {
			return err
		}
	}
	return nil
}

func allowedNodeAttribute(kind, key string) bool {
	switch kind {
	case TypeParagraph, TypeTable:
		return key == "id"
	case TypeImage:
		return key == "id" || key == "assetId" || key == "alt"
	case TypeHeading:
		return key == "id" || key == "level"
	case TypeOrderedList:
		return key == "start"
	default:
		return false
	}
}
