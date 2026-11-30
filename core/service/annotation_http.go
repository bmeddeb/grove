package service

import (
	"encoding/json"
	"net/http"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
)

// registerAnnotationRoutes adds the comment and suggestion REST surface
// (GROVE-41 S4). Routes are additive; they reuse the existing error taxonomy and
// the document-scoped identity resolution used by the command endpoint.
func (s *Service) registerAnnotationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/documents/{id}/comments", s.serveCreateComment)
	mux.HandleFunc("GET /v1/documents/{id}/comments", s.serveListComments)
	mux.HandleFunc("POST /v1/documents/{id}/comments/{threadId}/messages", s.serveReplyComment)
	mux.HandleFunc("PATCH /v1/documents/{id}/comments/{threadId}/messages/{msgId}", s.serveEditComment)
	mux.HandleFunc("DELETE /v1/documents/{id}/comments/{threadId}/messages/{msgId}", s.serveDeleteComment)
	mux.HandleFunc("POST /v1/documents/{id}/comments/{threadId}/resolve", s.serveResolveComment)
	mux.HandleFunc("POST /v1/documents/{id}/comments/{threadId}/reopen", s.serveReopenComment)
	mux.HandleFunc("POST /v1/documents/{id}/suggestions", s.serveProposeSuggestion)
	mux.HandleFunc("GET /v1/documents/{id}/suggestions", s.serveListSuggestions)
	mux.HandleFunc("POST /v1/documents/{id}/suggestions/{sid}/accept", s.serveAcceptSuggestion)
	mux.HandleFunc("POST /v1/documents/{id}/suggestions/{sid}/reject", s.serveRejectSuggestion)
	mux.HandleFunc("POST /v1/documents/{id}/suggestions/{sid}/withdraw", s.serveWithdrawSuggestion)
}

// writeAnnotationErr writes a typed error and, on a conflict, attaches the
// current entity so the client can refetch without a second round trip.
func writeAnnotationErr(w http.ResponseWriter, err error, kind string, entity any) {
	se, ok := err.(*Error)
	if !ok {
		se = &Error{Code: "internal", Message: err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	if se.Code == "unauthenticated" {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	w.WriteHeader(statusFor(se.Code))
	payload := map[string]any{"error": map[string]string{"code": se.Code, "message": se.Message}}
	if se.Code == "conflict" && entity != nil {
		payload[kind] = entity
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// annotationBodyLimit caps agent and service annotation payloads at the agent
// submission limit (GROVE-155), matching the command endpoint. A scoped
// credential always belongs to an agent principal after annotationMutationIdentity,
// so the scope field alone identifies the agent path. Human bodies keep the
// legacy uncapped decode.
func annotationBodyLimit(identity auth.Identity) int64 {
	if identity.AgentDocument != "" {
		return maxAgentRequestBytes
	}
	return 0
}

func decodeAnnotationBody(w http.ResponseWriter, r *http.Request, input any, limit int64) bool {
	if limit > 0 {
		if err := readJSONBody(w, r, input, limit); err != nil {
			writeErr(w, err)
			return false
		}
		return true
	}
	if err := json.NewDecoder(r.Body).Decode(input); err != nil {
		writeErr(w, &Error{Code: "invalid_command", Message: "bad request body"})
		return false
	}
	return true
}

// annotationMutationIdentity resolves the caller for annotation mutation routes
// and applies the same document write credential rules as the command endpoint
// (GROVE-189): agent and service principals must present a document-scoped
// credential, and a document-scoped credential requires an enabled agent
// principal. documentIdentity already rejects wrong-document scopes; human
// bearers keep using their document roles.
func (s *Service) annotationMutationIdentity(r *http.Request, docID string) (auth.Identity, error) {
	identity, err := s.documentIdentity(r, docID)
	if err != nil {
		return auth.Identity{}, err
	}
	kind, err := s.Store.PrincipalKind(identity.Principal)
	if err != nil {
		return auth.Identity{}, wrap(err)
	}
	if isAgent(kind) && identity.AgentDocument == "" {
		return auth.Identity{}, &Error{Code: "permission_denied", Message: "agent writes require a document-scoped credential"}
	}
	if identity.AgentDocument != "" && !isAgent(kind) {
		return auth.Identity{}, &Error{Code: "permission_denied", Message: "an agent credential requires an enabled agent principal"}
	}
	return identity, nil
}

func (s *Service) serveCreateComment(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.annotationMutationIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Anchor         *annotation.Anchor `json:"anchor"`
		Body           string             `json:"body"`
		IdempotencyKey string             `json:"idempotencyKey"`
		BaseRevision   int64              `json:"baseRevision"`
	}
	if !decodeAnnotationBody(w, r, &req, annotationBodyLimit(identity)) {
		return
	}
	t, err := s.CreateComment(docID, identity.Principal, req.Anchor, req.Body, req.IdempotencyKey, req.BaseRevision)
	if err != nil {
		writeAnnotationErr(w, err, "thread", t)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, t)
}

func (s *Service) serveListComments(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.documentIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	threads, err := s.ListComments(docID, identity.Principal, r.URL.Query().Get("status"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if threads == nil {
		threads = []annotation.Thread{}
	}
	writeJSON(w, map[string]any{"threads": threads})
}

func (s *Service) serveReplyComment(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.annotationMutationIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Body           string `json:"body"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if !decodeAnnotationBody(w, r, &req, annotationBodyLimit(identity)) {
		return
	}
	t, err := s.ReplyComment(docID, r.PathValue("threadId"), identity.Principal, req.Body, req.IdempotencyKey)
	if err != nil {
		writeAnnotationErr(w, err, "thread", t)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, t)
}

func (s *Service) serveEditComment(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.annotationMutationIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Body        string `json:"body"`
		BaseVersion int64  `json:"baseVersion"`
	}
	if !decodeAnnotationBody(w, r, &req, annotationBodyLimit(identity)) {
		return
	}
	t, err := s.EditComment(docID, r.PathValue("threadId"), r.PathValue("msgId"), identity.Principal, req.Body, req.BaseVersion)
	if err != nil {
		writeAnnotationErr(w, err, "thread", t)
		return
	}
	writeJSON(w, t)
}

func (s *Service) serveDeleteComment(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.annotationMutationIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		BaseVersion int64 `json:"baseVersion"`
	}
	if !decodeAnnotationBody(w, r, &req, annotationBodyLimit(identity)) {
		return
	}
	t, err := s.DeleteComment(docID, r.PathValue("threadId"), r.PathValue("msgId"), identity.Principal, req.BaseVersion)
	if err != nil {
		writeAnnotationErr(w, err, "thread", t)
		return
	}
	writeJSON(w, t)
}

func (s *Service) serveResolveComment(w http.ResponseWriter, r *http.Request) {
	s.serveThreadTransition(w, r, true)
}

func (s *Service) serveReopenComment(w http.ResponseWriter, r *http.Request) {
	s.serveThreadTransition(w, r, false)
}

func (s *Service) serveThreadTransition(w http.ResponseWriter, r *http.Request, resolve bool) {
	docID := r.PathValue("id")
	identity, err := s.annotationMutationIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		BaseVersion int64 `json:"baseVersion"`
	}
	if !decodeAnnotationBody(w, r, &req, annotationBodyLimit(identity)) {
		return
	}
	var t *annotation.Thread
	if resolve {
		t, err = s.ResolveComment(docID, r.PathValue("threadId"), identity.Principal, req.BaseVersion)
	} else {
		t, err = s.ReopenComment(docID, r.PathValue("threadId"), identity.Principal, req.BaseVersion)
	}
	if err != nil {
		writeAnnotationErr(w, err, "thread", t)
		return
	}
	writeJSON(w, t)
}

func (s *Service) serveProposeSuggestion(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.annotationMutationIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Command        document.Command `json:"command"`
		BaseRevision   int64            `json:"baseRevision"`
		IdempotencyKey string           `json:"idempotencyKey"`
	}
	if !decodeAnnotationBody(w, r, &req, annotationBodyLimit(identity)) {
		return
	}
	sg, err := s.ProposeSuggestion(docID, identity.Principal, req.Command, req.BaseRevision, req.IdempotencyKey)
	if err != nil {
		writeAnnotationErr(w, err, "suggestion", sg)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, sg)
}

func (s *Service) serveListSuggestions(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.documentIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	suggestions, err := s.ListSuggestions(docID, identity.Principal, r.URL.Query().Get("status"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if suggestions == nil {
		suggestions = []annotation.Suggestion{}
	}
	writeJSON(w, map[string]any{"suggestions": suggestions})
}

func (s *Service) serveAcceptSuggestion(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.annotationMutationIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		BaseVersion int64 `json:"baseVersion"`
	}
	if !decodeAnnotationBody(w, r, &req, annotationBodyLimit(identity)) {
		return
	}
	sg, res, err := s.AcceptSuggestion(docID, r.PathValue("sid"), identity.Principal, req.BaseVersion)
	if err != nil {
		// On conflict the suggestion stays open; hand back the current entity and
		// the current document head so the reviewer can rebase or reject.
		if se, ok := err.(*Error); ok && se.Code == "conflict" {
			payload := map[string]any{"error": map[string]string{"code": se.Code, "message": se.Message}}
			if sg != nil {
				payload["suggestion"] = sg
			}
			if _, rev, headErr := s.Store.HeadSnapshot(docID); headErr == nil {
				payload["revision"] = rev
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(payload)
			return
		}
		writeAnnotationErr(w, err, "suggestion", sg)
		return
	}
	writeJSON(w, map[string]any{"suggestion": sg, "revision": res.Revision, "hash": res.Hash, "snapshot": res.Snapshot})
}

func (s *Service) serveRejectSuggestion(w http.ResponseWriter, r *http.Request) {
	s.serveSuggestionDecision(w, r, "reject")
}

func (s *Service) serveWithdrawSuggestion(w http.ResponseWriter, r *http.Request) {
	s.serveSuggestionDecision(w, r, "withdraw")
}

func (s *Service) serveSuggestionDecision(w http.ResponseWriter, r *http.Request, decision string) {
	docID := r.PathValue("id")
	identity, err := s.annotationMutationIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		BaseVersion int64 `json:"baseVersion"`
	}
	if !decodeAnnotationBody(w, r, &req, annotationBodyLimit(identity)) {
		return
	}
	var sg *annotation.Suggestion
	if decision == "reject" {
		sg, err = s.RejectSuggestion(docID, r.PathValue("sid"), identity.Principal, req.BaseVersion)
	} else {
		sg, err = s.WithdrawSuggestion(docID, r.PathValue("sid"), identity.Principal, req.BaseVersion)
	}
	if err != nil {
		writeAnnotationErr(w, err, "suggestion", sg)
		return
	}
	writeJSON(w, sg)
}