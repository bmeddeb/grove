package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/bmeddeb/grove/core/document"
)

const restoreVersionOperation = "document.restoreVersion"

type RestoreDocumentRequest struct {
	Revision       int64
	BaseRevision   int64
	IdempotencyKey string
}

type restoreVersionPayload struct {
	Type                 string `json:"type"`
	RestoredFromRevision int64  `json:"restoredFromRevision"`
}

// RestoreDocumentVersion appends a validated snapshot from the selected
// revision. Authorization is performed by the service before entering this
// transaction, as with other document writes.
func (s *Store) RestoreDocumentVersion(docID, actor string, req RestoreDocumentRequest) (*SubmitResult, error) {
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	if !s.validID(actor) || actor == "" || req.Revision < 1 || req.BaseRevision < 1 {
		return nil, &document.Error{Code: document.CodeInvalidCommand, Message: "a valid actor and positive revision numbers are required"}
	}
	key := req.IdempotencyKey
	if strings.TrimSpace(key) == "" || len(key) > 128 || strings.ContainsRune(key, 0) {
		return nil, &document.Error{Code: document.CodeInvalidCommand, Message: "an idempotency key of 1 to 128 bytes is required"}
	}
	// Keep restore keys bound to the operation, source revision, and reviewed
	// head in the same namespace as other collaborative document writes.
	payload, err := json.Marshal(restoreVersionPayload{Type: restoreVersionOperation, RestoredFromRevision: req.Revision})
	if err != nil {
		return nil, err
	}
	fingerprint := collaborationFingerprint(req.BaseRevision, payload)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	head, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	if replay, err := replayCollaboration(tx, docID, actor, key, fingerprint); err != nil || replay != nil {
		return replay, err
	}
	if req.BaseRevision != head.revision {
		if err := recordCollaboration(tx, docID, actor, key, fingerprint, "conflict", nil, nil, nil); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, ErrConflict
	}

	_, selected, err := loadRevision(tx, docID, req.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	baseID, current, err := loadRevision(tx, docID, head.revision)
	if err != nil {
		return nil, err
	}
	// A restore can remove newer features from the content. Keep the later
	// schema version so the active document capability never moves backward.
	selected.SchemaVersion = max(selected.SchemaVersion, current.SchemaVersion)
	snapshot, hash, err := document.EncodeNewSnapshot(selected)
	if err != nil {
		return nil, err
	}
	for _, block := range selected.Content.Content {
		if block.Type == document.TypeImage {
			if err := s.validateRestoredImage(tx, head, block); err != nil {
				return nil, err
			}
		}
	}
	revision, _, err := s.appendCommand(tx, acceptedCommand{
		head: head, baseID: baseID, actor: actor, source: "restore", kind: restoreVersionOperation,
		payload: payload, snapshot: snapshot, hash: hash, schemaVersion: selected.SchemaVersion,
	})
	if err != nil {
		return nil, err
	}
	// A restore replaces the head content. Follow live anchors through it in the
	// same transaction: a block or text the restore removes orphans the anchor at
	// its last valid range; unchanged or extended text keeps it (GROVE-173).
	if err := s.transformOpenAnnotations(tx, head, current, selected, document.Command{Type: restoreVersionOperation}); err != nil {
		return nil, err
	}
	if err := recordCollaboration(tx, docID, actor, key, fingerprint, "accepted", revision, nil, nil); err != nil {
		return nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	document.Normalize(selected)
	return &SubmitResult{Revision: revision, Hash: hash, Snapshot: selected}, nil
}

// Images are pinned by document, asset and node across the entire history.
// Restoring a historical reference can only reuse a valid retained pin.
func (s *Store) validateRestoredImage(tx *storeTx, head commandHead, block *document.Node) error {
	invalid := &document.Error{Code: document.CodeInvalidCommand, Message: "restored image requires a retained raster asset from this document"}
	if !s.validID(block.AssetID()) {
		return invalid
	}
	query := `SELECT a.media_type FROM asset a WHERE a.id=? AND a.tenant_id=? AND EXISTS (
		SELECT 1 FROM asset_reference r WHERE r.tenant_id=a.tenant_id AND r.asset_id=a.id
		AND r.document_id=? AND r.node_id=? AND r.usage='image')`
	if tx.postgres {
		query += " FOR KEY SHARE OF a"
	}
	var mediaType string
	err := tx.QueryRow(query, block.AssetID(), head.tenantID, head.documentID, block.ID()).Scan(&mediaType)
	if errors.Is(err, sql.ErrNoRows) {
		return invalid
	}
	if err != nil {
		return err
	}
	if !isRasterImage(mediaType) {
		return invalid
	}
	return nil
}
