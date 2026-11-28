// Package store is the durable Grove persistence layer. It implements the ERD
// (tenant/principal/document/version/operation/permission) over database/sql. The
// default driver is pure-Go SQLite for local/dev durability; migrations/0001_init.sql
// provides the PostgreSQL schema for production.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	_ "modernc.org/sqlite"

	"github.com/bmeddeb/grove/core/document"
)

var (
	ErrNotFound = errors.New("not_found")
	ErrConflict = errors.New("stale_revision")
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
	db *sql.DB
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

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
`)
	return err
}

// ---- setup helpers ----

func (s *Store) CreateTenant(name string) (string, error) {
	id := NewID()
	_, err := s.db.Exec(`INSERT INTO tenant (id,name,created_at) VALUES (?,?,?)`, id, name, time.Now())
	return id, err
}

func (s *Store) CreatePrincipal(kind, name string) (string, error) {
	id := NewID()
	_, err := s.db.Exec(`INSERT INTO principal (id,kind,display_name,created_at) VALUES (?,?,?,?)`, id, kind, name, time.Now())
	return id, err
}

func (s *Store) AddMembership(tenantID, principalID, role string) error {
	_, err := s.db.Exec(`INSERT INTO tenant_membership (tenant_id,principal_id,role) VALUES (?,?,?)`, tenantID, principalID, role)
	return err
}

func (s *Store) GrantPermission(docID, principalID, role, grantedBy string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO document_permission (document_id,principal_id,role,granted_by) VALUES (?,?,?,?)`, docID, principalID, role, grantedBy)
	return err
}

func (s *Store) PermissionRole(docID, principalID string) (string, error) {
	var role string
	err := s.db.QueryRow(`SELECT role FROM document_permission WHERE document_id=? AND principal_id=?`, docID, principalID).Scan(&role)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return role, err
}

func (s *Store) MembershipRole(tenantID, principalID string) (string, error) {
	var role string
	err := s.db.QueryRow(`SELECT role FROM tenant_membership WHERE tenant_id=? AND principal_id=?`, tenantID, principalID).Scan(&role)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return role, err
}

// ---- documents ----

func (s *Store) CreateDocument(tenantID, creator, kind, title string, metadata map[string]any, env *document.Envelope) (*Document, error) {
	if err := document.Validate(env); err != nil {
		return nil, err
	}
	snap, err := document.CanonicalJSON(env)
	if err != nil {
		return nil, err
	}
	hash, err := document.ContentHash(env)
	if err != nil {
		return nil, err
	}
	meta, _ := json.Marshal(metadata)
	docID, verID := NewID(), NewID()
	now := time.Now()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO document (id,tenant_id,created_by,kind,title,schema_id,schema_version,head_revision,status,metadata,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		docID, tenantID, creator, kind, title, document.SchemaName, document.SchemaVersion, 1, "active", string(meta), now, now)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`INSERT INTO document_version (id,document_id,tenant_id,revision,parent_version_id,author_id,source,content_snapshot,content_hash,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, verID, docID, tenantID, 1, nil, creator, "system", string(snap), hash, now)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Document{ID: docID, TenantID: tenantID, CreatedBy: creator, Kind: kind, Title: title, HeadRevision: 1, Status: "active", Metadata: metadata}, nil
}

func (s *Store) GetDocument(id string) (*Document, error) {
	d := &Document{}
	var meta string
	var deleted sql.NullTime
	err := s.db.QueryRow(`SELECT id,tenant_id,created_by,kind,title,head_revision,status,metadata,deleted_at FROM document WHERE id=?`, id).
		Scan(&d.ID, &d.TenantID, &d.CreatedBy, &d.Kind, &d.Title, &d.HeadRevision, &d.Status, &meta, &deleted)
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
	var snap string
	var rev int64
	err := s.db.QueryRow(`SELECT v.content_snapshot, v.revision FROM document d JOIN document_version v ON v.document_id=d.id AND v.revision=d.head_revision WHERE d.id=?`, id).Scan(&snap, &rev)
	if err == sql.ErrNoRows {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	var env document.Envelope
	if err := json.Unmarshal([]byte(snap), &env); err != nil {
		return nil, 0, err
	}
	return &env, rev, nil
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

// ---- commands ----

// SubmitCommand executes an intent-only command against the head snapshot inside a
// transaction with revision compare-and-swap and permanent idempotency replay.
func (s *Store) SubmitCommand(docID, actor string, baseRevision int64, idempotencyKey string, cmd document.Command) (*SubmitResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if idempotencyKey != "" {
		var resultingID, outcome string
		err := tx.QueryRow(`SELECT resulting_version_id, outcome FROM document_operation WHERE document_id=? AND idempotency_key=?`, docID, idempotencyKey).Scan(&resultingID, &outcome)
		if err == nil {
			var snap, hash string
			var rev int64
			if err := tx.QueryRow(`SELECT content_snapshot, content_hash, revision FROM document_version WHERE id=?`, resultingID).Scan(&snap, &hash, &rev); err != nil {
				return nil, err
			}
			var env document.Envelope
			if err := json.Unmarshal([]byte(snap), &env); err != nil {
				return nil, err
			}
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			return &SubmitResult{Revision: rev, Hash: hash, Snapshot: &env, Replayed: true}, nil
		}
		if err != sql.ErrNoRows {
			return nil, err
		}
	}

	var head int64
	var tenantID string
	err = tx.QueryRow(`SELECT head_revision, tenant_id FROM document WHERE id=? AND deleted_at IS NULL`, docID).Scan(&head, &tenantID)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if baseRevision != head {
		return nil, ErrConflict
	}

	var snap string
	err = tx.QueryRow(`SELECT content_snapshot FROM document_version WHERE document_id=? AND revision=?`, docID, head).Scan(&snap)
	if err != nil {
		return nil, err
	}
	var base document.Envelope
	if err := json.Unmarshal([]byte(snap), &base); err != nil {
		return nil, err
	}
	result, err := document.Apply(&base, cmd)
	if err != nil {
		return nil, err
	}
	newSnap, err := document.CanonicalJSON(result)
	if err != nil {
		return nil, err
	}
	hash, err := document.ContentHash(result)
	if err != nil {
		return nil, err
	}

	newRev := head + 1
	verID, opID := NewID(), NewID()
	now := time.Now()
	payload, _ := json.Marshal(cmd)
	_, err = tx.Exec(`INSERT INTO document_version (id,document_id,tenant_id,revision,parent_version_id,author_id,source,content_snapshot,content_hash,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, verID, docID, tenantID, newRev, nil, actor, "editor", string(newSnap), hash, now)
	if err != nil {
		return nil, err
	}
	var key any
	if idempotencyKey != "" {
		key = idempotencyKey
	}
	_, err = tx.Exec(`INSERT INTO document_operation (id,document_id,tenant_id,base_version_id,resulting_version_id,actor_id,operation_type,payload,idempotency_key,outcome,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, opID, docID, tenantID, nil, verID, actor, cmd.Type, string(payload), key, "accepted", now)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`UPDATE document SET head_revision=?, updated_at=? WHERE id=? AND head_revision=?`, newRev, now, docID, head)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &SubmitResult{Revision: newRev, Hash: hash, Snapshot: result}, nil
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
	rows, err := s.db.Query(`SELECT id,document_id,actor_id,operation_type,outcome,resulting_version_id,idempotency_key FROM document_operation WHERE document_id=? AND id>? ORDER BY id ASC LIMIT ?`, docID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Operation
	for rows.Next() {
		var o Operation
		var key sql.NullString
		if err := rows.Scan(&o.ID, &o.DocumentID, &o.ActorID, &o.OperationType, &o.Outcome, &o.ResultingVersionID, &key); err != nil {
			return nil, err
		}
		o.IdempotencyKey = key.String
		out = append(out, o)
	}
	return out, rows.Err()
}