package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/collaboration"
	"github.com/bmeddeb/grove/core/document"
)

// sqliteAnnotationSchema upgrades an existing SQLite catalog with the durable
// comment and suggestion entities (GROVE-41 S3). It mirrors
// PostgreSQL annotation migrations. Flags are stored as 0/1 integers
// so both drivers bind them identically.
const sqliteAnnotationSchema = `
CREATE TABLE IF NOT EXISTS comment_thread (
  id TEXT PRIMARY KEY, document_id TEXT, tenant_id TEXT, anchor TEXT,
  orphaned INT NOT NULL DEFAULT 0, resolved INT NOT NULL DEFAULT 0,
  created_by TEXT, created_at TIMESTAMP, resolved_by TEXT, resolved_at TIMESTAMP,
  version INT NOT NULL DEFAULT 1, idempotency_key TEXT, request_hash TEXT, response_json TEXT,
  message_sequence INTEGER NOT NULL DEFAULT 0, anchor_version INTEGER NOT NULL DEFAULT 1,
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS comment_thread_idempotency ON comment_thread (document_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS comment_thread_document_resolved ON comment_thread (document_id, resolved);
CREATE TABLE IF NOT EXISTS comment_message (
  id TEXT PRIMARY KEY, thread_id TEXT, document_id TEXT, tenant_id TEXT,
  author_id TEXT, created_at TIMESTAMP, edited_at TIMESTAMP, body TEXT NOT NULL,
  deleted INT NOT NULL DEFAULT 0, version INT NOT NULL DEFAULT 1,
  idempotency_key TEXT, request_hash TEXT, response_json TEXT,
  created_sequence INTEGER NOT NULL DEFAULT 0,
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id),
  FOREIGN KEY (thread_id) REFERENCES comment_thread (id)
);
CREATE UNIQUE INDEX IF NOT EXISTS comment_message_idempotency ON comment_message (document_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS comment_message_thread ON comment_message (thread_id, created_at, id);
CREATE TABLE IF NOT EXISTS comment_message_history (
  message_id TEXT NOT NULL REFERENCES comment_message(id), superseded_at INTEGER NOT NULL,
  body TEXT NOT NULL, edited_at TIMESTAMP, version INTEGER NOT NULL,
  PRIMARY KEY (message_id, superseded_at)
);
CREATE TABLE IF NOT EXISTS suggestion (
  id TEXT PRIMARY KEY, document_id TEXT, tenant_id TEXT, command TEXT NOT NULL,
  base_revision INT NOT NULL, anchor TEXT, orphaned INT NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'open', author_id TEXT, created_at TIMESTAMP,
  decided_by TEXT, decided_at TIMESTAMP, result_revision INT,
  version INT NOT NULL DEFAULT 1, idempotency_key TEXT, request_hash TEXT, response_json TEXT,
  anchor_version INTEGER NOT NULL DEFAULT 1,
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS suggestion_idempotency ON suggestion (document_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS suggestion_document_status ON suggestion (document_id, status);
CREATE TABLE IF NOT EXISTS annotation_conflict (
  document_id TEXT NOT NULL, tenant_id TEXT NOT NULL, kind TEXT NOT NULL,
  idempotency_key TEXT NOT NULL, request_hash TEXT NOT NULL,
  error_code TEXT NOT NULL, error_message TEXT NOT NULL, created_at TIMESTAMP,
  PRIMARY KEY (document_id, kind, idempotency_key),
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);
`

func annotationErr(code, message string) *document.Error {
	return &document.Error{Code: code, Message: message}
}

func annotationConflict(message string) *document.Error {
	return annotationErr(annotation.CodeConflict, message)
}

func annotationDenied(message string) *document.Error {
	return annotationErr(annotation.CodePermissionDenied, message)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// annotationFingerprint binds an idempotency key to one original request, the
// same way collaborationFingerprint binds a command submission.
func annotationFingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func marshalAnchor(a *annotation.Anchor) any {
	if a == nil {
		return nil
	}
	b, _ := json.Marshal(a)
	return string(b)
}

func unmarshalAnchor(ns sql.NullString) *annotation.Anchor {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	var a annotation.Anchor
	if err := json.Unmarshal([]byte(ns.String), &a); err != nil {
		return nil
	}
	return &a
}

// replayAnnotation returns the stored entity id and original response for a
// repeated create key. A key bound to a different request is an idempotency
// mismatch, exactly like DOCUMENT_OPERATION. The table name is a fixed literal,
// never user input. A null response (rows created before migration 0006) leaves
// the caller to reload the live entity (GROVE-175).
func replayAnnotation(tx *storeTx, table, docID, key, fingerprint string) (string, sql.NullString, bool, error) {
	if !annotationKeyCanReplay(tx, key) {
		return "", sql.NullString{}, false, nil
	}
	var id, hash string
	var response sql.NullString
	err := tx.QueryRow("SELECT id, request_hash, response_json FROM "+table+" WHERE document_id=? AND idempotency_key=?", docID, key).Scan(&id, &hash, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return "", sql.NullString{}, false, nil
	}
	if err != nil {
		return "", sql.NullString{}, false, err
	}
	if hash != fingerprint {
		return "", sql.NullString{}, false, ErrIdempotencyMismatch
	}
	return id, response, true, nil
}

// replaySuggestion is replayAnnotation specialized for suggestions. Rows created
// before GROVE-174 bound their key to a fingerprint without the authoring
// revision; an exact retry after upgrade must still replay rather than mismatch.
// Recognize that legacy fingerprint only when the stored authoring revision
// equals the requested one, so a reused key against a different revision still
// mismatches (GROVE-178).
func replaySuggestion(tx *storeTx, docID, key, fingerprint, legacyFingerprint string, baseRevision int64) (string, sql.NullString, bool, error) {
	if !annotationKeyCanReplay(tx, key) {
		return "", sql.NullString{}, false, nil
	}
	var id, hash string
	var response sql.NullString
	var storedRevision int64
	err := tx.QueryRow("SELECT id, request_hash, response_json, base_revision FROM suggestion WHERE document_id=? AND idempotency_key=?", docID, key).Scan(&id, &hash, &response, &storedRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return "", sql.NullString{}, false, nil
	}
	if err != nil {
		return "", sql.NullString{}, false, err
	}
	if hash != fingerprint && (hash != legacyFingerprint || storedRevision != baseRevision) {
		return "", sql.NullString{}, false, ErrIdempotencyMismatch
	}
	return id, response, true, nil
}

// annotationKeyCanReplay skips omitted keys and keys PostgreSQL could never
// store in text columns. SQLite may already have stored keys containing NUL.
func annotationKeyCanReplay(tx *storeTx, key string) bool {
	return key != "" && (!tx.postgres || (utf8.ValidString(key) && !strings.ContainsRune(key, 0)))
}

// replayAnnotationConflict resolves the conflict side of the same key
// namespace as successful annotations. If an older human write stored a success
// under an already claimed key, exact retries can still match either record.
func replayAnnotationConflict(tx *storeTx, docID, kind, key, fingerprint string, successErr error) error {
	if successErr != nil && !errors.Is(successErr, ErrIdempotencyMismatch) {
		return successErr
	}
	if !annotationKeyCanReplay(tx, key) {
		return successErr
	}
	var hash, code, message string
	err := tx.QueryRow(`SELECT request_hash,error_code,error_message FROM annotation_conflict WHERE document_id=? AND kind=? AND idempotency_key=?`, docID, kind, key).Scan(&hash, &code, &message)
	if errors.Is(err, sql.ErrNoRows) {
		return successErr
	}
	if err != nil {
		return err
	}
	if hash != fingerprint {
		return ErrIdempotencyMismatch
	}
	return annotationErr(code, message)
}

// failKeyedAnnotation persists a terminal execution conflict for a keyed
// agent/service submission (check != nil) so an exact retry replays the
// original error before any policy check or rate token, even after the head
// advances (GROVE-210, mirroring agent_submission). Human, unkeyed, and
// non-typed failures return the cause unchanged; transient policy failures
// never reach this helper because the check runs before execution.
func (s *Store) failKeyedAnnotation(tx *storeTx, locked commandHead, kind, key, fingerprint string, check func() error, cause error) error {
	if check == nil || key == "" {
		return cause
	}
	var typed *document.Error
	if !errors.As(cause, &typed) {
		return cause
	}
	if _, err := tx.Exec(`INSERT INTO annotation_conflict (document_id,tenant_id,kind,idempotency_key,request_hash,error_code,error_message,created_at)
		VALUES (?,?,?,?,?,?,?,?)`, locked.documentID, locked.tenantID, kind, key, fingerprint, typed.Code, typed.Message, time.Now()); err != nil {
		return err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return err
	}
	return cause
}

// storeAnnotationResponse records the exact response a keyed create first
// returned, atomically with the create, so an identical retry replays that
// outcome rather than the live entity (GROVE-175). The table name is a fixed
// literal, never user input.
func storeAnnotationResponse(tx *storeTx, table, id string, response any) error {
	b, err := json.Marshal(response)
	if err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE "+table+" SET response_json=? WHERE id=?", string(b), id)
	return err
}

// decodeThreadResponse rebuilds the thread snapshot a keyed create or reply
// first returned (GROVE-175).
func decodeThreadResponse(stored string) (*annotation.Thread, error) {
	var t annotation.Thread
	if err := json.Unmarshal([]byte(stored), &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// replySnapshot stores the reply-time thread metadata and the message sequence
// that identifies which messages and versions it returned. Prior is read only
// for legacy snapshots recorded before message sequences were introduced.
type replySnapshot struct {
	Thread   annotation.Thread    `json:"thread"`
	Reply    annotation.Message   `json:"reply"`
	Prior    []annotation.Message `json:"prior,omitempty"`
	Sequence int64                `json:"sequence,omitempty"`
}

// storedResponseKind distinguishes the response_json formats a comment_message
// row may carry: a legacy full-thread reply snapshot (GROVE-175), the bounded
// replySnapshot (GROVE-184), or a compact per-message original (GROVE-181 root
// messages and legacy compact replies).
type storedResponseKind int

const (
	storedMessage storedResponseKind = iota
	storedThread
	storedReplySnapshot
)

func classifyStoredResponse(stored string) storedResponseKind {
	var probe struct {
		Reply    json.RawMessage `json:"reply"`
		Messages json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(stored), &probe); err != nil {
		return storedMessage
	}
	switch {
	case len(probe.Reply) > 0:
		return storedReplySnapshot
	case len(probe.Messages) > 0:
		return storedThread
	default:
		return storedMessage
	}
}

// decodeStoredMessage extracts a message's original body/version/editedAt from
// any stored response format, so a later reply can reconstruct a predecessor
// regardless of which format wrote its row (GROVE-183). A legacy full-thread
// snapshot is searched by message ID; found is false when the ID is absent, so
// the caller falls back to the live row.
func decodeStoredMessage(stored, messageID string) (m annotation.Message, found bool, err error) {
	switch classifyStoredResponse(stored) {
	case storedReplySnapshot:
		var rs replySnapshot
		if err := json.Unmarshal([]byte(stored), &rs); err != nil {
			return annotation.Message{}, false, err
		}
		return rs.Reply, true, nil
	case storedThread:
		var t annotation.Thread
		if err := json.Unmarshal([]byte(stored), &t); err != nil {
			return annotation.Message{}, false, err
		}
		for _, msg := range t.Messages {
			if msg.ID == messageID {
				return msg, true, nil
			}
		}
		return annotation.Message{}, false, nil
	default:
		if err := json.Unmarshal([]byte(stored), &m); err != nil {
			return annotation.Message{}, false, err
		}
		return m, true, nil
	}
}

// applyCurrentTombstones re-applies the live deleted state to a stored thread
// snapshot. A replay returns the original bodies and versions, but a message
// deleted after the snapshot was stored must still withhold its body and show
// the tombstone, exactly as the live thread does (GROVE-176). Identity, order,
// and versions are preserved.
func applyCurrentTombstones(db interface {
	Query(query string, args ...any) (*sql.Rows, error)
}, threadID string, messages []annotation.Message) error {
	rows, err := db.Query("SELECT id FROM comment_message WHERE thread_id=? AND deleted=1", threadID)
	if err != nil {
		return err
	}
	defer rows.Close()
	deleted := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		deleted[id] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range messages {
		if deleted[messages[i].ID] {
			messages[i].Deleted = true
			messages[i].Body = ""
		}
	}
	return nil
}

// reconstructReplySnapshot rebuilds the thread snapshot a keyed reply first
// returned. It dispatches on the stored response format (GROVE-183): a legacy
// full-thread snapshot is replayed directly with current tombstones; the bounded
// replySnapshot replays the reply-time wrapper, the reply's original, and the
// captured predecessors; a compact per-message record falls back to the create
// wrapper. Predecessors are walked in live order up to and including the replayed
// reply, each restored to its reply-time body/version, and deleted messages
// withhold their body (GROVE-176).
func (s *Store) reconstructReplySnapshot(tx *storeTx, docID, threadID, messageID string) (*annotation.Thread, error) {
	var response sql.NullString
	if err := tx.QueryRow("SELECT response_json FROM comment_message WHERE id=? AND thread_id=? AND document_id=?", messageID, threadID, docID).Scan(&response); err != nil {
		return nil, err
	}
	if !response.Valid {
		return s.threadWithMessages(tx, docID, threadID)
	}
	switch classifyStoredResponse(response.String) {
	case storedThread:
		t, err := decodeThreadResponse(response.String)
		if err != nil {
			return nil, err
		}
		if err := applyCurrentTombstones(tx, threadID, t.Messages); err != nil {
			return nil, err
		}
		return t, nil
	case storedReplySnapshot:
		var rs replySnapshot
		if err := json.Unmarshal([]byte(response.String), &rs); err != nil {
			return nil, err
		}
		if rs.Sequence > 0 {
			return s.replaySequencedReply(tx, threadID, rs)
		}
		return s.assembleReplySnapshot(tx, threadID, messageID, rs.Thread, rs.Reply, rs.Prior)
	default:
		var m annotation.Message
		if err := json.Unmarshal([]byte(response.String), &m); err != nil {
			return nil, err
		}
		base, err := s.createWrapper(tx, docID, threadID)
		if err != nil {
			return nil, err
		}
		return s.assembleReplySnapshot(tx, threadID, messageID, *base, m, nil)
	}
}

// replaySequencedReply selects the messages present at reply time. The first
// change after that reply carries the message version visible to it. The
// current deletion flag still controls whether the response may show a body.
func (s *Store) replaySequencedReply(tx *storeTx, threadID string, rs replySnapshot) (*annotation.Thread, error) {
	rows, err := tx.Query(`SELECT m.id, m.thread_id, m.tenant_id, m.author_id, m.created_at,
		m.edited_at,
		CASE WHEN m.deleted<>0 THEN '' WHEN h.superseded_at IS NULL THEN m.body ELSE h.body END,
		m.deleted, COALESCE(h.version, m.version), h.superseded_at IS NOT NULL, h.edited_at
		FROM comment_message m
		LEFT JOIN comment_message_history h ON h.message_id=m.id AND h.superseded_at=(
			SELECT MIN(p.superseded_at) FROM comment_message_history p
			WHERE p.message_id=m.id AND p.superseded_at>?
		)
		WHERE m.thread_id=? AND m.created_sequence<=?
		ORDER BY m.created_at, m.id`, rs.Sequence, threadID, rs.Sequence)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hasHistory bool
		var editedAt sql.NullTime
		m, err := scanMessage(rows, &hasHistory, &editedAt)
		if err != nil {
			return nil, err
		}
		if hasHistory {
			m.EditedAt = editedAt.Time
		}
		rs.Thread.Messages = append(rs.Thread.Messages, *m)
	}
	return &rs.Thread, rows.Err()
}

// createWrapper returns the thread wrapper from the original create snapshot
// when present, else the live thread row. Used for legacy compact reply records
// that did not store a reply-time wrapper.
func (s *Store) createWrapper(tx *storeTx, docID, threadID string) (*annotation.Thread, error) {
	var createResponse sql.NullString
	if err := tx.QueryRow("SELECT response_json FROM comment_thread WHERE id=? AND document_id=?", threadID, docID).Scan(&createResponse); err != nil {
		return nil, err
	}
	if createResponse.Valid {
		return decodeThreadResponse(createResponse.String)
	}
	return scanThread(tx.QueryRow("SELECT "+threadColumns+" FROM comment_thread WHERE id=? AND document_id=?", threadID, docID))
}

// assembleReplySnapshot walks the live messages in order up to and including the
// replayed reply, restoring each to its reply-time state: the replayed reply uses
// its stored original, a captured predecessor uses its captured state, and any
// other predecessor uses its own stored original (any format) or, lacking one,
// its live body. The live row supplies identity, order, and the current tombstone.
func (s *Store) assembleReplySnapshot(tx *storeTx, threadID, messageID string, base annotation.Thread, replyOriginal annotation.Message, prior []annotation.Message) (*annotation.Thread, error) {
	captured := make(map[string]annotation.Message, len(prior))
	for _, m := range prior {
		captured[m.ID] = m
	}
	rows, err := tx.Query("SELECT "+messageColumns+", response_json FROM comment_message WHERE thread_id=? ORDER BY created_at, id", threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []annotation.Message
	for rows.Next() {
		var m annotation.Message
		var editedAt sql.NullTime
		var deleted int
		var response sql.NullString
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.TenantID, &m.AuthorID, &m.CreatedAt, &editedAt, &m.Body, &deleted, &m.Version, &response); err != nil {
			return nil, err
		}
		m.Deleted = deleted != 0
		if editedAt.Valid {
			m.EditedAt = editedAt.Time
		}
		switch {
		case m.ID == messageID:
			m.Body, m.Version, m.EditedAt = replyOriginal.Body, replyOriginal.Version, replyOriginal.EditedAt
		case captured[m.ID].ID != "":
			c := captured[m.ID]
			m.Body, m.Version, m.EditedAt = c.Body, c.Version, c.EditedAt
		case response.Valid:
			original, found, err := decodeStoredMessage(response.String, m.ID)
			if err != nil {
				return nil, err
			}
			if found {
				m.Body, m.Version, m.EditedAt = original.Body, original.Version, original.EditedAt
			}
		}
		if m.Deleted {
			m.Body = "" // tombstone wins over the stored original body
		}
		msgs = append(msgs, m)
		if m.ID == messageID {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	base.Messages = msgs
	return &base, nil
}

// advanceMessageSequence is called under the document write lock for each
// reply, edit, or tombstone. The root and pre-migration messages start at zero.
func advanceMessageSequence(tx *storeTx, threadID string) (int64, error) {
	var sequence int64
	err := tx.QueryRow(`UPDATE comment_thread SET message_sequence=message_sequence+1
		WHERE id=? RETURNING message_sequence`, threadID).Scan(&sequence)
	return sequence, err
}

// saveMessageHistory records the version about to be superseded once for all
// earlier replays. A tombstone need only retain the previous version metadata.
func saveMessageHistory(tx *storeTx, threadID, messageID, body string) error {
	sequence, err := advanceMessageSequence(tx, threadID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO comment_message_history (message_id,superseded_at,body,edited_at,version)
		SELECT id,?,?,edited_at,version FROM comment_message WHERE id=?`, sequence, body, messageID)
	return err
}

type rowScanner interface{ Scan(dest ...any) error }

const threadColumns = `id,document_id,tenant_id,anchor,orphaned,resolved,created_by,created_at,resolved_by,resolved_at,version,anchor_version`

func scanThread(sc rowScanner) (*annotation.Thread, error) {
	t := &annotation.Thread{}
	var anchor, resolvedBy sql.NullString
	var resolvedAt sql.NullTime
	var orphaned, resolved int
	err := sc.Scan(&t.ID, &t.DocumentID, &t.TenantID, &anchor, &orphaned, &resolved,
		&t.CreatedBy, &t.CreatedAt, &resolvedBy, &resolvedAt, &t.Version, &t.AnchorVersion)
	if err != nil {
		return nil, err
	}
	t.Anchor = unmarshalAnchor(anchor)
	t.Orphaned, t.Resolved = orphaned != 0, resolved != 0
	t.ResolvedBy = resolvedBy.String
	if resolvedAt.Valid {
		t.ResolvedAt = resolvedAt.Time
	}
	return t, nil
}

const messageColumns = `id,thread_id,tenant_id,author_id,created_at,edited_at,body,deleted,version`

func scanMessage(sc rowScanner, extraColumns ...any) (*annotation.Message, error) {
	m := &annotation.Message{}
	var editedAt sql.NullTime
	var deleted int
	columns := []any{&m.ID, &m.ThreadID, &m.TenantID, &m.AuthorID, &m.CreatedAt, &editedAt, &m.Body, &deleted, &m.Version}
	err := sc.Scan(append(columns, extraColumns...)...)
	if err != nil {
		return nil, err
	}
	m.Deleted = deleted != 0
	if editedAt.Valid {
		m.EditedAt = editedAt.Time
	}
	if m.Deleted {
		m.Body = "" // tombstone: body withheld, reply order preserved
	}
	return m, nil
}

const suggestionColumns = `id,document_id,tenant_id,command,base_revision,anchor,orphaned,status,author_id,created_at,decided_by,decided_at,result_revision,version,anchor_version`

func scanSuggestion(sc rowScanner) (*annotation.Suggestion, error) {
	sg := &annotation.Suggestion{}
	var command, anchor, decidedBy sql.NullString
	var decidedAt sql.NullTime
	var resultRevision sql.NullInt64
	var orphaned int
	err := sc.Scan(&sg.ID, &sg.DocumentID, &sg.TenantID, &command, &sg.BaseRevision, &anchor, &orphaned,
		&sg.Status, &sg.AuthorID, &sg.CreatedAt, &decidedBy, &decidedAt, &resultRevision, &sg.Version, &sg.AnchorVersion)
	if err != nil {
		return nil, err
	}
	if command.Valid {
		if err := json.Unmarshal([]byte(command.String), &sg.Command); err != nil {
			return nil, err
		}
	}
	sg.Anchor = unmarshalAnchor(anchor)
	sg.Orphaned = orphaned != 0
	sg.DecidedBy = decidedBy.String
	if decidedAt.Valid {
		sg.DecidedAt = decidedAt.Time
	}
	if resultRevision.Valid {
		sg.ResultRevision = resultRevision.Int64
	}
	return sg, nil
}

func (s *Store) loadMessages(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, threadID string) ([]annotation.Message, error) {
	rows, err := db.Query("SELECT "+messageColumns+" FROM comment_message WHERE thread_id=? ORDER BY created_at, id", threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []annotation.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

func (s *Store) threadWithMessages(db interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}, docID, threadID string) (*annotation.Thread, error) {
	t, err := scanThread(db.QueryRow("SELECT "+threadColumns+" FROM comment_thread WHERE id=? AND document_id=?", threadID, docID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	msgs, err := s.loadMessages(db, threadID)
	if err != nil {
		return nil, err
	}
	t.Messages = msgs
	return t, nil
}

// ---- comment threads ----

// CreateThread persists a thread with its first message. A nil anchor is a
// document-level comment. The optional idempotency key replays the stored
// thread; capability flags are resolved by the service from the actor's roles.
func (s *Store) CreateThread(docID, actor string, anchor *annotation.Anchor, body, key string, canComment bool, baseRevision int64) (*annotation.Thread, error) {
	return s.CreateThreadWithPolicy(docID, actor, anchor, body, key, canComment, baseRevision, nil)
}

// CreateThreadWithPolicy is CreateThread with an optional submission-policy
// check that runs after keyed replay resolution, so an exact retry never needs
// a rate token (mirrors SubmitAgentCommandWithPolicy, GROVE-155). A non-nil
// check marks the agent/service submission path: terminal execution conflicts
// are persisted and replayed under the original key (GROVE-210).
func (s *Store) CreateThreadWithPolicy(docID, actor string, anchor *annotation.Anchor, body, key string, canComment bool, baseRevision int64, check func() error) (*annotation.Thread, error) {
	if !canComment {
		return nil, annotationDenied("commenting requires the commenter role")
	}
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	if !s.validID(actor) || actor == "" {
		return nil, annotationErr(document.CodeInvalidCommand, "a valid actor is required")
	}
	if baseRevision < 0 {
		return nil, annotationErr(document.CodeInvalidCommand, "base revision cannot be negative")
	}
	normalized, err := annotation.NormalizeBody(body)
	if err != nil {
		return nil, err
	}
	fp := annotationFingerprint("thread", actor, string(marshalAnchorString(anchor)), normalized)
	if baseRevision > 0 {
		// Bind the key to the reviewed revision too: the same anchor submitted
		// against a different revision is a different request (mirrors GROVE-174).
		// Zero keeps the legacy fingerprint so existing keyed replay still matches.
		fp = annotationFingerprint("thread", actor, strconv.FormatInt(baseRevision, 10), string(marshalAnchorString(anchor)), normalized)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locked, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	replayID, response, replayed, replayErr := replayAnnotation(tx, "comment_thread", docID, key, fp)
	if replayed {
		if response.Valid {
			t, err := decodeThreadResponse(response.String)
			if err != nil {
				return nil, err
			}
			if err := applyCurrentTombstones(tx, replayID, t.Messages); err != nil {
				return nil, err
			}
			return t, nil
		}
		return s.threadWithMessages(tx, docID, replayID)
	}
	if err := replayAnnotationConflict(tx, docID, "thread", key, fp, replayErr); err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	orphaned := false
	if anchor != nil {
		// GROVE-203: an anchored create binds to the revision the selection was
		// made against. Zero keeps the legacy head-bound behavior. The anchor is
		// validated at that revision and brought forward to the locked head, so a
		// concurrent peer edit retargets it onto the same text instead of silently
		// shifting it (mirrors ProposeSuggestion, GROVE-172).
		baseRev := baseRevision
		if baseRev == 0 {
			baseRev = locked.revision
		}
		if baseRev > locked.revision {
			return nil, s.failKeyedAnnotation(tx, locked, "thread", key, fp, check, annotationConflict("base revision is ahead of the current head"))
		}
		_, base, err := loadRevision(tx, docID, baseRev)
		if err != nil {
			return nil, err
		}
		if err := annotation.ValidateAnchor(anchor, base); err != nil {
			return nil, s.failKeyedAnnotation(tx, locked, "thread", key, fp, check, err)
		}
		next, orph, err := bringAnchorForward(tx, docID, baseRev, locked.revision, base, anchor)
		if err != nil {
			if errors.Is(err, collaboration.ErrConflict) {
				return nil, s.failKeyedAnnotation(tx, locked, "thread", key, fp, check, annotationConflict("comment anchor no longer applies at the current head"))
			}
			return nil, err
		}
		anchor, orphaned = next, orph
	}
	now := time.Now()
	threadID, messageID := s.nextID(), s.nextID()
	if _, err := tx.Exec(`INSERT INTO comment_thread (id,document_id,tenant_id,anchor,orphaned,resolved,created_by,created_at,version,idempotency_key,request_hash)
		VALUES (?,?,?,?,?,0,?,?,1,?,?)`,
		threadID, docID, locked.tenantID, marshalAnchor(anchor), b2i(orphaned), actor, now, nullableKey(key), fp); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO comment_message (id,thread_id,document_id,tenant_id,author_id,created_at,body,deleted,version)
		VALUES (?,?,?,?,?,?,?,0,1)`,
		messageID, threadID, docID, locked.tenantID, actor, now, normalized); err != nil {
		return nil, err
	}
	created, err := s.threadWithMessages(tx, docID, threadID)
	if err != nil {
		return nil, err
	}
	if key != "" {
		if err := storeAnnotationResponse(tx, "comment_thread", threadID, created); err != nil {
			return nil, err
		}
		// Store the root message's own original too, so a later keyed reply can
		// reconstruct its historical snapshot without copying the whole thread
		// into every reply row (GROVE-181).
		if err := storeAnnotationResponse(tx, "comment_message", messageID, created.Messages[0]); err != nil {
			return nil, err
		}
	}
	if err := queueAnnotationLifecycle(tx, docID, locked.revision, "comment", "created", threadID, annotation.Event{Thread: created}); err != nil {
		return nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	return created, nil
}

// Reply appends a message to a thread and returns the full thread.
func (s *Store) Reply(docID, threadID, actor, body, key string, canComment bool) (*annotation.Thread, error) {
	return s.ReplyWithPolicy(docID, threadID, actor, body, key, canComment, nil)
}

// ReplyWithPolicy is Reply with an optional submission-policy check that runs
// after keyed replay resolution (GROVE-155).
func (s *Store) ReplyWithPolicy(docID, threadID, actor, body, key string, canComment bool, check func() error) (*annotation.Thread, error) {
	if !canComment {
		return nil, annotationDenied("replying requires the commenter role")
	}
	if !s.validID(docID) || !s.validID(threadID) {
		return nil, ErrNotFound
	}
	if !s.validID(actor) || actor == "" {
		return nil, annotationErr(document.CodeInvalidCommand, "a valid actor is required")
	}
	normalized, err := annotation.NormalizeBody(body)
	if err != nil {
		return nil, err
	}
	fp := annotationFingerprint("reply", threadID, actor, normalized)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locked, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	if _, err := scanThread(tx.QueryRow("SELECT "+threadColumns+" FROM comment_thread WHERE id=? AND document_id=?", threadID, docID)); errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if id, response, replayed, err := replayAnnotation(tx, "comment_message", docID, key, fp); err != nil {
		return nil, err
	} else if replayed {
		if response.Valid {
			return s.reconstructReplySnapshot(tx, docID, threadID, id)
		}
		return s.threadWithMessages(tx, docID, threadID)
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	sequence, err := advanceMessageSequence(tx, threadID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	messageID := s.nextID()
	if _, err := tx.Exec(`INSERT INTO comment_message (id,thread_id,document_id,tenant_id,author_id,created_at,body,deleted,version,idempotency_key,request_hash,created_sequence)
		VALUES (?,?,?,?,?,?,?,0,1,?,?,?)`,
		messageID, threadID, docID, locked.tenantID, actor, now, normalized, nullableKey(key), fp, sequence); err != nil {
		return nil, err
	}
	replied, err := s.threadWithMessages(tx, docID, threadID)
	if err != nil {
		return nil, err
	}
	if key != "" {
		newMsg, err := s.loadMessageTx(tx, docID, threadID, messageID)
		if err != nil {
			return nil, err
		}
		wrapper := *replied
		wrapper.Messages = nil
		rs := replySnapshot{Thread: wrapper, Reply: *newMsg, Sequence: sequence}
		if err := storeAnnotationResponse(tx, "comment_message", messageID, rs); err != nil {
			return nil, err
		}
	}
	if err := queueAnnotationLifecycle(tx, docID, locked.revision, "comment", "replied", threadID, annotation.Event{Thread: replied}); err != nil {
		return nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	return replied, nil
}

// EditMessage replaces a live message body under CAS. On a stale baseVersion it
// returns the current thread with a conflict error so the client can refetch.
func (s *Store) EditMessage(docID, threadID, messageID, actor, body string, baseVersion int64, canComment bool) (*annotation.Thread, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locked, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	m, err := s.loadMessageTx(tx, docID, threadID, messageID)
	if err != nil {
		return nil, err
	}
	normalized, err := annotation.ValidateEdit(m, actor, canComment, baseVersion, body)
	if err != nil {
		return s.conflictThread(tx, docID, threadID, err)
	}
	if err := saveMessageHistory(tx, threadID, messageID, m.Body); err != nil {
		return nil, err
	}
	res, err := tx.Exec(`UPDATE comment_message SET body=?, edited_at=?, version=version+1 WHERE id=? AND version=?`,
		normalized, time.Now(), messageID, baseVersion)
	if err != nil {
		return nil, err
	}
	if err := requireOneRow(res); err != nil {
		return s.conflictThread(tx, docID, threadID, err)
	}
	return s.commitThreadEvent(tx, locked, threadID, "edited")
}

// DeleteMessage tombstones a live message under CAS, preserving reply order.
func (s *Store) DeleteMessage(docID, threadID, messageID, actor string, baseVersion int64, canComment bool) (*annotation.Thread, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locked, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	m, err := s.loadMessageTx(tx, docID, threadID, messageID)
	if err != nil {
		return nil, err
	}
	if err := annotation.ValidateDelete(m, actor, canComment, baseVersion); err != nil {
		return s.conflictThread(tx, docID, threadID, err)
	}
	if err := saveMessageHistory(tx, threadID, messageID, ""); err != nil {
		return nil, err
	}
	res, err := tx.Exec(`UPDATE comment_message SET body='', deleted=1, version=version+1 WHERE id=? AND version=?`, messageID, baseVersion)
	if err != nil {
		return nil, err
	}
	if err := requireOneRow(res); err != nil {
		return s.conflictThread(tx, docID, threadID, err)
	}
	return s.commitThreadEvent(tx, locked, threadID, "deleted")
}

// ResolveThread marks a thread resolved under CAS; resolved threads stay readable.
func (s *Store) ResolveThread(docID, threadID, actor string, baseVersion int64, canWrite bool) (*annotation.Thread, error) {
	return s.setThreadResolved(docID, threadID, actor, baseVersion, canWrite, true)
}

// ReopenThread reverses resolution under CAS.
func (s *Store) ReopenThread(docID, threadID, actor string, baseVersion int64, canWrite bool) (*annotation.Thread, error) {
	return s.setThreadResolved(docID, threadID, actor, baseVersion, canWrite, false)
}

func (s *Store) setThreadResolved(docID, threadID, actor string, baseVersion int64, canWrite, resolved bool) (*annotation.Thread, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locked, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	t, err := scanThread(tx.QueryRow("SELECT "+threadColumns+" FROM comment_thread WHERE id=? AND document_id=?", threadID, docID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if resolved {
		err = annotation.ValidateResolve(t, actor, canWrite, baseVersion)
	} else {
		err = annotation.ValidateReopen(t, actor, canWrite, baseVersion)
	}
	if err != nil {
		return s.conflictThread(tx, docID, threadID, err)
	}
	now := time.Now()
	var res sql.Result
	action := "reopened"
	if resolved {
		action = "resolved"
		res, err = tx.Exec(`UPDATE comment_thread SET resolved=1, resolved_by=?, resolved_at=?, version=version+1 WHERE id=? AND version=?`,
			actor, now, threadID, baseVersion)
	} else {
		res, err = tx.Exec(`UPDATE comment_thread SET resolved=0, resolved_by=NULL, resolved_at=NULL, version=version+1 WHERE id=? AND version=?`,
			threadID, baseVersion)
	}
	if err != nil {
		return nil, err
	}
	if err := requireOneRow(res); err != nil {
		return s.conflictThread(tx, docID, threadID, err)
	}
	return s.commitThreadEvent(tx, locked, threadID, action)
}

func (s *Store) commitThreadEvent(tx *storeTx, head commandHead, threadID, action string) (*annotation.Thread, error) {
	thread, err := s.threadWithMessages(tx, head.documentID, threadID)
	if err != nil {
		return nil, err
	}
	if err := queueAnnotationLifecycle(tx, head.documentID, head.revision, "comment", action, threadID, annotation.Event{Thread: thread}); err != nil {
		return nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	return thread, nil
}

// GetThread reads a thread with its messages.
func (s *Store) GetThread(docID, threadID string) (*annotation.Thread, error) {
	if !s.validID(docID) || !s.validID(threadID) {
		return nil, ErrNotFound
	}
	return s.threadWithMessages(s.db, docID, threadID)
}

// ListThreads reads threads filtered by status ("open", "resolved", or "all").
func (s *Store) ListThreads(docID, status string) ([]annotation.Thread, error) {
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	query := "SELECT " + threadColumns + " FROM comment_thread WHERE document_id=?"
	args := []any{docID}
	switch status {
	case "open":
		query += " AND resolved=0"
	case "resolved":
		query += " AND resolved=1"
	case "", "all":
	default:
		return nil, annotationErr(document.CodeInvalidCommand, "unknown thread status filter")
	}
	rows, err := s.db.Query(query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []annotation.Thread
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		msgs, err := s.loadMessages(s.db, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Messages = msgs
	}
	return out, nil
}

func (s *Store) loadMessageTx(tx *storeTx, docID, threadID, messageID string) (*annotation.Message, error) {
	m, err := scanMessage(tx.QueryRow("SELECT "+messageColumns+" FROM comment_message WHERE id=? AND thread_id=? AND document_id=?", messageID, threadID, docID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return m, err
}

// conflictThread returns the current thread alongside a lifecycle error so the
// service can hand the client the entity to refetch. Permission and validation
// errors carry no entity.
func (s *Store) conflictThread(tx *storeTx, docID, threadID string, cause error) (*annotation.Thread, error) {
	var de *document.Error
	if errors.As(cause, &de) && de.Code == annotation.CodeConflict {
		if t, err := s.threadWithMessages(tx, docID, threadID); err == nil {
			return t, cause
		}
	}
	return nil, cause
}

// ---- suggestions ----

// ProposeSuggestion stores a held intent: one command plus its authoring
// revision. The command is validated against that revision; acceptance later
// rebases it through the ordinary command path at the current head.
func (s *Store) ProposeSuggestion(docID, actor string, cmd document.Command, baseRevision int64, key string, canWrite bool) (*annotation.Suggestion, error) {
	return s.ProposeSuggestionWithPolicy(docID, actor, cmd, baseRevision, key, canWrite, nil)
}

// ProposeSuggestionWithPolicy is ProposeSuggestion with an optional
// submission-policy check that runs after keyed replay resolution (GROVE-155).
// A non-nil check marks the agent/service submission path: terminal execution
// conflicts are persisted and replayed under the original key (GROVE-210).
func (s *Store) ProposeSuggestionWithPolicy(docID, actor string, cmd document.Command, baseRevision int64, key string, canWrite bool, check func() error) (*annotation.Suggestion, error) {
	if !canWrite {
		return nil, annotationDenied("proposing a suggestion requires write access")
	}
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	if !s.validID(actor) || actor == "" {
		return nil, annotationErr(document.CodeInvalidCommand, "a valid actor is required")
	}
	if baseRevision < 1 {
		return nil, annotationErr(document.CodeInvalidCommand, "a positive base revision is required")
	}
	payload, err := json.Marshal(cmd)
	if err != nil {
		return nil, err
	}
	// Bind the key to the authoring revision as well as the command: the same
	// command proposed against a different revision is a different request, so a
	// reused key must mismatch rather than replay (GROVE-174).
	fp := annotationFingerprint("suggestion", actor, strconv.FormatInt(baseRevision, 10), string(payload))
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locked, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	legacyFP := annotationFingerprint("suggestion", actor, string(payload))
	replayID, response, replayed, replayErr := replaySuggestion(tx, docID, key, fp, legacyFP, baseRevision)
	if replayed {
		if response.Valid {
			var sg annotation.Suggestion
			if err := json.Unmarshal([]byte(response.String), &sg); err != nil {
				return nil, err
			}
			return &sg, nil
		}
		return s.getSuggestionTx(tx, docID, replayID)
	}
	if err := replayAnnotationConflict(tx, docID, "suggestion", key, fp, replayErr); err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	if baseRevision > locked.revision {
		return nil, s.failKeyedAnnotation(tx, locked, "suggestion", key, fp, check, annotationConflict("base revision is ahead of the current head"))
	}
	_, base, err := loadRevision(tx, docID, baseRevision)
	if err != nil {
		return nil, err
	}
	if err := annotation.ValidatePropose(cmd, base); err != nil {
		return nil, s.failKeyedAnnotation(tx, locked, "suggestion", key, fp, check, err)
	}
	anchor := annotation.AnchorFromCommand(cmd, base)
	// The display anchor is authored against baseRevision; bring it forward to the
	// locked head through the accepted transitions so it is valid where the editor
	// will render it. The held command and base revision stay intact for acceptance
	// (GROVE-172). An orphan freezes at the last valid range; an intervening restore
	// or log gap is a typed conflict.
	anchor, orphaned, err := bringAnchorForward(tx, docID, baseRevision, locked.revision, base, anchor)
	if err != nil {
		if errors.Is(err, collaboration.ErrConflict) {
			return nil, s.failKeyedAnnotation(tx, locked, "suggestion", key, fp, check, annotationConflict("suggestion anchor no longer applies at the current head"))
		}
		return nil, err
	}
	now := time.Now()
	id := s.nextID()
	if _, err := tx.Exec(`INSERT INTO suggestion (id,document_id,tenant_id,command,base_revision,anchor,orphaned,status,author_id,created_at,version,idempotency_key,request_hash)
		VALUES (?,?,?,?,?,?,?,'open',?,?,1,?,?)`,
		id, docID, locked.tenantID, string(payload), baseRevision, marshalAnchor(anchor), b2i(orphaned), actor, now, nullableKey(key), fp); err != nil {
		return nil, err
	}
	proposed, err := s.getSuggestionTx(tx, docID, id)
	if err != nil {
		return nil, err
	}
	if key != "" {
		if err := storeAnnotationResponse(tx, "suggestion", id, proposed); err != nil {
			return nil, err
		}
	}
	if err := queueAnnotationLifecycle(tx, docID, locked.revision, "suggestion", "proposed", id, annotation.Event{Suggestion: proposed}); err != nil {
		return nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	return proposed, nil
}

// GetSuggestion reads one suggestion.
func (s *Store) GetSuggestion(docID, id string) (*annotation.Suggestion, error) {
	if !s.validID(docID) || !s.validID(id) {
		return nil, ErrNotFound
	}
	sg, err := scanSuggestion(s.db.QueryRow("SELECT "+suggestionColumns+" FROM suggestion WHERE id=? AND document_id=?", id, docID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sg, err
}

func (s *Store) getSuggestionTx(tx *storeTx, docID, id string) (*annotation.Suggestion, error) {
	sg, err := scanSuggestion(tx.QueryRow("SELECT "+suggestionColumns+" FROM suggestion WHERE id=? AND document_id=?", id, docID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sg, err
}

// ListSuggestions reads suggestions filtered by status.
func (s *Store) ListSuggestions(docID, status string) ([]annotation.Suggestion, error) {
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	query := "SELECT " + suggestionColumns + " FROM suggestion WHERE document_id=?"
	args := []any{docID}
	switch status {
	case annotation.StatusOpen, annotation.StatusAccepted, annotation.StatusRejected, annotation.StatusWithdrawn:
		query += " AND status=?"
		args = append(args, status)
	case "", "all":
	default:
		return nil, annotationErr(document.CodeInvalidCommand, "unknown suggestion status filter")
	}
	rows, err := s.db.Query(query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []annotation.Suggestion
	for rows.Next() {
		sg, err := scanSuggestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sg)
	}
	return out, rows.Err()
}

// AcceptSuggestion runs the held command through the ordinary command path at
// the current head, atomically with the status transition. The resulting
// operation records the acceptor; the row keeps the author. An unresolvable
// rebase conflict leaves the suggestion open and returns the current entity.
func (s *Store) AcceptSuggestion(docID, id, actor string, baseVersion int64, canWrite bool) (*annotation.Suggestion, *SubmitResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	locked, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, nil, err
	}
	sg, err := s.getSuggestionTx(tx, docID, id)
	if err != nil {
		return nil, nil, err
	}
	fail := func(cause error) (*annotation.Suggestion, *SubmitResult, error) {
		current, err := s.conflictSuggestion(tx, docID, id, cause)
		return current, nil, err
	}
	if err := annotation.ValidateDecision(sg, annotation.DecisionAccept, actor, canWrite, baseVersion); err != nil {
		return fail(err)
	}
	head := locked.revision
	cmd := sg.Command
	if sg.BaseRevision != head {
		cmd, err = rebaseCommand(tx, docID, sg.BaseRevision, head, cmd)
		if err != nil {
			return fail(annotationConflict("suggestion no longer applies at the current head"))
		}
	}
	baseID, base, err := loadRevision(tx, docID, head)
	if err != nil {
		return nil, nil, err
	}
	if err := collaboration.ValidateTarget(cmd, base); err != nil {
		return fail(annotationConflict("suggestion target is no longer valid"))
	}
	result, err := document.Apply(base, cmd)
	if err != nil {
		return fail(annotationConflict("suggestion no longer applies at the current head"))
	}
	if err := document.Validate(result); err != nil {
		return fail(annotationConflict("suggestion no longer applies at the current head"))
	}
	// The revision source follows the accepting principal: agent and service
	// acceptances are agent writes, human acceptances are editor writes
	// (GROVE-211). The acceptor stays the revision author either way.
	source := "editor"
	var kind string
	switch err := tx.QueryRow("SELECT kind FROM principal WHERE id=? AND disabled_at IS NULL", actor).Scan(&kind); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, nil, err
	}
	if kind == "agent" || kind == "service" {
		source = "agent"
	}
	written, _, err := s.writeCommand(tx, commandWrite{
		head: locked, baseID: baseID, actor: actor, source: source, command: cmd, snapshot: result,
	})
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	res, err := tx.Exec(`UPDATE suggestion SET status='accepted', decided_by=?, decided_at=?, result_revision=?, version=version+1 WHERE id=? AND version=?`,
		actor, now, written.Revision, id, baseVersion)
	if err != nil {
		return nil, nil, err
	}
	if err := requireOneRow(res); err != nil {
		return fail(err)
	}
	updated, err := s.getSuggestionTx(tx, docID, id)
	if err != nil {
		return nil, nil, err
	}
	if err := queueAnnotationLifecycle(tx, docID, written.Revision, "suggestion", "accepted", id, annotation.Event{Suggestion: updated}); err != nil {
		return nil, nil, err
	}
	if err := s.transformOpenAnnotations(tx, locked, base, result, cmd); err != nil {
		return nil, nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, nil, err
	}
	return updated, written, nil
}

// RejectSuggestion is a status transition only; the held command is never applied.
func (s *Store) RejectSuggestion(docID, id, actor string, baseVersion int64, canWrite bool) (*annotation.Suggestion, error) {
	return s.decideSuggestion(docID, id, actor, baseVersion, canWrite, annotation.DecisionReject, annotation.StatusRejected)
}

// WithdrawSuggestion is the author's own status transition on an open suggestion.
func (s *Store) WithdrawSuggestion(docID, id, actor string, baseVersion int64, canWrite bool) (*annotation.Suggestion, error) {
	return s.decideSuggestion(docID, id, actor, baseVersion, canWrite, annotation.DecisionWithdraw, annotation.StatusWithdrawn)
}

func (s *Store) decideSuggestion(docID, id, actor string, baseVersion int64, canWrite bool, decision annotation.Decision, status string) (*annotation.Suggestion, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	locked, err := lockCommandHead(tx, docID)
	if err != nil {
		return nil, err
	}
	sg, err := s.getSuggestionTx(tx, docID, id)
	if err != nil {
		return nil, err
	}
	if err := annotation.ValidateDecision(sg, decision, actor, canWrite, baseVersion); err != nil {
		return s.conflictSuggestion(tx, docID, id, err)
	}
	res, err := tx.Exec(`UPDATE suggestion SET status=?, decided_by=?, decided_at=?, version=version+1 WHERE id=? AND version=?`,
		status, actor, time.Now(), id, baseVersion)
	if err != nil {
		return nil, err
	}
	if err := requireOneRow(res); err != nil {
		return s.conflictSuggestion(tx, docID, id, err)
	}
	updated, err := s.getSuggestionTx(tx, docID, id)
	if err != nil {
		return nil, err
	}
	if err := queueAnnotationLifecycle(tx, docID, locked.revision, "suggestion", status, id, annotation.Event{Suggestion: updated}); err != nil {
		return nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *Store) conflictSuggestion(tx *storeTx, docID, id string, cause error) (*annotation.Suggestion, error) {
	var de *document.Error
	if errors.As(cause, &de) && de.Code == annotation.CodeConflict {
		if sg, err := s.getSuggestionTx(tx, docID, id); err == nil {
			return sg, cause
		}
	}
	return nil, cause
}

// ---- eager anchor transformation ----

// transformOpenAnnotations follows every live anchored thread and open
// suggestion through one accepted content transition, inside the same
// transaction that accepts the command. Orphaned anchors freeze; document-level
// annotations are untouched. Orphan rows are preserved, never auto-deleted.
func (s *Store) transformOpenAnnotations(tx *storeTx, head commandHead, before, after *document.Envelope, cmd document.Command) error {
	transitions := []collaboration.Transition{{Before: before, After: after, Command: cmd}}

	type anchoredRow struct {
		id     string
		anchor annotation.Anchor
	}
	collect := func(query string) ([]anchoredRow, error) {
		rows, err := tx.Query(query, head.documentID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []anchoredRow
		for rows.Next() {
			var id, anchorStr string
			if err := rows.Scan(&id, &anchorStr); err != nil {
				return nil, err
			}
			a := unmarshalAnchor(sql.NullString{String: anchorStr, Valid: true})
			if a == nil {
				continue
			}
			out = append(out, anchoredRow{id: id, anchor: *a})
		}
		return out, rows.Err()
	}

	threads, err := collect(`SELECT id, anchor FROM comment_thread WHERE document_id=? AND orphaned=0 AND anchor IS NOT NULL`)
	if err != nil {
		return err
	}
	for _, r := range threads {
		t := &annotation.Thread{Anchor: &r.anchor}
		changed, err := annotation.TransformThreadAnchor(t, transitions)
		if err != nil {
			return err
		}
		if changed {
			if _, err := tx.Exec(`UPDATE comment_thread SET anchor=?, orphaned=?, anchor_version=anchor_version+1 WHERE id=?`, marshalAnchor(t.Anchor), b2i(t.Orphaned), r.id); err != nil {
				return err
			}
			if err := queueAnnotationEvent(tx, head.documentID, head.revision+1, "comment", "anchored", r.id, "{}"); err != nil {
				return err
			}
		}
	}

	suggestions, err := collect(`SELECT id, anchor FROM suggestion WHERE document_id=? AND status='open' AND orphaned=0 AND anchor IS NOT NULL`)
	if err != nil {
		return err
	}
	for _, r := range suggestions {
		sg := &annotation.Suggestion{Anchor: &r.anchor}
		changed, err := annotation.TransformSuggestionAnchor(sg, transitions)
		if err != nil {
			return err
		}
		if changed {
			if _, err := tx.Exec(`UPDATE suggestion SET anchor=?, orphaned=?, anchor_version=anchor_version+1 WHERE id=?`, marshalAnchor(sg.Anchor), b2i(sg.Orphaned), r.id); err != nil {
				return err
			}
			if err := queueAnnotationEvent(tx, head.documentID, head.revision+1, "suggestion", "anchored", r.id, "{}"); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- small helpers ----

// bringAnchorForward follows a display anchor from its authoring revision to the
// locked head through the accepted transitions, mirroring rebaseCommand's walk.
// The held command and base revision are never rewritten here. An intervening
// restore or a gap in the committed log conflicts; once an anchor orphans it
// freezes at its last valid range and ignores the remaining transitions
// (GROVE-172). before is the authoring-revision snapshot.
func bringAnchorForward(tx *storeTx, docID string, baseRevision, head int64, before *document.Envelope, anchor *annotation.Anchor) (*annotation.Anchor, bool, error) {
	if anchor == nil || baseRevision == head {
		return anchor, false, nil
	}
	current := *anchor
	orphaned := false
	err := walkCommittedCommands(tx, docID, baseRevision, head, func(snapshot, payload []byte) error {
		if orphaned {
			return nil
		}
		after, err := document.DecodeSnapshot(snapshot)
		if err != nil {
			return err
		}
		var committed document.Command
		if err := json.Unmarshal(payload, &committed); err != nil {
			return err
		}
		if committed.Type == restoreVersionOperation {
			return collaboration.ErrConflict
		}
		next, orph, err := collaboration.TransformAnchor(current, []collaboration.Transition{{Before: before, After: after, Command: committed}})
		if err != nil {
			return err
		}
		current, orphaned = next, orph
		before = after
		return nil
	})
	if err != nil {
		return anchor, false, err
	}
	return &current, orphaned, nil
}

func nullableKey(key string) any {
	if key == "" {
		return nil
	}
	return key
}

func marshalAnchorString(a *annotation.Anchor) string {
	if a == nil {
		return ""
	}
	b, _ := json.Marshal(a)
	return string(b)
}

func requireOneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return annotationConflict("entity version changed concurrently")
	}
	return nil
}
