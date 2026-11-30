package store

import (
	"database/sql"
	"fmt"

	"github.com/bmeddeb/grove/core/workbook"
)

// Open configures BEGIN IMMEDIATE so concurrent openers inspect the catalog
// after the preceding migration commits.
func (s *Store) migrateSQLite() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var legacyCatalog, unitCatalog bool
	err = tx.QueryRow(`SELECT
		EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name='document'),
		EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name='unit')`).
		Scan(&legacyCatalog, &unitCatalog)
	if err != nil {
		return err
	}
	if legacyCatalog && unitCatalog {
		return fmt.Errorf("cannot migrate SQLite catalog with both document and unit tables")
	}

	if legacyCatalog {
		// SQLite rewrites foreign keys on rename in modern mode, including
		// when enforcement is disabled for the opening connection.
		if _, err := tx.Exec(`PRAGMA legacy_alter_table=OFF`); err != nil {
			return err
		}
		if _, err := tx.Exec(`ALTER TABLE document RENAME TO unit`); err != nil {
			return fmt.Errorf("rename SQLite unit catalog: %w", err)
		}
		if _, err := tx.Exec(`UPDATE unit SET kind=? WHERE schema_id=? AND kind='spreadsheet'`, workbook.Kind, workbook.SchemaName); err != nil {
			return fmt.Errorf("update SQLite workbook kind: %w", err)
		}
	}
	if _, err := tx.Exec(sqliteUnitSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(sqliteAnnotationSchema); err != nil {
		return err
	}
	if _, err := tx.Exec(sqliteAnnotationEventSchema); err != nil {
		return err
	}
	if err := upgradeAnnotationStorage(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(sqliteAnnotationEventEntityIndex); err != nil {
		return err
	}
	return tx.Commit()
}

// upgradeAnnotationStorage adds annotation columns to existing SQLite tables,
// which CREATE TABLE IF NOT EXISTS leaves untouched.
func upgradeAnnotationStorage(tx *storeTx) error {
	type column struct {
		name, definition string
	}
	for _, table := range []struct {
		name    string
		columns []column
	}{
		{"comment_thread", []column{{"response_json", "TEXT"}, {"message_sequence", "INTEGER NOT NULL DEFAULT 0"}, {"anchor_version", "INTEGER NOT NULL DEFAULT 1"}}},
		{"comment_message", []column{{"response_json", "TEXT"}, {"created_sequence", "INTEGER NOT NULL DEFAULT 0"}}},
		{"suggestion", []column{{"response_json", "TEXT"}, {"anchor_version", "INTEGER NOT NULL DEFAULT 1"}}},
		{"annotation_event", []column{{"entity_id", "TEXT"}, {"content_revision", "INTEGER NOT NULL DEFAULT 0"}}},
	} {
		rows, err := tx.Query("PRAGMA table_info(" + table.name + ")")
		if err != nil {
			return err
		}
		present := make(map[string]bool)
		for rows.Next() {
			var cid int
			var name, typ string
			var notNull, pk int
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
				rows.Close()
				return err
			}
			present[name] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, column := range table.columns {
			if !present[column.name] {
				if _, err := tx.Exec("ALTER TABLE " + table.name + " ADD COLUMN " + column.name + " " + column.definition); err != nil {
					return err
				}
			}
		}
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS comment_message_thread_sequence ON comment_message (thread_id, created_sequence)`)
	return err
}

const sqliteUnitSchema = `
CREATE TABLE IF NOT EXISTS tenant (id TEXT PRIMARY KEY, name TEXT, created_at TIMESTAMP);
CREATE TABLE IF NOT EXISTS principal (id TEXT PRIMARY KEY, kind TEXT, display_name TEXT, created_at TIMESTAMP, disabled_at TIMESTAMP);
CREATE TABLE IF NOT EXISTS tenant_membership (tenant_id TEXT, principal_id TEXT, role TEXT, PRIMARY KEY (tenant_id, principal_id));
CREATE TABLE IF NOT EXISTS unit (
  id TEXT PRIMARY KEY, tenant_id TEXT, created_by TEXT, kind TEXT, title TEXT,
  schema_id TEXT, schema_version INT, head_revision INT, status TEXT, metadata TEXT,
  created_at TIMESTAMP, updated_at TIMESTAMP, deleted_at TIMESTAMP,
  UNIQUE (id, tenant_id)
);
CREATE TABLE IF NOT EXISTS document_version (
  id TEXT PRIMARY KEY, document_id TEXT, tenant_id TEXT, revision INT, parent_version_id TEXT,
  author_id TEXT, source TEXT, content_snapshot TEXT, content_hash TEXT, created_at TIMESTAMP,
  UNIQUE (document_id, revision),
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);
CREATE TABLE IF NOT EXISTS document_operation (
  id TEXT PRIMARY KEY, document_id TEXT, tenant_id TEXT, base_version_id TEXT, resulting_version_id TEXT,
  actor_id TEXT, operation_type TEXT, payload TEXT, idempotency_key TEXT, outcome TEXT, created_at TIMESTAMP,
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS op_idempotency ON document_operation (document_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE TABLE IF NOT EXISTS document_permission (document_id TEXT, principal_id TEXT, role TEXT, granted_by TEXT, PRIMARY KEY (document_id, principal_id));
CREATE TABLE IF NOT EXISTS external_identity (id TEXT PRIMARY KEY, principal_id TEXT, issuer TEXT, subject TEXT, created_at TIMESTAMP, UNIQUE (issuer, subject));
CREATE TABLE IF NOT EXISTS asset (id TEXT PRIMARY KEY, tenant_id TEXT, storage_key TEXT, media_type TEXT, size_bytes INT, content_hash TEXT, created_at TIMESTAMP, UNIQUE (id, tenant_id));
CREATE TABLE IF NOT EXISTS asset_reference (id TEXT PRIMARY KEY, tenant_id TEXT, document_id TEXT, asset_id TEXT, node_id TEXT, usage TEXT,
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id),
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
`
