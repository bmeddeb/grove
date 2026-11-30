package service

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

func (s *Service) serveDocumentVersionSummaries(w http.ResponseWriter, r *http.Request) {
	if err := s.authorizeDocumentHistory(r); err != nil {
		writeErr(w, err)
		return
	}
	query := r.URL.Query()
	if query.Has("after") {
		writeErr(w, &Error{Code: document.CodeInvalidCommand, Message: "version summaries use before pagination"})
		return
	}
	var before int64
	if query.Has("before") {
		var err error
		before, err = strconv.ParseInt(query.Get("before"), 10, 64)
		if err != nil || before < 1 {
			writeErr(w, &Error{Code: document.CodeInvalidCommand, Message: "before must be a positive revision"})
			return
		}
	}
	limit := 50
	if query.Has("limit") {
		var err error
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > 200 {
			writeErr(w, &Error{Code: document.CodeInvalidCommand, Message: "limit must be between 1 and 200"})
			return
		}
	}
	versions, err := s.Store.ListVersionSummaries(r.PathValue("id"), before, limit+1)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	page := documentVersionPage{Versions: versions}
	if len(versions) > limit {
		page.Versions = versions[:limit]
		page.NextBefore = versions[limit-1].Revision
	}
	writeJSON(w, page)
}

type documentVersionPage struct {
	Versions   []store.VersionSummary `json:"versions"`
	NextBefore int64                  `json:"nextBefore,omitempty"`
}

func (s *Service) serveDocumentVersion(w http.ResponseWriter, r *http.Request) {
	if err := s.authorizeDocumentHistory(r); err != nil {
		writeErr(w, err)
		return
	}
	revision, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || revision < 1 {
		writeErr(w, &Error{Code: document.CodeInvalidCommand, Message: "revision must be a positive integer"})
		return
	}
	version, err := s.Store.GetVersion(r.PathValue("id"), revision)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	writeJSON(w, documentVersionSnapshot{Revision: version.Revision, ContentHash: version.ContentHash, Snapshot: version.Snapshot})
}

type documentVersionSnapshot struct {
	Revision    int64           `json:"revision"`
	ContentHash string          `json:"contentHash"`
	Snapshot    json.RawMessage `json:"snapshot"`
}

func (s *Service) authorizeDocumentHistory(r *http.Request) error {
	docID := r.PathValue("id")
	identity, err := s.documentIdentity(r, docID)
	if err != nil {
		return err
	}
	kind, err := s.Store.PrincipalKind(identity.Principal)
	if err != nil {
		return wrap(err)
	}
	if kind != "human" || identity.AgentDocument != "" {
		return &Error{Code: "permission_denied", Message: "document revision previews require a human editor"}
	}
	_, err = s.authorize(docID, identity.Principal, true)
	return err
}
