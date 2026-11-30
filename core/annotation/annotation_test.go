package annotation_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/collaboration"
	"github.com/bmeddeb/grove/core/document"
)

func codeOf(t *testing.T, err error) string {
	t.Helper()
	var de *document.Error
	if !errors.As(err, &de) {
		t.Fatalf("err = %v, want a typed document error", err)
	}
	return de.Code
}

func envWith(id, text string) *document.Envelope {
	env := document.NewEnvelope()
	block := document.NewParagraph(id)
	if text != "" {
		block.Content = []*document.Node{document.NewText(text)}
	}
	env.Content.Content = []*document.Node{block}
	return env
}

func TestNormalizeBody(t *testing.T) {
	// NFC composition, matching document text input.
	got, err := annotation.NormalizeBody("cafe\u0301")
	if err != nil || got != "caf\u00E9" {
		t.Fatalf("NFC: %q, %v", got, err)
	}
	// Stream-safe format: a CGJ breaks a run of more than 30 non-starters.
	long := "x" + strings.Repeat("\u0350", 31)
	got, err = annotation.NormalizeBody(long)
	want := "x" + strings.Repeat("\u0350", 30) + "\u034F" + "\u0350"
	if err != nil || got != want {
		t.Fatalf("stream-safe: %q, %v", got, err)
	}
	for _, body := range []string{"", strings.Repeat("a", annotation.MaxBodyCodePoints+1)} {
		if _, err := annotation.NormalizeBody(body); codeOf(t, err) != document.CodeInvalidCommand {
			t.Fatalf("body len %d: err = %v, want invalid_command", len(body), err)
		}
	}
	if _, err := annotation.NormalizeBody(strings.Repeat("字", annotation.MaxBodyCodePoints)); err != nil {
		t.Fatalf("max code-point body rejected: %v", err)
	}
	if _, err := annotation.NormalizeBody("\xff\xfe"); codeOf(t, err) != document.CodeInvalidCommand {
		t.Fatalf("invalid UTF-8: err = %v", err)
	}
}

func TestValidateAnchor(t *testing.T) {
	env := envWith("p1", "abcdefgh")
	if err := annotation.ValidateAnchor(nil, env); err != nil {
		t.Fatalf("document-level anchor rejected: %v", err)
	}
	a := annotation.Anchor{NodeID: "p1", From: 2, To: 6}
	if err := annotation.ValidateAnchor(&a, env); err != nil {
		t.Fatalf("valid anchor rejected: %v", err)
	}
	collapsed := annotation.Anchor{NodeID: "p1", From: 3, To: 3}
	if err := annotation.ValidateAnchor(&collapsed, env); err != nil {
		t.Fatalf("insertion-point anchor rejected: %v", err)
	}
	for _, bad := range []annotation.Anchor{
		{NodeID: "", From: 0, To: 1},
		{NodeID: "missing", From: 0, To: 1},
		{NodeID: "p1", From: -1, To: 1},
		{NodeID: "p1", From: 5, To: 4},
		{NodeID: "p1", From: 0, To: 9},
	} {
		if err := annotation.ValidateAnchor(&bad, env); err == nil {
			t.Fatalf("invalid anchor %+v accepted", bad)
		}
	}
}

func thread(version int64, resolved bool) *annotation.Thread {
	return &annotation.Thread{
		ID: "t1", DocumentID: "d1", TenantID: "ten1",
		Anchor:    &annotation.Anchor{NodeID: "p1", From: 2, To: 6},
		CreatedBy: "author", CreatedAt: time.Unix(100, 0), Version: version, Resolved: resolved,
	}
}

func TestResolveReopenLifecycle(t *testing.T) {
	th := thread(3, false)
	if err := annotation.ValidateResolve(th, "author", false, 3); err != nil {
		t.Fatalf("author resolve: %v", err)
	}
	if err := annotation.ValidateResolve(th, "editor", true, 3); err != nil {
		t.Fatalf("editor resolve: %v", err)
	}
	if err := annotation.ValidateResolve(th, "stranger", false, 3); codeOf(t, err) != annotation.CodePermissionDenied {
		t.Fatalf("stranger resolve: %v", err)
	}
	if err := annotation.ValidateResolve(th, "author", false, 2); codeOf(t, err) != annotation.CodeConflict {
		t.Fatalf("stale resolve: %v", err)
	}
	resolved := thread(4, true)
	if err := annotation.ValidateResolve(resolved, "author", true, 4); codeOf(t, err) != annotation.CodeConflict {
		t.Fatalf("double resolve: %v", err)
	}
	if err := annotation.ValidateReopen(resolved, "editor", true, 4); err != nil {
		t.Fatalf("editor reopen: %v", err)
	}
	if err := annotation.ValidateReopen(th, "author", true, 3); codeOf(t, err) != annotation.CodeConflict {
		t.Fatalf("reopen of open thread: %v", err)
	}
	// Orphaned threads stay resolvable.
	orphaned := thread(3, false)
	orphaned.Orphaned = true
	if err := annotation.ValidateResolve(orphaned, "author", false, 3); err != nil {
		t.Fatalf("orphaned resolve: %v", err)
	}
}

func message(version int64, deleted bool) *annotation.Message {
	return &annotation.Message{
		ID: "m1", ThreadID: "t1", TenantID: "ten1", AuthorID: "author",
		CreatedAt: time.Unix(100, 0), Body: "hello", Version: version, Deleted: deleted,
	}
}

func TestMessageEditDelete(t *testing.T) {
	m := message(2, false)
	body, err := annotation.ValidateEdit(m, "author", true, 2, "updated")
	if err != nil || body != "updated" {
		t.Fatalf("author edit: %q, %v", body, err)
	}
	if _, err := annotation.ValidateEdit(m, "other", true, 2, "x"); codeOf(t, err) != annotation.CodePermissionDenied {
		t.Fatalf("non-author edit: %v", err)
	}
	if _, err := annotation.ValidateEdit(m, "author", false, 2, "x"); codeOf(t, err) != annotation.CodePermissionDenied {
		t.Fatalf("edit without comment access: %v", err)
	}
	if _, err := annotation.ValidateEdit(m, "author", true, 1, "x"); codeOf(t, err) != annotation.CodeConflict {
		t.Fatalf("stale edit: %v", err)
	}
	if _, err := annotation.ValidateEdit(m, "author", true, 2, ""); codeOf(t, err) != document.CodeInvalidCommand {
		t.Fatalf("empty edit: %v", err)
	}
	tomb := message(3, true)
	if _, err := annotation.ValidateEdit(tomb, "author", true, 3, "x"); codeOf(t, err) != annotation.CodeConflict {
		t.Fatalf("edit of tombstone: %v", err)
	}
	if err := annotation.ValidateDelete(tomb, "author", true, 3); codeOf(t, err) != annotation.CodeConflict {
		t.Fatalf("double delete: %v", err)
	}
	if err := annotation.ValidateDelete(m, "author", true, 2); err != nil {
		t.Fatalf("author delete: %v", err)
	}
	if err := annotation.ValidateDelete(m, "other", true, 2); codeOf(t, err) != annotation.CodePermissionDenied {
		t.Fatalf("non-author delete: %v", err)
	}
}

func suggestion(version int64, status string) *annotation.Suggestion {
	return &annotation.Suggestion{
		ID: "s1", DocumentID: "d1", TenantID: "ten1",
		Command:      document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 4, To: 4}, Text: "!"},
		BaseRevision: 1, Status: status, AuthorID: "author", CreatedAt: time.Unix(100, 0), Version: version,
	}
}

func TestSuggestionDecisions(t *testing.T) {
	s := suggestion(2, annotation.StatusOpen)
	for _, d := range []annotation.Decision{annotation.DecisionAccept, annotation.DecisionReject} {
		if err := annotation.ValidateDecision(s, d, "editor", true, 2); err != nil {
			t.Fatalf("%s by editor: %v", d, err)
		}
		if err := annotation.ValidateDecision(s, d, "commenter", false, 2); codeOf(t, err) != annotation.CodePermissionDenied {
			t.Fatalf("%s without write: %v", d, err)
		}
	}
	if err := annotation.ValidateDecision(s, annotation.DecisionWithdraw, "author", true, 2); err != nil {
		t.Fatalf("author withdraw: %v", err)
	}
	if err := annotation.ValidateDecision(s, annotation.DecisionWithdraw, "editor", true, 2); codeOf(t, err) != annotation.CodePermissionDenied {
		t.Fatalf("non-author withdraw: %v", err)
	}
	if err := annotation.ValidateDecision(s, annotation.DecisionAccept, "editor", true, 1); codeOf(t, err) != annotation.CodeConflict {
		t.Fatalf("stale decision: %v", err)
	}
	for _, status := range []string{annotation.StatusAccepted, annotation.StatusRejected, annotation.StatusWithdrawn} {
		decided := suggestion(3, status)
		if err := annotation.ValidateDecision(decided, annotation.DecisionAccept, "editor", true, 3); codeOf(t, err) != annotation.CodeConflict {
			t.Fatalf("decision on %s: %v", status, err)
		}
	}
	if err := annotation.ValidateDecision(s, "explode", "editor", true, 2); codeOf(t, err) != document.CodeInvalidCommand {
		t.Fatalf("unknown decision: %v", err)
	}
}

func TestValidatePropose(t *testing.T) {
	env := envWith("p1", "abcd")
	good := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 4, To: 4}, Text: "!"}
	if err := annotation.ValidatePropose(good, env); err != nil {
		t.Fatalf("valid proposal: %v", err)
	}
	read := document.Command{Type: document.CmdRead}
	if err := annotation.ValidatePropose(read, env); codeOf(t, err) != document.CodeInvalidCommand {
		t.Fatalf("read proposal: %v", err)
	}
	badOffset := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 2, To: 9}, Text: "x"}
	if err := annotation.ValidatePropose(badOffset, env); codeOf(t, err) != document.CodeInvalidOffset {
		t.Fatalf("out-of-bounds proposal: %v", err)
	}
	missing := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "nope", From: 0, To: 0}, Text: "x"}
	if err := annotation.ValidatePropose(missing, env); codeOf(t, err) != document.CodeNodeNotFound {
		t.Fatalf("missing-target proposal: %v", err)
	}
}

func TestAnchorFromCommand(t *testing.T) {
	env := envWith("p1", "abcdefgh")
	text := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 2, To: 6}, Text: "x"}
	a := annotation.AnchorFromCommand(text, env)
	if a == nil || *a != (annotation.Anchor{NodeID: "p1", From: 2, To: 6}) {
		t.Fatalf("text anchor = %+v", a)
	}
	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 3, To: 3}, Text: "x"}
	a = annotation.AnchorFromCommand(insert, env)
	if a == nil || a.From != 3 || a.To != 3 {
		t.Fatalf("collapsed insert anchor = %+v", a)
	}
	structural := document.Command{Type: document.CmdSetBlockType, Target: document.Target{NodeID: "p1"}, BlockType: "heading", Level: 2}
	a = annotation.AnchorFromCommand(structural, env)
	if a == nil || a.From != 0 || a.To != 8 {
		t.Fatalf("block-wide anchor = %+v", a)
	}
	if a := annotation.AnchorFromCommand(document.Command{Type: document.CmdSetPageSetup}, env); a != nil {
		t.Fatalf("page setup anchor = %+v, want nil", a)
	}
}

// GROVE-157: structural suggestions on non-text targets derive a document-level
// (nil) anchor that passes validation, not a collapsed text anchor on an image
// or table ID.
func TestAnchorFromCommandNonText(t *testing.T) {
	base := envWith("p1", "abcdefgh")
	withImage, err := document.Apply(base, document.Command{
		Type: document.CmdInsertImage, Target: document.Target{NodeID: "p1"}, NewID: "img1", AssetID: "asset-1",
	})
	if err != nil {
		t.Fatalf("insert image: %v", err)
	}
	withTable, err := document.Apply(withImage, document.Command{
		Type: document.CmdInsertTable, Target: document.Target{NodeID: "p1"}, NewID: "t1", Rows: 2, Cols: 2,
	})
	if err != nil {
		t.Fatalf("insert table: %v", err)
	}
	cases := []struct {
		name string
		cmd  document.Command
		env  *document.Envelope
	}{
		{"remove image", document.Command{Type: document.CmdRemoveImage, Target: document.Target{NodeID: "img1"}}, withImage},
		{"remove table", document.Command{Type: document.CmdRemoveTable, Target: document.Target{NodeID: "t1"}}, withTable},
		{"insert table after image", document.Command{Type: document.CmdInsertTable, Target: document.Target{NodeID: "img1"}, NewID: "t2", Rows: 1, Cols: 1}, withImage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := annotation.ValidatePropose(tc.cmd, tc.env); err != nil {
				t.Fatalf("proposal rejected: %v", err)
			}
			a := annotation.AnchorFromCommand(tc.cmd, tc.env)
			if a != nil {
				t.Fatalf("non-text anchor = %+v, want nil", a)
			}
			if err := annotation.ValidateAnchor(a, tc.env); err != nil {
				t.Fatalf("derived anchor fails validation: %v", err)
			}
		})
	}
	// A text-range command on a text block keeps its range anchor.
	text := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 2, To: 6}, Text: "x"}
	if a := annotation.AnchorFromCommand(text, withTable); a == nil || *a != (annotation.Anchor{NodeID: "p1", From: 2, To: 6}) {
		t.Fatalf("text anchor = %+v", a)
	}
}

func acceptedTransition(t *testing.T, before *document.Envelope, cmd document.Command) collaboration.Transition {
	t.Helper()
	after, err := document.Apply(before, cmd)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	return collaboration.Transition{Before: before, After: after, Command: cmd}
}

func TestTransformThreadAnchor(t *testing.T) {
	env := envWith("p1", "abcdefgh")
	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 0, To: 0}, Text: "XY"}
	tr := acceptedTransition(t, env, insert)

	th := thread(1, false)
	changed, err := annotation.TransformThreadAnchor(th, []collaboration.Transition{tr})
	if err != nil || !changed || th.Orphaned || *th.Anchor != (annotation.Anchor{NodeID: "p1", From: 4, To: 8}) {
		t.Fatalf("shift: changed=%v orphaned=%v anchor=%+v err=%v", changed, th.Orphaned, th.Anchor, err)
	}
	// A second pass over the same transitions is not idempotent by design;
	// the store passes each acceptance exactly once. Orphaned threads freeze.
	deleteCmd := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 2, To: 6}}
	del := acceptedTransition(t, env, deleteCmd)
	frozen := thread(1, false)
	changed, err = annotation.TransformThreadAnchor(frozen, []collaboration.Transition{del})
	if err != nil || !changed || !frozen.Orphaned || *frozen.Anchor != (annotation.Anchor{NodeID: "p1", From: 2, To: 6}) {
		t.Fatalf("orphan: changed=%v orphaned=%v anchor=%+v err=%v", changed, frozen.Orphaned, frozen.Anchor, err)
	}
	changed, err = annotation.TransformThreadAnchor(frozen, []collaboration.Transition{tr})
	if err != nil || changed {
		t.Fatalf("orphaned thread moved: changed=%v err=%v", changed, err)
	}
	docLevel := thread(1, false)
	docLevel.Anchor = nil
	if changed, err := annotation.TransformThreadAnchor(docLevel, []collaboration.Transition{tr}); err != nil || changed {
		t.Fatalf("document-level thread: changed=%v err=%v", changed, err)
	}
}

func TestTransformSuggestionAnchor(t *testing.T) {
	env := envWith("p1", "abcdefgh")
	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 0, To: 0}, Text: "XY"}
	tr := acceptedTransition(t, env, insert)
	s := suggestion(1, annotation.StatusOpen)
	s.Anchor = &annotation.Anchor{NodeID: "p1", From: 2, To: 6}
	changed, err := annotation.TransformSuggestionAnchor(s, []collaboration.Transition{tr})
	if err != nil || !changed || s.Orphaned || *s.Anchor != (annotation.Anchor{NodeID: "p1", From: 4, To: 8}) {
		t.Fatalf("shift: changed=%v orphaned=%v anchor=%+v err=%v", changed, s.Orphaned, s.Anchor, err)
	}
	// The held command is never rewritten by the anchor transform.
	if s.Command.Target.From != 4 || s.Command.Type != document.CmdInsertText {
		t.Fatalf("held command changed: %+v", s.Command)
	}
	deleteCmd := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 2, To: 6}}
	del := acceptedTransition(t, env, deleteCmd)
	s2 := suggestion(1, annotation.StatusOpen)
	s2.Anchor = &annotation.Anchor{NodeID: "p1", From: 2, To: 6}
	changed, err = annotation.TransformSuggestionAnchor(s2, []collaboration.Transition{del})
	if err != nil || !changed || !s2.Orphaned || *s2.Anchor != (annotation.Anchor{NodeID: "p1", From: 2, To: 6}) {
		t.Fatalf("orphan: changed=%v orphaned=%v anchor=%+v err=%v", changed, s2.Orphaned, s2.Anchor, err)
	}
}

// GROVE-158: a batch that first moves an anchor and then orphans it must freeze
// at the last valid range, identically to applying the transitions one at a
// time, for both threads and suggestions. Later transitions leave it intact.
func TestTransformAnchorBatchFreeze(t *testing.T) {
	env := envWith("p1", "abcdefgh")
	ins := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 0, To: 0}, Text: "XY"}
	tr1 := acceptedTransition(t, env, ins)
	del := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p1", From: 4, To: 8}}
	tr2 := acceptedTransition(t, tr1.After, del)
	batch := []collaboration.Transition{tr1, tr2}
	frozen := annotation.Anchor{NodeID: "p1", From: 4, To: 8}

	t.Run("thread", func(t *testing.T) {
		th := thread(1, false)
		changed, err := annotation.TransformThreadAnchor(th, batch)
		if err != nil || !changed || !th.Orphaned || *th.Anchor != frozen {
			t.Fatalf("batch: changed=%v orphaned=%v anchor=%+v err=%v, want frozen %+v", changed, th.Orphaned, th.Anchor, err, frozen)
		}
		seq := thread(1, false)
		if _, err := annotation.TransformThreadAnchor(seq, []collaboration.Transition{tr1}); err != nil {
			t.Fatalf("step 1: %v", err)
		}
		if _, err := annotation.TransformThreadAnchor(seq, []collaboration.Transition{tr2}); err != nil {
			t.Fatalf("step 2: %v", err)
		}
		if !seq.Orphaned || *seq.Anchor != *th.Anchor {
			t.Fatalf("sequential != batch: %+v vs %+v", seq.Anchor, th.Anchor)
		}
		if changed, err := annotation.TransformThreadAnchor(seq, []collaboration.Transition{tr1}); err != nil || changed {
			t.Fatalf("frozen anchor moved: changed=%v err=%v", changed, err)
		}
	})

	t.Run("suggestion", func(t *testing.T) {
		s := suggestion(1, annotation.StatusOpen)
		s.Anchor = &annotation.Anchor{NodeID: "p1", From: 2, To: 6}
		changed, err := annotation.TransformSuggestionAnchor(s, batch)
		if err != nil || !changed || !s.Orphaned || *s.Anchor != frozen {
			t.Fatalf("batch: changed=%v orphaned=%v anchor=%+v err=%v, want frozen %+v", changed, s.Orphaned, s.Anchor, err, frozen)
		}
		seq := suggestion(1, annotation.StatusOpen)
		seq.Anchor = &annotation.Anchor{NodeID: "p1", From: 2, To: 6}
		if _, err := annotation.TransformSuggestionAnchor(seq, []collaboration.Transition{tr1}); err != nil {
			t.Fatalf("step 1: %v", err)
		}
		if _, err := annotation.TransformSuggestionAnchor(seq, []collaboration.Transition{tr2}); err != nil {
			t.Fatalf("step 2: %v", err)
		}
		if !seq.Orphaned || *seq.Anchor != *s.Anchor {
			t.Fatalf("sequential != batch: %+v vs %+v", seq.Anchor, s.Anchor)
		}
		if changed, err := annotation.TransformSuggestionAnchor(seq, []collaboration.Transition{tr1}); err != nil || changed {
			t.Fatalf("frozen anchor moved: changed=%v err=%v", changed, err)
		}
	})
}
