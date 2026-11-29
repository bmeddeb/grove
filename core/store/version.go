package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// GetVersion reads exactly one immutable revision without relying on history pagination.
func (s *Store) GetVersion(docID string, revision int64) (*Version, error) {
	var v Version
	var snapshot string
	err := s.db.QueryRow(`SELECT id,document_id,revision,content_hash,content_snapshot,source,author_id
		FROM document_version WHERE document_id=? AND revision=?`, docID, revision).
		Scan(&v.ID, &v.DocumentID, &v.Revision, &v.ContentHash, &snapshot, &v.Source, &v.AuthorID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v.Snapshot = json.RawMessage(snapshot)
	return &v, nil
}
