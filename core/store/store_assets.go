package store

import (
	"database/sql"
	"errors"
	"time"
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

func (s *Store) AssetReferenced(assetID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM asset_reference WHERE asset_id=?`, assetID).Scan(&n)
	return n > 0, err
}

// DeleteAsset removes an asset only if no reference pins it (retention policy).
func (s *Store) DeleteAsset(assetID string) error {
	ref, err := s.AssetReferenced(assetID)
	if err != nil {
		return err
	}
	if ref {
		return ErrReferenced
	}
	_, err = s.db.Exec(`DELETE FROM asset WHERE id=?`, assetID)
	return err
}
