package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/bmeddeb/grove/core/annotation"
)

const annotationEventRetention = 24 * time.Hour

// AnnotationEventRow is an outbox entry. Revision is the minimum content
// revision a subscriber must have seen. Anchored rows with an EntityID hold a
// reference to the entity; lifecycle and legacy rows hold their wire payload.
type AnnotationEventRow struct {
	Seq      int64
	Revision int64
	Kind     string
	Action   string
	EntityID string
	Payload  json.RawMessage
}

func queueAnnotationLifecycle(tx *storeTx, docID string, revision int64, kind, action, entityID string, event annotation.Event) error {
	event.Type, event.Kind, event.Action = "annotation", kind, action
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return queueAnnotationEvent(tx, docID, revision, kind, action, entityID, string(payload))
}

// All producers hold the document writer lock from lockCommandHead until
// commit. PostgreSQL allocates seq before commit, so the lock is necessary to
// keep a later event for this document from becoming visible first.
func queueAnnotationEvent(tx *storeTx, docID string, revision int64, kind, action, entityID, payload string) error {
	_, err := tx.Exec(`INSERT INTO annotation_event (document_id,kind,action,entity_id,content_revision,payload,created_at)
		VALUES (?,?,?,?,?,?,?)`, docID, kind, action, entityID, revision, payload, time.Now())
	if err == nil {
		tx.annotationQueued = true
	}
	return err
}

func (s *Store) commitAnnotationWrite(tx *storeTx) error {
	if err := tx.Commit(); err != nil {
		return err
	}
	if tx.annotationQueued {
		s.pruneAnnotationEvents()
	}
	return nil
}

// Retention cleanup is opportunistic, rate-limited per store and independent of
// the committed mutation. One command can change any number of anchors.
func (s *Store) pruneAnnotationEvents() {
	now := time.Now()
	next := s.nextAnnotationPrune.Load()
	if now.UnixNano() < next || !s.nextAnnotationPrune.CompareAndSwap(next, now.Add(5*time.Minute).UnixNano()) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _ = s.db.ExecContext(ctx, bind(`DELETE FROM annotation_event WHERE created_at < ?`, s.db.postgres), now.Add(-annotationEventRetention))
}

// ListAnnotationEvents returns a bounded page of frames in document commit
// order. Legacy rows have no causal revision, so use the head observed by this
// read to fence them behind the content snapshot.
func (s *Store) ListAnnotationEvents(docID string, afterSeq int64, limit int) ([]AnnotationEventRow, error) {
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(`SELECT e.seq, CASE WHEN e.content_revision = 0 THEN u.head_revision ELSE e.content_revision END,
		e.kind, e.action, e.entity_id, e.payload
		FROM annotation_event e JOIN unit u ON u.id=e.document_id
		WHERE e.document_id=? AND e.seq>? ORDER BY e.seq ASC LIMIT ?`, docID, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AnnotationEventRow
	for rows.Next() {
		var row AnnotationEventRow
		var entityID sql.NullString
		var payload string
		if err := rows.Scan(&row.Seq, &row.Revision, &row.Kind, &row.Action, &entityID, &payload); err != nil {
			return nil, err
		}
		row.EntityID = entityID.String
		row.Payload = json.RawMessage(payload)
		out = append(out, row)
	}
	return out, rows.Err()
}

// ResolveAnnotationEvent builds the wire event at delivery time. A newer event
// for the same entity supersedes a compact anchor record: the successor carries
// the new anchor or will materialize it. Checking after loading the entity also
// prevents an older marker from sending the state of a concurrent mutation
// ahead of its lifecycle frame.
func (s *Store) ResolveAnnotationEvent(docID string, row AnnotationEventRow) (*annotation.Event, error) {
	if row.Action == "anchored" && row.EntityID != "" {
		event := &annotation.Event{Type: "annotation", Kind: row.Kind, Action: row.Action}
		var err error
		if row.Kind == "comment" {
			event.Thread, err = s.GetThread(docID, row.EntityID)
		} else {
			event.Suggestion, err = s.GetSuggestion(docID, row.EntityID)
		}
		if err != nil {
			return nil, err
		}
		var superseded bool
		err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM annotation_event
			WHERE document_id=? AND kind=? AND entity_id=? AND seq>?)`,
			docID, row.Kind, row.EntityID, row.Seq).Scan(&superseded)
		if err != nil || superseded {
			return nil, err
		}
		return event, nil
	}

	var event annotation.Event
	if err := json.Unmarshal(row.Payload, &event); err != nil {
		return nil, err
	}
	if event.Thread != nil {
		if err := applyCurrentTombstones(s.db, event.Thread.ID, event.Thread.Messages); err != nil {
			return nil, err
		}
	}
	if event.Message != nil {
		messages := []annotation.Message{*event.Message}
		if err := applyCurrentTombstones(s.db, event.Message.ThreadID, messages); err != nil {
			return nil, err
		}
		event.Message = &messages[0]
	}
	return &event, nil
}

// AnnotationEventCursor returns the latest visible event for a joining socket.
func (s *Store) AnnotationEventCursor(docID string) (int64, error) {
	if !s.validID(docID) {
		return 0, ErrNotFound
	}
	var seq int64
	err := s.db.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM annotation_event WHERE document_id=?`, docID).Scan(&seq)
	return seq, err
}

const sqliteAnnotationEventSchema = `
CREATE TABLE IF NOT EXISTS annotation_event (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  document_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  action TEXT NOT NULL,
  payload TEXT NOT NULL,
  dedup TEXT,
  created_at TIMESTAMP NOT NULL,
  entity_id TEXT,
  content_revision INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS annotation_event_dedup ON annotation_event (document_id, dedup);
CREATE INDEX IF NOT EXISTS annotation_event_document_seq ON annotation_event (document_id, seq);
CREATE INDEX IF NOT EXISTS annotation_event_created ON annotation_event (created_at);
`

const sqliteAnnotationEventEntityIndex = `
CREATE INDEX IF NOT EXISTS annotation_event_entity_seq
  ON annotation_event (document_id, kind, entity_id, seq)
  WHERE entity_id IS NOT NULL;
`
