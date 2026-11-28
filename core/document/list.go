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
		removeChild(loc.parent, block)
		lp := loc.listParent.Content
		loc.listParent.Content = append(lp[:loc.listIdx], append([]*Node{block}, lp[loc.listIdx:]...)...)
		if len(loc.parent.Content) == 0 {
			removeChild(loc.list, loc.parent)
		}
		if len(loc.list.Content) == 0 {
			removeChild(loc.listParent, loc.list)
		}
		return nil
	}

	loc.list.Type = cmd.ListType
	if cmd.ListType == TypeBulletList {
		delete(loc.list.Attrs, "start")
	}
	return nil
}