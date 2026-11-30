package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/document"
)

func isCode(err error, code string) bool {
	var de *document.Error
	return errors.As(err, &de) && de.Code == code
}

// annotationFixture opens a store with one tenant, an author principal, and a
// document whose single paragraph "p" holds the given text.
func annotationFixture(t *testing.T, open func() (*Store, error), text string) (*Store, string, string, string) {
	t.Helper()
	s, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tenant, err := s.CreateTenant("annotations")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := s.CreatePrincipal("human", "author")
	if err != nil {
		t.Fatal(err)
	}
	env := document.NewEnvelope()
	p := document.NewParagraph("p")
	if text != "" {
		p.Content = []*document.Node{document.NewText(text)}
	}
	env.Content.Content = []*document.Node{p}
	doc, err := s.CreateDocument(tenant, actor, "document", "Test", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	return s, tenant, actor, doc.ID
}

func sqliteOpen(t *testing.T) func() (*Store, error) {
	file := filepath.Join(t.TempDir(), "annotations.db")
	return func() (*Store, error) { return Open(file) }
}

func postgresOpen(t *testing.T) func() (*Store, error) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	return func() (*Store, error) { return OpenPostgres(dsn) }
}

func TestAnnotationThreadLifecycle(t *testing.T) {
	testAnnotationThreadLifecycle(t, sqliteOpen(t))
}

func TestAnnotationThreadLifecyclePostgres(t *testing.T) {
	testAnnotationThreadLifecycle(t, postgresOpen(t))
}

func testAnnotationThreadLifecycle(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "hello world")

	// Permission gate: commenting requires the commenter capability.
	if _, err := s.CreateThread(docID, actor, nil, "hi", "", false, 0); !isCode(err, annotation.CodePermissionDenied) {
		t.Fatalf("create without canComment: %v", err)
	}

	anchor := &annotation.Anchor{NodeID: "p", From: 0, To: 5}
	thread, err := s.CreateThread(docID, actor, anchor, "hi", "k1", true, 0)
	if err != nil || thread.Version != 1 || len(thread.Messages) != 1 || thread.Orphaned {
		t.Fatalf("create: %+v, %v", thread, err)
	}
	if thread.Messages[0].Body != "hi" {
		t.Fatalf("first message body = %q", thread.Messages[0].Body)
	}

	// Keyed replay returns the same thread; a different request under the same
	// key is an idempotency mismatch.
	replayed, err := s.CreateThread(docID, actor, anchor, "hi", "k1", true, 0)
	if err != nil || replayed.ID != thread.ID {
		t.Fatalf("keyed replay: %+v, %v", replayed, err)
	}
	if _, err := s.CreateThread(docID, actor, anchor, "different", "k1", true, 0); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("idempotency mismatch: %v", err)
	}

	// Reply appends; the thread now has two messages.
	thread, err = s.Reply(docID, thread.ID, actor, "there", "", true)
	if err != nil || len(thread.Messages) != 2 {
		t.Fatalf("reply: %+v, %v", thread, err)
	}
	first, second := thread.Messages[0].ID, thread.Messages[1].ID

	// Edit under CAS, then a stale edit returns the current thread + conflict.
	thread, err = s.EditMessage(docID, thread.ID, first, actor, "edited", 1, true)
	if err != nil || thread.Messages[0].Body != "edited" || thread.Messages[0].Version != 2 {
		t.Fatalf("edit: %+v, %v", thread, err)
	}
	current, err := s.EditMessage(docID, thread.ID, first, actor, "stale", 1, true)
	if !isCode(err, annotation.CodeConflict) || current == nil || current.Messages[0].Body != "edited" {
		t.Fatalf("stale edit must return current entity + conflict: %+v, %v", current, err)
	}

	// Delete is a tombstone: body withheld, order preserved.
	thread, err = s.DeleteMessage(docID, thread.ID, second, actor, 1, true)
	if err != nil || len(thread.Messages) != 2 || !thread.Messages[1].Deleted || thread.Messages[1].Body != "" {
		t.Fatalf("delete tombstone: %+v, %v", thread, err)
	}

	// Resolve / reopen under CAS.
	thread, err = s.ResolveThread(docID, thread.ID, actor, thread.Version, true)
	if err != nil || !thread.Resolved || thread.ResolvedBy != actor {
		t.Fatalf("resolve: %+v, %v", thread, err)
	}
	if _, err := s.ResolveThread(docID, thread.ID, actor, thread.Version, true); !isCode(err, annotation.CodeConflict) {
		t.Fatalf("double resolve must conflict: %v", err)
	}
	thread, err = s.ReopenThread(docID, thread.ID, actor, thread.Version, true)
	if err != nil || thread.Resolved {
		t.Fatalf("reopen: %+v, %v", thread, err)
	}

	// Status filters.
	openThreads, err := s.ListThreads(docID, "open")
	if err != nil || len(openThreads) != 1 {
		t.Fatalf("list open: %+v, %v", openThreads, err)
	}
	resolved, err := s.ListThreads(docID, "resolved")
	if err != nil || len(resolved) != 0 {
		t.Fatalf("list resolved: %+v, %v", resolved, err)
	}
}

func TestAnnotationTibetanHistoricalSnapshotCommits(t *testing.T) {
	testAnnotationTibetanHistoricalSnapshotCommits(t, sqliteOpen(t))
}

func TestAnnotationTibetanHistoricalSnapshotCommitsPostgres(t *testing.T) {
	testAnnotationTibetanHistoricalSnapshotCommits(t, postgresOpen(t))
}

// testAnnotationTibetanHistoricalSnapshotCommits accepts a valid edit on a
// historical schema-v1 snapshot that stores the precomposed Tibetan letter
// U+0F43 as one code point. NFC decomposes it into two starters (U+0F42 U+0FB7),
// so the rune's accepted span straddles the open-tail boundary in the eager
// anchor transform. The edit must commit and the anchor must cover [0,2);
// before GROVE-182 the straddling span indexed the join negatively, panicking
// and rolling the accept back.
func testAnnotationTibetanHistoricalSnapshotCommits(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "placeholder")
	// Inject the raw precomposed snapshot as revision 1, bypassing the
	// normalization CreateDocument applies, so the accept path decodes a genuine
	// historical snapshot (DecodeSnapshot does not normalize).
	env := document.NewEnvelope()
	p := document.NewParagraph("p")
	p.Content = []*document.Node{document.NewText("\u0f43")}
	env.Content.Content = []*document.Node{p}
	raw, err := document.CanonicalJSON(env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE document_version SET content_snapshot=? WHERE document_id=? AND revision=1", string(raw), docID); err != nil {
		t.Fatal(err)
	}
	head, rev, err := s.HeadSnapshot(docID)
	if err != nil || rev != 1 {
		t.Fatalf("head = %d, %v", rev, err)
	}
	if got := head.FindBlock("p").TextRunes(); len(got) != 1 || got[0] != '\u0f43' {
		t.Fatalf("historical head text = %q, want a single U+0F43", string(got))
	}
	a := annotation.Anchor{NodeID: "p", From: 0, To: 1}
	thread, err := s.CreateThread(docID, actor, &a, "note", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitCommand(docID, actor, 1, "tibetan-insert", document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 1, To: 1}, Text: "x",
	}); err != nil {
		t.Fatalf("accept content on historical Tibetan snapshot: %v", err)
	}
	got, err := s.GetThread(docID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := annotation.Anchor{NodeID: "p", From: 0, To: 2}
	if got.Anchor == nil || *got.Anchor != want || got.Orphaned {
		t.Fatalf("anchor = %+v orphaned=%v, want %+v orphaned=false", got.Anchor, got.Orphaned, want)
	}
	if _, rev, err := s.HeadSnapshot(docID); err != nil || rev != 2 {
		t.Fatalf("head after accept = %d, %v", rev, err)
	}
}

func TestAnnotationEagerAnchorTransform(t *testing.T) {
	testAnnotationEagerAnchorTransform(t, sqliteOpen(t))
}

func TestAnnotationEagerAnchorTransformPostgres(t *testing.T) {
	testAnnotationEagerAnchorTransform(t, postgresOpen(t))
}

func testAnnotationEagerAnchorTransform(t *testing.T, open func() (*Store, error)) {
	cases := []struct {
		name     string
		text     string
		anchor   annotation.Anchor
		cmd      document.Command
		want     annotation.Anchor
		orphaned bool
	}{
		{
			name: "insert inside grows the range", text: "abcd",
			anchor: annotation.Anchor{NodeID: "p", From: 0, To: 2},
			cmd:    document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 1, To: 1}, Text: "x"},
			want:   annotation.Anchor{NodeID: "p", From: 0, To: 3},
		},
		{
			name: "insert at from shifts right", text: "abcd",
			anchor: annotation.Anchor{NodeID: "p", From: 0, To: 2},
			cmd:    document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "x"},
			want:   annotation.Anchor{NodeID: "p", From: 1, To: 3},
		},
		{
			name: "insert at to is excluded", text: "abcd",
			anchor: annotation.Anchor{NodeID: "p", From: 0, To: 2},
			cmd:    document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 2, To: 2}, Text: "x"},
			want:   annotation.Anchor{NodeID: "p", From: 0, To: 2},
		},
		{
			name: "overlapping delete clamps to survivors", text: "abcd",
			anchor: annotation.Anchor{NodeID: "p", From: 0, To: 3},
			cmd:    document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 1, To: 3}, Text: ""},
			want:   annotation.Anchor{NodeID: "p", From: 0, To: 1},
		},
		{
			name: "fully deleted range orphans and freezes", text: "abcd",
			anchor: annotation.Anchor{NodeID: "p", From: 0, To: 4},
			cmd:    document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 0, To: 4}, Text: ""},
			want:   annotation.Anchor{NodeID: "p", From: 0, To: 4}, orphaned: true,
		},
		{
			name: "split clamps to the retained block", text: "abcd",
			anchor: annotation.Anchor{NodeID: "p", From: 0, To: 3},
			cmd:    document.Command{Type: document.CmdSplitBlock, Target: document.Target{NodeID: "p", From: 2}, NewID: "q"},
			want:   annotation.Anchor{NodeID: "p", From: 0, To: 2},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, actor, docID := annotationFixture(t, open, tc.text)
			a := tc.anchor
			thread, err := s.CreateThread(docID, actor, &a, "note", "", true, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.SubmitCommand(docID, actor, 1, "edit-"+tc.name, tc.cmd); err != nil {
				t.Fatalf("accept content: %v", err)
			}
			// The anchor transform committed atomically with the content accept.
			got, err := s.GetThread(docID, thread.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Anchor == nil || *got.Anchor != tc.want || got.Orphaned != tc.orphaned {
				t.Fatalf("anchor = %+v orphaned=%v, want %+v orphaned=%v", got.Anchor, got.Orphaned, tc.want, tc.orphaned)
			}
			if _, rev, err := s.HeadSnapshot(docID); err != nil || rev != 2 {
				t.Fatalf("head after accept = %d, %v", rev, err)
			}
			// Orphan rows are preserved, never auto-deleted.
			if tc.orphaned {
				threads, err := s.ListThreads(docID, "all")
				if err != nil || len(threads) != 1 {
					t.Fatalf("orphan thread must be kept: %+v, %v", threads, err)
				}
			}
		})
	}

	// Merge follows the anchor into the previous sibling at the pre-merge offset.
	t.Run("merge follows into previous sibling", func(t *testing.T) {
		s, err := open()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		tenant, _ := s.CreateTenant("merge")
		actor, _ := s.CreatePrincipal("human", "author")
		env := document.NewEnvelope()
		a := document.NewParagraph("a")
		a.Content = []*document.Node{document.NewText("XY")}
		p := document.NewParagraph("p")
		p.Content = []*document.Node{document.NewText("abcd")}
		env.Content.Content = []*document.Node{a, p}
		doc, err := s.CreateDocument(tenant, actor, "document", "Test", nil, env)
		if err != nil {
			t.Fatal(err)
		}
		anchor := annotation.Anchor{NodeID: "p", From: 0, To: 2}
		thread, err := s.CreateThread(doc.ID, actor, &anchor, "note", "", true, 0)
		if err != nil {
			t.Fatal(err)
		}
		merge := document.Command{Type: document.CmdMergeWithPrevious, Target: document.Target{NodeID: "p"}}
		if _, err := s.SubmitCommand(doc.ID, actor, 1, "merge", merge); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetThread(doc.ID, thread.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := annotation.Anchor{NodeID: "a", From: 2, To: 4}
		if got.Anchor == nil || *got.Anchor != want || got.Orphaned {
			t.Fatalf("merge anchor = %+v orphaned=%v, want %+v", got.Anchor, got.Orphaned, want)
		}
	})

	t.Run("unmarking compatibility non-starters publishes the moved anchor", func(t *testing.T) {
		s, err := open()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		tenant, err := s.CreateTenant("compatibility join")
		if err != nil {
			t.Fatal(err)
		}
		actor, err := s.CreatePrincipal("human", "author")
		if err != nil {
			t.Fatal(err)
		}

		const halfwidthMark = "\uff9e"
		leading := strings.Repeat(halfwidthMark, 30)
		paragraph := document.NewParagraph("p")
		paragraph.Content = []*document.Node{
			document.NewText(leading, document.Mark{Type: document.MarkBold}),
			document.NewText(halfwidthMark + "Z"),
		}
		env := document.NewEnvelope()
		env.Content.Content = []*document.Node{paragraph}
		doc, err := s.CreateDocument(tenant, actor, "document", "Test", nil, env)
		if err != nil {
			t.Fatal(err)
		}
		anchor := annotation.Anchor{NodeID: "p", From: 31, To: 32}
		thread, err := s.CreateThread(doc.ID, actor, &anchor, "trailing Z", "", true, 0)
		if err != nil {
			t.Fatal(err)
		}
		before, err := s.AnnotationEventCursor(doc.ID)
		if err != nil {
			t.Fatal(err)
		}
		cmd := document.Command{
			Type: document.CmdFormatRange, Target: document.Target{NodeID: "p", From: 0, To: 30},
			Mark: document.MarkBold, Action: document.FormatRemove,
		}
		result, err := s.SubmitCommand(doc.ID, actor, 1, "unmark", cmd)
		if err != nil || result.Revision != 2 {
			t.Fatalf("accept unmarking: %+v, %v", result, err)
		}
		if text := string(result.Snapshot.Content.Content[0].TextRunes()); text != leading+"\u034f"+halfwidthMark+"Z" {
			t.Fatalf("accepted text = %q, want joiner before final mark", text)
		}
		want := annotation.Anchor{NodeID: "p", From: 32, To: 33}
		got, err := s.GetThread(doc.ID, thread.ID)
		if err != nil || got.Anchor == nil || *got.Anchor != want || got.Orphaned {
			t.Fatalf("committed thread = %+v, %v, want live anchor %+v", got, err, want)
		}
		rows, err := s.ListAnnotationEvents(doc.ID, before, 10)
		if err != nil || len(rows) != 1 || rows[0].Action != "anchored" || rows[0].Revision != 2 {
			t.Fatalf("anchor events = %+v, %v", rows, err)
		}
		event, err := s.ResolveAnnotationEvent(doc.ID, rows[0])
		if err != nil || event == nil || event.Thread == nil || event.Thread.ID != thread.ID ||
			event.Thread.Anchor == nil || *event.Thread.Anchor != want || event.Thread.Orphaned {
			t.Fatalf("anchor event = %+v, %v, want live anchor %+v", event, err, want)
		}
	})

	// The collaborative accept path transforms anchors in the same transaction.
	t.Run("collaborative accept transforms anchors", func(t *testing.T) {
		s, _, actor, docID := annotationFixture(t, open, "abcd")
		anchor := annotation.Anchor{NodeID: "p", From: 0, To: 2}
		thread, err := s.CreateThread(docID, actor, &anchor, "note", "", true, 0)
		if err != nil {
			t.Fatal(err)
		}
		cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 1, To: 1}, Text: "x"}
		if _, err := s.SubmitCollaborativeCommand(docID, actor, 1, "collab-edit", cmd); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetThread(docID, thread.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := annotation.Anchor{NodeID: "p", From: 0, To: 3}
		if got.Anchor == nil || *got.Anchor != want {
			t.Fatalf("collaborative anchor = %+v, want %+v", got.Anchor, want)
		}
	})
}

func TestSuggestionLifecycle(t *testing.T) {
	testSuggestionLifecycle(t, sqliteOpen(t))
}

func TestSuggestionLifecyclePostgres(t *testing.T) {
	testSuggestionLifecycle(t, postgresOpen(t))
}

func testSuggestionLifecycle(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")

	if _, err := s.ProposeSuggestion(docID, actor, document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 2, To: 2}, Text: "X"}, 1, "", false); !isCode(err, annotation.CodePermissionDenied) {
		t.Fatalf("propose without canWrite: %v", err)
	}

	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 2, To: 2}, Text: "X"}
	sg, err := s.ProposeSuggestion(docID, actor, cmd, 1, "sk1", true)
	if err != nil || sg.Status != annotation.StatusOpen || sg.Version != 1 || sg.Anchor == nil {
		t.Fatalf("propose: %+v, %v", sg, err)
	}
	// A read holds no intent.
	read := document.Command{Type: document.CmdRead, Target: document.Target{NodeID: "p"}}
	if _, err := s.ProposeSuggestion(docID, actor, read, 1, "", true); !isCode(err, document.CodeInvalidCommand) {
		t.Fatalf("propose read must be rejected: %v", err)
	}
	// Keyed replay + mismatch.
	replayed, err := s.ProposeSuggestion(docID, actor, cmd, 1, "sk1", true)
	if err != nil || replayed.ID != sg.ID {
		t.Fatalf("keyed replay: %+v, %v", replayed, err)
	}
	other := cmd
	other.Text = "Y"
	if _, err := s.ProposeSuggestion(docID, actor, other, 1, "sk1", true); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("idempotency mismatch: %v", err)
	}

	// Accept runs the held command at the current head and records the acceptor.
	accepted, written, err := s.AcceptSuggestion(docID, sg.ID, actor, 1, true)
	if err != nil || accepted.Status != annotation.StatusAccepted || accepted.ResultRevision != 2 || accepted.AuthorID != actor {
		t.Fatalf("accept: %+v written=%+v err=%v", accepted, written, err)
	}
	if written == nil || written.Revision != 2 {
		t.Fatalf("accept must advance head: %+v", written)
	}
	env, rev, err := s.HeadSnapshot(docID)
	if err != nil || rev != 2 {
		t.Fatalf("head after accept = %d, %v", rev, err)
	}
	if got := string(env.Content.Content[0].TextRunes()); got != "abXcd" {
		t.Fatalf("accepted text = %q, want abXcd", got)
	}
	// A decided suggestion cannot be decided again; conflict carries the entity.
	current, _, err := s.AcceptSuggestion(docID, sg.ID, actor, 1, true)
	if !isCode(err, annotation.CodeConflict) || current == nil || current.Status != annotation.StatusAccepted {
		t.Fatalf("re-accept must conflict with current entity: %+v, %v", current, err)
	}

	// Reject and withdraw are status transitions only.
	sg2, err := s.ProposeSuggestion(docID, actor, cmd, 2, "", true)
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := s.RejectSuggestion(docID, sg2.ID, actor, 1, true)
	if err != nil || rejected.Status != annotation.StatusRejected {
		t.Fatalf("reject: %+v, %v", rejected, err)
	}
	sg3, err := s.ProposeSuggestion(docID, actor, cmd, 2, "", true)
	if err != nil {
		t.Fatal(err)
	}
	withdrawn, err := s.WithdrawSuggestion(docID, sg3.ID, actor, 1, true)
	if err != nil || withdrawn.Status != annotation.StatusWithdrawn {
		t.Fatalf("withdraw: %+v, %v", withdrawn, err)
	}
	if _, rev, err := s.HeadSnapshot(docID); err != nil || rev != 2 {
		t.Fatalf("reject/withdraw must not advance head = %d, %v", rev, err)
	}

	// An unresolvable stale accept leaves the suggestion open with a conflict.
	structural := document.Command{Type: document.CmdSplitBlock, Target: document.Target{NodeID: "p", From: 2}, NewID: "q"}
	sg4, err := s.ProposeSuggestion(docID, actor, structural, 2, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitCommand(docID, actor, 2, "advance", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatal(err)
	}
	stale, _, err := s.AcceptSuggestion(docID, sg4.ID, actor, 1, true)
	if !isCode(err, annotation.CodeConflict) || stale == nil || stale.Status != annotation.StatusOpen {
		t.Fatalf("stale structural accept must stay open + conflict: %+v, %v", stale, err)
	}
}

func TestSuggestionStaleAnchorBroughtForward(t *testing.T) {
	testSuggestionStaleAnchorBroughtForward(t, sqliteOpen(t))
}

func TestSuggestionStaleAnchorBroughtForwardPostgres(t *testing.T) {
	testSuggestionStaleAnchorBroughtForward(t, postgresOpen(t))
}

// A suggestion authored against an older revision stores a display anchor that is
// valid at the current head, not at the authoring revision. The held command and
// base revision stay intact for acceptance (GROVE-172).
func testSuggestionStaleAnchorBroughtForward(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")
	// rev2: delete "bcd" -> "a".
	del := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 1, To: 4}, Text: ""}
	if _, err := s.SubmitCommand(docID, actor, 1, "del", del); err != nil {
		t.Fatal(err)
	}
	// Propose against rev1: insert "!" at offset 4 (end of "abcd"). The raw display
	// anchor [4,4) is out of bounds at head "a"; it must be brought forward to [1,1).
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 4, To: 4}, Text: "!"}
	sg, err := s.ProposeSuggestion(docID, actor, cmd, 1, "stale", true)
	if err != nil {
		t.Fatalf("propose stale: %v", err)
	}
	if sg.Anchor == nil || sg.Orphaned || sg.Anchor.From != 1 || sg.Anchor.To != 1 {
		t.Fatalf("display anchor not brought forward to [1,1): %+v orphaned=%v", sg.Anchor, sg.Orphaned)
	}
	if sg.BaseRevision != 1 || sg.Command.Target.From != 4 {
		t.Fatalf("held intent rewritten: base=%d cmd=%+v", sg.BaseRevision, sg.Command)
	}
	// A subsequent ordinary editor write at head must succeed: the stored anchor is
	// valid, so the eager transform follows it instead of rolling back invalid_offset.
	if _, err := s.SubmitCommand(docID, actor, 2, "ins", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatalf("editor write after stale propose must succeed: %v", err)
	}
	got, err := s.GetSuggestion(docID, sg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Anchor == nil || got.Orphaned || got.Anchor.From != 2 || got.Anchor.To != 2 {
		t.Fatalf("anchor after editor insert at 0: %+v orphaned=%v, want [2,2)", got.Anchor, got.Orphaned)
	}
}

func TestSuggestionStaleAnchorOrphanAndRestore(t *testing.T) {
	testSuggestionStaleAnchorOrphanAndRestore(t, sqliteOpen(t))
}

func TestSuggestionStaleAnchorOrphanAndRestorePostgres(t *testing.T) {
	testSuggestionStaleAnchorOrphanAndRestore(t, postgresOpen(t))
}

// Bringing a stale anchor forward preserves orphan behavior (a split before the
// anchored range freezes it) and conflicts on an intervening restore (GROVE-172).
func testSuggestionStaleAnchorOrphanAndRestore(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")
	// rev2: split p at 1 -> p="a", q="bcd".
	split := document.Command{Type: document.CmdSplitBlock, Target: document.Target{NodeID: "p", From: 1, To: 1}, NewID: "q"}
	if _, err := s.SubmitCommand(docID, actor, 1, "split", split); err != nil {
		t.Fatal(err)
	}
	// Propose against rev1 a replacement of p[2,4); its display anchor [2,4) lies
	// after the split point, so bringing it forward orphans it (split before the
	// anchor). The frozen anchor and orphan flag are stored; the held intent stays.
	cmd := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 2, To: 4}, Text: "X"}
	sg, err := s.ProposeSuggestion(docID, actor, cmd, 1, "orphan", true)
	if err != nil {
		t.Fatalf("propose stale orphan: %v", err)
	}
	if !sg.Orphaned || sg.Anchor == nil || sg.Anchor.From != 2 || sg.Anchor.To != 4 {
		t.Fatalf("orphan must freeze at [2,4): %+v orphaned=%v", sg.Anchor, sg.Orphaned)
	}
	if sg.BaseRevision != 1 || sg.Command.Target.From != 2 {
		t.Fatalf("held intent rewritten: base=%d cmd=%+v", sg.BaseRevision, sg.Command)
	}

	// Intervening restore: a propose whose authoring-to-head walk crosses a restore
	// is a typed conflict (the display anchor cannot be reliably brought forward).
	s2, _, actor2, doc2 := annotationFixture(t, open, "abcd")
	if _, err := s2.SubmitCommand(doc2, actor2, 1, "adv", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.RestoreDocumentVersion(doc2, actor2, RestoreDocumentRequest{Revision: 1, BaseRevision: 2, IdempotencyKey: "restore"}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	cmd2 := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 4, To: 4}, Text: "!"}
	if _, err := s2.ProposeSuggestion(doc2, actor2, cmd2, 1, "restore-conflict", true); !isCode(err, annotation.CodeConflict) {
		t.Fatalf("propose across an intervening restore must conflict: %v", err)
	}
}

func TestSuggestionIdempotencyBindsRevision(t *testing.T) {
	testSuggestionIdempotencyBindsRevision(t, sqliteOpen(t))
}

func TestSuggestionIdempotencyBindsRevisionPostgres(t *testing.T) {
	testSuggestionIdempotencyBindsRevision(t, postgresOpen(t))
}

// A suggestion idempotency key is bound to the authoring revision: the same
// command and key against a different revision is a mismatch, while an identical
// retry replays the original (GROVE-174).
func testSuggestionIdempotencyBindsRevision(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")
	if _, err := s.SubmitCommand(docID, actor, 1, "adv", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatal(err)
	}
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 2, To: 2}, Text: "X"}
	sg, err := s.ProposeSuggestion(docID, actor, cmd, 1, "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := s.ProposeSuggestion(docID, actor, cmd, 1, "rk", true)
	if err != nil || replayed.ID != sg.ID {
		t.Fatalf("identical retry must replay original: %+v, %v", replayed, err)
	}
	if _, err := s.ProposeSuggestion(docID, actor, cmd, 2, "rk", true); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("key reuse across authoring revisions must mismatch: %v", err)
	}
}

func TestAgentWriteTransformsAnchors(t *testing.T) {
	testAgentWriteTransformsAnchors(t, sqliteOpen(t))
}

func TestAgentWriteTransformsAnchorsPostgres(t *testing.T) {
	testAgentWriteTransformsAnchors(t, postgresOpen(t))
}

// A direct agent write follows live thread and suggestion anchors in the same
// transaction, exactly as the editor path does. A partial delete shifts the
// anchored range; a later ordinary editor write then succeeds because the stored
// anchor is valid at head (GROVE-173).
func testAgentWriteTransformsAnchors(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")
	agent, err := s.CreatePrincipal("agent", "bot")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.CreateThread(docID, actor, &annotation.Anchor{NodeID: "p", From: 2, To: 4}, "note", "tk", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	sg, err := s.ProposeSuggestion(docID, actor, document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 2, To: 4}, Text: "X"}, 1, "sk", true)
	if err != nil {
		t.Fatal(err)
	}
	// Agent deletes "b" [1,2): "abcd" -> "acd". The anchored "cd" [2,4) shifts to [1,3).
	del := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 1, To: 2}, Text: ""}
	if _, err := s.SubmitAgentCommand(docID, agent, 1, "ak", del, "v1"); err != nil {
		t.Fatalf("agent write: %v", err)
	}
	gotThread, err := s.GetThread(docID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotThread.Orphaned || gotThread.Anchor == nil || gotThread.Anchor.From != 1 || gotThread.Anchor.To != 3 {
		t.Fatalf("thread anchor after agent delete: %+v orphaned=%v, want [1,3)", gotThread.Anchor, gotThread.Orphaned)
	}
	gotSg, err := s.GetSuggestion(docID, sg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSg.Orphaned || gotSg.Anchor == nil || gotSg.Anchor.From != 1 || gotSg.Anchor.To != 3 {
		t.Fatalf("suggestion anchor after agent delete: %+v orphaned=%v, want [1,3)", gotSg.Anchor, gotSg.Orphaned)
	}
	// A subsequent ordinary editor write at head must succeed and follow the anchor.
	if _, err := s.SubmitCommand(docID, actor, 2, "ins", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatalf("editor write after agent write must succeed: %v", err)
	}
	gotThread, err = s.GetThread(docID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotThread.Orphaned || gotThread.Anchor == nil || gotThread.Anchor.From != 2 || gotThread.Anchor.To != 4 {
		t.Fatalf("thread anchor after editor insert at 0: %+v orphaned=%v, want [2,4)", gotThread.Anchor, gotThread.Orphaned)
	}
}

func TestApprovedProposalTransformsAnchors(t *testing.T) {
	testApprovedProposalTransformsAnchors(t, sqliteOpen(t))
}

func TestApprovedProposalTransformsAnchorsPostgres(t *testing.T) {
	testApprovedProposalTransformsAnchors(t, postgresOpen(t))
}

// Approving an agent proposal is an accepted content write: live anchors follow
// it in the same transaction, and a later editor write succeeds (GROVE-173).
func testApprovedProposalTransformsAnchors(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")
	agent, err := s.CreatePrincipal("agent", "bot")
	if err != nil {
		t.Fatal(err)
	}
	thread, err := s.CreateThread(docID, actor, &annotation.Anchor{NodeID: "p", From: 2, To: 4}, "note", "tk", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	del := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 1, To: 2}, Text: ""}
	raw, err := json.Marshal(del)
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.CreateProposal(docID, agent, 1, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DecideAgentProposal(id, actor, true); err != nil {
		t.Fatalf("approve proposal: %v", err)
	}
	got, err := s.GetThread(docID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Orphaned || got.Anchor == nil || got.Anchor.From != 1 || got.Anchor.To != 3 {
		t.Fatalf("thread anchor after approved proposal: %+v orphaned=%v, want [1,3)", got.Anchor, got.Orphaned)
	}
	if _, err := s.SubmitCommand(docID, actor, 2, "ins", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatalf("editor write after approved proposal must succeed: %v", err)
	}
	got, err = s.GetThread(docID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Orphaned || got.Anchor == nil || got.Anchor.From != 2 || got.Anchor.To != 4 {
		t.Fatalf("thread anchor after editor insert at 0: %+v orphaned=%v, want [2,4)", got.Anchor, got.Orphaned)
	}
}

func TestRestoreTransformsAnchors(t *testing.T) {
	testRestoreTransformsAnchors(t, sqliteOpen(t))
}

func TestRestoreTransformsAnchorsPostgres(t *testing.T) {
	testRestoreTransformsAnchors(t, postgresOpen(t))
}

// A restore follows live anchors in the same transaction. Restoring content that
// removes the annotated text orphans the anchor at its frozen range; restoring
// identical content keeps it live. A later editor write succeeds either way
// (GROVE-173).
func testRestoreTransformsAnchors(t *testing.T, open func() (*Store, error)) {
	// Orphan: rev1 "a", rev2 "abcd" with a thread on "cd" [2,4); restore rev1.
	s, _, actor, docID := annotationFixture(t, open, "a")
	if _, err := s.SubmitCommand(docID, actor, 1, "grow", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 1, To: 1}, Text: "bcd"}); err != nil {
		t.Fatal(err)
	}
	thread, err := s.CreateThread(docID, actor, &annotation.Anchor{NodeID: "p", From: 2, To: 4}, "note", "tk", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreDocumentVersion(docID, actor, RestoreDocumentRequest{Revision: 1, BaseRevision: 2, IdempotencyKey: "restore"}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	got, err := s.GetThread(docID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Orphaned || got.Anchor == nil || got.Anchor.From != 2 || got.Anchor.To != 4 {
		t.Fatalf("restore removing text must orphan at frozen [2,4): %+v orphaned=%v", got.Anchor, got.Orphaned)
	}
	if _, err := s.SubmitCommand(docID, actor, 3, "ins", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatalf("editor write after orphaning restore must succeed: %v", err)
	}
	got, err = s.GetThread(docID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Orphaned || got.Anchor == nil || got.Anchor.From != 2 || got.Anchor.To != 4 {
		t.Fatalf("orphan must stay frozen after later edit: %+v orphaned=%v", got.Anchor, got.Orphaned)
	}

	// Keep: restoring identical head content leaves a live anchor untouched.
	s2, _, actor2, doc2 := annotationFixture(t, open, "abcd")
	thread2, err := s2.CreateThread(doc2, actor2, &annotation.Anchor{NodeID: "p", From: 2, To: 4}, "note", "tk", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.RestoreDocumentVersion(doc2, actor2, RestoreDocumentRequest{Revision: 1, BaseRevision: 1, IdempotencyKey: "restore"}); err != nil {
		t.Fatalf("no-op restore: %v", err)
	}
	got2, err := s2.GetThread(doc2, thread2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Orphaned || got2.Anchor == nil || got2.Anchor.From != 2 || got2.Anchor.To != 4 {
		t.Fatalf("identical restore must keep live [2,4): %+v orphaned=%v", got2.Anchor, got2.Orphaned)
	}
	if _, err := s2.SubmitCommand(doc2, actor2, 2, "ins", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatalf("editor write after keeping restore must succeed: %v", err)
	}
	got2, err = s2.GetThread(doc2, thread2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Orphaned || got2.Anchor == nil || got2.Anchor.From != 3 || got2.Anchor.To != 5 {
		t.Fatalf("kept anchor after editor insert at 0: %+v orphaned=%v, want [3,5)", got2.Anchor, got2.Orphaned)
	}
}

func TestRestoreKeepsPrefixAnchors(t *testing.T) {
	testRestoreKeepsPrefixAnchors(t, sqliteOpen(t))
}

func TestRestoreKeepsPrefixAnchorsPostgres(t *testing.T) {
	testRestoreKeepsPrefixAnchors(t, postgresOpen(t))
}

// A restore that truncates a block to a surviving prefix keeps anchors wholly
// inside the prefix live, clamps ranges overlapping the removed suffix to the
// boundary, and orphans anchors wholly inside the suffix at their frozen range.
// Threads and suggestions follow the same rule (GROVE-179).
func testRestoreKeepsPrefixAnchors(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")
	if _, err := s.SubmitCommand(docID, actor, 1, "grow", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 4, To: 4}, Text: "ef"}); err != nil {
		t.Fatal(err)
	}
	prefix, err := s.CreateThread(docID, actor, &annotation.Anchor{NodeID: "p", From: 1, To: 3}, "prefix", "pk", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	suffix, err := s.CreateThread(docID, actor, &annotation.Anchor{NodeID: "p", From: 4, To: 6}, "suffix", "sk", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	overlap, err := s.CreateThread(docID, actor, &annotation.Anchor{NodeID: "p", From: 3, To: 5}, "overlap", "ok", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	sg, err := s.ProposeSuggestion(docID, actor, document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 1, To: 3}, Text: "Y"}, 2, "sgk", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreDocumentVersion(docID, actor, RestoreDocumentRequest{Revision: 1, BaseRevision: 2, IdempotencyKey: "restore"}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	check := func(id string, wantFrom, wantTo int, wantOrphaned bool) {
		t.Helper()
		got, err := s.GetThread(docID, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Orphaned != wantOrphaned || got.Anchor == nil || got.Anchor.From != wantFrom || got.Anchor.To != wantTo {
			t.Fatalf("thread %s = %+v orphaned=%v; want [%d,%d) orphaned=%v", id, got.Anchor, got.Orphaned, wantFrom, wantTo, wantOrphaned)
		}
	}
	check(prefix.ID, 1, 3, false)  // wholly inside the surviving prefix "abcd"
	check(overlap.ID, 3, 4, false) // overlaps the removed suffix: clamped to the boundary
	check(suffix.ID, 4, 6, true)   // wholly inside the removed suffix: frozen orphan
	gotSg, err := s.GetSuggestion(docID, sg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSg.Orphaned || gotSg.Anchor == nil || gotSg.Anchor.From != 1 || gotSg.Anchor.To != 3 {
		t.Fatalf("suggestion in prefix must stay live [1,3): %+v orphaned=%v", gotSg.Anchor, gotSg.Orphaned)
	}
	if _, err := s.SubmitCommand(docID, actor, 3, "ins", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "z"}); err != nil {
		t.Fatalf("editor write after truncating restore: %v", err)
	}
	check(prefix.ID, 2, 4, false)
}

func TestProposeSuggestionReplaysLegacyFingerprint(t *testing.T) {
	testProposeSuggestionReplaysLegacyFingerprint(t, sqliteOpen(t))
}

func TestProposeSuggestionReplaysLegacyFingerprintPostgres(t *testing.T) {
	testProposeSuggestionReplaysLegacyFingerprint(t, postgresOpen(t))
}

// A suggestion keyed before GROVE-174 bound its hash without the authoring
// revision. An exact retry after upgrade replays it (legacy fingerprint plus a
// matching stored revision); a retry against a different revision still
// mismatches (GROVE-178).
func testProposeSuggestionReplaysLegacyFingerprint(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")
	cmd := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 1, To: 3}, Text: "Y"}
	sg, err := s.ProposeSuggestion(docID, actor, cmd, 1, "sk", true)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-174/pre-0006 row: legacy fingerprint, no stored response.
	payload, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	legacyFP := annotationFingerprint("suggestion", actor, string(payload))
	if _, err := s.db.Exec("UPDATE suggestion SET request_hash=?, response_json=NULL WHERE id=?", legacyFP, sg.ID); err != nil {
		t.Fatal(err)
	}
	replay, err := s.ProposeSuggestion(docID, actor, cmd, 1, "sk", true)
	if err != nil || replay.ID != sg.ID {
		t.Fatalf("legacy retry must replay the original suggestion: %+v, %v", replay, err)
	}
	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM suggestion WHERE document_id=?", docID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("suggestion count = %d, %v; want 1", count, err)
	}
	// Advance head so a different authoring revision is valid, then reuse the key.
	if _, err := s.SubmitCommand(docID, actor, 1, "grow", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 4, To: 4}, Text: "ef"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProposeSuggestion(docID, actor, cmd, 2, "sk", true); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("legacy key reused against a different revision must mismatch: %v", err)
	}
	replay, err = s.ProposeSuggestion(docID, actor, cmd, 1, "sk", true)
	if err != nil || replay.ID != sg.ID {
		t.Fatalf("legacy retry at the original revision must still replay: %+v, %v", replay, err)
	}
}

func TestReplayWithholdsDeletedBodies(t *testing.T) {
	testReplayWithholdsDeletedBodies(t, sqliteOpen(t))
}

func TestReplayWithholdsDeletedBodiesPostgres(t *testing.T) {
	testReplayWithholdsDeletedBodies(t, postgresOpen(t))
}

// A keyed replay returns the original bodies and versions, but a message deleted
// after the snapshot was stored must still withhold its body and show the
// tombstone — for both the saved create snapshot and a reconstructed reply
// snapshot (GROVE-176).
func testReplayWithholdsDeletedBodies(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "text")
	created, err := s.CreateThread(docID, actor, nil, "root body", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	rootID := created.Messages[0].ID
	replied, err := s.Reply(docID, created.ID, actor, "reply body", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	replyID := replied.Messages[len(replied.Messages)-1].ID
	if _, err := s.DeleteMessage(docID, created.ID, rootID, actor, 1, true); err != nil {
		t.Fatal(err)
	}
	// Create replay: the saved root snapshot must show the current tombstone.
	gotCreate, err := s.CreateThread(docID, actor, nil, "root body", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotCreate.Messages) != 1 || !gotCreate.Messages[0].Deleted || gotCreate.Messages[0].Body != "" {
		t.Fatalf("create replay must withhold deleted root: %+v", gotCreate.Messages)
	}
	// Reply replay: root tombstoned, reply still original.
	gotReply, err := s.Reply(docID, created.ID, actor, "reply body", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotReply.Messages) != 2 || !gotReply.Messages[0].Deleted || gotReply.Messages[0].Body != "" ||
		gotReply.Messages[1].Deleted || gotReply.Messages[1].Body != "reply body" {
		t.Fatalf("reply replay must tombstone root and keep reply: %+v", gotReply.Messages)
	}
	// Delete the reply too; its own replay must now withhold its body.
	if _, err := s.DeleteMessage(docID, created.ID, replyID, actor, 1, true); err != nil {
		t.Fatal(err)
	}
	gotReply, err = s.Reply(docID, created.ID, actor, "reply body", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotReply.Messages) != 2 || !gotReply.Messages[1].Deleted || gotReply.Messages[1].Body != "" {
		t.Fatalf("reply replay must withhold deleted reply: %+v", gotReply.Messages)
	}
}

func TestReplyReplayStorageIsBounded(t *testing.T) {
	testReplyReplayStorageIsBounded(t, sqliteOpen(t))
}

func TestReplyReplayStorageIsBoundedPostgres(t *testing.T) {
	testReplyReplayStorageIsBounded(t, postgresOpen(t))
}

// Each keyed reply stores only its own original message, so durable replay data
// grows linearly with the thread rather than quadratically, while replay still
// reconstructs the historical snapshot (GROVE-181).
func testReplyReplayStorageIsBounded(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "text")
	thread, err := s.CreateThread(docID, actor, nil, "root", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("a", 1024)
	const n = 80
	for i := 0; i < n; i++ {
		if _, err := s.Reply(docID, thread.ID, actor, body, fmt.Sprintf("r%d", i), true); err != nil {
			t.Fatal(err)
		}
	}
	// The last reply sits atop an 81-message thread but stores only its own message.
	var lastLen int
	if err := s.db.QueryRow("SELECT LENGTH(response_json) FROM comment_message WHERE thread_id=? AND idempotency_key='r79'", thread.ID).Scan(&lastLen); err != nil {
		t.Fatal(err)
	}
	if lastLen > 2048 {
		t.Fatalf("last reply stored %d bytes; want bounded per-message data (<2048)", lastLen)
	}
	var total int
	if err := s.db.QueryRow("SELECT COALESCE(SUM(LENGTH(response_json)),0) FROM comment_message WHERE thread_id=?", thread.ID).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total > 200000 {
		t.Fatalf("total reply replay data = %d bytes; want linear growth (<200000)", total)
	}
	first, err := s.Reply(docID, thread.ID, actor, body, "r0", true)
	if err != nil || len(first.Messages) != 2 {
		t.Fatalf("r0 replay = %d messages, %v; want 2", len(first.Messages), err)
	}
	last, err := s.Reply(docID, thread.ID, actor, body, "r79", true)
	if err != nil || len(last.Messages) != n+1 {
		t.Fatalf("r79 replay = %d messages, %v; want %d", len(last.Messages), err, n+1)
	}
}

func TestReplyReplayMembershipIgnoresClockSkew(t *testing.T) {
	testReplyReplayMembershipIgnoresClockSkew(t, sqliteOpen(t))
}

func TestReplyReplayMembershipIgnoresClockSkewPostgres(t *testing.T) {
	testReplyReplayMembershipIgnoresClockSkew(t, postgresOpen(t))
}

func testReplyReplayMembershipIgnoresClockSkew(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "text")
	thread, err := s.CreateThread(docID, actor, nil, "root", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	prior, err := s.Reply(docID, thread.ID, actor, "prior", "", true)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an earlier committed reply from a replica whose clock is ahead.
	if _, err := s.db.Exec("UPDATE comment_message SET created_at=? WHERE id=?", time.Now().Add(time.Hour), prior.Messages[1].ID); err != nil {
		t.Fatal(err)
	}
	first, err := s.Reply(docID, thread.ID, actor, "target", "target-key", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Messages) != 3 || first.Messages[1].Body != "target" || first.Messages[2].Body != "prior" {
		t.Fatalf("first response must include the earlier commit after the target in timestamp order: %+v", first.Messages)
	}
	if _, err := s.Reply(docID, thread.ID, actor, "later", "later-key", true); err != nil {
		t.Fatal(err)
	}
	// A later commit from a slow replica sorts ahead of the target.
	if _, err := s.db.Exec("UPDATE comment_message SET created_at=? WHERE thread_id=? AND idempotency_key=?",
		time.Now().Add(-time.Hour), thread.ID, "later-key"); err != nil {
		t.Fatal(err)
	}
	replayed, err := s.Reply(docID, thread.ID, actor, "target", "target-key", true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(replayed.Messages, first.Messages, func(a, b annotation.Message) bool {
		return a.ID == b.ID && a.CreatedAt.Equal(b.CreatedAt) && a.Body == b.Body
	}) {
		t.Fatalf("retry changed reply-time membership or order: got %+v, want %+v", replayed.Messages, first.Messages)
	}
}

func TestReplyReplayMixedStorageIsBounded(t *testing.T) {
	testReplyReplayMixedStorageIsBounded(t, sqliteOpen(t))
}

func TestReplyReplayMixedStorageIsBoundedPostgres(t *testing.T) {
	testReplyReplayMixedStorageIsBounded(t, postgresOpen(t))
}

func testReplyReplayMixedStorageIsBounded(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "text")
	thread, err := s.CreateThread(docID, actor, nil, "root", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	rootID := thread.Messages[0].ID
	body := strings.Repeat("x", 1024)
	var halfway int
	for i := 1; i <= 80; i++ {
		if i%10 == 0 {
			if _, err := s.EditMessage(docID, thread.ID, rootID, actor, fmt.Sprintf("edit %d", i), int64(i/10), true); err != nil {
				t.Fatal(err)
			}
		}
		key := ""
		if i%2 == 0 {
			key = fmt.Sprintf("r%d", i)
		}
		if _, err := s.Reply(docID, thread.ID, actor, body, key, true); err != nil {
			t.Fatal(err)
		}
		if i != 40 && i != 80 {
			continue
		}
		var size int
		if err := s.db.QueryRow(`SELECT
			(SELECT COALESCE(SUM(LENGTH(response_json)),0) FROM comment_message WHERE thread_id=?)
			+ (SELECT COALESCE(SUM(LENGTH(h.body)),0) FROM comment_message_history h
			   JOIN comment_message m ON m.id=h.message_id WHERE m.thread_id=?)`, thread.ID, thread.ID).Scan(&size); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d mixed replies store %d replay bytes", i, size)
		if i == 40 {
			halfway = size
		} else if size > 9*halfway/4 {
			t.Fatalf("doubling the mixed thread grew replay data from %d to %d bytes", halfway, size)
		}
	}
	var historyCount int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM comment_message_history WHERE message_id=?", rootID).Scan(&historyCount); err != nil {
		t.Fatal(err)
	}
	if historyCount != 8 {
		t.Fatalf("stored %d historical versions for eight edits", historyCount)
	}
	for _, want := range []struct {
		key, body string
		version   int64
		replies   int
	}{{"r2", "root", 1, 2}, {"r40", "edit 40", 5, 40}, {"r80", "edit 80", 9, 80}} {
		got, err := s.Reply(docID, thread.ID, actor, body, want.key, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Messages) != want.replies+1 || got.Messages[0].Body != want.body || got.Messages[0].Version != want.version {
			t.Fatalf("replay %s has %d messages with root %+v", want.key, len(got.Messages), got.Messages[0])
		}
	}
}

func TestCreateThreadReplaysOriginalResponse(t *testing.T) {
	testCreateThreadReplaysOriginalResponse(t, sqliteOpen(t))
}

func TestCreateThreadReplaysOriginalResponsePostgres(t *testing.T) {
	testCreateThreadReplaysOriginalResponse(t, postgresOpen(t))
}

// A keyed thread create replays the response it first returned, even after later
// edits and replies change the live thread. A different request under the same
// key still mismatches (GROVE-175).
func testCreateThreadReplaysOriginalResponse(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "hello world")
	anchor := &annotation.Anchor{NodeID: "p", From: 0, To: 5}
	created, err := s.CreateThread(docID, actor, anchor, "original", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	first := created.Messages[0].ID
	if _, err := s.EditMessage(docID, created.ID, first, actor, "edited", 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(docID, created.ID, actor, "second", "", true); err != nil {
		t.Fatal(err)
	}
	replayed, err := s.CreateThread(docID, actor, anchor, "original", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.ID != created.ID || replayed.Version != 1 || len(replayed.Messages) != 1 ||
		replayed.Messages[0].Body != "original" || replayed.Messages[0].Version != 1 {
		t.Fatalf("keyed create must replay original v1 response: %+v", replayed)
	}
	if _, err := s.CreateThread(docID, actor, anchor, "different", "ck", true, 0); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("mismatched create request: %v", err)
	}
}

func TestReplyReplaysOriginalResponse(t *testing.T) {
	testReplyReplaysOriginalResponse(t, sqliteOpen(t))
}

func TestReplyReplaysOriginalResponsePostgres(t *testing.T) {
	testReplyReplaysOriginalResponse(t, postgresOpen(t))
}

// A keyed reply replays the thread snapshot it first returned, even after the
// reply is edited and further replies are appended (GROVE-175).
func testReplyReplaysOriginalResponse(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "hello world")
	thread, err := s.CreateThread(docID, actor, nil, "root", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	replied, err := s.Reply(docID, thread.ID, actor, "first reply", "rk", true)
	if err != nil || len(replied.Messages) != 2 {
		t.Fatalf("reply: %+v, %v", replied, err)
	}
	replyID := replied.Messages[1].ID
	if _, err := s.EditMessage(docID, thread.ID, replyID, actor, "edited reply", 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(docID, thread.ID, actor, "third", "", true); err != nil {
		t.Fatal(err)
	}
	replayed, err := s.Reply(docID, thread.ID, actor, "first reply", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed.Messages) != 2 || replayed.Messages[1].Body != "first reply" || replayed.Messages[1].Version != 1 {
		t.Fatalf("keyed reply must replay the original two-message snapshot: %+v", replayed)
	}
	if _, err := s.Reply(docID, thread.ID, actor, "different", "rk", true); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("mismatched reply request: %v", err)
	}
}

func TestReplyReplaysReplyTimeState(t *testing.T) {
	testReplyReplaysReplyTimeState(t, sqliteOpen(t))
}

func TestReplyReplaysReplyTimeStatePostgres(t *testing.T) {
	testReplyReplaysReplyTimeState(t, postgresOpen(t))
}

// A keyed reply replays the thread metadata, anchor, and prior-message versions
// as they were at reply time, including edits, an anchor shift, and resolution
// before the reply, and ignoring changes made after it (GROVE-184).
func testReplyReplaysReplyTimeState(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "hello world")
	anchor := &annotation.Anchor{NodeID: "p", From: 1, To: 3}
	thread, err := s.CreateThread(docID, actor, anchor, "initial root", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	rootID := thread.Messages[0].ID
	if _, err := s.EditMessage(docID, thread.ID, rootID, actor, "edited before reply", 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitCommand(docID, actor, 1, "shift", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolveThread(docID, thread.ID, actor, 1, true); err != nil {
		t.Fatal(err)
	}
	replied, err := s.Reply(docID, thread.ID, actor, "the reply", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	shifted := annotation.Anchor{NodeID: "p", From: 2, To: 4}
	if !replied.Resolved || replied.Version != 2 || replied.Anchor == nil || *replied.Anchor != shifted ||
		replied.Messages[0].Body != "edited before reply" || replied.Messages[0].Version != 2 {
		t.Fatalf("reply did not return reply-time state: %+v", replied)
	}
	replayed, err := s.Reply(docID, thread.ID, actor, "the reply", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	assertReplyTimeState(t, replayed, shifted)
	// Changes after the reply must not leak into the replayed snapshot.
	if _, err := s.EditMessage(docID, thread.ID, rootID, actor, "edited after reply", 2, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReopenThread(docID, thread.ID, actor, 2, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitCommand(docID, actor, 2, "shift2", document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "y"}); err != nil {
		t.Fatal(err)
	}
	replayed2, err := s.Reply(docID, thread.ID, actor, "the reply", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	assertReplyTimeState(t, replayed2, shifted)
}

func assertReplyTimeState(t *testing.T, got *annotation.Thread, wantAnchor annotation.Anchor) {
	t.Helper()
	if !got.Resolved || got.Version != 2 || got.Anchor == nil || *got.Anchor != wantAnchor {
		t.Fatalf("replay wrapper = resolved %v version %d anchor %+v; want resolved v2 %+v", got.Resolved, got.Version, got.Anchor, wantAnchor)
	}
	if len(got.Messages) != 2 || got.Messages[0].Body != "edited before reply" || got.Messages[0].Version != 2 || got.Messages[1].Body != "the reply" {
		t.Fatalf("replay messages = %+v; want edited root v2 + the reply", got.Messages)
	}
}

func TestReplyReplaysUnkeyedPredecessorState(t *testing.T) {
	testReplyReplaysUnkeyedPredecessorState(t, sqliteOpen(t))
}

func TestReplyReplaysUnkeyedPredecessorStatePostgres(t *testing.T) {
	testReplyReplaysUnkeyedPredecessorState(t, postgresOpen(t))
}

// An unkeyed predecessor's message history preserves its reply-time version.
func testReplyReplaysUnkeyedPredecessorState(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "hello world")
	thread, err := s.CreateThread(docID, actor, nil, "root", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	unkeyed, err := s.Reply(docID, thread.ID, actor, "unkeyed original", "", true)
	if err != nil {
		t.Fatal(err)
	}
	uid := unkeyed.Messages[1].ID
	if _, err := s.EditMessage(docID, thread.ID, uid, actor, "unkeyed edited", 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(docID, thread.ID, actor, "keyed reply", "rk", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EditMessage(docID, thread.ID, uid, actor, "unkeyed after", 2, true); err != nil {
		t.Fatal(err)
	}
	replayed, err := s.Reply(docID, thread.ID, actor, "keyed reply", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed.Messages) != 3 || replayed.Messages[1].Body != "unkeyed edited" || replayed.Messages[1].Version != 2 || replayed.Messages[2].Body != "keyed reply" {
		t.Fatalf("unkeyed predecessor replay = %+v; want reply-time edited v2", replayed.Messages)
	}
}

func TestReplyReplaysLegacyFullThreadSnapshot(t *testing.T) {
	testReplyReplaysLegacyFullThreadSnapshot(t, sqliteOpen(t))
}

func TestReplyReplaysLegacyFullThreadSnapshotPostgres(t *testing.T) {
	testReplyReplaysLegacyFullThreadSnapshot(t, postgresOpen(t))
}

// A keyed reply stored in the older full-thread format replays its body rather
// than an empty message; a later compact reply reconstructs past the legacy row;
// and current tombstones still apply (GROVE-183).
func testReplyReplaysLegacyFullThreadSnapshot(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "hello world")
	thread, err := s.CreateThread(docID, actor, nil, "root", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	replied, err := s.Reply(docID, thread.ID, actor, "legacy body", "lk", true)
	if err != nil {
		t.Fatal(err)
	}
	// Rewrite the reply row in the pre-compact full-thread format (GROVE-175).
	legacy, err := json.Marshal(replied)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE comment_message SET response_json=? WHERE thread_id=? AND idempotency_key='lk'", string(legacy), thread.ID); err != nil {
		t.Fatal(err)
	}
	replayed, err := s.Reply(docID, thread.ID, actor, "legacy body", "lk", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed.Messages) != 2 || replayed.Messages[1].Body != "legacy body" || replayed.Messages[1].Version != 1 {
		t.Fatalf("legacy retry = %+v; want legacy body v1", replayed.Messages)
	}
	// A later compact reply walks past the legacy row without losing its body.
	if _, err := s.Reply(docID, thread.ID, actor, "modern reply", "rk", true); err != nil {
		t.Fatal(err)
	}
	mixed, err := s.Reply(docID, thread.ID, actor, "modern reply", "rk", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(mixed.Messages) != 3 || mixed.Messages[1].Body != "legacy body" || mixed.Messages[2].Body != "modern reply" {
		t.Fatalf("mixed-format replay = %+v; want legacy body preserved", mixed.Messages)
	}
	// Tombstones still apply when replaying the legacy snapshot.
	rootID := thread.Messages[0].ID
	if _, err := s.DeleteMessage(docID, thread.ID, rootID, actor, 1, true); err != nil {
		t.Fatal(err)
	}
	tombstoned, err := s.Reply(docID, thread.ID, actor, "legacy body", "lk", true)
	if err != nil {
		t.Fatal(err)
	}
	if !tombstoned.Messages[0].Deleted || tombstoned.Messages[0].Body != "" || tombstoned.Messages[1].Body != "legacy body" {
		t.Fatalf("legacy retry must apply current tombstones: %+v", tombstoned.Messages)
	}
}

func TestProposeSuggestionReplaysOriginalResponse(t *testing.T) {
	testProposeSuggestionReplaysOriginalResponse(t, sqliteOpen(t))
}

func TestProposeSuggestionReplaysOriginalResponsePostgres(t *testing.T) {
	testProposeSuggestionReplaysOriginalResponse(t, postgresOpen(t))
}

// A keyed proposal replays the original open suggestion even after it is accepted
// (status, version, and result revision change on the live row) (GROVE-175).
func testProposeSuggestionReplaysOriginalResponse(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcd")
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 2, To: 2}, Text: "X"}
	sg, err := s.ProposeSuggestion(docID, actor, cmd, 1, "sk", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AcceptSuggestion(docID, sg.ID, actor, 1, true); err != nil {
		t.Fatalf("accept: %v", err)
	}
	replayed, err := s.ProposeSuggestion(docID, actor, cmd, 1, "sk", true)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.ID != sg.ID || replayed.Status != "open" || replayed.Version != 1 || replayed.ResultRevision != 0 ||
		replayed.Anchor == nil || replayed.Anchor.From != 2 || replayed.Anchor.To != 2 {
		t.Fatalf("keyed propose must replay original open v1 suggestion: %+v", replayed)
	}
	other := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 3, To: 3}, Text: "Y"}
	if _, err := s.ProposeSuggestion(docID, actor, other, 1, "sk", true); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("mismatched propose request: %v", err)
	}
}

func TestAnnotationSQLiteUpgrade(t *testing.T) {
	file := filepath.Join(t.TempDir(), "upgrade.db")
	first, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := first.CreateTenant("upgrade")
	actor, _ := first.CreatePrincipal("human", "author")
	env := document.NewEnvelope()
	env.Content.Content = []*document.Node{document.NewParagraph("p")}
	doc, err := first.CreateDocument(tenant, actor, "document", "Test", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := first.CreateThread(doc.ID, actor, nil, "persisted", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()

	second, err := Open(file)
	if err != nil {
		t.Fatalf("reopen upgraded catalog: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	got, err := second.GetThread(doc.ID, thread.ID)
	if err != nil || len(got.Messages) != 1 || got.Messages[0].Body != "persisted" {
		t.Fatalf("thread after upgrade: %+v, %v", got, err)
	}
}

// A catalog created before migration 0006 lacks response_json; reopening adds it
// idempotently and keyed replay then returns the original response (GROVE-175).
func TestAnnotationResponseColumnUpgrade(t *testing.T) {
	file := filepath.Join(t.TempDir(), "upgrade-resp.db")
	first, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := first.CreateTenant("upgrade")
	actor, _ := first.CreatePrincipal("human", "author")
	env := document.NewEnvelope()
	p := document.NewParagraph("p")
	p.Content = []*document.Node{document.NewText("hello world")}
	env.Content.Content = []*document.Node{p}
	doc, err := first.CreateDocument(tenant, actor, "document", "Test", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-0006 catalog by removing the response column.
	for _, table := range []string{"comment_thread", "comment_message", "suggestion"} {
		if _, err := first.db.Exec("ALTER TABLE " + table + " DROP COLUMN response_json"); err != nil {
			t.Fatalf("simulate pre-0006 catalog: %v", err)
		}
	}
	_ = first.Close()

	second, err := Open(file)
	if err != nil {
		t.Fatalf("reopen must add response_json: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
	anchor := &annotation.Anchor{NodeID: "p", From: 0, To: 5}
	created, err := second.CreateThread(doc.ID, actor, anchor, "original", "ck", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.EditMessage(doc.ID, created.ID, created.Messages[0].ID, actor, "edited", 1, true); err != nil {
		t.Fatal(err)
	}
	replayed, err := second.CreateThread(doc.ID, actor, anchor, "original", "ck", true, 0)
	if err != nil || len(replayed.Messages) != 1 || replayed.Messages[0].Body != "original" {
		t.Fatalf("replay after column upgrade: %+v, %v", replayed, err)
	}
}

func TestReplyReplaySequenceUpgrade(t *testing.T) {
	file := filepath.Join(t.TempDir(), "upgrade-replay.db")
	open := func() (*Store, error) { return Open(file) }
	first, _, actor, docID := annotationFixture(t, open, "text")
	thread, err := first.CreateThread(docID, actor, nil, "root", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := first.Reply(docID, thread.ID, actor, "legacy", "legacy-key", true)
	if err != nil {
		t.Fatal(err)
	}
	legacyJSON, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	legacyID := legacy.Messages[1].ID
	if _, err := first.db.Exec("UPDATE comment_message SET response_json=? WHERE id=?", string(legacyJSON), legacyID); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"DROP INDEX comment_message_thread_sequence",
		"DROP TABLE comment_message_history",
		"ALTER TABLE comment_message DROP COLUMN created_sequence",
		"ALTER TABLE comment_thread DROP COLUMN message_sequence",
	} {
		if _, err := first.db.Exec(sql); err != nil {
			t.Fatalf("simulate pre-0007 catalog: %v", err)
		}
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = upgraded.Close() })
	if _, err := upgraded.Reply(docID, thread.ID, actor, "modern", "modern-key", true); err != nil {
		t.Fatal(err)
	}
	if _, err := upgraded.EditMessage(docID, thread.ID, legacyID, actor, "edited", 1, true); err != nil {
		t.Fatal(err)
	}
	oldReplay, err := upgraded.Reply(docID, thread.ID, actor, "legacy", "legacy-key", true)
	if err != nil {
		t.Fatal(err)
	}
	newReplay, err := upgraded.Reply(docID, thread.ID, actor, "modern", "modern-key", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(oldReplay.Messages) != 2 || len(newReplay.Messages) != 3 ||
		oldReplay.Messages[1].Body != "legacy" || newReplay.Messages[1].Body != "legacy" || newReplay.Messages[1].Version != 1 {
		t.Fatalf("legacy or sequenced replay lost the original outcome: old %+v, new %+v", oldReplay.Messages, newReplay.Messages)
	}
}
