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
	data, mediaType, err := s.loadDocumentImage(doc.TenantID, docID, r.PathValue("assetId"))
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

func (s *Service) loadDocumentImage(tenantID, docID, assetID string) ([]byte, string, error) {
	asset, err := s.Store.DocumentImageAsset(tenantID, docID, assetID)
	if err != nil {
		return nil, "", wrap(err)
	}
	unavailable := &Error{Code: "not_found", Message: "image asset unavailable"}
	if s.Objects == nil {
		return nil, "", unavailable
	}
	data, err := s.Objects.Get(asset.StorageKey)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", unavailable
	}
	if err != nil {
		return nil, "", &Error{Code: "internal", Message: "image asset could not be read"}
	}
	// The upload metadata alone cannot identify renderable image bytes.
	if http.DetectContentType(data) != asset.MediaType {
		return nil, "", unavailable
	}
	return data, asset.MediaType, nil
}
