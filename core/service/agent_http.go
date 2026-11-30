package service

import (
	"net/http"
	"strconv"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
)

const maxAgentRequestBytes = 256 << 10

func (s *Service) agentCredential(r *http.Request) (auth.Identity, error) {
	identity, err := s.verifiedIdentity(r)
	if err != nil {
		return auth.Identity{}, err
	}
	if identity.AgentDocument == "" {
		return auth.Identity{}, &Error{Code: "permission_denied", Message: "agent writes require a document-scoped credential"}
	}
	return identity, nil
}

func (s *Service) registerAgentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/agent/tools", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"tools": AgentTools()})
	})
	mux.HandleFunc("POST /v1/agent/apply", s.applyAgentCommand)
	mux.HandleFunc("GET /v1/agent/runs/{id}", s.getAgentRun)
	mux.HandleFunc("POST /v1/agent/proposals", s.submitAgentProposal)
	mux.HandleFunc("POST /v1/agent/proposals/{id}/review", s.reviewAgentProposal)
	mux.HandleFunc("GET /v1/agent/documents/{id}/inspect", s.inspectAgentContent)
	mux.HandleFunc("GET /v1/agent/documents/{id}/versions/{revision}", s.getAgentVersion)
}

func (s *Service) applyAgentCommand(w http.ResponseWriter, r *http.Request) {
	identity, err := s.agentCredential(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		DocumentID     string           `json:"documentId"`
		BaseRevision   int64            `json:"baseRevision"`
		IdempotencyKey string           `json:"idempotencyKey"`
		Command        document.Command `json:"command"`
		ToolsetVersion string           `json:"toolsetVersion"`
	}
	if err := readJSONBody(w, r, &req, maxAgentRequestBytes); err != nil {
		writeErr(w, err)
		return
	}
	if err := documentScope(identity, req.DocumentID); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.AgentApply(req.DocumentID, identity.Principal, req.BaseRevision, req.IdempotencyKey, req.Command, req.ToolsetVersion)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !res.Replayed {
		s.broadcastAnchored(req.DocumentID)
	}
	writeJSON(w, map[string]any{"revision": res.Revision, "hash": res.Hash, "snapshot": res.Snapshot, "replayed": res.Replayed, "runId": res.RunID})
}

func (s *Service) getAgentRun(w http.ResponseWriter, r *http.Request) {
	identity, err := s.verifiedIdentity(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	run, err := s.AgentRun(r.PathValue("id"), identity)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, run)
}

func (s *Service) submitAgentProposal(w http.ResponseWriter, r *http.Request) {
	identity, err := s.agentCredential(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		DocumentID   string           `json:"documentId"`
		BaseRevision int64            `json:"baseRevision"`
		Command      document.Command `json:"command"`
	}
	if err := readJSONBody(w, r, &req, maxAgentRequestBytes); err != nil {
		writeErr(w, err)
		return
	}
	if err := documentScope(identity, req.DocumentID); err != nil {
		writeErr(w, err)
		return
	}
	id, err := s.CreateProposal(req.DocumentID, identity.Principal, req.BaseRevision, req.Command)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, map[string]string{"proposalId": id})
}

func (s *Service) reviewAgentProposal(w http.ResponseWriter, r *http.Request) {
	identity, err := s.verifiedIdentity(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if identity.AgentDocument != "" {
		writeErr(w, &Error{Code: "permission_denied", Message: "proposal review requires a human credential"})
		return
	}
	var req struct {
		Approve *bool `json:"approve"`
	}
	if err := readJSONBody(w, r, &req, maxAgentRequestBytes); err != nil {
		writeErr(w, err)
		return
	}
	if req.Approve == nil {
		writeErr(w, &Error{Code: "invalid_command", Message: "an explicit boolean approve field is required"})
		return
	}
	res, err := s.ReviewProposal(r.PathValue("id"), identity.Principal, *req.Approve)
	if err != nil {
		writeErr(w, err)
		return
	}
	if res == nil {
		writeJSON(w, map[string]string{"status": "rejected"})
		return
	}
	writeJSON(w, map[string]any{"status": "applied", "revision": res.Revision, "hash": res.Hash})
}

func (s *Service) agentReadPrincipal(r *http.Request) (string, error) {
	identity, err := s.verifiedIdentity(r)
	if err != nil {
		return "", err
	}
	if err := documentScope(identity, r.PathValue("id")); err != nil {
		return "", err
	}
	return identity.Principal, nil
}

func (s *Service) getAgentVersion(w http.ResponseWriter, r *http.Request) {
	principal, err := s.agentReadPrincipal(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	revision, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || revision < 1 {
		writeErr(w, &Error{Code: "invalid_command", Message: "revision must be a positive integer"})
		return
	}
	version, err := s.agentVersion(r.PathValue("id"), principal, revision)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"revision": version.Revision, "hash": version.ContentHash, "snapshot": version.Snapshot, "source": version.Source})
}
