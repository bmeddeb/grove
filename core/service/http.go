// HTTP surface for the Grove service (net/http). Principal identity is supplied by
// the host identity adapter via X-Grove-Principal for this slice; token exchange
// (GROVE-28) plugs in here next. Errors are typed JSON with stable codes.
package service

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/importexport"
)

func statusFor(code string) int {
	switch code {
	case "not_found":
		return http.StatusNotFound
	case "conflict":
		return http.StatusConflict
	case "unauthenticated":
		return http.StatusUnauthorized
	case "permission_denied":
		return http.StatusForbidden
	case "rate_limited":
		return http.StatusTooManyRequests
	case "internal":
		return http.StatusInternalServerError
	default:
		return http.StatusBadRequest
	}
}

func writeErr(w http.ResponseWriter, err error) {
	se, ok := err.(*Error)
	if !ok {
		se = &Error{Code: "internal", Message: err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusFor(se.Code))
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": se.Code, "message": se.Message}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) principal(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") && s.Tokens != nil {
		if pid, err := s.Tokens.Verify(strings.TrimPrefix(h, "Bearer ")); err == nil {
			return pid
		}
		return ""
	}
	return r.Header.Get("X-Grove-Principal")
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/documents/{id}/sync", s.serveSync)

	mux.HandleFunc("POST /v1/documents", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID string             `json:"tenantId"`
			Kind     string             `json:"kind"`
			Title    string             `json:"title"`
			Metadata map[string]any     `json:"metadata"`
			Envelope *document.Envelope `json:"envelope"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
			return
		}
		if req.Envelope == nil {
			req.Envelope = document.NewEnvelope()
		}
		doc, err := s.CreateDocument(req.TenantID, s.principal(r), req.Kind, req.Title, req.Metadata, req.Envelope)
		if err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, doc)
	})

	mux.HandleFunc("GET /v1/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
		doc, env, rev, err := s.Get(r.PathValue("id"), s.principal(r))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"document": doc, "envelope": env, "revision": rev})
	})

	mux.HandleFunc("PATCH /v1/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Title    string         `json:"title"`
			Metadata map[string]any `json:"metadata"`
			Status   string         `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
			return
		}
		if err := s.Patch(r.PathValue("id"), s.principal(r), req.Title, req.Metadata, req.Status); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("DELETE /v1/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Delete(r.PathValue("id"), s.principal(r)); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /v1/documents/{id}/commands", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			BaseRevision   int64            `json:"baseRevision"`
			IdempotencyKey string           `json:"idempotencyKey"`
			Command        document.Command `json:"command"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
			return
		}
		res, err := s.Submit(r.PathValue("id"), s.principal(r), req.BaseRevision, req.IdempotencyKey, req.Command)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"revision": res.Revision, "hash": res.Hash, "snapshot": res.Snapshot, "replayed": res.Replayed})
	})

	mux.HandleFunc("GET /v1/documents/{id}/versions", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		limit := queryLimit(r)
		v, err := s.Versions(r.PathValue("id"), s.principal(r), after, limit)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"versions": v})
	})

	mux.HandleFunc("GET /v1/documents/{id}/operations", func(w http.ResponseWriter, r *http.Request) {
		limit := queryLimit(r)
		o, err := s.Operations(r.PathValue("id"), s.principal(r), r.URL.Query().Get("after"), limit)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"operations": o})
	})

	mux.HandleFunc("POST /v1/auth/exchange", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Issuer, Subject string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
			return
		}
		if s.Tokens == nil {
			writeErr(w, &Error{Code: "internal", Message: "token service not configured"})
			return
		}
		adapter := &auth.Adapter{Store: s.Store, Tokens: s.Tokens}
		token, err := adapter.Exchange(req.Issuer, req.Subject)
		if err != nil {
			writeErr(w, &Error{Code: "unknown_identity", Message: "no principal for issuer/subject"})
			return
		}
		writeJSON(w, map[string]string{"token": token})
	})

	mux.HandleFunc("POST /v1/assets", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID   string `json:"tenantId"`
			MediaType  string `json:"mediaType"`
			DataBase64 string `json:"dataBase64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
			return
		}
		data, err := base64.StdEncoding.DecodeString(req.DataBase64)
		if err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad base64 data"})
			return
		}
		a, err := s.UploadAsset(req.TenantID, s.principal(r), req.MediaType, data)
		if err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, a)
	})

	mux.HandleFunc("POST /v1/documents/{id}/assets/{assetId}/reference", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ NodeID, Usage string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if err := s.ReferenceAsset(r.PathValue("id"), s.principal(r), r.PathValue("assetId"), req.NodeID, req.Usage); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("DELETE /v1/assets/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.DeleteAsset(r.PathValue("id"), s.principal(r)); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /v1/agent/tools", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"tools": AgentTools()})
	})

	mux.HandleFunc("POST /v1/agent/apply", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DocumentID     string           `json:"documentId"`
			BaseRevision   int64            `json:"baseRevision"`
			IdempotencyKey string           `json:"idempotencyKey"`
			Command        document.Command `json:"command"`
			ToolsetVersion string           `json:"toolsetVersion"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
			return
		}
		res, err := s.AgentApply(req.DocumentID, s.principal(r), req.BaseRevision, req.IdempotencyKey, req.Command, req.ToolsetVersion)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"revision": res.Revision, "hash": res.Hash, "snapshot": res.Snapshot, "replayed": res.Replayed, "runId": res.RunID})
	})

	mux.HandleFunc("GET /v1/agent/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		run, err := s.Store.GetAgentRun(r.PathValue("id"))
		if err != nil {
			writeErr(w, wrap(err))
			return
		}
		writeJSON(w, run)
	})

	mux.HandleFunc("POST /v1/agent/proposals", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DocumentID   string           `json:"documentId"`
			BaseRevision int64            `json:"baseRevision"`
			Command      document.Command `json:"command"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
			return
		}
		id, err := s.CreateProposal(req.DocumentID, s.principal(r), req.BaseRevision, req.Command)
		if err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]string{"proposalId": id})
	})

	mux.HandleFunc("POST /v1/agent/proposals/{id}/review", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Approve bool }
		_ = json.NewDecoder(r.Body).Decode(&req)
		res, err := s.ReviewProposal(r.PathValue("id"), s.principal(r), req.Approve)
		if err != nil {
			writeErr(w, err)
			return
		}
		if res == nil {
			writeJSON(w, map[string]string{"status": "rejected"})
			return
		}
		writeJSON(w, map[string]any{"status": "applied", "revision": res.Revision, "hash": res.Hash})
	})

	mux.HandleFunc("GET /v1/documents/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		_, env, _, err := s.Get(r.PathValue("id"), s.principal(r))
		if err != nil {
			writeErr(w, err)
			return
		}
		switch r.URL.Query().Get("format") {
		case "text":
			writeJSON(w, map[string]string{"format": "text", "content": importexport.ExportText(env)})
		case "docx":
			data, err := importexport.ExportDOCX(env)
			if err != nil {
				writeErr(w, wrap(err))
				return
			}
			writeJSON(w, map[string]string{"format": "docx", "dataBase64": base64.StdEncoding.EncodeToString(data)})
		default:
			writeJSON(w, map[string]string{"format": "html", "content": importexport.ExportHTML(env)})
		}
	})

	mux.HandleFunc("POST /v1/import", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TenantID   string `json:"tenantId"`
			Title      string `json:"title"`
			Format     string `json:"format"`
			Data       string `json:"data"`
			DataBase64 string `json:"dataBase64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
			return
		}
		var env *document.Envelope
		var err error
		if req.Format == "docx" {
			raw, decErr := base64.StdEncoding.DecodeString(req.DataBase64)
			if decErr != nil {
				writeErr(w, &Error{Code: "invalid_command", Message: "bad base64"})
				return
			}
			env, err = importexport.ImportDOCX(raw)
		} else {
			env, err = importexport.ImportHTML(req.Data)
		}
		if err != nil {
			writeErr(w, &Error{Code: "invalid_schema", Message: err.Error()})
			return
		}
		doc, err := s.CreateDocument(req.TenantID, s.principal(r), "document", req.Title, nil, env)
		if err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, doc)
	})

	mux.HandleFunc("GET /v1/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(openapiSpec))
	})

	return mux
}

func queryLimit(r *http.Request) int {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit <= 0 || limit > 200 {
		return 50
	}
	return limit
}
