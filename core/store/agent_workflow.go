package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/document"
)

var ErrProposalNotPending = errors.New("proposal_not_pending")

// ValidateIdempotencyKey enforces the agent submission retry-key rules: 1 to
// 128 Unicode characters including a non-whitespace character, valid UTF-8,
// and no NUL. Agent annotation creates share the same rules (GROVE-208).
func ValidateIdempotencyKey(key string) error {
	if strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) || !utf8.ValidString(key) || utf8.RuneCountInString(key) > 128 {
		return &document.Error{Code: document.CodeInvalidCommand, Message: "idempotency key must contain 1 to 128 Unicode characters, including a non-whitespace character, and cannot contain NUL"}
	}
	return nil
}

type AgentSubmitResult struct {
	*SubmitResult
	RunID string
}

// SubmitAgentCommand records the command, result, and linked audit trail in
// one transaction. An accepted replay returns the original run and snapshot.
func (s *Store) SubmitAgentCommand(docID, principal string, baseRev int64, key string, cmd document.Command, toolset string) (*AgentSubmitResult, error) {
	return s.SubmitAgentCommandWithPolicy(docID, principal, baseRev, key, cmd, toolset, nil)
}

// SubmitAgentCommandWithPolicy checks policy for a new submission only.
// The check runs under the document lock and must not access the Store.
func (s *Store) SubmitAgentCommandWithPolicy(docID, principal string, baseRev int64, key string, cmd document.Command, toolset string, check func() error) (*AgentSubmitResult, error) {
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	if principal == "" || !s.validID(principal) {
		return nil, &document.Error{Code: document.CodeInvalidCommand, Message: "a valid command actor is required"}
	}
	if baseRev < 1 {
		return nil, &document.Error{Code: document.CodeInvalidCommand, Message: "a positive base revision is required"}
	}
	if err := ValidateIdempotencyKey(key); err != nil {
		return nil, err
	}
	requestHash, err := agentRequestHash(baseRev, cmd, toolset)
	if err != nil {
		return nil, err
	}
	startedAt := time.Now()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	head, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	prior, err := replayAgentSubmission(tx, docID, principal, key, requestHash)
	if prior != nil || err != nil {
		return prior, err
	}
	prior, err = replayLegacyAgentSubmission(tx, docID, principal, key, requestHash)
	if err != nil {
		return nil, err
	}
	if prior != nil {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return prior, nil
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}

	audit := agentAudit{
		head: head, principal: principal, baseRevision: baseRev, toolset: toolset,
		input: agentActionInput{Command: cmd}, startedAt: startedAt,
	}
	baseID, before, result, applyErr := applyAgentCommand(tx, head, baseRev, cmd)
	var written *SubmitResult
	if applyErr == nil {
		written, audit.operationID, err = s.writeCommand(tx, commandWrite{
			head: head, baseID: baseID, actor: principal, source: "agent", command: cmd, snapshot: result,
		})
		if err != nil {
			var validation *document.Error
			if !errors.As(err, &validation) {
				return nil, err
			}
			applyErr = validation
		}
	}
	if applyErr != nil {
		var validation *document.Error
		switch {
		case errors.Is(applyErr, ErrConflict):
			audit.result = agentActionResult{Code: "conflict", Message: "base revision does not match head"}
		case errors.As(applyErr, &validation):
			audit.result = agentActionResult{Code: validation.Code, Message: validation.Message}
		default:
			return nil, applyErr
		}
		audit.runStatus, audit.actionStatus = "failed", "failed"
	} else {
		audit.runStatus, audit.actionStatus = "completed", "accepted"
		audit.result = agentActionResult{Revision: written.Revision, Hash: written.Hash}
		// Follow live annotation anchors through the accepted agent write in the
		// same transaction, exactly as the editor path does (GROVE-173).
		if err := s.transformOpenAnnotations(tx, head, before, result, cmd); err != nil {
			return nil, err
		}
	}
	runID, err := s.writeAgentAudit(tx, audit)
	if err != nil {
		return nil, err
	}
	var revision, errorCode, errorMessage any
	if applyErr == nil {
		revision = written.Revision
	} else {
		errorCode, errorMessage = audit.result.Code, audit.result.Message
	}
	if _, err := tx.Exec(`INSERT INTO agent_submission (document_id,actor_id,idempotency_key,request_hash,run_id,result_revision,error_code,error_message)
		VALUES (?,?,?,?,?,?,?,?)`, docID, principal, key, requestHash, runID, revision, errorCode, errorMessage); err != nil {
		return nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	if applyErr != nil {
		return nil, applyErr
	}
	return &AgentSubmitResult{SubmitResult: written, RunID: runID}, nil
}

func agentRequestHash(baseRev int64, cmd document.Command, toolset string) (string, error) {
	request := struct {
		BaseRevision int64            `json:"baseRevision"`
		Toolset      string           `json:"toolsetVersion"`
		Command      document.Command `json:"command"`
	}{BaseRevision: baseRev, Toolset: toolset, Command: cmd}
	payload, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(payload)
	return hex.EncodeToString(hash[:]), nil
}

func replayAgentSubmission(tx *storeTx, docID, actor, key, requestHash string) (*AgentSubmitResult, error) {
	var savedHash, runID string
	var revision sql.NullInt64
	var code, message sql.NullString
	err := tx.QueryRow(`SELECT request_hash,run_id,result_revision,error_code,error_message
		FROM agent_submission WHERE document_id=? AND actor_id=? AND idempotency_key=?`,
		docID, actor, key).Scan(&savedHash, &runID, &revision, &code, &message)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if savedHash != requestHash {
		return nil, ErrIdempotencyMismatch
	}
	if code.Valid {
		if code.String == "conflict" {
			return nil, ErrConflict
		}
		return nil, &document.Error{Code: code.String, Message: message.String}
	}
	if !revision.Valid {
		return nil, errors.New("missing result revision for accepted agent submission")
	}
	result, err := replayVersion(tx.QueryRow("SELECT revision,content_hash,content_snapshot FROM document_version WHERE document_id=? AND revision=?", docID, revision.Int64))
	if err != nil {
		return nil, err
	}
	return &AgentSubmitResult{SubmitResult: result, RunID: runID}, nil
}

// Older agent runs did not link their action to the command. Bind an old retry
// only when the original actor, accepted operation, revision, and recorded run
// match. Ordinary legacy command keys stay outside the agent key namespace.
func replayLegacyAgentSubmission(tx *storeTx, docID, actor, key, requestHash string) (*AgentSubmitResult, error) {
	var runID, toolset, payload string
	var baseRev, revision int64
	err := tx.QueryRow(`SELECT r.id, COALESCE(r.toolset_version,''), o.payload, r.base_revision, v.revision
		FROM document_operation o
		JOIN document_version v ON v.id=o.resulting_version_id AND v.document_id=o.document_id
		JOIN agent_run r ON r.document_id=o.document_id AND r.principal_id=o.actor_id
		  AND r.result_revision=v.revision AND r.base_revision=v.revision-1 AND r.status='completed'
		JOIN agent_action a ON a.agent_run_id=r.id AND a.action_name=o.operation_type AND a.status='accepted'
		  AND COALESCE(CAST(a.operation_id AS TEXT),'')=''
		  AND COALESCE(CAST(a.input AS TEXT),'')=''
		WHERE o.document_id=? AND o.actor_id=? AND o.idempotency_key=? AND o.outcome='accepted'
		ORDER BY r.started_at, r.id LIMIT 1`, docID, actor, key).
		Scan(&runID, &toolset, &payload, &baseRev, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var command document.Command
	if err := json.Unmarshal([]byte(payload), &command); err != nil {
		return nil, err
	}
	legacyHash, err := agentRequestHash(baseRev, command, toolset)
	if err != nil {
		return nil, err
	}
	if legacyHash != requestHash {
		return nil, ErrIdempotencyMismatch
	}
	result, err := replayVersion(tx.QueryRow("SELECT revision,content_hash,content_snapshot FROM document_version WHERE document_id=? AND revision=?", docID, revision))
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`INSERT INTO agent_submission (document_id,actor_id,idempotency_key,request_hash,run_id,result_revision)
		VALUES (?,?,?,?,?,?)`, docID, actor, key, requestHash, runID, revision)
	if err != nil {
		return nil, err
	}
	return &AgentSubmitResult{SubmitResult: result, RunID: runID}, nil
}

func applyAgentCommand(tx *storeTx, head commandHead, baseRev int64, cmd document.Command) (string, *document.Envelope, *document.Envelope, error) {
	if baseRev != head.revision {
		return "", nil, nil, ErrConflict
	}
	baseID, snapshot, err := loadRevision(tx, head.documentID, head.revision)
	if err != nil {
		return "", nil, nil, err
	}
	result, err := document.Apply(snapshot, cmd)
	if err != nil {
		return "", nil, nil, err
	}
	if err := document.Validate(result); err != nil {
		return "", nil, nil, err
	}
	return baseID, snapshot, result, nil
}

// DecideAgentProposal serializes competing decisions on the pending proposal.
// Approval applies the original author's command and records the reviewer in
// the audit input. The document and decision either both commit or both roll back.
func (s *Store) DecideAgentProposal(id, reviewer string, approve bool) (*SubmitResult, error) {
	if !s.validID(id) {
		return nil, ErrNotFound
	}
	if reviewer == "" || !s.validID(reviewer) {
		return nil, &document.Error{Code: document.CodeInvalidCommand, Message: "a valid proposal reviewer is required"}
	}
	startedAt := time.Now()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	query := selectProposal
	if tx.postgres {
		query += " FOR UPDATE"
	}
	proposal, err := scanProposal(tx.QueryRow(query, id))
	if err != nil {
		return nil, err
	}
	if proposal.Status != "pending" {
		return nil, ErrProposalNotPending
	}
	head, err := lockCommandHead(tx, proposal.DocumentID)
	if err != nil {
		return nil, err
	}
	var cmd document.Command
	if err := json.Unmarshal([]byte(proposal.CommandJSON), &cmd); err != nil {
		return nil, err
	}
	audit := agentAudit{
		head: head, principal: proposal.PrincipalID, baseRevision: proposal.BaseRevision,
		input: agentActionInput{Command: cmd, ReviewerID: reviewer, ProposalID: proposal.ID}, startedAt: startedAt,
		runStatus: "rejected", actionStatus: "rejected",
	}
	status := "rejected"
	var result *SubmitResult
	if approve {
		baseID, before, snapshot, err := applyAgentCommand(tx, head, proposal.BaseRevision, cmd)
		if err != nil {
			return nil, err
		}
		result, audit.operationID, err = s.writeCommand(tx, commandWrite{
			head: head, baseID: baseID, actor: proposal.PrincipalID, source: "agent", command: cmd, snapshot: snapshot,
		})
		if err != nil {
			return nil, err
		}
		status, audit.runStatus, audit.actionStatus = "applied", "completed", "accepted"
		audit.result = agentActionResult{Revision: result.Revision, Hash: result.Hash}
		// An approved proposal is an accepted content write: follow live anchors
		// in the same transaction (GROVE-173).
		if err := s.transformOpenAnnotations(tx, head, before, snapshot, cmd); err != nil {
			return nil, err
		}
	}
	if _, err := s.writeAgentAudit(tx, audit); err != nil {
		return nil, err
	}
	updated, err := tx.Exec("UPDATE agent_proposal SET status=? WHERE id=? AND status='pending'", status, id)
	if err != nil {
		return nil, err
	}
	count, err := updated.RowsAffected()
	if err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, ErrProposalNotPending
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	return result, nil
}

type agentActionInput struct {
	document.Command
	ReviewerID string `json:"reviewerId,omitempty"`
	ProposalID string `json:"proposalId,omitempty"`
}

type agentActionResult struct {
	Revision int64  `json:"revision,omitempty"`
	Hash     string `json:"hash,omitempty"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
}

type agentAudit struct {
	head         commandHead
	principal    string
	baseRevision int64
	toolset      string
	startedAt    time.Time
	input        agentActionInput
	result       agentActionResult
	operationID  string
	runStatus    string
	actionStatus string
}

func (s *Store) writeAgentAudit(tx *storeTx, audit agentAudit) (string, error) {
	input, err := json.Marshal(audit.input)
	if err != nil {
		return "", err
	}
	result, err := json.Marshal(audit.result)
	if err != nil {
		return "", err
	}
	var operationID, revision any
	if audit.operationID != "" {
		operationID, revision = audit.operationID, audit.result.Revision
	}
	runID := s.nextID()
	completedAt := time.Now()
	if _, err := tx.Exec(`INSERT INTO agent_run (id,tenant_id,document_id,principal_id,status,toolset_version,base_revision,result_revision,started_at,completed_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, runID, audit.head.tenantID, audit.head.documentID, audit.principal, audit.runStatus, audit.toolset, audit.baseRevision, revision, audit.startedAt, completedAt); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT INTO agent_action (id,agent_run_id,operation_id,action_name,input,result,status,created_at)
		VALUES (?,?,?,?,?,?,?,?)`, s.nextID(), runID, operationID, audit.input.Type, string(input), string(result), audit.actionStatus, completedAt); err != nil {
		return "", err
	}
	return runID, nil
}
