package document_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/conformance"
	"github.com/bmeddeb/grove/core/document"
)

// TestConformanceCorpus replays every recorded case and asserts the resulting
// snapshot, content hash, and error code match the binding fixtures. This is the
// regression guard the TypeScript adapter must also satisfy.
func TestConformanceCorpus(t *testing.T) {
	c, err := conformance.Load("testdata/corpus.json")
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}
	if len(c.Cases) == 0 {
		t.Fatal("corpus is empty")
	}
	for _, tc := range c.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			if tc.Expect == nil {
				t.Fatalf("case has no recorded expectation; run gen-corpus")
			}
			result, err := document.Apply(tc.Base, tc.Command)

			if tc.Expect.Error != "" {
				if err == nil {
					t.Fatalf("expected error %q, got nil", tc.Expect.Error)
				}
				var de *document.Error
				if !errors.As(err, &de) || de.Code != tc.Expect.Error {
					t.Fatalf("expected error code %q, got %v", tc.Expect.Error, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			gotCanonical, err := document.CanonicalJSON(result)
			if err != nil {
				t.Fatalf("canonical result: %v", err)
			}
			wantCanonical, err := document.CanonicalJSON(tc.Expect.Snapshot)
			if err != nil {
				t.Fatalf("canonical expectation: %v", err)
			}
			if !bytes.Equal(gotCanonical, wantCanonical) {
				t.Fatalf("snapshot mismatch:\n got %s\nwant %s", gotCanonical, wantCanonical)
			}
			hash, err := document.ContentHash(result)
			if err != nil {
				t.Fatalf("hash: %v", err)
			}
			if hash != tc.Expect.Hash {
				t.Fatalf("hash mismatch: got %s want %s", hash, tc.Expect.Hash)
			}
		})
	}
}