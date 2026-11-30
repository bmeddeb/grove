// Package service is the Grove application logic: authorization over the store,
// document lifecycle, and intent-only command submission. It maps store/core
// errors to stable typed codes for the HTTP layer.
package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
	"github.com/bmeddeb/grove/core/workbook"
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
	if typed, ok := err.(*Error); ok {
		return typed
	}
	switch err {
	case store.ErrNotFound:
		return &Error{Code: "not_found", Message: "document not found"}
	case store.ErrConflict:
		return &Error{Code: "conflict", Message: "base revision does not match head"}
	case store.ErrIdempotencyMismatch:
		return &Error{Code: "idempotency_mismatch", Message: "the key already identifies a different submission"}
	case store.ErrProposalNotPending:
		return &Error{Code: "proposal_not_pending", Message: "proposal has already been reviewed"}
	case store.ErrReferenced:
		return &Error{Code: "asset_referenced", Message: "asset is pinned by a reference"}
	}
	if de, ok := err.(*document.Error); ok {
		return &Error{Code: de.Code, Message: de.Message}
	}
	if we, ok := err.(*workbook.Error); ok {
		return &Error{Code: we.Code, Message: we.Message}
	}
	return &Error{Code: "internal", Message: err.Error()}
}

type Service struct {
	Store   *store.Store
	Tokens  *auth.TokenService
	Objects ObjectStore
	Limiter *RateLimiter
	// VerifyHostIdentity verifies an opaque host assertion before token exchange.
	VerifyHostIdentity func(context.Context, string) (issuer, subject string, err error)
	// SyncOrigins permits explicitly configured cross-origin WebSocket requests.
	// Without patterns, browsers must connect from the same origin.
	SyncOrigins      []string
	SyncPollInterval time.Duration
	// annotations fans comment/suggestion lifecycle events to live document sync
	// sockets. The zero value is ready to use; it is an in-memory live hook.
	annotations annotationBroadcaster
}

func New(s *store.Store) *Service {
	return &Service{Store: s, Limiter: NewRateLimiter(20, 40)}
}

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

func (s *Service) authorize(docID, principal string, write bool) (*store.Unit, error) {
	return s.authorizeSchema(docID, principal, document.SchemaName, write)
}

func (s *Service) authorizeWorkbook(id, principal string, write bool) (*store.Unit, error) {
	return s.authorizeSchema(id, principal, workbook.SchemaName, write)
}

// authorizeSchema resolves the effective role for a unit in the selected
// content schema. Document callers can supply kind labels that overlap with
// the canonical workbook kind.
func (s *Service) authorizeSchema(unitID, principal, schema string, write bool) (*store.Unit, error) {
	active, err := s.Store.PrincipalActive(principal)
	if err != nil {
		return nil, wrap(err)
	}
	if !active {
		return nil, &Error{Code: "permission_denied", Message: "principal lacks access"}
	}
	unit, err := s.Store.GetUnit(unitID)
	if err != nil {
		return nil, wrap(err)
	}
	if unit.SchemaID != schema {
		return nil, wrap(store.ErrNotFound)
	}
	role, err := s.Store.PermissionRole(unitID, principal)
	if err != nil {
		return nil, wrap(err)
	}
	if role == "" {
		role, err = s.Store.MembershipRole(unit.TenantID, principal)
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
	return unit, nil
}

func (s *Service) CreateDocument(tenantID, principal, kind, title string, metadata map[string]any, env *document.Envelope) (*store.Unit, error) {
	role, err := s.Store.MembershipRole(tenantID, principal)
	if err != nil {
		return nil, wrap(err)
	}
	if role == "" {
		return nil, &Error{Code: "permission_denied", Message: "not a tenant member"}
	}
	unit, err := s.Store.CreateUnit(tenantID, principal, kind, title, metadata, env)
	if err != nil {
		return nil, wrap(err)
	}
	if err := s.Store.GrantPermission(unit.ID, principal, roleOwner, principal); err != nil {
		return nil, wrap(err)
	}
	return unit, nil
}

func (s *Service) Get(docID, principal string) (*store.Unit, *document.Envelope, int64, error) {
	if _, err := s.authorize(docID, principal, false); err != nil {
		return nil, nil, 0, err
	}
	env, rev, err := s.Store.HeadSnapshot(docID)
	if err != nil {
		return nil, nil, 0, wrap(err)
	}
	unit, _ := s.Store.GetUnit(docID)
	return unit, env, rev, nil
}

func (s *Service) Patch(docID, principal, title string, metadata map[string]any, status string) error {
	if _, err := s.authorize(docID, principal, true); err != nil {
		return err
	}
	return wrap(s.Store.PatchUnit(docID, title, metadata, status))
}

func (s *Service) Delete(docID, principal string) error {
	if _, err := s.authorize(docID, principal, true); err != nil {
		return err
	}
	return wrap(s.Store.DeleteUnit(docID))
}

func (s *Service) Submit(docID, principal string, baseRevision int64, idempotencyKey string, cmd document.Command) (*store.SubmitResult, error) {
	kind, err := s.Store.PrincipalKind(principal)
	if err != nil {
		return nil, wrap(err)
	}
	if isAgent(kind) {
		res, err := s.AgentApply(docID, principal, baseRevision, idempotencyKey, cmd, "")
		if err != nil {
			return nil, err
		}
		s.broadcastAnchored(docID)
		return res.SubmitResult, nil
	}
	if _, err := s.authorize(docID, principal, true); err != nil {
		return nil, err
	}
	res, err := s.Store.SubmitCommand(docID, principal, baseRevision, idempotencyKey, cmd)
	if err != nil {
		return nil, wrap(err)
	}
	s.broadcastAnchored(docID)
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

// ---- assets ----

func (s *Service) UploadAsset(tenantID, principal, mediaType string, data []byte) (*store.Asset, error) {
	role, err := s.Store.MembershipRole(tenantID, principal)
	if err != nil {
		return nil, wrap(err)
	}
	if role == "" {
		return nil, &Error{Code: "permission_denied", Message: "not a tenant member"}
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	key := store.NewID()
	if s.Objects != nil {
		if err := s.Objects.Put(key, data); err != nil {
			return nil, wrap(err)
		}
	}
	a, err := s.Store.CreateAsset(tenantID, key, mediaType, int64(len(data)), hash)
	return a, wrap(err)
}

func (s *Service) ReferenceAsset(docID, principal, assetID, nodeID, usage string) error {
	doc, err := s.authorize(docID, principal, true)
	if err != nil {
		return err
	}
	asset, err := s.Store.GetAsset(assetID)
	if err != nil {
		return wrap(err)
	}
	if asset.TenantID != doc.TenantID {
		return &Error{Code: "permission_denied", Message: "asset in different tenant"}
	}
	return wrap(s.Store.AddAssetReference(doc.TenantID, docID, assetID, nodeID, usage))
}

func (s *Service) DeleteAsset(assetID, principal string) error {
	asset, err := s.Store.GetAsset(assetID)
	if err != nil {
		return wrap(err)
	}
	role, err := s.Store.MembershipRole(asset.TenantID, principal)
	if err != nil {
		return wrap(err)
	}
	if !canWrite(role) {
		return &Error{Code: "permission_denied", Message: "lacks access"}
	}
	if err := s.Store.DeleteAsset(assetID); err != nil {
		return wrap(err)
	}
	if s.Objects != nil {
		_ = s.Objects.Delete(asset.StorageKey)
	}
	return nil
}
