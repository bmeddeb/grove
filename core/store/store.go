// Package store is the durable Grove persistence layer. It implements the ERD
// (tenant/principal/unit/version/operation/permission) over database/sql. The
// default driver is pure-Go SQLite for local use. Replicated services open a
// shared PostgreSQL database using the production SQL migrations.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/workbook"
)

var (
	ErrNotFound            = errors.New("not_found")
	ErrConflict            = errors.New("stale_revision")
	ErrIdempotencyMismatch = errors.New("idempotency_mismatch")
)

func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Unit is the shared editable record for a document or a workbook.
type Unit struct {
	ID           string
	TenantID     string
	CreatedBy    string
	Kind         string
	SchemaID     string `json:"-"`
	Title        string
	HeadRevision int64
	Status       string
	Metadata     map[string]any
	DeletedAt    *time.Time
}

// Document is the earlier name for Unit.
type Document = Unit

type Version struct {
	ID          string
	DocumentID  string
	Revision    int64
	ContentHash string
	Snapshot    json.RawMessage
	Source      string
	AuthorID    string
}

type Operation struct {
	ID                   string
	DocumentID           string
	ActorID              string
	OperationType        string
	Outcome              string
	ResultingVersionID   string
	IdempotencyKey       string
	RestoredFromRevision int64 `json:"restoredFromRevision,omitempty"`
}

type SubmitResult struct {
	Revision int64
	Hash     string
	Snapshot *document.Envelope
	Replayed bool
	TextEdit *AcceptedTextEdit `json:"-"`
}

type Store struct {
	db                  *storeDB
	nextAnnotationPrune atomic.Int64
}

func Open(path string) (*Store, error) {
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	// Acquire the SQLite writer lock at begin, before reading a head revision.
	// The busy timeout lets an independent local connection wait for that writer.
	db, err := sql.Open("sqlite", path+separator+"_txlock=immediate&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: &storeDB{DB: db}}
	if err := s.migrateSQLite(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) nextID() string {
	if s.db.postgres {
		return uuid.NewString()
	}
	return NewID()
}

func (s *Store) validID(id string) bool {
	if !s.db.postgres {
		return true
	}
	_, err := uuid.Parse(id)
	return err == nil
}

// ---- setup helpers ----

func (s *Store) CreateTenant(name string) (string, error) {
	id := s.nextID()
	_, err := s.db.Exec(`INSERT INTO tenant (id,name,created_at) VALUES (?,?,?)`, id, name, time.Now())
	return id, err
}

func (s *Store) CreatePrincipal(kind, name string) (string, error) {
	id := s.nextID()
	_, err := s.db.Exec(`INSERT INTO principal (id,kind,display_name,created_at) VALUES (?,?,?,?)`, id, kind, name, time.Now())
	return id, err
}

func (s *Store) AddMembership(tenantID, principalID, role string) error {
	_, err := s.db.Exec(`INSERT INTO tenant_membership (tenant_id,principal_id,role) VALUES (?,?,?)`, tenantID, principalID, role)
	return err
}

func (s *Store) GrantPermission(docID, principalID, role, grantedBy string) error {
	_, err := s.db.Exec(`INSERT INTO document_permission (document_id,principal_id,role,granted_by) VALUES (?,?,?,?)
		ON CONFLICT (document_id, principal_id) DO UPDATE SET role=excluded.role, granted_by=excluded.granted_by`, docID, principalID, role, grantedBy)
	return err
}

func (s *Store) PermissionRole(docID, principalID string) (string, error) {
	if !s.validID(docID) || !s.validID(principalID) {
		return "", nil
	}
	var role string
	err := s.db.QueryRow(`SELECT role FROM document_permission WHERE document_id=? AND principal_id=?`, docID, principalID).Scan(&role)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return role, err
}

func (s *Store) MembershipRole(tenantID, principalID string) (string, error) {
	if !s.validID(tenantID) || !s.validID(principalID) {
		return "", nil
	}
	var role string
	err := s.db.QueryRow(`SELECT role FROM tenant_membership WHERE tenant_id=? AND principal_id=?`, tenantID, principalID).Scan(&role)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return role, err
}

// ---- editable units ----

// CreateUnit persists a document or workbook envelope with its first revision.
// The document path accepts existing product kind labels. Workbooks always use
// workbook.Kind. Each content type retains its own validation and encoding.
func (s *Store) CreateUnit(tenantID, creator, kind, title string, metadata map[string]any, envelope any) (*Unit, error) {
	switch env := envelope.(type) {
	case *document.Envelope:
		return s.createDocumentUnit(tenantID, creator, kind, title, metadata, env, "system")
	case *workbook.Envelope:
		return s.createWorkbookUnit(tenantID, creator, title, metadata, env, "system")
	default:
		return nil, &document.Error{Code: document.CodeInvalidSchema, Message: "a document or workbook envelope is required"}
	}
}

// CreateDocument creates a document unit using the typed document API.
func (s *Store) CreateDocument(tenantID, creator, kind, title string, metadata map[string]any, env *document.Envelope) (*Unit, error) {
	return s.CreateUnit(tenantID, creator, kind, title, metadata, env)
}

// ImportDocument saves the imported snapshot and its owner's grant together.
func (s *Store) ImportDocument(tenantID, creator, title string, env *document.Envelope) (*Unit, error) {
	return s.createDocumentUnit(tenantID, creator, "document", title, nil, env, "import")
}

func (s *Store) createDocumentUnit(tenantID, creator, kind, title string, metadata map[string]any, env *document.Envelope, source string) (*Unit, error) {
	snap, hash, err := document.EncodeNewSnapshot(env)
	if err != nil {
		return nil, err
	}
	return s.createUnitRecord(tenantID, creator, kind, title, metadata, initialSnapshot{
		schema: document.SchemaName, version: env.SchemaVersion, data: snap, hash: hash,
		source: source, grantOwner: source == "import", blocks: env.Content.Content,
	})
}

type initialSnapshot struct {
	schema     string
	version    int
	data       []byte
	hash       string
	source     string
	grantOwner bool
	blocks     []*document.Node
}

// createUnitRecord writes the shared product and revision records together.
// The content-specific caller validates and encodes the snapshot first.
func (s *Store) createUnitRecord(tenantID, creator, kind, title string, metadata map[string]any, initial initialSnapshot) (*Unit, error) {
	meta, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	unitID, verID := s.nextID(), s.nextID()
	now := time.Now()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO unit (id,tenant_id,created_by,kind,title,schema_id,schema_version,head_revision,status,metadata,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		unitID, tenantID, creator, kind, title, initial.schema, initial.version, 1, "active", string(meta), now, now)
	if err != nil {
		return nil, err
	}
	for _, block := range initial.blocks {
		if block.Type == document.TypeImage {
			if err := s.pinImageAsset(tx, tenantID, unitID, block.AssetID(), block.ID()); err != nil {
				return nil, err
			}
		}
	}
	_, err = tx.Exec(`INSERT INTO document_version (id,document_id,tenant_id,revision,parent_version_id,author_id,source,content_snapshot,content_hash,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, verID, unitID, tenantID, 1, nil, creator, initial.source, string(initial.data), initial.hash, now)
	if err != nil {
		return nil, err
	}
	if initial.grantOwner {
		if _, err := tx.Exec("INSERT INTO document_permission (document_id,principal_id,role,granted_by) VALUES (?,?,?,?)",
			unitID, creator, "owner", creator); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Unit{ID: unitID, TenantID: tenantID, CreatedBy: creator, Kind: kind, SchemaID: initial.schema, Title: title, HeadRevision: 1, Status: "active", Metadata: metadata}, nil
}

// GetUnit reads the active product record, regardless of content schema.
func (s *Store) GetUnit(id string) (*Unit, error) {
	if !s.validID(id) {
		return nil, ErrNotFound
	}
	d := &Unit{}
	var meta string
	var deleted sql.NullTime
	err := s.db.QueryRow(`SELECT id,tenant_id,created_by,kind,schema_id,title,head_revision,status,metadata,deleted_at FROM unit WHERE id=?`, id).
		Scan(&d.ID, &d.TenantID, &d.CreatedBy, &d.Kind, &d.SchemaID, &d.Title, &d.HeadRevision, &d.Status, &meta, &deleted)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if deleted.Valid {
		return nil, ErrNotFound
	}
	_ = json.Unmarshal([]byte(meta), &d.Metadata)
	return d, nil
}

// GetDocument is the earlier name for GetUnit.
func (s *Store) GetDocument(id string) (*Unit, error) {
	return s.GetUnit(id)
}

func (s *Store) HeadSnapshot(id string) (*document.Envelope, int64, error) {
	return s.SyncHead(id, 0)
}

// SyncHead returns a snapshot only when the caller has not seen the head.
func (s *Store) SyncHead(id string, after int64) (*document.Envelope, int64, error) {
	data, rev, err := s.snapshotHead(id, after, document.SchemaName)
	if err != nil || data == nil {
		return nil, rev, err
	}
	env, err := document.DecodeSnapshot(data)
	if err != nil {
		return nil, 0, err
	}
	return env, rev, nil
}

func (s *Store) snapshotHead(id string, after int64, schema string) ([]byte, int64, error) {
	if !s.validID(id) {
		return nil, 0, ErrNotFound
	}
	var snap sql.NullString
	var rev int64
	err := s.db.QueryRow(`SELECT CASE WHEN v.revision <> ? THEN v.content_snapshot END, v.revision
		FROM unit u JOIN document_version v ON v.document_id=u.id AND v.revision=u.head_revision
		WHERE u.id=? AND u.schema_id=? AND u.deleted_at IS NULL`, after, id, schema).Scan(&snap, &rev)
	if err == sql.ErrNoRows {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	if !snap.Valid {
		return nil, rev, nil
	}
	return []byte(snap.String), rev, nil
}

func (s *Store) PatchUnit(id, title string, metadata map[string]any, status string) error {
	meta, _ := json.Marshal(metadata)
	_, err := s.db.Exec(`UPDATE unit SET title=?, metadata=?, status=?, updated_at=? WHERE id=?`, title, string(meta), status, time.Now(), id)
	return err
}

func (s *Store) DeleteUnit(id string) error {
	_, err := s.db.Exec(`UPDATE unit SET deleted_at=?, status=? WHERE id=?`, time.Now(), "deleted", id)
	return err
}

func (s *Store) PatchDocument(id, title string, metadata map[string]any, status string) error {
	return s.PatchUnit(id, title, metadata, status)
}

func (s *Store) DeleteDocument(id string) error {
	return s.DeleteUnit(id)
}

// ---- reads ----

func (s *Store) ListVersions(docID string, afterRev int64, limit int) ([]Version, error) {
	rows, err := s.db.Query(`SELECT id,document_id,revision,content_hash,content_snapshot,source,author_id FROM document_version WHERE document_id=? AND revision>? ORDER BY revision ASC LIMIT ?`, docID, afterRev, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		var snap, source, author string
		if err := rows.Scan(&v.ID, &v.DocumentID, &v.Revision, &v.ContentHash, &snap, &source, &author); err != nil {
			return nil, err
		}
		v.Snapshot = json.RawMessage(snap)
		v.Source, v.AuthorID = source, author
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) ListOperations(docID string, afterID string, limit int) ([]Operation, error) {
	query := `SELECT id,document_id,actor_id,operation_type,outcome,resulting_version_id,idempotency_key,
		CASE WHEN operation_type=? THEN payload END FROM document_operation WHERE document_id=?`
	args := []any{restoreVersionOperation, docID}
	if afterID != "" {
		if !s.validID(afterID) {
			return nil, &document.Error{Code: document.CodeInvalidCommand, Message: "invalid operations cursor"}
		}
		query += " AND id>?"
		args = append(args, afterID)
	}
	rows, err := s.db.Query(query+" ORDER BY id ASC LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Operation
	for rows.Next() {
		var o Operation
		var resultID, key, restorePayload sql.NullString
		if err := rows.Scan(&o.ID, &o.DocumentID, &o.ActorID, &o.OperationType, &o.Outcome, &resultID, &key, &restorePayload); err != nil {
			return nil, err
		}
		if restorePayload.Valid {
			var payload restoreVersionPayload
			if err := json.Unmarshal([]byte(restorePayload.String), &payload); err != nil {
				return nil, err
			}
			o.RestoredFromRevision = payload.RestoredFromRevision
		}
		o.ResultingVersionID = resultID.String
		o.IdempotencyKey = key.String
		out = append(out, o)
	}
	return out, rows.Err()
}
