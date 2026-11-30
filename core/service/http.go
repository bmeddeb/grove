// HTTP surface for the Grove service. Errors are typed JSON with stable codes.
package service

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/bmeddeb/grove/core/document"
)

func statusFor(code string) int {
	switch code {
	case "not_found":
		return http.StatusNotFound
	case "conflict", "idempotency_mismatch", "proposal_not_pending":
		return http.StatusConflict
	case "unauthenticated":
		return http.StatusUnauthorized
	case "permission_denied":
		return http.StatusForbidden
	case "payload_too_large":
		return http.StatusRequestEntityTooLarge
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
	if se.Code == "unauthenticated" {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.WriteHeader(statusFor(se.Code))
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": se.Code, "message": se.Message}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/documents/{id}/sync", s.serveSync)
	mux.HandleFunc("GET /v1/documents/{id}/assets/{assetId}", s.serveDocumentImage)
	s.registerWorkbookRoutes(mux)
	s.registerAnnotationRoutes(mux)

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
		docID := r.PathValue("id")
		identity, err := s.documentIdentity(r, docID)
		if err != nil {
			writeErr(w, err)
			return
		}
		doc, env, rev, err := s.Get(docID, identity.Principal)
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
		docID := r.PathValue("id")
		identity, err := s.documentIdentity(r, docID)
		if err != nil {
			writeErr(w, err)
			return
		}
		kind, err := s.Store.PrincipalKind(identity.Principal)
		if err != nil {
			writeErr(w, wrap(err))
			return
		}
		if isAgent(kind) && identity.AgentDocument == "" {
			writeErr(w, &Error{Code: "permission_denied", Message: "agent writes require a document-scoped credential"})
			return
		}
		if identity.AgentDocument != "" && !isAgent(kind) {
			writeErr(w, &Error{Code: "permission_denied", Message: "an agent credential requires an enabled agent principal"})
			return
		}
		var req struct {
			BaseRevision   int64            `json:"baseRevision"`
			IdempotencyKey string           `json:"idempotencyKey"`
			Command        document.Command `json:"command"`
		}
		if isAgent(kind) {
			err = readJSONBody(w, r, &req, maxAgentRequestBytes)
		} else if json.NewDecoder(r.Body).Decode(&req) != nil {
			err = &Error{Code: "invalid_command", Message: "bad request body"}
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		res, err := s.Submit(docID, identity.Principal, req.BaseRevision, req.IdempotencyKey, req.Command)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"revision": res.Revision, "hash": res.Hash, "snapshot": res.Snapshot, "replayed": res.Replayed})
	})

	mux.HandleFunc("GET /v1/documents/{id}/versions", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("view") == "summary" {
			s.serveDocumentVersionSummaries(w, r)
			return
		}
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		limit := queryLimit(r)
		docID := r.PathValue("id")
		identity, err := s.documentIdentity(r, docID)
		if err != nil {
			writeErr(w, err)
			return
		}
		v, err := s.Versions(docID, identity.Principal, after, limit)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"versions": v})
	})
	mux.HandleFunc("GET /v1/documents/{id}/versions/{revision}", s.serveDocumentVersion)
	mux.HandleFunc("POST /v1/documents/{id}/versions/{revision}/restore", s.serveDocumentRestore)

	mux.HandleFunc("GET /v1/documents/{id}/operations", func(w http.ResponseWriter, r *http.Request) {
		limit := queryLimit(r)
		docID := r.PathValue("id")
		identity, err := s.documentIdentity(r, docID)
		if err != nil {
			writeErr(w, err)
			return
		}
		o, err := s.Operations(docID, identity.Principal, r.URL.Query().Get("after"), limit)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"operations": o})
	})

	mux.HandleFunc("POST /v1/auth/exchange", s.exchangeHostToken)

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

	s.registerAgentRoutes(mux)
	mux.HandleFunc("GET /v1/documents/{id}/export", s.exportDocument)
	mux.HandleFunc("POST /v1/import", s.importDocument)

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
