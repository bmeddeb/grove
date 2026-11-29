package document

import (
	"reflect"
	"sort"
	"strings"
)

// Normalize puts the envelope into deterministic canonical form: NFC text,
// marks sorted by type, empty text nodes removed, and adjacent text nodes with
// identical marks merged. Block IDs and structure are preserved. Normalization
// is idempotent and is applied before hashing and after every command.
func Normalize(e *Envelope) {
	if e == nil || e.Content == nil {
		return
	}
	normalizeContainer(e.Content)
	if e.PageSetup != nil {
		e.PageSetup.Header = normalizePageText(e.PageSetup.Header)
		e.PageSetup.Footer = normalizePageText(e.PageSetup.Footer)
	}
}

func normalizeContainer(n *Node) {
	for _, child := range n.Content {
		if child.IsBlock() {
			child.Content = normalizeInline(child.Content)
		} else if IsList(child.Type) {
			for _, li := range child.Content {
				if li.Type == TypeListItem {
					normalizeContainer(li)
				}
			}
		} else if child.Type == TypeTable || child.Type == TypeTableRow || isTableCell(child.Type) {
			normalizeContainer(child)
		} else if child.Type == TypeImage {
			alt, _ := child.Attrs["alt"].(string)
			if alt == "" {
				delete(child.Attrs, "alt")
			} else {
				child.Attrs["alt"] = strings.ToValidUTF8(alt, "\uFFFD")
			}
		}
	}
}

func normalizeInline(nodes []*Node) []*Node {
	var out []*Node
	for _, n := range nodes {
		if n == nil || n.Type != TypeText {
			continue
		}
		n.Text = NormalizeString(n.Text)
		n.Marks = sortMarks(n.Marks)
		if n.Text == "" {
			continue
		}
		if len(out) > 0 {
			last := out[len(out)-1]
			if marksEqual(last.Marks, n.Marks) {
				// Re-normalize the joined text: concatenating two NFC runs can
				// compose across the boundary (e + U+0301 -> é), so hashing a
				// split-run document must equal hashing the single-run form.
				last.Text = NormalizeString(last.Text + n.Text)
				continue
			}
		}
		out = append(out, n)
	}
	if out == nil {
		out = []*Node{}
	}
	return out
}

func sortMarks(marks []Mark) []Mark {
	if len(marks) == 0 {
		return nil
	}
	out := make([]Mark, len(marks))
	copy(out, marks)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return markAttrLess(out[i], out[j])
	})
	return out
}

func markAttrLess(a, b Mark) bool {
	ah, _ := a.Attrs["href"].(string)
	bh, _ := b.Attrs["href"].(string)
	return ah < bh
}

func marksEqual(a, b []Mark) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type || !reflect.DeepEqual(a[i].Attrs, b[i].Attrs) {
			return false
		}
	}
	return true
}
