package store

import (
	"database/sql"
	"errors"
	"time"

	"github.com/bmeddeb/grove/core/document"
)

// ErrReferenced is returned when deleting an asset still pinned by a reference.
var ErrReferenced = errors.New("asset_referenced")

type Asset struct {
	ID          string
	TenantID    string
	StorageKey  string
	MediaType   string
	SizeBytes   int64
	ContentHash string
}

func (s *Store) CreateAsset(tenantID, storageKey, mediaType string, size int64, hash string) (*Asset, error) {
	id := s.nextID()
	_, err := s.db.Exec(`INSERT INTO asset (id,tenant_id,storage_key,media_type,size_bytes,content_hash,created_at) VALUES (?,?,?,?,?,?,?)`,
		id, tenantID, storageKey, mediaType, size, hash, time.Now())
	if err != nil {
		return nil, err
	}
	return &Asset{ID: id, TenantID: tenantID, StorageKey: storageKey, MediaType: mediaType, SizeBytes: size, ContentHash: hash}, nil
}

func (s *Store) GetAsset(id string) (*Asset, error) {
	a := &Asset{}
	err := s.db.QueryRow(`SELECT id,tenant_id,storage_key,media_type,size_bytes,content_hash FROM asset WHERE id=?`, id).
		Scan(&a.ID, &a.TenantID, &a.StorageKey, &a.MediaType, &a.SizeBytes, &a.ContentHash)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	return a, err
}

func (s *Store) AddAssetReference(tenantID, docID, assetID, nodeID, usage string) error {
	_, err := s.db.Exec(`INSERT INTO asset_reference (id,tenant_id,document_id,asset_id,node_id,usage) VALUES (?,?,?,?,?,?)`,
		s.nextID(), tenantID, docID, assetID, nodeID, usage)
	return err
}

func isRasterImage(mediaType string) bool {
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

// pinImageAsset records retention for every revision using this image. The
// document writer holds the transaction until the new revision is durable.
func (s *Store) pinImageAsset(tx *storeTx, tenantID, docID, assetID, nodeID string) error {
	invalid := &document.Error{Code: document.CodeInvalidCommand, Message: "image requires a raster asset from this tenant"}
	if !s.validID(assetID) {
		return invalid
	}
	query := `SELECT media_type FROM asset WHERE id=? AND tenant_id=?`
	if tx.postgres {
		query += " FOR KEY SHARE"
	}
	var mediaType string
	err := tx.QueryRow(query, assetID, tenantID).Scan(&mediaType)
	if errors.Is(err, sql.ErrNoRows) {
		return invalid
	}
	if err != nil {
		return err
	}
	if !isRasterImage(mediaType) {
		return invalid
	}
	_, err = tx.Exec(`INSERT INTO asset_reference (id,tenant_id,document_id,asset_id,node_id,usage) VALUES (?,?,?,?,?,?)
		ON CONFLICT (document_id,asset_id,node_id) WHERE node_id IS NOT NULL DO UPDATE SET usage=excluded.usage`,
		s.nextID(), tenantID, docID, assetID, nodeID, "image")
	return err
}

// DocumentImageAsset returns a raster asset pinned to the requested document,
// including one used by a historical revision.
func (s *Store) DocumentImageAsset(tenantID, docID, assetID string) (*Asset, error) {
	if !s.validID(assetID) {
		return nil, ErrNotFound
	}
	a := &Asset{}
	err := s.db.QueryRow(`SELECT a.id,a.tenant_id,a.storage_key,a.media_type,a.size_bytes,a.content_hash
		FROM asset a WHERE a.id=? AND a.tenant_id=? AND EXISTS (
			SELECT 1 FROM asset_reference r WHERE r.tenant_id=a.tenant_id AND r.asset_id=a.id
			AND r.document_id=? AND r.usage='image'
		)`, assetID, tenantID, docID).Scan(&a.ID, &a.TenantID, &a.StorageKey, &a.MediaType, &a.SizeBytes, &a.ContentHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !isRasterImage(a.MediaType) {
		return nil, ErrNotFound
	}
	return a, nil
}

func (s *Store) AssetReferenced(assetID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM asset_reference WHERE asset_id=?`, assetID).Scan(&n)
	return n > 0, err
}

// DeleteAsset removes an asset only if no reference pins it (retention policy).
func (s *Store) DeleteAsset(assetID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := `SELECT id FROM asset WHERE id=?`
	if tx.postgres {
		query += " FOR UPDATE"
	}
	var id string
	err = tx.QueryRow(query, assetID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var ref bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM asset_reference WHERE asset_id=?)`, id).Scan(&ref); err != nil {
		return err
	}
	if ref {
		return ErrReferenced
	}
	if _, err := tx.Exec(`DELETE FROM asset WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}
