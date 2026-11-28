// HTTP surface for the Grove service (net/http). Principal identity is supplied by
// the host identity adapter via X-Grove-Principal for this slice; token exchange
// (GROVE-28) plugs in here next. Errors are typed JSON with stable codes.
package service

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/bmeddeb/grove/core/document"
)

func statusFor(code string) int {
	switch code {
	case "not_found":
		return http.StatusNotFound
	case "conflict":
		return http.StatusConflict
	case "permission_denied":
		return http.StatusForbidden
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

func principal(r *http.Request) string { return r.Header.Get("X-Grove-Principal") }

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()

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
		doc, err := s.CreateDocument(req.TenantID, principal(r), req.Kind, req.Title, req.Metadata, req.Envelope)
		if err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, doc)
	})

	mux.HandleFunc("GET /v1/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
		doc, env, rev, err := s.Get(r.PathValue("id"), principal(r))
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
		if err := s.Patch(r.PathValue("id"), principal(r), req.Title, req.Metadata, req.Status); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("DELETE /v1/documents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Delete(r.PathValue("id"), principal(r)); err != nil {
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
		res, err := s.Submit(r.PathValue("id"), principal(r), req.BaseRevision, req.IdempotencyKey, req.Command)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"revision": res.Revision, "hash": res.Hash, "snapshot": res.Snapshot, "replayed": res.Replayed})
	})

	mux.HandleFunc("GET /v1/documents/{id}/versions", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		limit := queryLimit(r)
		v, err := s.Versions(r.PathValue("id"), principal(r), after, limit)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"versions": v})
	})

	mux.HandleFunc("GET /v1/documents/{id}/operations", func(w http.ResponseWriter, r *http.Request) {
		limit := queryLimit(r)
		o, err := s.Operations(r.PathValue("id"), principal(r), r.URL.Query().Get("after"), limit)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, map[string]any{"operations": o})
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