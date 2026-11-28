package store

import (
	"database/sql"
	"time"
)

type AgentRun struct {
	ID            string
	DocumentID    string
	PrincipalID   string
	Status        string
	ToolsetVersion string
	BaseRevision  int64
	ResultRevision int64
}

func (s *Store) StartAgentRun(tenantID, docID, principalID, toolset string, baseRev int64) (string, error) {
	id := NewID()
	_, err := s.db.Exec(`INSERT INTO agent_run (id,tenant_id,document_id,principal_id,status,toolset_version,base_revision,started_at) VALUES (?,?,?,?,?,?,?,?)`,
		id, tenantID, docID, principalID, "running", toolset, baseRev, time.Now())
	return id, err
}

func (s *Store) CompleteAgentRun(id, status string, resultRev int64) error {
	_, err := s.db.Exec(`UPDATE agent_run SET status=?, result_revision=?, completed_at=? WHERE id=?`, status, resultRev, time.Now(), id)
	return err
}

func (s *Store) RecordAgentAction(runID, operationID, name, input, result, status string) error {
	_, err := s.db.Exec(`INSERT INTO agent_action (id,agent_run_id,operation_id,action_name,input,result,status,created_at) VALUES (?,?,?,?,?,?,?,?)`,
		NewID(), runID, operationID, name, input, result, status, time.Now())
	return err
}

func (s *Store) GetAgentRun(id string) (*AgentRun, error) {
	r := &AgentRun{}
	err := s.db.QueryRow(`SELECT id,document_id,principal_id,status,toolset_version,base_revision,result_revision FROM agent_run WHERE id=?`, id).
		Scan(&r.ID, &r.DocumentID, &r.PrincipalID, &r.Status, &r.ToolsetVersion, &r.BaseRevision, &r.ResultRevision)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return r, err
}

// ---- proposals (optional human-review workflow) ----

func (s *Store) CreateProposal(docID, principalID string, baseRev int64, commandJSON string) (string, error) {
	id := NewID()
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

func (s *Store) GetProposal(id string) (*Proposal, error) {
	p := &Proposal{}
	err := s.db.QueryRow(`SELECT id,document_id,principal_id,base_revision,command,status FROM agent_proposal WHERE id=?`, id).
		Scan(&p.ID, &p.DocumentID, &p.PrincipalID, &p.BaseRevision, &p.CommandJSON, &p.Status)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *Store) SetProposalStatus(id, status string) error {
	_, err := s.db.Exec(`UPDATE agent_proposal SET status=? WHERE id=?`, status, id)
	return err
}