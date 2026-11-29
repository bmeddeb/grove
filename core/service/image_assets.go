package service

import (
	"errors"
	"net/http"
	"os"
)

func (s *Service) serveDocumentImage(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.documentIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	doc, err := s.authorize(docID, identity.Principal, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	asset, err := s.Store.DocumentImageAsset(doc.TenantID, docID, r.PathValue("assetId"))
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	unavailable := &Error{Code: "not_found", Message: "image asset unavailable"}
	if s.Objects == nil {
		writeErr(w, unavailable)
		return
	}
	data, err := s.Objects.Get(asset.StorageKey)
	if errors.Is(err, os.ErrNotExist) {
		writeErr(w, unavailable)
		return
	}
	if err != nil {
		writeErr(w, &Error{Code: "internal", Message: "image asset could not be read"})
		return
	}
	// The upload metadata alone cannot identify renderable image bytes.
	if http.DetectContentType(data) != asset.MediaType {
		writeErr(w, unavailable)
		return
	}
	w.Header().Set("Content-Type", asset.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}
