package store

import (
	"database/sql"
	"time"
)

// MapExternalIdentity links a host IdP issuer/subject pair to a Grove principal.
func (s *Store) MapExternalIdentity(issuer, subject, principalID string) error {
	_, err := s.db.Exec(`INSERT INTO external_identity (id,principal_id,issuer,subject,created_at) VALUES (?,?,?,?,?)`,
		NewID(), principalID, issuer, subject, time.Now())
	return err
}

// ResolvePrincipal returns the Grove principal for an issuer/subject, or "" if none.
func (s *Store) ResolvePrincipal(issuer, subject string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT principal_id FROM external_identity WHERE issuer=? AND subject=?`, issuer, subject).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}