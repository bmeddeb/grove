package store

import (
	"encoding/json"
	"time"
)

// Annotation events are delivered to document sync sockets through a durable
// outbox rather than an in-memory bus, so a mutation committed on one replica
// reaches sockets connected to every other replica (GROVE-188). The sync refresh
// path polls this table after revalidating read access (GROVE-187), mirroring how
// collaboration presence is shared through collaboration_presence.

// annotationEventRetention bounds outbox growth. Active sockets poll every sync
// interval and reconnecting sockets start from the current cursor, so a generous
// window only ever discards events no live socket can still need.
const annotationEventRetention = 24 * time.Hour

// AnnotationEventRow is one queued annotation broadcast. Payload is the opaque
// grove.sync.v1 annotation frame; Seq is the monotonic per-replica delivery cursor.
type AnnotationEventRow struct {
	Seq     int64
	Payload json.RawMessage
}

// AppendAnnotationEvent queues one annotation frame for cross-replica delivery.
// A non-empty dedup suppresses an exact idempotent replay of the same committed
// entity version (GROVE-190); an empty dedup always inserts. The unique index
// treats NULL dedup values as distinct, so non-deduplicated frames never collide.
func (s *Store) AppendAnnotationEvent(docID, kind, action string, payload []byte, dedup string) error {
	if !s.validID(docID) {
		return ErrNotFound
	}
	var dedupArg any
	if dedup != "" {
		dedupArg = dedup
	}
	if _, err := s.db.Exec(`INSERT INTO annotation_event (document_id,kind,action,payload,dedup,created_at)
		VALUES (?,?,?,?,?,?) ON CONFLICT (document_id, dedup) DO NOTHING`,
		docID, kind, action, string(payload), dedupArg, time.Now()); err != nil {
		return err
	}
	_, _ = s.db.Exec(`DELETE FROM annotation_event WHERE created_at < ?`, time.Now().Add(-annotationEventRetention))
	return nil
}

// ListAnnotationEvents returns queued frames for a document after a cursor, in
// delivery order. The caller advances its cursor past each delivered Seq.
func (s *Store) ListAnnotationEvents(docID string, afterSeq int64, limit int) ([]AnnotationEventRow, error) {
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(`SELECT seq,payload FROM annotation_event WHERE document_id=? AND seq>? ORDER BY seq ASC LIMIT ?`, docID, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AnnotationEventRow
	for rows.Next() {
		var row AnnotationEventRow
		var payload string
		if err := rows.Scan(&row.Seq, &payload); err != nil {
			return nil, err
		}
		row.Payload = json.RawMessage(payload)
		out = append(out, row)
	}
	return out, rows.Err()
}

// AnnotationEventCursor returns the current delivery cursor for a document so a
// newly connected socket receives only events committed after it joined.
func (s *Store) AnnotationEventCursor(docID string) (int64, error) {
	if !s.validID(docID) {
		return 0, ErrNotFound
	}
	var seq int64
	err := s.db.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM annotation_event WHERE document_id=?`, docID).Scan(&seq)
	return seq, err
}

// sqliteAnnotationEventSchema creates the durable annotation outbox for local
// SQLite catalogs. PostgreSQL uses migrations/0007_annotation_events.sql.
const sqliteAnnotationEventSchema = `
CREATE TABLE IF NOT EXISTS annotation_event (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  document_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  action TEXT NOT NULL,
  payload TEXT NOT NULL,
  dedup TEXT,
  created_at TIMESTAMP NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS annotation_event_dedup ON annotation_event (document_id, dedup);
CREATE INDEX IF NOT EXISTS annotation_event_document_seq ON annotation_event (document_id, seq);
CREATE INDEX IF NOT EXISTS annotation_event_created ON annotation_event (created_at);
`