package store

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func TestCommandRejectionReplay(t *testing.T) {
	file := filepath.Join(t.TempDir(), "rest.db")
	testCommandRejectionReplay(t, func() (*Store, error) { return Open(file) })
}

func TestCommandRejectionPostgresReplay(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testCommandRejectionReplay(t, func() (*Store, error) { return OpenPostgres(dsn) })
}

func testCommandRejectionReplay(t *testing.T, open func() (*Store, error)) {
	t.Helper()
	first, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	tenant, err := first.CreateTenant("command rejection replay")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := first.CreatePrincipal("human", "author")
	if err != nil {
		t.Fatal(err)
	}
	env := document.NewEnvelope()
	env.Content.Content = []*document.Node{document.NewParagraph("p")}
	doc, err := first.CreateDocument(tenant, actor, "document", "Test", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	insert := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p"}, Text: "x"}
	if _, err := first.SubmitCommand(doc.ID, actor, 2, "future", insert); !errors.Is(err, ErrConflict) {
		t.Fatalf("initial future submission: %v", err)
	}
	accepted, err := first.SubmitCommand(doc.ID, actor, 1, "accepted", insert)
	if err != nil || accepted.Revision != 2 {
		t.Fatalf("fresh key: %+v, %v", accepted, err)
	}
	invalid := insert
	invalid.Target.From, invalid.Target.To = 99, 99
	var validation *document.Error
	if _, err := first.SubmitCommand(doc.ID, actor, 2, "invalid", invalid); !errors.As(err, &validation) || validation.Code != document.CodeInvalidOffset {
		t.Fatalf("initial validation rejection: %v", err)
	}
	second, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if _, err := second.SubmitCommand(doc.ID, actor, 2, "future", insert); !errors.Is(err, ErrConflict) {
		t.Fatalf("replay after requested revision is reached: %v", err)
	}
	var replayed *document.Error
	if _, err := second.SubmitCommand(doc.ID, actor, 2, "invalid", insert); !errors.As(err, &replayed) || *replayed != *validation {
		t.Fatalf("replay must preserve original validation rejection: %v", err)
	}
	history, err := second.ListOperations(doc.ID, "", 10)
	if err != nil || len(history) != 3 {
		t.Fatalf("history = %+v, %v", history, err)
	}
	for _, op := range history {
		if op.IdempotencyKey != "accepted" && (op.Outcome != "rejected" || op.ResultingVersionID != "") {
			t.Fatalf("unexpected rejection record: %+v", op)
		}
	}
	if _, rev, err := second.HeadSnapshot(doc.ID); err != nil || rev != 2 {
		t.Fatalf("head after replays = %d, %v", rev, err)
	}
}

func TestCollaborativeSubmissionOrderingAndRecovery(t *testing.T) {
	file := filepath.Join(t.TempDir(), "test.db")
	testCollaborativeSubmission(t, func() (*Store, error) {
		return Open(file)
	})
}

func TestCollaborativeSubmissionPostgresOrderingAndRecovery(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testCollaborativeSubmission(t, func() (*Store, error) { return OpenPostgres(dsn) })
}

func testCollaborativeSubmission(t *testing.T, open func() (*Store, error)) {
	t.Helper()
	first, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	tenant, err := first.CreateTenant("concurrency")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := first.CreatePrincipal("human", "alice")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := first.CreatePrincipal("human", "bob")
	if err != nil {
		t.Fatal(err)
	}
	env := document.NewEnvelope()
	p := document.NewParagraph("p")
	p.Content = []*document.Node{document.NewText("🌱 abc")}
	env.Content.Content = []*document.Node{p}
	doc, err := first.CreateDocument(tenant, alice, "document", "Test", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	type submission struct {
		store *Store
		actor string
		edit  document.Command
		res   *SubmitResult
		err   error
	}
	writes := []*submission{
		{store: first, actor: alice, edit: document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p"}, Text: "A"}},
		{store: second, actor: bob, edit: document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p"}, Text: "B"}},
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, w := range writes {
		wg.Go(func() {
			<-start
			w.res, w.err = w.store.SubmitCollaborativeCommand(doc.ID, w.actor, 1, "same-key-different-actors", w.edit)
		})
	}
	close(start)
	wg.Wait()
	for _, w := range writes {
		if w.err != nil {
			t.Fatal(w.err)
		}
		if w.res.Revision != 2 && w.res.Revision != 3 {
			t.Fatalf("accepted revision = %d, want 2 or 3", w.res.Revision)
		}
		res, err := second.SubmitCollaborativeCommand(doc.ID, w.actor, 1, "same-key-different-actors", w.edit)
		if err != nil || !res.Replayed || res.Revision != w.res.Revision || res.Hash != w.res.Hash {
			t.Fatalf("replay = %+v, %v, original = %+v", res, err, w.res)
		}
	}
	if writes[0].res.Revision == writes[1].res.Revision {
		t.Fatal("simultaneous edits share a revision")
	}
	snap, rev, err := second.HeadSnapshot(doc.ID)
	if err != nil || rev != 3 {
		t.Fatalf("head revision = %d, %v, want 3", rev, err)
	}
	text := string(snap.FindBlock("p").TextRunes())
	if text != "AB🌱 abc" && text != "BA🌱 abc" {
		t.Fatalf("collaborative text = %q", text)
	}
	if _, err := second.SubmitCollaborativeCommand(doc.ID, alice, 1, "same-key-different-actors", writes[1].edit); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("mismatched key error = %v", err)
	}

	bad := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 99, To: 99}, Text: "?"}
	_, err = second.SubmitCollaborativeCommand(doc.ID, alice, 3, "invalid", bad)
	var validation *document.Error
	if !errors.As(err, &validation) || validation.Code != document.CodeInvalidOffset {
		t.Fatalf("bad edit error = %v", err)
	}
	if _, err := first.SubmitCollaborativeCommand(doc.ID, alice, 3, "invalid", writes[0].edit); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("reusing rejected key error = %v", err)
	}
	structural := document.Command{Type: document.CmdSetBlockType, BlockType: document.TypeHeading, Level: 1, Target: document.Target{NodeID: "p"}}
	for _, st := range []*Store{first, second} {
		if _, err := st.SubmitCollaborativeCommand(doc.ID, alice, 1, "stale-structural", structural); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale structural edit error = %v", err)
		}
	}
	history, err := second.ListOperations(doc.ID, "", 10)
	if err != nil || len(history) != 2 {
		t.Fatalf("operation history = %v, %v, want exactly two writes", history, err)
	}
}
