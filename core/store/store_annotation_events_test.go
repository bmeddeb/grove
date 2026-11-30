package store

import (
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/document"
)

func TestAnnotationOutboxAnchorVersions(t *testing.T) {
	testAnnotationOutboxAnchorVersions(t, sqliteOpen(t))
}

func TestAnnotationOutboxAnchorVersionsPostgres(t *testing.T) {
	testAnnotationOutboxAnchorVersions(t, postgresOpen(t))
}

func testAnnotationOutboxAnchorVersions(t *testing.T, open func() (*Store, error)) {
	t.Helper()
	s, _, actor, docID := annotationFixture(t, open, "abcdef")
	anchor := &annotation.Anchor{NodeID: "p", From: 1, To: 2}
	thread, err := s.CreateThread(docID, actor, anchor, "note", "create", true, 1)
	if err != nil || thread.AnchorVersion != 1 {
		t.Fatalf("initial thread: %+v, %v", thread, err)
	}
	proposed := document.Command{Type: document.CmdReplaceText, Target: document.Target(*anchor), Text: "B"}
	suggestion, err := s.ProposeSuggestion(docID, actor, proposed, 1, "proposal", true)
	if err != nil || suggestion.AnchorVersion != 1 {
		t.Fatalf("initial suggestion: %+v, %v", suggestion, err)
	}
	resolved, err := s.ResolveThread(docID, thread.ID, actor, thread.Version, true)
	if err != nil || resolved.AnchorVersion != 1 {
		t.Fatalf("resolving changed the anchor version: %+v, %v", resolved, err)
	}
	before, err := s.AnnotationEventCursor(docID)
	if err != nil {
		t.Fatal(err)
	}
	remove := document.Command{Type: document.CmdReplaceText, Target: document.Target(*anchor)}
	if _, err := s.SubmitCommand(docID, actor, 1, "remove", remove); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListAnnotationEvents(docID, before, 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("want two anchor events, got %+v, %v", rows, err)
	}
	for _, row := range rows {
		event, err := s.ResolveAnnotationEvent(docID, row)
		if err != nil || event == nil || event.Action != "anchored" {
			t.Fatalf("unexpected anchor event: %+v, %v", event, err)
		}
		if event.Kind == "comment" {
			got := event.Thread
			if got == nil || !got.Orphaned || got.Version != resolved.Version || got.AnchorVersion != 2 {
				t.Fatalf("unexpected thread anchor event: %+v", got)
			}
		} else {
			got := event.Suggestion
			if got == nil || !got.Orphaned || got.Version != suggestion.Version || got.AnchorVersion != 2 {
				t.Fatalf("unexpected suggestion anchor event: %+v", got)
			}
		}
	}
	replay, err := s.CreateThread(docID, actor, anchor, "note", "create", true, 1)
	if err != nil || replay.ID != thread.ID || replay.AnchorVersion != 1 || replay.Orphaned {
		t.Fatalf("exact create did not replay the original anchor: %+v, %v", replay, err)
	}
}

func TestAnnotationOutboxFailureRollsBackMutation(t *testing.T) {
	s, _, actor, docID := annotationFixture(t, sqliteOpen(t), "abcdef")
	block := func(action string) {
		t.Helper()
		if _, err := s.db.Exec("CREATE TRIGGER reject_annotation_event BEFORE INSERT ON annotation_event WHEN NEW.action='" +
			action + "' BEGIN SELECT RAISE(ABORT, 'test outbox failure'); END"); err != nil {
			t.Fatal(err)
		}
	}
	unblock := func() {
		t.Helper()
		if _, err := s.db.Exec("DROP TRIGGER reject_annotation_event"); err != nil {
			t.Fatal(err)
		}
	}
	anchor := &annotation.Anchor{NodeID: "p", From: 0, To: 3}
	block("created")
	if _, err := s.CreateThread(docID, actor, anchor, "note", "key", true, 0); err == nil {
		t.Fatal("successful create despite outbox failure")
	}
	if threads, err := s.ListThreads(docID, "all"); err != nil || len(threads) != 0 {
		t.Fatalf("failed create left a thread: %+v, %v", threads, err)
	}
	if rows, err := s.ListAnnotationEvents(docID, 0, 10); err != nil || len(rows) != 0 {
		t.Fatalf("failed create left events: %+v, %v", rows, err)
	}
	unblock()
	thread, err := s.CreateThread(docID, actor, anchor, "note", "key", true, 0)
	if err != nil {
		t.Fatal(err)
	}

	block("anchored")
	move := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p"}, Text: "X"}
	if _, err := s.SubmitCommand(docID, actor, 1, "move", move); err == nil {
		t.Fatal("successful document write despite anchor outbox failure")
	}
	if _, revision, err := s.HeadSnapshot(docID); err != nil || revision != 1 {
		t.Fatalf("failed document write changed head to %d, %v", revision, err)
	}
	if current, err := s.GetThread(docID, thread.ID); err != nil || *current.Anchor != *anchor {
		t.Fatalf("failed document write changed the anchor: %+v, %v", current, err)
	}
	if rows, err := s.ListAnnotationEvents(docID, 0, 10); err != nil || len(rows) != 1 || rows[0].Action != "created" {
		t.Fatalf("failed document write changed events: %+v, %v", rows, err)
	}
	unblock()
	if result, err := s.SubmitCommand(docID, actor, 1, "move", move); err != nil || result.Replayed || result.Revision != 2 {
		t.Fatalf("retry after outbox recovery: %+v, %v", result, err)
	}
}

func TestAnnotationOutboxRetriesAfterOriginalEventsExpire(t *testing.T) {
	s, _, actor, docID := annotationFixture(t, sqliteOpen(t), "abcdef")
	thread, err := s.CreateThread(docID, actor, nil, "original", "create", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reply(docID, thread.ID, actor, "reply", "reply", true); err != nil {
		t.Fatal(err)
	}
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p"}, Text: "X"}
	proposal, err := s.ProposeSuggestion(docID, actor, cmd, 1, "propose", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE annotation_event SET created_at=? WHERE document_id=?",
		time.Now().Add(-annotationEventRetention-time.Hour), docID); err != nil {
		t.Fatal(err)
	}
	s.nextAnnotationPrune.Store(0)
	s.pruneAnnotationEvents()
	if rows, err := s.ListAnnotationEvents(docID, 0, 10); err != nil || len(rows) != 0 {
		t.Fatalf("expired events remain: %+v, %v", rows, err)
	}

	if _, err := s.EditMessage(docID, thread.ID, thread.Messages[0].ID, actor, "edited", 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RejectSuggestion(docID, proposal.ID, actor, 1, true); err != nil {
		t.Fatal(err)
	}
	if replay, err := s.CreateThread(docID, actor, nil, "original", "create", true, 0); err != nil ||
		replay.ID != thread.ID || len(replay.Messages) != 1 || replay.Messages[0].Body != "original" {
		t.Fatalf("create replay: %+v, %v", replay, err)
	}
	if replay, err := s.Reply(docID, thread.ID, actor, "reply", "reply", true); err != nil ||
		len(replay.Messages) != 2 || replay.Messages[0].Body != "original" || replay.Messages[1].Body != "reply" {
		t.Fatalf("reply replay: %+v, %v", replay, err)
	}
	if replay, err := s.ProposeSuggestion(docID, actor, cmd, 1, "propose", true); err != nil ||
		replay.ID != proposal.ID || replay.Status != annotation.StatusOpen {
		t.Fatalf("proposal replay: %+v, %v", replay, err)
	}
	if rows, err := s.ListAnnotationEvents(docID, 0, 10); err != nil || len(rows) != 2 ||
		rows[0].Action != "edited" || rows[1].Action != "rejected" {
		t.Fatalf("exact retries queued events: %+v, %v", rows, err)
	}
}

func TestAnnotationOutboxUpgradeRedactsLegacyFrames(t *testing.T) {
	open := sqliteOpen(t)
	s, _, actor, docID := annotationFixture(t, open, "abcdef")
	thread, err := s.CreateThread(docID, actor, nil, "old body", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteMessage(docID, thread.ID, thread.Messages[0].ID, actor, 1, true); err != nil {
		t.Fatal(err)
	}
	// Recreate the 0008 layout with its original serialized frames intact.
	for _, stmt := range []string{
		"DROP INDEX annotation_event_entity_seq",
		"ALTER TABLE annotation_event DROP COLUMN entity_id",
		"ALTER TABLE annotation_event DROP COLUMN content_revision",
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	upgraded, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	rows, err := upgraded.ListAnnotationEvents(docID, 0, 10)
	if err != nil || len(rows) != 2 || rows[0].Revision != 1 || rows[0].EntityID != "" {
		t.Fatalf("upgraded legacy rows: %+v, %v", rows, err)
	}
	event, err := upgraded.ResolveAnnotationEvent(docID, rows[0])
	if err != nil || event.Action != "created" || len(event.Thread.Messages) != 1 {
		t.Fatalf("legacy frame: %+v, %v", event, err)
	}
	message := event.Thread.Messages[0]
	if message.ID != thread.Messages[0].ID || message.Body != "" || !message.Deleted {
		t.Fatalf("legacy frame did not preserve the tombstone: %+v", message)
	}
}

func TestAnnotationOutboxPostgresSerializesSameDocumentCommits(t *testing.T) {
	open := postgresOpen(t)
	writer, _, actor, docID := annotationFixture(t, open, "abcdef")
	other, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.db.SetMaxOpenConns(1)
	var otherPID int
	if err := other.db.QueryRow("SELECT pg_backend_pid()").Scan(&otherPID); err != nil {
		t.Fatal(err)
	}

	tx, err := writer.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	head, err := lockCommandHead(tx, docID)
	if err != nil {
		t.Fatal(err)
	}
	firstID := writer.nextID()
	if err := queueAnnotationLifecycle(tx, docID, head.revision, "comment", "created", firstID,
		annotation.Event{Thread: &annotation.Thread{ID: firstID}}); err != nil {
		t.Fatal(err)
	}

	finished := make(chan error, 1)
	go func() {
		_, err := other.CreateThread(docID, actor, nil, "second", "", true, 0)
		finished <- err
	}()
	t.Cleanup(func() {
		// Rollback releases the row lock even if an assertion fails mid-test.
		_ = tx.Rollback()
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		var blocked bool
		if err := tx.QueryRow("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?))", otherPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-finished:
			t.Fatalf("second writer finished before first committed: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("second writer did not wait on the document lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cursor, err := writer.AnnotationEventCursor(docID); err != nil || cursor != 0 {
		t.Fatalf("cursor advanced before the first commit: %d, %v", cursor, err)
	}
	if err := writer.commitAnnotationWrite(tx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second writer did not finish")
	}
	rows, err := writer.ListAnnotationEvents(docID, 0, 1)
	if err != nil || len(rows) != 1 || rows[0].EntityID != firstID {
		t.Fatalf("first poll skipped the earlier event: %+v, %v", rows, err)
	}
	rest, err := writer.ListAnnotationEvents(docID, rows[0].Seq, 1)
	if err != nil || len(rest) != 1 || rest[0].EntityID == firstID {
		t.Fatalf("second poll missed the later event: %+v, %v", rest, err)
	}
}
