package document

// toggleList wraps a top-level block in a list, unwraps a block from a list of the
// same type, or converts the enclosing list to a different type. Empty list items
// and lists produced by unwrapping are removed so the schema stays valid.
func toggleList(e *Envelope, cmd Command) error {
	if !IsList(cmd.ListType) {
		return errf(CodeInvalidCommand, "listType must be bulletList or orderedList; got %q", cmd.ListType)
	}
	loc := e.locateForList(cmd.Target.NodeID)
	if loc == nil {
		return errf(CodeNodeNotFound, "no block with id %q", cmd.Target.NodeID)
	}
	block := loc.parent.Content[loc.idx]

	if loc.list == nil {
		li := &Node{Type: TypeListItem, Content: []*Node{block}}
		list := &Node{Type: cmd.ListType, Content: []*Node{li}}
		loc.parent.Content[loc.idx] = list
		return nil
	}

	if loc.list.Type == cmd.ListType {
		// Unwrap the block while preserving reading order: split the enclosing
		// list into the items before and after the target listItem, and place the
		// bare block between them. Any other content of the target listItem stays
		// wrapped on its original side of the block. Inserting the block before the
		// whole list (the old behavior) reordered middle/last items.
		list := loc.list
		item := loc.parent
		liIdx := 0
		for i, li := range list.Content {
			if li == item {
				liIdx = i
				break
			}
		}
		before := item.Content[:loc.idx]
		after := item.Content[loc.idx+1:]

		var beforeItems, afterItems []*Node
		beforeItems = append(beforeItems, list.Content[:liIdx]...)
		if len(before) > 0 {
			beforeItems = append(beforeItems, &Node{Type: TypeListItem, Content: before})
		}
		if len(after) > 0 {
			afterItems = append(afterItems, &Node{Type: TypeListItem, Content: after})
		}
		afterItems = append(afterItems, list.Content[liIdx+1:]...)

		var replacement []*Node
		if len(beforeItems) > 0 {
			replacement = append(replacement, &Node{Type: list.Type, Attrs: cloneAttrs(list.Attrs), Content: beforeItems})
		}
		replacement = append(replacement, block)
		if len(afterItems) > 0 {
			replacement = append(replacement, &Node{Type: list.Type, Content: afterItems})
		}
		lp := loc.listParent.Content
		loc.listParent.Content = spliceNodes(lp, loc.listIdx, replacement)
		return nil
	}

	loc.list.Type = cmd.ListType
	if cmd.ListType == TypeBulletList {
		delete(loc.list.Attrs, "start")
	}
	return nil
}

// spliceNodes replaces the element at idx with the replacement sequence,
// preserving the order of the surrounding elements.
func spliceNodes(s []*Node, idx int, replacement []*Node) []*Node {
	out := make([]*Node, 0, len(s)-1+len(replacement))
	out = append(out, s[:idx]...)
	out = append(out, replacement...)
	out = append(out, s[idx+1:]...)
	return out
}