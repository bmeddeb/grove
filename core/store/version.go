package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type VersionSummary struct {
	Revision   int64      `json:"revision"`
	AuthorID   string     `json:"authorId,omitempty"`
	AuthorName string     `json:"authorName,omitempty"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
	Source     string     `json:"source,omitempty"`
}

// ListVersionSummaries reads lightweight revision metadata newest first.
// A zero before starts at the newest revision. A positive before is exclusive.
func (s *Store) ListVersionSummaries(docID string, before int64, limit int) ([]VersionSummary, error) {
	query := `SELECT v.revision,v.author_id,p.display_name,v.created_at,v.source
		FROM document_version v LEFT JOIN principal p ON p.id=v.author_id
		WHERE v.document_id=?`
	args := []any{docID}
	if before > 0 {
		query += " AND v.revision<?"
		args = append(args, before)
	}
	rows, err := s.db.Query(query+" ORDER BY v.revision DESC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make([]VersionSummary, 0, limit)
	for rows.Next() {
		var version VersionSummary
		var authorID, authorName, source sql.NullString
		var createdAt sql.NullTime
		if err := rows.Scan(&version.Revision, &authorID, &authorName, &createdAt, &source); err != nil {
			return nil, err
		}
		version.AuthorID, version.AuthorName, version.Source = authorID.String, authorName.String, source.String
		if createdAt.Valid {
			createdUTC := createdAt.Time.UTC()
			version.CreatedAt = &createdUTC
		}
		versions = append(versions, version)
	}
	return versions, rows.Err()
}

// GetVersion reads exactly one immutable revision without relying on history pagination.
func (s *Store) GetVersion(docID string, revision int64) (*Version, error) {
	var v Version
	var snapshot string
	var source, authorID sql.NullString
	err := s.db.QueryRow(`SELECT id,document_id,revision,content_hash,content_snapshot,source,author_id
		FROM document_version WHERE document_id=? AND revision=?`, docID, revision).
		Scan(&v.ID, &v.DocumentID, &v.Revision, &v.ContentHash, &snapshot, &source, &authorID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v.Snapshot = json.RawMessage(snapshot)
	v.Source, v.AuthorID = source.String, authorID.String
	return &v, nil
}
