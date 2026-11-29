// Package store is the durable Grove persistence layer. It implements the ERD
// (tenant/principal/document/version/operation/permission) over database/sql. The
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
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/bmeddeb/grove/core/document"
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

type Document struct {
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
	ID                 string
	DocumentID         string
	ActorID            string
	OperationType      string
	Outcome            string
	ResultingVersionID string
	IdempotencyKey     string
}

type SubmitResult struct {
	Revision int64
	Hash     string
	Snapshot *document.Envelope
	Replayed bool
}

type Store struct {
	db *storeDB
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
	if err := s.migrate(); err != nil {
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

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS tenant (id TEXT PRIMARY KEY, name TEXT, created_at TIMESTAMP);
CREATE TABLE IF NOT EXISTS principal (id TEXT PRIMARY KEY, kind TEXT, display_name TEXT, created_at TIMESTAMP, disabled_at TIMESTAMP);
CREATE TABLE IF NOT EXISTS tenant_membership (tenant_id TEXT, principal_id TEXT, role TEXT, PRIMARY KEY (tenant_id, principal_id));
CREATE TABLE IF NOT EXISTS document (
  id TEXT PRIMARY KEY, tenant_id TEXT, created_by TEXT, kind TEXT, title TEXT,
  schema_id TEXT, schema_version INT, head_revision INT, status TEXT, metadata TEXT,
  created_at TIMESTAMP, updated_at TIMESTAMP, deleted_at TIMESTAMP,
  UNIQUE (id, tenant_id)
);
CREATE TABLE IF NOT EXISTS document_version (
  id TEXT PRIMARY KEY, document_id TEXT, tenant_id TEXT, revision INT, parent_version_id TEXT,
  author_id TEXT, source TEXT, content_snapshot TEXT, content_hash TEXT, created_at TIMESTAMP,
  UNIQUE (document_id, revision),
  FOREIGN KEY (document_id, tenant_id) REFERENCES document (id, tenant_id)
);
CREATE TABLE IF NOT EXISTS document_operation (
  id TEXT PRIMARY KEY, document_id TEXT, tenant_id TEXT, base_version_id TEXT, resulting_version_id TEXT,
  actor_id TEXT, operation_type TEXT, payload TEXT, idempotency_key TEXT, outcome TEXT, created_at TIMESTAMP,
  FOREIGN KEY (document_id, tenant_id) REFERENCES document (id, tenant_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS op_idempotency ON document_operation (document_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE TABLE IF NOT EXISTS document_permission (document_id TEXT, principal_id TEXT, role TEXT, granted_by TEXT, PRIMARY KEY (document_id, principal_id));
CREATE TABLE IF NOT EXISTS external_identity (id TEXT PRIMARY KEY, principal_id TEXT, issuer TEXT, subject TEXT, created_at TIMESTAMP, UNIQUE (issuer, subject));
CREATE TABLE IF NOT EXISTS asset (id TEXT PRIMARY KEY, tenant_id TEXT, storage_key TEXT, media_type TEXT, size_bytes INT, content_hash TEXT, created_at TIMESTAMP, UNIQUE (id, tenant_id));
CREATE TABLE IF NOT EXISTS asset_reference (id TEXT PRIMARY KEY, tenant_id TEXT, document_id TEXT, asset_id TEXT, node_id TEXT, usage TEXT,
  FOREIGN KEY (document_id, tenant_id) REFERENCES document (id, tenant_id),
  FOREIGN KEY (asset_id, tenant_id) REFERENCES asset (id, tenant_id));
CREATE UNIQUE INDEX IF NOT EXISTS asset_ref_node ON asset_reference (document_id, asset_id, node_id) WHERE node_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS agent_run (id TEXT PRIMARY KEY, tenant_id TEXT, document_id TEXT, principal_id TEXT, status TEXT, toolset_version TEXT, base_revision INT, result_revision INT, started_at TIMESTAMP, completed_at TIMESTAMP);
CREATE TABLE IF NOT EXISTS agent_action (id TEXT PRIMARY KEY, agent_run_id TEXT, operation_id TEXT, action_name TEXT, input TEXT, result TEXT, status TEXT, created_at TIMESTAMP);
CREATE TABLE IF NOT EXISTS agent_proposal (id TEXT PRIMARY KEY, document_id TEXT, principal_id TEXT, base_revision INT, command TEXT, status TEXT, created_at TIMESTAMP);
CREATE TABLE IF NOT EXISTS agent_submission (
  document_id TEXT NOT NULL, actor_id TEXT NOT NULL, idempotency_key TEXT NOT NULL,
  request_hash TEXT NOT NULL, run_id TEXT NOT NULL, result_revision INT, error_code TEXT, error_message TEXT,
  PRIMARY KEY (document_id, actor_id, idempotency_key)
);
CREATE TABLE IF NOT EXISTS collaboration_submission (
  document_id TEXT NOT NULL, actor_id TEXT NOT NULL, idempotency_key TEXT NOT NULL,
  request_hash TEXT NOT NULL, outcome TEXT NOT NULL, result_revision INT,
  error_code TEXT, error_message TEXT,
  PRIMARY KEY (document_id, actor_id, idempotency_key)
);
CREATE INDEX IF NOT EXISTS collaboration_operation_version ON document_operation (resulting_version_id);
CREATE TABLE IF NOT EXISTS collaboration_presence (
  document_id TEXT NOT NULL, id TEXT NOT NULL, principal_id TEXT NOT NULL, selection TEXT NOT NULL,
  expires_at INT NOT NULL, PRIMARY KEY (document_id, id)
);
CREATE INDEX IF NOT EXISTS collaboration_presence_expiry ON collaboration_presence (expires_at);
`)
	return err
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

// ---- documents ----

func (s *Store) CreateDocument(tenantID, creator, kind, title string, metadata map[string]any, env *document.Envelope) (*Document, error) {
	return s.createDocument(tenantID, creator, kind, title, metadata, env, "system")
}

// ImportDocument saves the imported snapshot and its owner's grant together.
func (s *Store) ImportDocument(tenantID, creator, title string, env *document.Envelope) (*Document, error) {
	return s.createDocument(tenantID, creator, "document", title, nil, env, "import")
}

func (s *Store) createDocument(tenantID, creator, kind, title string, metadata map[string]any, env *document.Envelope, source string) (*Document, error) {
	snap, hash, err := document.EncodeNewSnapshot(env)
	if err != nil {
		return nil, err
	}
	return s.createSnapshotRecord(tenantID, creator, kind, title, metadata, initialSnapshot{
		schema: document.SchemaName, version: document.SchemaVersion, data: snap, hash: hash,
		source: source, grantOwner: source == "import",
	})
}

type initialSnapshot struct {
	schema     string
	version    int
	data       []byte
	hash       string
	source     string
	grantOwner bool
}

// createSnapshotRecord writes the shared product and revision records together.
// The content-specific caller validates and encodes the snapshot first.
func (s *Store) createSnapshotRecord(tenantID, creator, kind, title string, metadata map[string]any, initial initialSnapshot) (*Document, error) {
	meta, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	docID, verID := s.nextID(), s.nextID()
	now := time.Now()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO document (id,tenant_id,created_by,kind,title,schema_id,schema_version,head_revision,status,metadata,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		docID, tenantID, creator, kind, title, initial.schema, initial.version, 1, "active", string(meta), now, now)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`INSERT INTO document_version (id,document_id,tenant_id,revision,parent_version_id,author_id,source,content_snapshot,content_hash,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, verID, docID, tenantID, 1, nil, creator, initial.source, string(initial.data), initial.hash, now)
	if err != nil {
		return nil, err
	}
	if initial.grantOwner {
		if _, err := tx.Exec("INSERT INTO document_permission (document_id,principal_id,role,granted_by) VALUES (?,?,?,?)",
			docID, creator, "owner", creator); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Document{ID: docID, TenantID: tenantID, CreatedBy: creator, Kind: kind, SchemaID: initial.schema, Title: title, HeadRevision: 1, Status: "active", Metadata: metadata}, nil
}

func (s *Store) GetDocument(id string) (*Document, error) {
	if !s.validID(id) {
		return nil, ErrNotFound
	}
	d := &Document{}
	var meta string
	var deleted sql.NullTime
	err := s.db.QueryRow(`SELECT id,tenant_id,created_by,kind,schema_id,title,head_revision,status,metadata,deleted_at FROM document WHERE id=?`, id).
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
		FROM document d JOIN document_version v ON v.document_id=d.id AND v.revision=d.head_revision
		WHERE d.id=? AND d.schema_id=? AND d.deleted_at IS NULL`, after, id, schema).Scan(&snap, &rev)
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

func (s *Store) PatchDocument(id, title string, metadata map[string]any, status string) error {
	meta, _ := json.Marshal(metadata)
	_, err := s.db.Exec(`UPDATE document SET title=?, metadata=?, status=?, updated_at=? WHERE id=?`, title, string(meta), status, time.Now(), id)
	return err
}

func (s *Store) DeleteDocument(id string) error {
	_, err := s.db.Exec(`UPDATE document SET deleted_at=?, status=? WHERE id=?`, time.Now(), "deleted", id)
	return err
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
	query := `SELECT id,document_id,actor_id,operation_type,outcome,resulting_version_id,idempotency_key FROM document_operation WHERE document_id=?`
	args := []any{docID}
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
		var resultID, key sql.NullString
		if err := rows.Scan(&o.ID, &o.DocumentID, &o.ActorID, &o.OperationType, &o.Outcome, &resultID, &key); err != nil {
			return nil, err
		}
		o.ResultingVersionID = resultID.String
		o.IdempotencyKey = key.String
		out = append(out, o)
	}
	return out, rows.Err()
}
