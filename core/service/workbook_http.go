package service

import (
	"net/http"
	"strconv"

	"github.com/bmeddeb/grove/core/workbook"
)

const workbookCreateLimit = 32 << 20

func (s *Service) registerWorkbookRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/workbooks", s.createWorkbook)
	mux.HandleFunc("POST /v1/workbooks/import", s.importWorkbook)
	mux.HandleFunc("GET /v1/workbooks/{id}", s.getWorkbook)
	mux.HandleFunc("GET /v1/workbooks/{id}/export", s.exportWorkbook)
	mux.HandleFunc("GET /v1/workbooks/{id}/versions", s.workbookVersions)
	mux.HandleFunc("POST /v1/workbooks/{id}/commands", s.submitWorkbook)
	mux.HandleFunc("GET /v1/workbooks/{id}/sync", s.serveWorkbookSync)
}

func (s *Service) workbookPrincipal(r *http.Request, write bool) (string, error) {
	identity, err := s.verifiedIdentity(r)
	if err != nil {
		return "", err
	}
	if identity.AgentDocument != "" {
		return "", &Error{Code: "permission_denied", Message: "workbook access requires an unscoped credential"}
	}
	if write {
		kind, err := s.Store.PrincipalKind(identity.Principal)
		if err != nil {
			return "", wrap(err)
		}
		if kind != "human" {
			return "", &Error{Code: "permission_denied", Message: "workbook writes require a human principal"}
		}
	}
	return identity.Principal, nil
}

func (s *Service) workbookTenantWriter(r *http.Request, tenantID string) (string, error) {
	if tenantID == "" {
		return "", &Error{Code: "invalid_command", Message: "tenantId is required"}
	}
	principal, err := s.workbookPrincipal(r, true)
	if err != nil {
		return "", err
	}
	role, err := s.Store.MembershipRole(tenantID, principal)
	if err != nil {
		return "", wrap(err)
	}
	if !canWrite(role) {
		return "", &Error{Code: "permission_denied", Message: "tenant write permission is required"}
	}
	return principal, nil
}

func (s *Service) createWorkbook(w http.ResponseWriter, r *http.Request) {
	if _, err := s.workbookPrincipal(r, true); err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		TenantID string             `json:"tenantId"`
		Title    string             `json:"title"`
		Metadata map[string]any     `json:"metadata"`
		Envelope *workbook.Envelope `json:"envelope"`
	}
	if err := readJSONBody(w, r, &body, workbookCreateLimit); err != nil {
		writeErr(w, err)
		return
	}
	principal, err := s.workbookTenantWriter(r, body.TenantID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if body.Envelope == nil {
		body.Envelope = workbook.NewEnvelope()
	}
	record, err := s.Store.CreateWorkbook(body.TenantID, principal, body.Title, body.Metadata, body.Envelope)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	w.Header().Set("Location", "/v1/workbooks/"+record.ID)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, record)
}

func (s *Service) getWorkbook(w http.ResponseWriter, r *http.Request) {
	principal, err := s.workbookPrincipal(r, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	record, err := s.authorizeWorkbook(id, principal, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	snapshot, revision, err := s.Store.WorkbookHead(id, 0)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	record.HeadRevision = revision
	writeJSON(w, map[string]any{"workbook": record, "envelope": snapshot, "revision": revision})
}

func (s *Service) workbookVersions(w http.ResponseWriter, r *http.Request) {
	principal, err := s.workbookPrincipal(r, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	if _, err := s.authorizeWorkbook(id, principal, false); err != nil {
		writeErr(w, err)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	versions, err := s.Store.ListVersions(id, after, queryLimit(r))
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	writeJSON(w, map[string]any{"versions": versions})
}

func (s *Service) workbookWriter(r *http.Request) (string, error) {
	principal, err := s.workbookPrincipal(r, true)
	if err != nil {
		return "", err
	}
	if _, err := s.authorizeWorkbook(r.PathValue("id"), principal, true); err != nil {
		return "", err
	}
	return principal, nil
}

func (s *Service) submitWorkbook(w http.ResponseWriter, r *http.Request) {
	if _, err := s.workbookWriter(r); err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		BaseRevision   int64             `json:"baseRevision"`
		IdempotencyKey string            `json:"idempotencyKey"`
		Command        *workbook.Command `json:"command"`
	}
	if err := readJSONBody(w, r, &body, syncReadLimit); err != nil {
		writeErr(w, err)
		return
	}
	if body.Command == nil {
		writeErr(w, &Error{Code: "invalid_command", Message: "a workbook command is required"})
		return
	}
	// Recheck after decoding because an upload can span a permission change.
	principal, err := s.workbookWriter(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	result, err := s.Store.SubmitWorkbookCommand(r.PathValue("id"), principal, body.BaseRevision, body.IdempotencyKey, *body.Command)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	writeJSON(w, map[string]any{"revision": result.Revision, "hash": result.Hash, "snapshot": result.Snapshot, "replayed": result.Replayed})
}
