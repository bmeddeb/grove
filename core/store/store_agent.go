package store

import (
	"database/sql"
	"encoding/json"
	"time"
)

type AgentRun struct {
	ID             string
	DocumentID     string
	PrincipalID    string
	Status         string
	ToolsetVersion string
	BaseRevision   int64
	ResultRevision int64
}

func (s *Store) StartAgentRun(tenantID, docID, principalID, toolset string, baseRev int64) (string, error) {
	id := s.nextID()
	_, err := s.db.Exec(`INSERT INTO agent_run (id,tenant_id,document_id,principal_id,status,toolset_version,base_revision,started_at) VALUES (?,?,?,?,?,?,?,?)`,
		id, tenantID, docID, principalID, "running", toolset, baseRev, time.Now())
	return id, err
}

func (s *Store) CompleteAgentRun(id, status string, resultRev int64) error {
	_, err := s.db.Exec(`UPDATE agent_run SET status=?, result_revision=?, completed_at=? WHERE id=?`, status, resultRev, time.Now(), id)
	return err
}

func (s *Store) RecordAgentAction(runID, operationID, name, input, result, status string) error {
	var op, args, out any = operationID, input, result
	if s.db.postgres {
		if operationID == "" {
			op = nil
		}
		args, out = optionalJSON(input), optionalJSON(result)
	}
	_, err := s.db.Exec(`INSERT INTO agent_action (id,agent_run_id,operation_id,action_name,input,result,status,created_at) VALUES (?,?,?,?,?,?,?,?)`,
		s.nextID(), runID, op, name, args, out, status, time.Now())
	return err
}

func optionalJSON(value string) any {
	if value == "" {
		return nil
	}
	if json.Valid([]byte(value)) {
		return value
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func (s *Store) GetAgentRun(id string) (*AgentRun, error) {
	if !s.validID(id) {
		return nil, ErrNotFound
	}
	r := &AgentRun{}
	err := s.db.QueryRow(`SELECT id,document_id,principal_id,status,COALESCE(toolset_version,''),COALESCE(base_revision,0),COALESCE(result_revision,0) FROM agent_run WHERE id=?`, id).
		Scan(&r.ID, &r.DocumentID, &r.PrincipalID, &r.Status, &r.ToolsetVersion, &r.BaseRevision, &r.ResultRevision)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return r, err
}

// ---- proposals (optional human-review workflow) ----

func (s *Store) CreateProposal(docID, principalID string, baseRev int64, commandJSON string) (string, error) {
	id := s.nextID()
	_, err := s.db.Exec(`INSERT INTO agent_proposal (id,document_id,principal_id,base_revision,command,status,created_at) VALUES (?,?,?,?,?,?,?)`,
		id, docID, principalID, baseRev, commandJSON, "pending", time.Now())
	return id, err
}

type Proposal struct {
	ID           string
	DocumentID   string
	PrincipalID  string
	BaseRevision int64
	CommandJSON  string
	Status       string
}

const selectProposal = "SELECT id,document_id,principal_id,base_revision,command,status FROM agent_proposal WHERE id=?"

func (s *Store) GetProposal(id string) (*Proposal, error) {
	if !s.validID(id) {
		return nil, ErrNotFound
	}
	return scanProposal(s.db.QueryRow(selectProposal, id))
}

func scanProposal(row *sql.Row) (*Proposal, error) {
	p := &Proposal{}
	err := row.Scan(&p.ID, &p.DocumentID, &p.PrincipalID, &p.BaseRevision, &p.CommandJSON, &p.Status)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *Store) SetProposalStatus(id, status string) error {
	_, err := s.db.Exec(`UPDATE agent_proposal SET status=? WHERE id=?`, status, id)
	return err
}
