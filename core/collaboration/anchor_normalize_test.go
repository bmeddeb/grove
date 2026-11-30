package collaboration

import (
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

// normalizeGroupWholeFold is the original whole-prefix pairwise fold, kept as a
// test-only oracle. The incremental normalizeGroup must reproduce its accepted
// text and per-code-point spans byte-for-byte (GROVE-177): stream-safe NFC is
// not confluent between a single pass and the pairwise fold once joiners are
// generated, so the fold result itself is the contract, not just NFC equivalence.
func normalizeGroupWholeFold(group []runSegment) ([]rune, [][2]int) {
	var acc []rune
	var spans [][2]int
	for gi, r := range group {
		rn, rs := nfcSpan(r.text)
		if gi == 0 {
			acc, spans = rn, rs
			continue
		}
		joined := append(slices.Clone(acc), rn...)
		newAcc, js := nfcSpan(joined)
		old := len(acc)
		for k := range spans {
			spans[k] = remapSpan(spans[k], js, 0, len(newAcc))
		}
		for k := range rs {
			spans = append(spans, remapSpan(rs[k], js, old, len(newAcc)))
		}
		acc = newAcc
	}
	return acc, spans
}

func freshGroup(texts []string) []runSegment {
	var g []runSegment
	for _, tx := range texts {
		if tx != "" {
			g = append(g, runSegment{text: []rune(tx)})
		}
	}
	return g
}

func TestNFCSpanFencesBeforeDecomposition(t *testing.T) {
	prefix := "q" + strings.Repeat("\u0315", 29)
	got, spans := nfcSpan([]rune(prefix + "\u0344Z"))
	want := prefix + "\u034f\u0308\u0301Z"
	if string(got) != want {
		t.Fatalf("normalized text = %q, want %q", string(got), want)
	}
	for i := 0; i < 30; i++ {
		if spans[i] != [2]int{i, i + 1} {
			t.Fatalf("source rune %d moved across the joiner: %v", i, spans[i])
		}
	}
	if spans[30] != [2]int{31, 33} || spans[31] != [2]int{33, 34} {
		t.Fatalf("split mark and trailing letter mapped to %v", spans[30:])
	}
}

// TestNormalizeGroupIncrementalMatchesFold checks the incremental fold against
// the whole-prefix oracle on fixed tricky cases and randomized run splits over
// an alphabet that exercises decomposition, canonical reordering, precomposed
// identity, stream-safe joiner overflow, and Hangul Jamo non-starters.
func TestNormalizeGroupIncrementalMatchesFold(t *testing.T) {
	fixed := [][]string{
		{"a", "b", "c"},
		{"hello", "world"},
		{"e", "\u0301", "abc"},
		{"e", "\u0301"},
		{"abc", "def", "ghi"},
		{"q", "\u0315", "\u0316"},
		{"q", strings.Repeat("\u1161", 31), "\u0315", "Z", "\u0316"},
		{"q", strings.Repeat("\u0315", 35)},
		{"q", strings.Repeat("\u0315", 20), strings.Repeat("\u0315", 20)},
		{strings.Repeat("\uff9e", 30), "\uff9eZ"},
		{strings.Repeat("\u3133", 29), "\u3133", "\u3133Z"},
		{"\u00e9", "\u0301", "x"},
		{"\u1e69", "\u0327", "y"},
		{"\u1100", "\u1161", "\u11a8", "\u1100", "\u1161"},
		{"\u00c7", "\u0301", "z"},
		{"a", "\u034f", "\u0301", "b"},
		{strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)},
		// Tibetan letters canonically decompose into two starters (e.g. U+0F43
		// -> U+0F42 U+0FB7), so one input rune's accepted span straddles the
		// open-tail boundary (GROVE-182).
		{"\u0f43"},
		{"\u0f43", "x"},
		{"a", "\u0f43", "b"},
		{"\u0f43", "\u0f43"},
		{"\u0f42", "\u0fb7", "x"},
		{"\u0f69", "y"},
		{"\u0f93", "z", "\u0f43"},
		{"q", "\u0f43", "\u0301", "w"},
	}
	// Randomized groups over a mixed alphabet.
	alphabet := []rune{
		'a', 'b', 'c', 'Z', 'q',
		'\u0301', '\u0300', '\u0315', '\u0316', '\u0327', '\u034f',
		'\u00e9', '\u00e8', '\u1e69', '\u00c7',
		'\u1100', '\u1161', '\u11a8', '\ud7b0',
		'\u0f43', '\u0f42', '\u0fb7', '\u0f69', '\u0f93',
	}
	rng := rand.New(rand.NewSource(177))
	for iter := 0; iter < 4000; iter++ {
		nruns := 1 + rng.Intn(9)
		var texts []string
		for r := 0; r < nruns; r++ {
			n := 1 + rng.Intn(7)
			var sb strings.Builder
			for i := 0; i < n; i++ {
				sb.WriteRune(alphabet[rng.Intn(len(alphabet))])
			}
			texts = append(texts, sb.String())
		}
		fixed = append(fixed, texts)
	}
	for _, texts := range fixed {
		gotAcc, gotSpans := normalizeGroup(freshGroup(texts))
		wantAcc, wantSpans := normalizeGroupWholeFold(freshGroup(texts))
		if !slices.Equal(gotAcc, wantAcc) || !slices.Equal(gotSpans, wantSpans) {
			t.Fatalf("incremental fold diverges for %q\n got acc=%q spans=%v\nwant acc=%q spans=%v",
				texts, string(gotAcc), gotSpans, string(wantAcc), wantSpans)
		}
	}
}

// markedParagraph builds a paragraph from marked runs for the scaling benchmark.
func markedParagraph(id string, runs []runSegment) *document.Node {
	node := document.NewParagraph(id)
	for _, r := range runs {
		node.Content = append(node.Content, document.NewText(string(r.text), r.marks...))
	}
	return node
}

// BenchmarkTransformAnchorMarkRemovalManyRuns measures one TransformAnchor over
// an accepted bold removal across many alternating plain/bold ASCII runs. After
// the removal every run is equal-marked, so normalization folds them into one
// group; the incremental fold must keep the transform linear in the text rather
// than quadratic in the number of runs (GROVE-177). The paragraph starts with a
// plain "e" and a bold acute accent (which compose to é on the join), followed by
// n alternating 32-character ASCII runs. The accepted transition is built once,
// outside the timed loop, and the anchor sits on the last character.
func BenchmarkTransformAnchorMarkRemovalManyRuns(b *testing.B) {
	for _, n := range []int{128, 512, 2048} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			bold := document.Mark{Type: document.MarkBold}
			runs := []runSegment{
				{text: []rune("e")},
				{text: []rune("\u0301"), marks: []document.Mark{bold}},
			}
			for i := 0; i < n; i++ {
				r := runSegment{text: []rune(strings.Repeat("a", 32))}
				if i%2 == 1 {
					r.marks = []document.Mark{bold}
				}
				runs = append(runs, r)
			}
			base := snapshot(markedParagraph("p1", runs))
			total := runsLen(runs)
			cmd := document.Command{
				Type: document.CmdFormatRange, Target: document.Target{NodeID: "p1", From: 0, To: total},
				Mark: document.MarkBold, Action: document.FormatRemove,
			}
			after, err := document.Apply(base, cmd)
			if err != nil {
				b.Fatal(err)
			}
			transitions := []Transition{{Before: base, After: after, Command: cmd}}
			anchor := Anchor{NodeID: "p1", From: total - 1, To: total}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, _, err := TransformAnchor(anchor, transitions); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
