package document

// editMarks implements formatRange, setLink, and removeLink over a non-empty
// code-point range. The range is split out, its marks transformed, and the block
// reassembled; normalization then merges adjacent equal marks.
func editMarks(e *Envelope, cmd Command) error {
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
	if from < 0 || to > total || from >= to {
		return errf(CodeInvalidOffset, "format range [%d,%d) must be non-empty and within %d code points", from, to, total)
	}

	mid := sliceSegments(segs, from, to)
	transform, err := markTransform(cmd, mid)
	if err != nil {
		return err
	}
	for i := range mid {
		mid[i].marks = transform(mid[i].marks)
	}

	var result []segment
	result = append(result, sliceSegments(segs, 0, from)...)
	result = append(result, mid...)
	result = append(result, sliceSegments(segs, to, total)...)
	block.Content = segmentsToNodes(result)
	return nil
}

// markTransform returns the mark mutation for a range command, resolving toggle
// against the current range content.
func markTransform(cmd Command, mid []segment) (func([]Mark) []Mark, error) {
	switch cmd.Type {
	case CmdFormatRange:
		switch cmd.Mark {
		case MarkBold, MarkItalic, MarkCode:
		default:
			return nil, errf(CodeInvalidCommand, "formatRange mark must be bold, italic, or code; got %q", cmd.Mark)
		}
		action := cmd.Action
		switch action {
		case FormatAdd, FormatRemove:
		case FormatToggle:
			all := true
			for _, s := range mid {
				if !hasMarkType(s.marks, cmd.Mark) {
					all = false
					break
				}
			}
			if all {
				action = FormatRemove
			} else {
				action = FormatAdd
			}
		default:
			return nil, errf(CodeInvalidCommand, "formatRange action must be add, remove, or toggle; got %q", cmd.Action)
		}
		if action == FormatAdd {
			return func(m []Mark) []Mark { return addMarkType(m, cmd.Mark) }, nil
		}
		return func(m []Mark) []Mark { return removeMarkType(m, cmd.Mark) }, nil

	case CmdSetLink:
		if !ValidLinkHref(cmd.Href) {
			return nil, errf(CodeInvalidCommand, "setLink requires an http://, https://, or mailto: href without ASCII control characters")
		}
		href := cmd.Href
		return func(m []Mark) []Mark {
			m = removeMarkType(m, MarkLink)
			return addMark(m, Mark{Type: MarkLink, Attrs: map[string]any{"href": href}})
		}, nil

	case CmdRemoveLink:
		return func(m []Mark) []Mark { return removeMarkType(m, MarkLink) }, nil
	}
	return nil, errf(CodeInvalidCommand, "not a mark command: %q", cmd.Type)
}

func setBlockType(e *Envelope, cmd Command) error {
	block := e.FindBlock(cmd.Target.NodeID)
	if block == nil {
		return errf(CodeNodeNotFound, "no block with id %q", cmd.Target.NodeID)
	}
	switch cmd.BlockType {
	case TypeParagraph:
		block.Type = TypeParagraph
		delete(block.Attrs, "level")
	case TypeHeading:
		if cmd.Level < 1 || cmd.Level > 6 {
			return errf(CodeInvalidCommand, "heading level must be 1-6, got %d", cmd.Level)
		}
		block.Type = TypeHeading
		block.Attrs["level"] = cmd.Level
	default:
		return errf(CodeInvalidCommand, "blockType must be paragraph or heading; got %q", cmd.BlockType)
	}
	return nil
}

func splitBlock(e *Envelope, cmd Command) error {
	loc := e.locateForList(cmd.Target.NodeID)
	if loc == nil {
		return errf(CodeNodeNotFound, "no block with id %q", cmd.Target.NodeID)
	}
	block := loc.parent.Content[loc.idx]
	if cmd.NewID == "" {
		return errf(CodeInvalidCommand, "splitBlock requires newId")
	}
	if !walkAddressableNodes(e.Content, func(n *Node) bool { return n.ID() != cmd.NewID }) {
		return errf(CodeInvalidCommand, "newId %q already exists", cmd.NewID)
	}
	segs := blockSegments(block)
	total := 0
	for _, s := range segs {
		total += len(s.runes)
	}
	from := cmd.Target.From
	if from < 0 || from > total {
		return errf(CodeInvalidOffset, "split offset %d out of bounds for %d code points", from, total)
	}

	right := newBlockLike(block, cmd.NewID)
	right.Content = segmentsToNodes(sliceSegments(segs, from, total))
	block.Content = segmentsToNodes(sliceSegments(segs, 0, from))

	content := loc.parent.Content
	loc.parent.Content = append(content[:loc.idx+1], append([]*Node{right}, content[loc.idx+1:]...)...)
	return nil
}

func mergeWithPrevious(e *Envelope, cmd Command) error {
	loc := e.locateForList(cmd.Target.NodeID)
	if loc == nil {
		return errf(CodeNodeNotFound, "no block with id %q", cmd.Target.NodeID)
	}
	if loc.idx == 0 {
		return errf(CodeInvalidCommand, "no previous block to merge into")
	}
	content := loc.parent.Content
	prev, cur := content[loc.idx-1], content[loc.idx]
	// The merge target must be a block. When the previous sibling is a list, merge
	// into the last block of its last listItem so the snapshot stays schema-valid
	// (a list may only contain listItem children, never bare inline text).
	target := prev
	if !target.IsBlock() {
		target = lastBlock(target)
		if target == nil {
			return errf(CodeInvalidCommand, "cannot merge into previous %s: no block to merge into", prev.Type)
		}
	}
	target.Content = append(target.Content, cur.Content...)
	loc.parent.Content = append(content[:loc.idx], content[loc.idx+1:]...)

	// Clean up an emptied listItem (and its list) so the schema stays valid.
	if loc.parent.Type == TypeListItem && len(loc.parent.Content) == 0 && loc.list != nil {
		removeChild(loc.list, loc.parent)
		if len(loc.list.Content) == 0 && loc.listParent != nil {
			removeChild(loc.listParent, loc.list)
		}
	}
	return nil
}

func removeChild(parent, child *Node) {
	var out []*Node
	for _, c := range parent.Content {
		if c != child {
			out = append(out, c)
		}
	}
	parent.Content = out
}

// lastBlock descends a list/listItem structure to its deepest last block, used to
// find a schema-valid merge target at a list boundary. It returns nil if none.
func lastBlock(n *Node) *Node {
	if n == nil {
		return nil
	}
	if n.IsBlock() {
		return n
	}
	if (IsList(n.Type) || n.Type == TypeListItem) && len(n.Content) > 0 {
		return lastBlock(n.Content[len(n.Content)-1])
	}
	return nil
}

func newBlockLike(src *Node, id string) *Node {
	n := &Node{Type: src.Type, Attrs: map[string]any{"id": id}, Content: []*Node{}}
	if src.Type == TypeHeading {
		n.Attrs["level"] = src.Level()
	}
	return n
}

func segmentsToNodes(segs []segment) []*Node {
	nodes := make([]*Node, 0, len(segs))
	for _, s := range segs {
		nodes = append(nodes, NewText(string(s.runes), s.marks...))
	}
	return nodes
}

func hasMarkType(marks []Mark, t string) bool {
	for _, m := range marks {
		if m.Type == t {
			return true
		}
	}
	return false
}

func addMarkType(marks []Mark, t string) []Mark {
	if hasMarkType(marks, t) {
		return marks
	}
	return append(marks, Mark{Type: t})
}

func addMark(marks []Mark, m Mark) []Mark {
	for _, existing := range marks {
		if existing.Type == m.Type && marksEqual([]Mark{existing}, []Mark{m}) {
			return marks
		}
	}
	return append(marks, m)
}

func removeMarkType(marks []Mark, t string) []Mark {
	var out []Mark
	for _, m := range marks {
		if m.Type != t {
			out = append(out, m)
		}
	}
	return out
}
