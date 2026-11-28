// Package service is the Grove application logic: authorization over the store,
// document lifecycle, and intent-only command submission. It maps store/core
// errors to stable typed codes for the HTTP layer.
package service

import (
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func wrap(err error) error {
	if err == nil {
		return nil
	}
	switch err {
	case store.ErrNotFound:
		return &Error{Code: "not_found", Message: "document not found"}
	case store.ErrConflict:
		return &Error{Code: "conflict", Message: "base revision does not match head"}
	}
	if de, ok := err.(*document.Error); ok {
		return &Error{Code: de.Code, Message: de.Message}
	}
	return &Error{Code: "internal", Message: err.Error()}
}

type Service struct {
	Store *store.Store
}

func New(s *store.Store) *Service { return &Service{Store: s} }

const (
	roleOwner     = "owner"
	roleEditor    = "editor"
	roleCommenter = "commenter"
	roleViewer    = "viewer"
)

func canRead(role string) bool {
	return role == roleOwner || role == roleEditor || role == roleCommenter || role == roleViewer
}
func canWrite(role string) bool { return role == roleOwner || role == roleEditor }

// authorize resolves the effective role (per-document override, else tenant
// membership) and checks read/write access.
func (s *Service) authorize(docID, principal string, write bool) (*store.Document, error) {
	doc, err := s.Store.GetDocument(docID)
	if err != nil {
		return nil, wrap(err)
	}
	role, err := s.Store.PermissionRole(docID, principal)
	if err != nil {
		return nil, wrap(err)
	}
	if role == "" {
		role, err = s.Store.MembershipRole(doc.TenantID, principal)
		if err != nil {
			return nil, wrap(err)
		}
	}
	ok := canRead(role)
	if write {
		ok = canWrite(role)
	}
	if !ok {
		return nil, &Error{Code: "permission_denied", Message: "principal lacks access"}
	}
	return doc, nil
}

func (s *Service) CreateDocument(tenantID, principal, kind, title string, metadata map[string]any, env *document.Envelope) (*store.Document, error) {
	role, err := s.Store.MembershipRole(tenantID, principal)
	if err != nil {
		return nil, wrap(err)
	}
	if role == "" {
		return nil, &Error{Code: "permission_denied", Message: "not a tenant member"}
	}
	doc, err := s.Store.CreateDocument(tenantID, principal, kind, title, metadata, env)
	if err != nil {
		return nil, wrap(err)
	}
	if err := s.Store.GrantPermission(doc.ID, principal, roleOwner, principal); err != nil {
		return nil, wrap(err)
	}
	return doc, nil
}

func (s *Service) Get(docID, principal string) (*store.Document, *document.Envelope, int64, error) {
	if _, err := s.authorize(docID, principal, false); err != nil {
		return nil, nil, 0, err
	}
	env, rev, err := s.Store.HeadSnapshot(docID)
	if err != nil {
		return nil, nil, 0, wrap(err)
	}
	doc, _ := s.Store.GetDocument(docID)
	return doc, env, rev, nil
}

func (s *Service) Patch(docID, principal, title string, metadata map[string]any, status string) error {
	if _, err := s.authorize(docID, principal, true); err != nil {
		return err
	}
	return wrap(s.Store.PatchDocument(docID, title, metadata, status))
}

func (s *Service) Delete(docID, principal string) error {
	if _, err := s.authorize(docID, principal, true); err != nil {
		return err
	}
	return wrap(s.Store.DeleteDocument(docID))
}

func (s *Service) Submit(docID, principal string, baseRevision int64, idempotencyKey string, cmd document.Command) (*store.SubmitResult, error) {
	if _, err := s.authorize(docID, principal, true); err != nil {
		return nil, err
	}
	res, err := s.Store.SubmitCommand(docID, principal, baseRevision, idempotencyKey, cmd)
	if err != nil {
		return nil, wrap(err)
	}
	return res, nil
}

func (s *Service) Versions(docID, principal string, afterRev int64, limit int) ([]store.Version, error) {
	if _, err := s.authorize(docID, principal, false); err != nil {
		return nil, err
	}
	v, err := s.Store.ListVersions(docID, afterRev, limit)
	return v, wrap(err)
}

func (s *Service) Operations(docID, principal string, afterID string, limit int) ([]store.Operation, error) {
	if _, err := s.authorize(docID, principal, false); err != nil {
		return nil, err
	}
	o, err := s.Store.ListOperations(docID, afterID, limit)
	return o, wrap(err)
}