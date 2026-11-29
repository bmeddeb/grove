package collaboration

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func paragraph(id, text string) *document.Node {
	node := document.NewParagraph(id)
	if text != "" {
		node.Content = []*document.Node{document.NewText(text)}
	}
	return node
}

func snapshot(blocks ...*document.Node) *document.Envelope {
	env := document.NewEnvelope()
	env.Content.Content = blocks
	return env
}

func textCommand(kind, id string, from, to int, text string) document.Command {
	return document.Command{Type: kind, Target: document.Target{NodeID: id, From: from, To: to}, Text: text}
}

func format(id string, from, to int, mark string) document.Command {
	return document.Command{
		Type: document.CmdFormatRange, Target: document.Target{NodeID: id, From: from, To: to},
		Mark: mark, Action: document.FormatAdd,
	}
}

func accepted(t testing.TB, before *document.Envelope, cmd document.Command) Transition {
	t.Helper()
	after, err := document.Apply(before, cmd)
	if err != nil {
		t.Fatalf("apply setup command %v: %v", cmd, err)
	}
	return Transition{Before: before, After: after, Command: cmd}
}

func TestRebaseImageCommands(t *testing.T) {
	base := snapshot(paragraph("p", "forest"))
	image := document.Command{
		Type: document.CmdInsertImage, Target: document.Target{NodeID: "p"},
		NewID: "photo", AssetID: "asset-1",
	}
	insertion := accepted(t, base, image)
	pending := textCommand(document.CmdInsertText, "p", 0, 0, "old ")
	got, err := Rebase(pending, []Transition{insertion})
	if err != nil || got != pending {
		t.Fatalf("image insertion disturbed text edit of its anchor: %+v, %v", got, err)
	}
	edited := accepted(t, insertion.After, pending)
	for _, cmd := range []document.Command{
		image,
		{Type: document.CmdRemoveImage, Target: document.Target{NodeID: "photo"}},
	} {
		got, err := Rebase(cmd, []Transition{edited})
		if !errors.Is(err, ErrConflict) || got != cmd {
			t.Fatalf("stale %s returned %+v, %v, want conflict with original command", cmd.Type, got, err)
		}
	}
}

func TestRebasePageSetupCommands(t *testing.T) {
	base := snapshot(paragraph("p", "draft"))
	setup := document.DefaultPageSetup()
	setup.Header = "Review"
	pageSetup := document.Command{
		Type: document.CmdSetPageSetup, PageSetup: &setup,
		Target: document.Target{NodeID: "p"}, // Setup does not address a text block.
	}
	updated := accepted(t, base, pageSetup)
	pending := textCommand(document.CmdInsertText, "p", 0, 0, "final ")
	got, err := Rebase(pending, []Transition{updated})
	if err != nil || got != pending {
		t.Fatalf("page setup changed text command: %+v, %v", got, err)
	}
	edited := accepted(t, base, pending)
	got, err = Rebase(pageSetup, []Transition{edited})
	if !errors.Is(err, ErrConflict) || got != pageSetup {
		t.Fatalf("stale page setup = %+v, %v, want conflict with original command", got, err)
	}
}

func TestRebaseTextBoundaries(t *testing.T) {
	tests := []struct {
		name       string
		base       string
		first      document.Command
		pending    document.Command
		from, to   int
		resultText string
	}{
		{
			name: "same position insert follows committed insert in code points",
			base: "AéZ", first: textCommand(document.CmdInsertText, "p", 1, 1, "😀"),
			pending: textCommand(document.CmdInsertText, "p", 1, 1, "字"),
			from:    2, to: 2, resultText: "A😀字éZ",
		},
		{
			name: "repeated characters use the recorded position",
			base: "aaaa", first: textCommand(document.CmdInsertText, "p", 0, 0, "a"),
			pending: textCommand(document.CmdReplaceText, "p", 1, 2, "B"),
			from:    2, to: 3, resultText: "aaBaa",
		},
		{
			name: "range shifts past an insertion at its start",
			base: "ABCD", first: textCommand(document.CmdInsertText, "p", 1, 1, "x"),
			pending: textCommand(document.CmdReplaceText, "p", 1, 3, "y"),
			from:    2, to: 4, resultText: "AxyD",
		},
		{
			name: "range excludes an insertion at its end",
			base: "ABCD", first: textCommand(document.CmdInsertText, "p", 3, 3, "x"),
			pending: textCommand(document.CmdReplaceText, "p", 1, 3, "y"),
			from:    1, to: 3, resultText: "AyxD",
		},
		{
			name: "right range shifts after a deletion",
			base: "ABCDE", first: textCommand(document.CmdReplaceText, "p", 1, 3, ""),
			pending: textCommand(document.CmdReplaceText, "p", 3, 4, "y"),
			from:    1, to: 2, resultText: "AyE",
		},
		{
			name: "cursor on the left replacement boundary stays left",
			base: "ABCDE", first: textCommand(document.CmdReplaceText, "p", 1, 4, "xx"),
			pending: textCommand(document.CmdInsertText, "p", 1, 1, "y"),
			from:    1, to: 1, resultText: "AyxxE",
		},
		{
			name: "cursor on the right replacement boundary stays right",
			base: "ABCDE", first: textCommand(document.CmdReplaceText, "p", 1, 4, "xx"),
			pending: textCommand(document.CmdInsertText, "p", 4, 4, "y"),
			from:    3, to: 3, resultText: "AxxyE",
		},
		{
			name: "empty insertion does not split a pending range",
			base: "ABCDE", first: textCommand(document.CmdInsertText, "p", 3, 3, ""),
			pending: textCommand(document.CmdReplaceText, "p", 1, 4, "y"),
			from:    1, to: 4, resultText: "AyE",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first := accepted(t, snapshot(paragraph("p", tt.base)), tt.first)
			rebased, err := Rebase(tt.pending, []Transition{first})
			if err != nil {
				t.Fatal(err)
			}
			if rebased.Target.From != tt.from || rebased.Target.To != tt.to {
				t.Fatalf("target = %v, want range [%d,%d)", rebased.Target, tt.from, tt.to)
			}
			after := accepted(t, first.After, rebased).After
			if got := string(after.FindBlock("p").TextRunes()); got != tt.resultText {
				t.Fatalf("text = %q, want %q", got, tt.resultText)
			}
		})
	}
}

func TestRebaseDisjointChangesConverge(t *testing.T) {
	base := snapshot(paragraph("p", "abcdef"), paragraph("q", "xyz"))
	tests := []struct {
		first, second document.Command
	}{
		{textCommand(document.CmdReplaceText, "p", 1, 3, "1"), textCommand(document.CmdReplaceText, "p", 4, 6, "23")},
		{textCommand(document.CmdInsertText, "q", 0, 0, "2"), format("p", 2, 4, document.MarkBold)},
		{format("p", 0, 2, document.MarkBold), format("p", 3, 6, document.MarkItalic)},
	}
	for i, tt := range tests {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			applyBoth := func(first, second document.Command) *document.Envelope {
				t.Helper()
				transition := accepted(t, base, first)
				rebased, err := Rebase(second, []Transition{transition})
				if err != nil {
					t.Fatal(err)
				}
				return accepted(t, transition.After, rebased).After
			}
			a, err := document.ContentHash(applyBoth(tt.first, tt.second))
			if err != nil {
				t.Fatal(err)
			}
			b, err := document.ContentHash(applyBoth(tt.second, tt.first))
			if err != nil {
				t.Fatal(err)
			}
			if a != b {
				t.Fatalf("two server orders for disjoint edits yielded %s and %s", a, b)
			}
		})
	}
}

func TestRebaseFormattingMovesWithRange(t *testing.T) {
	base := snapshot(paragraph("p", "abcdef"))
	first := accepted(t, base, textCommand(document.CmdInsertText, "p", 0, 0, "😀"))
	got, err := Rebase(format("p", 1, 3, document.MarkItalic), []Transition{first})
	if err != nil {
		t.Fatal(err)
	}
	if got.Target != (document.Target{NodeID: "p", From: 2, To: 4}) {
		t.Fatalf("target = %v", got.Target)
	}
	block := accepted(t, first.After, got).After.FindBlock("p")
	if runs := block.Content; len(runs) != 3 || runs[1].Text != "bc" || len(runs[1].Marks) != 1 || runs[1].Marks[0].Type != document.MarkItalic {
		t.Fatalf("rebased formatting did not follow the original text: %+v", block)
	}
}

func TestRebaseReturnsOriginalCommandOnConflict(t *testing.T) {
	base := snapshot(paragraph("p", "abcdef"))
	first := accepted(t, base, textCommand(document.CmdInsertText, "p", 0, 0, "1"))
	second := accepted(t, first.After, textCommand(document.CmdReplaceText, "p", 4, 5, "2"))
	pending := textCommand(document.CmdReplaceText, "p", 2, 5, "3")
	got, err := Rebase(pending, []Transition{first, second})
	if !errors.Is(err, ErrConflict) || got != pending {
		t.Fatalf("got (%v, %v), want original command and conflict", got, err)
	}
}

func TestRebaseRejectsAmbiguousTargetsAndOperations(t *testing.T) {
	tests := []struct {
		name    string
		base    *document.Envelope
		first   document.Command
		pending document.Command
	}{
		{
			name:  "insertion inside a pending span",
			base:  snapshot(paragraph("p", "ab")),
			first: textCommand(document.CmdInsertText, "p", 1, 1, "z"), pending: format("p", 0, 2, document.MarkBold),
		},
		{
			name:    "cursor inside replaced text",
			base:    snapshot(paragraph("p", "abcd")),
			first:   textCommand(document.CmdReplaceText, "p", 1, 3, "Z"),
			pending: textCommand(document.CmdInsertText, "p", 2, 2, "w"),
		},
		{
			name:  "overlapping mark ranges",
			base:  snapshot(paragraph("p", "abcde")),
			first: format("p", 0, 3, document.MarkBold), pending: format("p", 2, 4, document.MarkItalic),
		},
		{
			name:    "insertion would inherit different formatting",
			base:    snapshot(paragraph("p", "abcde")),
			first:   format("p", 0, 2, document.MarkBold),
			pending: textCommand(document.CmdInsertText, "p", 2, 2, "w"),
		},
		{
			name:    "normalization moved offsets outside committed splice",
			base:    snapshot(paragraph("p", "e\u0301z")),
			first:   textCommand(document.CmdInsertText, "p", 3, 3, "w"),
			pending: textCommand(document.CmdInsertText, "p", 2, 2, "q"),
		},
		{
			name:    "structural edit changed target position",
			base:    snapshot(paragraph("p", "abc")),
			first:   document.Command{Type: document.CmdToggleList, Target: document.Target{NodeID: "p"}, ListType: document.TypeBulletList},
			pending: textCommand(document.CmdInsertText, "p", 1, 1, "w"),
		},
		{
			name:    "merge altered a text block using another target ID",
			base:    snapshot(paragraph("p", "abc"), paragraph("q", "def")),
			first:   document.Command{Type: document.CmdMergeWithPrevious, Target: document.Target{NodeID: "q"}},
			pending: textCommand(document.CmdInsertText, "p", 1, 1, "w"),
		},
		{
			name:    "pending target was removed",
			base:    snapshot(paragraph("p", "abc"), paragraph("q", "def")),
			first:   document.Command{Type: document.CmdMergeWithPrevious, Target: document.Target{NodeID: "q"}},
			pending: textCommand(document.CmdInsertText, "q", 1, 1, "w"),
		},
		{
			name:    "pending structural command needs a new base",
			base:    snapshot(paragraph("p", "abc"), paragraph("q", "def")),
			first:   textCommand(document.CmdInsertText, "q", 1, 1, "w"),
			pending: document.Command{Type: document.CmdSplitBlock, Target: document.Target{NodeID: "p", From: 1}, NewID: "p2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first := accepted(t, tt.base, tt.first)
			got, err := Rebase(tt.pending, []Transition{first})
			if !errors.Is(err, ErrConflict) || got != tt.pending {
				t.Fatalf("got (%v, %v), want original command and conflict", got, err)
			}
		})
	}
}

func TestRebaseRejectsDuplicateID(t *testing.T) {
	pending := textCommand(document.CmdInsertText, "p", 1, 1, "w")
	base := snapshot(paragraph("p", "abc"))
	bad := snapshot(paragraph("p", "abc"), &document.Node{
		Type: document.TypeBulletList, Content: []*document.Node{{
			Type: document.TypeListItem, Content: []*document.Node{paragraph("p", "duplicate")},
		}},
	})
	if err := ValidateTarget(pending, bad); !errors.Is(err, ErrConflict) {
		t.Fatalf("fresh command: got %v, want conflict", err)
	}
	for _, transition := range []Transition{
		{Before: base, After: bad, Command: document.Command{Type: document.CmdRead}},
		{Before: bad, After: base, Command: document.Command{Type: document.CmdRead}},
	} {
		if _, err := Rebase(pending, []Transition{transition}); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale command: got %v, want conflict", err)
		}
	}
}

func TestRebaseRejectsRangeInvalidAtOriginalBase(t *testing.T) {
	base := snapshot(paragraph("p", "abc"))
	first := accepted(t, base, textCommand(document.CmdInsertText, "p", 0, 0, "abcd"))
	_, err := Rebase(textCommand(document.CmdInsertText, "p", 5, 5, "w"), []Transition{first})
	var typed *document.Error
	if !errors.As(err, &typed) || typed.Code != document.CodeInvalidOffset {
		t.Fatalf("got %v, want invalid_offset for the original base", err)
	}
}

func BenchmarkRebase(b *testing.B) {
	b.Run("SameBlockTyping", func(b *testing.B) {
		line := strings.Repeat("word ", 100)
		base := snapshot(paragraph("p", line))
		end := len(line)
		transition := accepted(b, base, textCommand(document.CmdInsertText, "p", end, end, "a"))
		benchmarkRebase(b, textCommand(document.CmdInsertText, "p", end, end, "b"), []Transition{transition})
	})

	b.Run("DisjointBlocks", func(b *testing.B) {
		var blocks []*document.Node
		line := strings.Repeat("word ", 100)
		for i := range 100 {
			blocks = append(blocks, paragraph(fmt.Sprint(i), line))
		}
		transition := accepted(b, snapshot(blocks...), format("0", 0, 5, document.MarkBold))
		benchmarkRebase(b, textCommand(document.CmdInsertText, "99", 100, 100, "b"), []Transition{transition})
	})

	b.Run("OfflineWindow64", func(b *testing.B) {
		line := strings.Repeat("word ", 100)
		before := snapshot(paragraph("p", line))
		transitions := make([]Transition, 0, 64)
		for range cap(transitions) {
			transition := accepted(b, before, textCommand(document.CmdInsertText, "p", 0, 0, "a"))
			transitions = append(transitions, transition)
			before = transition.After
		}
		benchmarkRebase(b, textCommand(document.CmdInsertText, "p", len(line), len(line), "b"), transitions)
	})
}

func benchmarkRebase(b *testing.B, cmd document.Command, transitions []Transition) {
	b.Helper()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Rebase(cmd, transitions); err != nil {
			b.Fatal(err)
		}
	}
}
