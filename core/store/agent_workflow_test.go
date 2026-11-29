package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

type agentFixture struct {
	store      *Store
	docID      string
	agentID    string
	reviewerID string
	command    document.Command
}

func newAgentFixture(t *testing.T, open func() (*Store, error)) agentFixture {
	t.Helper()
	s, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tenant, err := s.CreateTenant("agent tests")
	if err != nil {
		t.Fatal(err)
	}
	agent, err := s.CreatePrincipal("agent", "author")
	if err != nil {
		t.Fatal(err)
	}
	reviewer, err := s.CreatePrincipal("human", "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := document.NewEnvelope()
	block := document.NewParagraph("p1")
	block.Content = []*document.Node{document.NewText("Hello")}
	snapshot.Content.Content = []*document.Node{block}
	doc, err := s.CreateDocument(tenant, reviewer, "document", "Agent tests", nil, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	cmd := document.Command{
		Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 5, To: 5}, Text: " agent",
	}
	return agentFixture{store: s, docID: doc.ID, agentID: agent, reviewerID: reviewer, command: cmd}
}

func (f agentFixture) proposal(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(f.command)
	if err != nil {
		t.Fatal(err)
	}
	id, err := f.store.CreateProposal(f.docID, f.agentID, 1, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f agentFixture) assertRevision(t *testing.T, want int64) {
	t.Helper()
	_, revision, err := f.store.HeadSnapshot(f.docID)
	if err != nil || revision != want {
		t.Fatalf("head revision = %d, %v; want %d", revision, err, want)
	}
}

func (f agentFixture) assertRunCount(t *testing.T, want int) {
	t.Helper()
	var count int
	err := f.store.db.QueryRow("SELECT COUNT(*) FROM agent_run WHERE document_id=?", f.docID).Scan(&count)
	if err != nil || count != want {
		t.Fatalf("run count = %d, %v; want %d", count, err, want)
	}
}

func (f agentFixture) assertOperationCount(t *testing.T, want int) {
	t.Helper()
	ops, err := f.store.ListOperations(f.docID, "", 10)
	if err != nil || len(ops) != want {
		t.Fatalf("operations = %v, %v; want %d operations", ops, err, want)
	}
}

func (f agentFixture) assertAudit(t *testing.T, runID string, wantInput agentActionInput, wantResult *SubmitResult) {
	t.Helper()
	s := f.store
	run, err := s.GetAgentRun(runID)
	if err != nil || run.PrincipalID != f.agentID || run.DocumentID != f.docID || run.Status != "completed" || run.ResultRevision != wantResult.Revision {
		t.Fatalf("run = %+v, %v", run, err)
	}
	var source, author, actor, inputJSON, resultJSON string
	err = s.db.QueryRow(`SELECT v.source,v.author_id,o.actor_id,a.input,a.result
		FROM agent_action a JOIN document_operation o ON o.id=a.operation_id
		JOIN document_version v ON v.id=o.resulting_version_id
		WHERE a.agent_run_id=? AND a.action_name=? AND a.status='accepted' AND v.revision=?`,
		runID, f.command.Type, wantResult.Revision).Scan(&source, &author, &actor, &inputJSON, &resultJSON)
	if err != nil || source != "agent" || author != f.agentID || actor != f.agentID {
		t.Fatalf("linked audit = (source %q, author %q, actor %q), %v", source, author, actor, err)
	}
	var input agentActionInput
	if err := json.Unmarshal([]byte(inputJSON), &input); err != nil || input != wantInput {
		t.Fatalf("audit input = %+v, %v; want %+v", input, err, wantInput)
	}
	var result agentActionResult
	if err := json.Unmarshal([]byte(resultJSON), &result); err != nil || result.Revision != wantResult.Revision || result.Hash != wantResult.Hash {
		t.Fatalf("audit result = %+v, %v", result, err)
	}
}

func TestAgentCommandAuditAndReplay(t *testing.T) {
	file := filepath.Join(t.TempDir(), "agent.db")
	testAgentCommandAuditAndReplay(t, func() (*Store, error) { return Open(file) })
}

func TestAgentCommandPostgresAuditAndReplay(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testAgentCommandAuditAndReplay(t, func() (*Store, error) { return OpenPostgres(dsn) })
}

func testAgentCommandAuditAndReplay(t *testing.T, open func() (*Store, error)) {
	t.Helper()
	f := newAgentFixture(t, open)
	submit := f.store.SubmitAgentCommand
	first, err := submit(f.docID, f.agentID, 1, "apply", f.command, "v1")
	if err != nil || first.Replayed || first.Revision != 2 {
		t.Fatalf("first submission = %+v, %v", first, err)
	}
	f.assertAudit(t, first.RunID, agentActionInput{Command: f.command}, first.SubmitResult)
	newer := f.command
	newer.Text = " reviewer"
	if _, err := f.store.SubmitCommand(f.docID, f.reviewerID, 2, "apply", newer); err != nil {
		t.Fatal(err)
	}
	second, err := f.store.SubmitAgentCommandWithPolicy(f.docID, f.agentID, 1, "apply", f.command, "v1", func() error {
		t.Error("the policy check ran on an accepted replay")
		return errors.New("no tokens")
	})
	if err != nil || !second.Replayed || second.RunID != first.RunID || second.Revision != first.Revision || second.Hash != first.Hash {
		t.Fatalf("accepted replay = %+v, %v; want original %+v", second, err, first)
	}
	if got := string(second.Snapshot.FindBlock("p1").TextRunes()); got != "Hello agent" {
		t.Fatalf("replay snapshot = %q, want original revision", got)
	}
	for _, req := range []struct {
		base    int64
		command document.Command
		toolset string
	}{
		{1, newer, "v1"},
		{3, f.command, "v1"},
		{1, f.command, "v2"},
	} {
		if _, err := submit(f.docID, f.agentID, req.base, "apply", req.command, req.toolset); !errors.Is(err, ErrIdempotencyMismatch) {
			t.Fatalf("reused idempotency key with changed request returned %v", err)
		}
	}
	f.assertRunCount(t, 1)
	f.assertRevision(t, 3)
	f.assertOperationCount(t, 2)

	// A stale submission also binds its request without adding an edit.
	for range 2 {
		if _, err := submit(f.docID, f.agentID, 1, "stale", f.command, "v1"); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale submission returned %v", err)
		}
	}
	if _, err := submit(f.docID, f.agentID, 3, "stale", f.command, "v1"); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("changed request after a conflict returned %v", err)
	}
	f.assertRunCount(t, 2)
	f.assertRevision(t, 3)

	bad := f.command
	bad.Target.From, bad.Target.To = 100, 100
	for range 2 {
		_, err := submit(f.docID, f.agentID, 3, "invalid-edit", bad, "v1")
		var validation *document.Error
		if !errors.As(err, &validation) || validation.Code != document.CodeInvalidOffset {
			t.Fatalf("invalid edit returned %v", err)
		}
	}
	if _, err := submit(f.docID, f.agentID, 3, "invalid-edit", f.command, "v1"); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("changed request after validation failure returned %v", err)
	}
	f.assertRunCount(t, 3)
	f.assertRevision(t, 3)

	otherActor, err := f.store.CreatePrincipal("agent", "second author")
	if err != nil {
		t.Fatal(err)
	}
	otherResult, err := submit(f.docID, otherActor, 3, "apply", f.command, "v1")
	if err != nil || otherResult.Replayed || otherResult.RunID == first.RunID {
		t.Fatalf("same key from a different actor returned %+v, %v", otherResult, err)
	}
	f.assertRevision(t, 4)
}

func TestAgentCommandRollsBackAuditWriteFailure(t *testing.T) {
	f := newAgentFixture(t, func() (*Store, error) { return Open(filepath.Join(t.TempDir(), "agent.db")) })
	if _, err := f.store.db.Exec(`CREATE TRIGGER fail_agent_audit BEFORE INSERT ON agent_action
		BEGIN SELECT RAISE(ABORT, 'audit write failed'); END`); err != nil {
		t.Fatal(err)
	}
	if result, err := f.store.SubmitAgentCommand(f.docID, f.agentID, 1, "apply", f.command, "v1"); err == nil || result != nil {
		t.Fatalf("audit failure returned %+v, %v", result, err)
	}
	f.assertRevision(t, 1)
	f.assertRunCount(t, 0)
	f.assertOperationCount(t, 0)
	if _, err := f.store.db.Exec("DROP TRIGGER fail_agent_audit"); err != nil {
		t.Fatal(err)
	}
	result, err := f.store.SubmitAgentCommand(f.docID, f.agentID, 1, "apply", f.command, "v1")
	if err != nil || result.Replayed {
		t.Fatalf("retry after rollback returned %+v, %v", result, err)
	}
	f.assertAudit(t, result.RunID, agentActionInput{Command: f.command}, result.SubmitResult)
}

func TestAgentProposalRollsBackDecisionWriteFailure(t *testing.T) {
	f := newAgentFixture(t, func() (*Store, error) { return Open(filepath.Join(t.TempDir(), "proposal.db")) })
	id := f.proposal(t)
	if _, err := f.store.db.Exec(`CREATE TRIGGER fail_proposal_decision BEFORE UPDATE ON agent_proposal
		BEGIN SELECT RAISE(ABORT, 'decision write failed'); END`); err != nil {
		t.Fatal(err)
	}
	if result, err := f.store.DecideAgentProposal(id, f.reviewerID, true); err == nil || result != nil {
		t.Fatalf("decision write failure returned %+v, %v", result, err)
	}
	proposal, err := f.store.GetProposal(id)
	if err != nil || proposal.Status != "pending" {
		t.Fatalf("proposal = %+v, %v; want pending proposal", proposal, err)
	}
	f.assertRunCount(t, 0)
	f.assertOperationCount(t, 0)
	f.assertRevision(t, 1)
	if _, err := f.store.db.Exec("DROP TRIGGER fail_proposal_decision"); err != nil {
		t.Fatal(err)
	}
	result, err := f.store.DecideAgentProposal(id, f.reviewerID, true)
	if err != nil {
		t.Fatal(err)
	}
	var runID string
	if err := f.store.db.QueryRow("SELECT id FROM agent_run WHERE document_id=?", f.docID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	f.assertAudit(t, runID, agentActionInput{Command: f.command, ReviewerID: f.reviewerID, ProposalID: id}, result)
}

func TestAgentProposalHasOneConcurrentDecision(t *testing.T) {
	file := filepath.Join(t.TempDir(), "proposal.db")
	testAgentProposalHasOneConcurrentDecision(t, func() (*Store, error) { return Open(file) })
}

func TestAgentProposalPostgresHasOneConcurrentDecision(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testAgentProposalHasOneConcurrentDecision(t, func() (*Store, error) { return OpenPostgres(dsn) })
}

func testAgentProposalHasOneConcurrentDecision(t *testing.T, open func() (*Store, error)) {
	t.Helper()
	f := newAgentFixture(t, open)
	id := f.proposal(t)
	other, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	var approved, rejected error
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		<-start
		_, approved = f.store.DecideAgentProposal(id, f.reviewerID, true)
	})
	wg.Go(func() {
		<-start
		_, rejected = other.DecideAgentProposal(id, f.reviewerID, false)
	})
	close(start)
	wg.Wait()
	proposal, err := f.store.GetProposal(id)
	if err != nil {
		t.Fatal(err)
	}
	var operationID sql.NullString
	var status, inputJSON string
	if err := f.store.db.QueryRow(`SELECT a.operation_id,a.status,a.input FROM agent_action a
		JOIN agent_run r ON r.id=a.agent_run_id WHERE r.document_id=?`, f.docID).Scan(&operationID, &status, &inputJSON); err != nil {
		t.Fatal(err)
	}
	switch {
	case approved == nil && errors.Is(rejected, ErrProposalNotPending):
		if proposal.Status != "applied" || status != "accepted" || !operationID.Valid {
			t.Fatalf("approval won but proposal = %+v, action = %q, operation = %v", proposal, status, operationID)
		}
		f.assertRevision(t, 2)
		f.assertOperationCount(t, 1)
	case rejected == nil && errors.Is(approved, ErrProposalNotPending):
		if proposal.Status != "rejected" || status != "rejected" || operationID.Valid {
			t.Fatalf("rejection won but proposal = %+v, action = %q, operation = %v", proposal, status, operationID)
		}
		f.assertRevision(t, 1)
		f.assertOperationCount(t, 0)
	default:
		t.Fatalf("approve = %v, reject = %v; expected one successful decision", approved, rejected)
	}
	var input agentActionInput
	if err := json.Unmarshal([]byte(inputJSON), &input); err != nil || input.ReviewerID != f.reviewerID || input.ProposalID != id {
		t.Fatalf("decision audit input = %+v, %v", input, err)
	}
	f.assertRunCount(t, 1)
}

func TestAgentCommandReplaysExistingLegacyRun(t *testing.T) {
	file := filepath.Join(t.TempDir(), "agent.db")
	testAgentCommandReplaysExistingLegacyRun(t, func() (*Store, error) { return Open(file) })
}

func TestAgentCommandPostgresReplaysExistingLegacyRun(t *testing.T) {
	dsn := os.Getenv("GROVE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GROVE_TEST_POSTGRES_DSN requires a disposable database with Grove migrations applied")
	}
	testAgentCommandReplaysExistingLegacyRun(t, func() (*Store, error) { return OpenPostgres(dsn) })
}

func testAgentCommandReplaysExistingLegacyRun(t *testing.T, open func() (*Store, error)) {
	f := newAgentFixture(t, open)
	doc, err := f.store.GetDocument(f.docID)
	if err != nil {
		t.Fatal(err)
	}
	runID, err := f.store.StartAgentRun(doc.TenantID, f.docID, f.agentID, "v1", 1)
	if err != nil {
		t.Fatal(err)
	}
	old, err := f.store.SubmitCommand(f.docID, f.agentID, 1, "old-key", f.command)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordAgentAction(runID, "", f.command.Type, "", old.Hash, "accepted"); err != nil {
		t.Fatal(err)
	}
	if err := f.store.CompleteAgentRun(runID, "completed", old.Revision); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		replay, err := f.store.SubmitAgentCommandWithPolicy(f.docID, f.agentID, 1, "old-key", f.command, "v1", func() error {
			return errors.New("matching a legacy run must not charge for a new edit")
		})
		if err != nil || !replay.Replayed || replay.RunID != runID || replay.Revision != old.Revision || replay.Hash != old.Hash {
			t.Fatalf("legacy replay: %+v, %v", replay, err)
		}
	}
	f.assertRevision(t, 2)
	f.assertRunCount(t, 1)
	f.assertOperationCount(t, 1)
}
