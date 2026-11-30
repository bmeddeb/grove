package store

import (
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

// GROVE-155: the annotation submission-policy check runs after keyed replay
// resolution, so an exact retry replays the stored outcome without re-running
// the check (mirrors SubmitAgentCommandWithPolicy). A fresh write with a
// failing check is blocked and leaves no row behind.
func TestAnnotationPolicyCheckAfterReplay(t *testing.T) {
	testAnnotationPolicyCheckAfterReplay(t, sqliteOpen(t))
}

func TestAnnotationPolicyCheckAfterReplayPostgres(t *testing.T) {
	testAnnotationPolicyCheckAfterReplay(t, postgresOpen(t))
}

func testAnnotationPolicyCheckAfterReplay(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcdef")
	deny := func() error { return errors.New("policy denied") }
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "X"}

	if _, err := s.CreateThreadWithPolicy(docID, actor, nil, "note", "ck", true, 0, deny); err == nil {
		t.Fatal("a failing policy check allowed a fresh keyed create")
	}
	if threads, err := s.ListThreads(docID, "all"); err != nil || len(threads) != 0 {
		t.Fatalf("blocked create left rows: %v %v", threads, err)
	}
	created, err := s.CreateThreadWithPolicy(docID, actor, nil, "note", "ck", true, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := s.CreateThreadWithPolicy(docID, actor, nil, "note", "ck", true, 0, deny)
	if err != nil || replayed.ID != created.ID || len(replayed.Messages) != 1 {
		t.Fatalf("exact create replay ran the check: %v %+v", err, replayed)
	}

	if _, err := s.ReplyWithPolicy(docID, created.ID, actor, "again", "rk", true, deny); err == nil {
		t.Fatal("a failing policy check allowed a fresh keyed reply")
	}
	replied, err := s.ReplyWithPolicy(docID, created.ID, actor, "again", "rk", true, nil)
	if err != nil || len(replied.Messages) != 2 {
		t.Fatalf("keyed reply: %v %+v", err, replied)
	}
	replayedReply, err := s.ReplyWithPolicy(docID, created.ID, actor, "again", "rk", true, deny)
	if err != nil || len(replayedReply.Messages) != 2 {
		t.Fatalf("exact reply replay ran the check: %v %+v", err, replayedReply)
	}

	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, cmd, 1, "sk", true, deny); err == nil {
		t.Fatal("a failing policy check allowed a fresh keyed propose")
	}
	proposed, err := s.ProposeSuggestionWithPolicy(docID, actor, cmd, 1, "sk", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	replayedPropose, err := s.ProposeSuggestionWithPolicy(docID, actor, cmd, 1, "sk", true, deny)
	if err != nil || replayedPropose.ID != proposed.ID {
		t.Fatalf("exact propose replay ran the check: %v %+v", err, replayedPropose)
	}
}