package annotation_test

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/bmeddeb/grove/core/collaboration"
	"github.com/bmeddeb/grove/core/document"
)

// The shared corpus binds Go and TypeScript byte-for-byte on anchor
// transformation and suggestion accept/rebase outcomes (GROVE-41 S2).
// Cases are additive; the document and workbook corpora are untouched.

type anchorCase struct {
	Name     string               `json:"name"`
	Base     *document.Envelope   `json:"base"`
	Anchor   collaboration.Anchor `json:"anchor"`
	Commands []document.Command   `json:"commands"`
	Expect   struct {
		Anchor   collaboration.Anchor `json:"anchor"`
		Orphaned bool                 `json:"orphaned"`
	} `json:"expect"`
}

type suggestionCase struct {
	Name        string             `json:"name"`
	Base        *document.Envelope `json:"base"`
	Command     document.Command   `json:"command"`
	Transitions []document.Command `json:"transitions"`
	Expect      struct {
		Outcome string           `json:"outcome"`
		Command document.Command `json:"command"`
	} `json:"expect"`
}

func loadCorpus(t *testing.T) ([]anchorCase, []suggestionCase) {
	t.Helper()
	raw, err := os.ReadFile("testdata/corpus.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var corpus struct {
		AnchorCases     []anchorCase     `json:"anchorCases"`
		SuggestionCases []suggestionCase `json:"suggestionCases"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatalf("decode corpus: %v", err)
	}
	if len(corpus.AnchorCases) == 0 || len(corpus.SuggestionCases) == 0 {
		t.Fatal("corpus is empty")
	}
	return corpus.AnchorCases, corpus.SuggestionCases
}

func fold(t *testing.T, base *document.Envelope, commands []document.Command) []collaboration.Transition {
	t.Helper()
	var transitions []collaboration.Transition
	current := base
	for _, cmd := range commands {
		after, err := document.Apply(current, cmd)
		if err != nil {
			t.Fatalf("apply corpus command %v: %v", cmd, err)
		}
		transitions = append(transitions, collaboration.Transition{Before: current, After: after, Command: cmd})
		current = after
	}
	return transitions
}

func TestAnchorCorpus(t *testing.T) {
	cases, _ := loadCorpus(t)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			transitions := fold(t, tc.Base, tc.Commands)
			anchor, orphaned, err := collaboration.TransformAnchor(tc.Anchor, transitions)
			if err != nil {
				t.Fatalf("TransformAnchor: %v", err)
			}
			if anchor != tc.Expect.Anchor || orphaned != tc.Expect.Orphaned {
				t.Fatalf("anchor %+v orphaned=%v, want %+v orphaned=%v", anchor, orphaned, tc.Expect.Anchor, tc.Expect.Orphaned)
			}
		})
	}
}

func TestSuggestionCorpus(t *testing.T) {
	_, cases := loadCorpus(t)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			transitions := fold(t, tc.Base, tc.Transitions)
			got, err := collaboration.Rebase(tc.Command, transitions)
			switch tc.Expect.Outcome {
			case "rebased":
				if err != nil {
					t.Fatalf("Rebase: %v", err)
				}
				if !reflect.DeepEqual(got, tc.Expect.Command) {
					t.Fatalf("rebased command %+v, want %+v", got, tc.Expect.Command)
				}
			case "conflict":
				if !errors.Is(err, collaboration.ErrConflict) {
					t.Fatalf("err = %v, want conflict", err)
				}
				if !reflect.DeepEqual(got, tc.Command) {
					t.Fatalf("conflict must leave the held command intact: %+v", got)
				}
			default:
				t.Fatalf("unknown expected outcome %q", tc.Expect.Outcome)
			}
		})
	}
}
