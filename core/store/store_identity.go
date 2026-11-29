package store

import (
	"database/sql"
	"time"
)

// PrincipalActive reports whether a verified identity still names an enabled principal.
func (s *Store) PrincipalActive(principalID string) (bool, error) {
	kind, err := s.PrincipalKind(principalID)
	return kind != "", err
}

// PrincipalKind returns the kind of an enabled principal or an empty string.
func (s *Store) PrincipalKind(principalID string) (string, error) {
	if principalID == "" || !s.validID(principalID) {
		return "", nil
	}
	var kind string
	err := s.db.QueryRow("SELECT kind FROM principal WHERE id=? AND disabled_at IS NULL", principalID).Scan(&kind)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return kind, err
}

// MapExternalIdentity links a host IdP issuer/subject pair to a Grove principal.
func (s *Store) MapExternalIdentity(issuer, subject, principalID string) error {
	_, err := s.db.Exec(`INSERT INTO external_identity (id,principal_id,issuer,subject,created_at) VALUES (?,?,?,?,?)`,
		s.nextID(), principalID, issuer, subject, time.Now())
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
