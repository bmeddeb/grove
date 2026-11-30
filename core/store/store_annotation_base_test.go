package store

import (
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/document"
)

// GROVE-203: an anchored comment create binds to the revision the selection was
// made against and is brought forward to the committing head, so a concurrent
// peer edit cannot silently retarget it onto different text.
func TestCreateThreadBaseRevision(t *testing.T) {
	testCreateThreadBaseRevision(t, sqliteOpen(t))
}

func TestCreateThreadBaseRevisionPostgres(t *testing.T) {
	testCreateThreadBaseRevision(t, postgresOpen(t))
}

func testCreateThreadBaseRevision(t *testing.T, open func() (*Store, error)) {
	insertX := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "X"}

	t.Run("delayed create keeps the selected text across a peer insertion", func(t *testing.T) {
		s, _, actor, docID := annotationFixture(t, open, "abcdef")
		if _, err := s.SubmitCommand(docID, actor, 1, "ins", insertX); err != nil {
			t.Fatal(err)
		}
		anchor := annotation.Anchor{NodeID: "p", From: 1, To: 2} // "b" at revision 1
		thread, err := s.CreateThread(docID, actor, &anchor, "note", "", true, 1)
		if err != nil {
			t.Fatal(err)
		}
		want := annotation.Anchor{NodeID: "p", From: 2, To: 3}
		if thread.Anchor == nil || *thread.Anchor != want || thread.Orphaned {
			t.Fatalf("anchor = %+v orphaned=%v, want %+v on the shifted b", thread.Anchor, thread.Orphaned, want)
		}
	})

	t.Run("legacy zero base stays head-bound", func(t *testing.T) {
		s, _, actor, docID := annotationFixture(t, open, "abcdef")
		if _, err := s.SubmitCommand(docID, actor, 1, "ins", insertX); err != nil {
			t.Fatal(err)
		}
		anchor := annotation.Anchor{NodeID: "p", From: 1, To: 2}
		thread, err := s.CreateThread(docID, actor, &anchor, "note", "", true, 0)
		if err != nil {
			t.Fatal(err)
		}
		if thread.Anchor == nil || *thread.Anchor != anchor {
			t.Fatalf("legacy anchor = %+v, want the head-bound %+v", thread.Anchor, anchor)
		}
	})

	t.Run("base ahead of head conflicts", func(t *testing.T) {
		s, _, actor, docID := annotationFixture(t, open, "abcdef")
		anchor := annotation.Anchor{NodeID: "p", From: 1, To: 2}
		if _, err := s.CreateThread(docID, actor, &anchor, "note", "", true, 5); !isCode(err, annotation.CodeConflict) {
			t.Fatalf("err = %v, want conflict", err)
		}
	})

	t.Run("anchor is validated at the reviewed revision", func(t *testing.T) {
		s, _, actor, docID := annotationFixture(t, open, "abcdef")
		if _, err := s.SubmitCommand(docID, actor, 1, "ins", insertX); err != nil {
			t.Fatal(err)
		}
		anchor := annotation.Anchor{NodeID: "p", From: 6, To: 7} // only valid after the insertion
		if _, err := s.CreateThread(docID, actor, &anchor, "note", "", true, 1); !isCode(err, document.CodeInvalidOffset) {
			t.Fatalf("err = %v, want invalid offset at the reviewed revision", err)
		}
		if _, err := s.CreateThread(docID, actor, &anchor, "note", "", true, 0); err != nil {
			t.Fatalf("legacy head-bound create: %v", err)
		}
	})

	t.Run("removed text orphans the frozen anchor", func(t *testing.T) {
		s, _, actor, docID := annotationFixture(t, open, "abcdef")
		del := document.Command{Type: document.CmdReplaceText, Target: document.Target{NodeID: "p", From: 1, To: 2}, Text: ""}
		if _, err := s.SubmitCommand(docID, actor, 1, "del", del); err != nil {
			t.Fatal(err)
		}
		anchor := annotation.Anchor{NodeID: "p", From: 1, To: 2}
		thread, err := s.CreateThread(docID, actor, &anchor, "note", "", true, 1)
		if err != nil {
			t.Fatal(err)
		}
		if !thread.Orphaned || thread.Anchor == nil || *thread.Anchor != anchor {
			t.Fatalf("orphaned=%v anchor=%+v, want frozen %+v", thread.Orphaned, thread.Anchor, anchor)
		}
	})

	t.Run("keyed replay preserves the reviewed revision", func(t *testing.T) {
		s, _, actor, docID := annotationFixture(t, open, "abcdef")
		anchor := annotation.Anchor{NodeID: "p", From: 1, To: 2}
		thread, err := s.CreateThread(docID, actor, &anchor, "note", "k", true, 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SubmitCommand(docID, actor, 1, "ins", insertX); err != nil {
			t.Fatal(err)
		}
		replayed, err := s.CreateThread(docID, actor, &anchor, "note", "k", true, 1)
		if err != nil || replayed.ID != thread.ID {
			t.Fatalf("replay = %v err = %v, want the original thread %s", replayed, err, thread.ID)
		}
		if _, err := s.CreateThread(docID, actor, &anchor, "note", "k", true, 2); !errors.Is(err, ErrIdempotencyMismatch) {
			t.Fatalf("err = %v, want idempotency mismatch for a different reviewed revision", err)
		}
	})

	t.Run("an intervening restore conflicts", func(t *testing.T) {
		s, _, actor, docID := annotationFixture(t, open, "abcdef")
		if _, err := s.SubmitCommand(docID, actor, 1, "ins", insertX); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RestoreDocumentVersion(docID, actor, RestoreDocumentRequest{Revision: 1, BaseRevision: 2, IdempotencyKey: "restore"}); err != nil {
			t.Fatal(err)
		}
		anchor := annotation.Anchor{NodeID: "p", From: 1, To: 2}
		if _, err := s.CreateThread(docID, actor, &anchor, "note", "", true, 1); !isCode(err, annotation.CodeConflict) {
			t.Fatalf("err = %v, want conflict across a restore", err)
		}
	})
}