package store

import (
	"errors"
	"testing"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/document"
)

// GROVE-210: keyed agent/service annotation submissions persist terminal
// execution conflicts and replay them under the original key, before any
// policy check, even after the head advances. Human (nil-check) submissions
// and transient policy failures are not persisted.
func TestAnnotationConflictReplay(t *testing.T) {
	testAnnotationConflictReplay(t, sqliteOpen(t))
}

func TestAnnotationConflictReplayPostgres(t *testing.T) {
	testAnnotationConflictReplay(t, postgresOpen(t))
}

func testAnnotationConflictReplay(t *testing.T, open func() (*Store, error)) {
	s, _, actor, docID := annotationFixture(t, open, "abcdef")
	human, err := s.CreatePrincipal("human", "second editor")
	if err != nil {
		t.Fatal(err)
	}
	noop := func() error { return nil }
	insertX := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "X"}
	insertZ := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p", From: 0, To: 0}, Text: "Z"}

	// A keyed agent proposal against a future revision conflicts and is recorded.
	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, insertX, 2, "k", true, noop); !isCode(err, annotation.CodeConflict) {
		t.Fatalf("first propose: %v, want conflict", err)
	}
	if _, err := s.ProposeSuggestion(docID, human, insertZ, 1, "k", true); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("human proposal under agent conflict key: %v, want mismatch", err)
	}
	// The head advances past the authored revision; the exact retry still
	// replays the original conflict instead of creating a suggestion.
	if _, err := s.SubmitCommand(docID, actor, 1, "ins", insertX); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, insertX, 2, "k", true, noop); !isCode(err, annotation.CodeConflict) {
		t.Fatalf("retry after head advance: %v, want the recorded conflict", err)
	}
	if list, err := s.ListSuggestions(docID, "all"); err != nil || len(list) != 0 {
		t.Fatalf("conflict replay created a suggestion: %v %v", list, err)
	}
	// A changed payload under the recorded key mismatches.
	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, insertZ, 2, "k", true, noop); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("changed payload: %v, want idempotency mismatch", err)
	}
	// A fresh key proposes normally at the new head.
	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, insertX, 2, "fresh", true, noop); err != nil {
		t.Fatalf("fresh key: %v", err)
	}

	// A transient policy failure is not recorded: the same key succeeds once
	// the policy passes.
	limited := func() error { return annotationErr("rate_limited", "slow down") }
	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, insertX, 2, "t", true, limited); !isCode(err, "rate_limited") {
		t.Fatalf("limited propose: %v", err)
	}
	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, insertX, 2, "t", true, noop); err != nil {
		t.Fatalf("retry after transient failure: %v", err)
	}

	// Human submissions keep the legacy behavior: a conflict is not recorded,
	// so the same key succeeds once the head catches up.
	if _, err := s.ProposeSuggestion(docID, actor, insertX, 3, "h", true); !isCode(err, annotation.CodeConflict) {
		t.Fatalf("human propose: %v, want conflict", err)
	}
	if _, err := s.SubmitCommand(docID, actor, 2, "ins2", insertX); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProposeSuggestion(docID, actor, insertX, 3, "h", true); err != nil {
		t.Fatalf("human retry after head advance: %v, want success", err)
	}

	// Anchored comment creates record and replay terminal conflicts too.
	anchor := annotation.Anchor{NodeID: "p", From: 0, To: 1}
	if _, err := s.CreateThreadWithPolicy(docID, actor, &anchor, "ahead", "ac", true, 9, noop); !isCode(err, annotation.CodeConflict) {
		t.Fatalf("anchored create: %v, want conflict", err)
	}
	if _, err := s.CreateThread(docID, human, nil, "human note", "ac", true, 0); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("human comment under agent conflict key: %v, want mismatch", err)
	}
	if _, err := s.SubmitCommand(docID, actor, 3, "ins3", insertX); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateThreadWithPolicy(docID, actor, &anchor, "ahead", "ac", true, 9, noop); !isCode(err, annotation.CodeConflict) {
		t.Fatalf("anchored retry: %v, want the recorded conflict", err)
	}
	if _, err := s.CreateThreadWithPolicy(docID, actor, &anchor, "different", "ac", true, 9, noop); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("anchored changed payload: %v, want mismatch", err)
	}
	// Successful keyed replays are untouched by the conflict store.
	thread, err := s.CreateThreadWithPolicy(docID, actor, nil, "note", "ok", true, 0, noop)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := s.CreateThreadWithPolicy(docID, actor, nil, "note", "ok", true, 0, noop)
	if err != nil || replayed.ID != thread.ID {
		t.Fatalf("successful replay: %v %v", replayed, err)
	}

	// Before the two replay paths shared a namespace, a human success could
	// coexist with an agent conflict. Both exact retries still resolve.
	humanSuggestion, err := s.ProposeSuggestion(docID, human, insertZ, 1, "human-proposal", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE suggestion SET idempotency_key=? WHERE id=?", "k", humanSuggestion.ID); err != nil {
		t.Fatal(err)
	}
	replayedSuggestion, err := s.ProposeSuggestion(docID, human, insertZ, 1, "k", true)
	if err != nil || replayedSuggestion.ID != humanSuggestion.ID {
		t.Fatalf("human success with colliding historical key: %v %v", replayedSuggestion, err)
	}
	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, insertX, 2, "k", true, noop); !isCode(err, annotation.CodeConflict) {
		t.Fatalf("agent conflict with colliding historical key: %v, want conflict", err)
	}

	// A fresh key with NUL must reach validation even on PostgreSQL, where
	// a lookup with that key would fail if sent as a text parameter.
	nulKey := "invalid\x00key"
	validate := func() error { return ValidateIdempotencyKey(nulKey) }
	if _, err := s.CreateThreadWithPolicy(docID, actor, nil, "note", nulKey, true, 0, validate); !isCode(err, document.CodeInvalidCommand) {
		t.Fatalf("fresh NUL comment key: %v, want invalid_command", err)
	}
	if _, err := s.ReplyWithPolicy(docID, thread.ID, actor, "reply", nulKey, true, validate); !isCode(err, document.CodeInvalidCommand) {
		t.Fatalf("fresh NUL reply key: %v, want invalid_command", err)
	}
	if _, err := s.ProposeSuggestionWithPolicy(docID, actor, insertX, 1, nulKey, true, validate); !isCode(err, document.CodeInvalidCommand) {
		t.Fatalf("fresh NUL proposal key: %v, want invalid_command", err)
	}
}
