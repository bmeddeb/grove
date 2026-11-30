package collaboration

import (
	"strconv"
	"strings"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

// BenchmarkTransformAnchorPlain measures anchor transformation over a plain
// ASCII paragraph, where normalization changes no lengths. The offset map must
// be linear in the block size, not quadratic from re-normalizing every prefix
// (GROVE-162). The accepted transition is built once, outside the timed loop.
func BenchmarkTransformAnchorPlain(b *testing.B) {
	for _, size := range []int{1024, 4096, 16384, 65536} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			base := snapshot(paragraph("p1", strings.Repeat("a", size)))
			cmd := textCommand(document.CmdInsertText, "p1", size/2, size/2, "x")
			after, err := document.Apply(base, cmd)
			if err != nil {
				b.Fatal(err)
			}
			transitions := []Transition{{Before: base, After: after, Command: cmd}}
			anchor := Anchor{NodeID: "p1", From: size / 2, To: size/2 + 1}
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

// BenchmarkTransformAnchorComposing measures a block whose text needs NFC
// composition (decomposed e+U+0301 pairs), exercising the per-segment identity
// path rather than the already-normal fast path. It must also scale linearly.
func BenchmarkTransformAnchorComposing(b *testing.B) {
	for _, pairs := range []int{512, 2048, 8192} {
		b.Run(strconv.Itoa(pairs), func(b *testing.B) {
			base := snapshot(paragraph("p1", strings.Repeat("e\u0301", pairs)))
			size := 2 * pairs
			cmd := textCommand(document.CmdInsertText, "p1", size, size, "x")
			after, err := document.Apply(base, cmd)
			if err != nil {
				b.Fatal(err)
			}
			transitions := []Transition{{Before: base, After: after, Command: cmd}}
			anchor := Anchor{NodeID: "p1", From: 0, To: 1}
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
