package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/bmeddeb/grove/core/collaboration"
	"github.com/bmeddeb/grove/core/document"
)

const maxRebaseRevisions = 128

type documentCommandMode uint8

const (
	legacyDocumentCommand documentCommandMode = iota
	collaborativeDocumentCommand
	reviewedDocumentCommand
)

// SubmitCommand executes a command against the requested head. Existing HTTP
// callers retain their strict revision and idempotency semantics.
func (s *Store) SubmitCommand(docID, actor string, baseRevision int64, key string, cmd document.Command) (*SubmitResult, error) {
	return s.submit(docID, actor, baseRevision, key, cmd, legacyDocumentCommand, nil)
}

// SubmitCollaborativeCommand rebases eligible stale commands. Each key belongs
// to an actor and document and can identify only one original request.
func (s *Store) SubmitCollaborativeCommand(docID, actor string, baseRevision int64, key string, cmd document.Command) (*SubmitResult, error) {
	return s.SubmitCollaborativeCommandWithPolicy(docID, actor, baseRevision, key, cmd, nil)
}

// SubmitCollaborativeCommandWithPolicy applies the ingress policy only to a
// fresh request. A matching retry returns its recorded result.
func (s *Store) SubmitCollaborativeCommandWithPolicy(docID, actor string, baseRevision int64, key string, cmd document.Command, policy func() error) (*SubmitResult, error) {
	return s.submit(docID, actor, baseRevision, key, cmd, collaborativeDocumentCommand, policy)
}

// SubmitReviewedCommand commits a resolution only at the revision the editor reviewed.
// Replays still return the recorded result after the head advances.
func (s *Store) SubmitReviewedCommand(docID, actor string, baseRevision int64, key string, cmd document.Command, policy func() error) (*SubmitResult, error) {
	return s.submit(docID, actor, baseRevision, key, cmd, reviewedDocumentCommand, policy)
}

func (s *Store) submit(docID, actor string, baseRevision int64, key string, cmd document.Command, mode documentCommandMode, policy func() error) (*SubmitResult, error) {
	collaborative := mode != legacyDocumentCommand
	if collaborative && (key == "" || len(key) > 128 || baseRevision < 1) {
		return nil, &document.Error{Code: document.CodeInvalidCommand, Message: "a positive base revision and a key of 1 to 128 bytes are required"}
	}
	if !s.validID(docID) {
		return nil, ErrNotFound
	}
	if !s.validID(actor) || actor == "" {
		return nil, &document.Error{Code: document.CodeInvalidCommand, Message: "a valid command actor is required"}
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
	head := locked.revision

	fingerprint := ""
	if collaborative {
		payload, err := json.Marshal(cmd)
		if err != nil {
			return nil, err
		}
		if mode == reviewedDocumentCommand {
			payload = append([]byte("resolve:"), payload...)
		}
		fingerprint = collaborationFingerprint(baseRevision, payload)
		replayed, err := replayCollaboration(tx, docID, actor, key, fingerprint)
		if err != nil {
			return nil, err
		}
		if replayed != nil {
			if isTextEdit(cmd) {
				replayed.TextEdit, err = replayAcceptedTextEdit(tx, docID, replayed.Revision)
				if err != nil {
					return nil, err
				}
			}
			return replayed, nil
		}
		if policy != nil {
			if err := policy(); err != nil {
				return nil, err
			}
		}
	} else if key != "" {
		replayed, err := replayCommand(tx, docID, key)
		if err != nil || replayed != nil {
			return replayed, err
		}
	}

	reject := func(cause error) (*SubmitResult, error) {
		var outcome string
		var code, message any
		var validation *document.Error
		switch {
		case errors.Is(cause, ErrConflict), errors.Is(cause, collaboration.ErrConflict):
			cause, outcome = ErrConflict, "conflict"
		case errors.As(cause, &validation):
			outcome, code, message = "rejected", validation.Code, validation.Message
		default:
			return nil, cause
		}
		if collaborative {
			if err := recordCollaboration(tx, docID, actor, key, fingerprint, outcome, nil, code, message); err != nil {
				return nil, err
			}
		} else if key != "" {
			rejected := commandRejection{BaseRevision: baseRevision, Command: cmd, Outcome: outcome}
			if validation != nil {
				rejected.Code, rejected.Message = validation.Code, validation.Message
			}
			if err := s.recordCommandRejection(tx, locked, actor, key, rejected); err != nil {
				return nil, err
			}
		} else {
			return nil, cause
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, cause
	}

	if baseRevision != head && (mode != collaborativeDocumentCommand || baseRevision > head || head-baseRevision > maxRebaseRevisions) {
		return reject(ErrConflict)
	}
	baseID, base, err := loadRevision(tx, docID, head)
	if err != nil {
		return nil, err
	}
	if collaborative {
		if baseRevision != head {
			cmd, err = rebaseCommand(tx, docID, baseRevision, head, cmd)
			if err != nil {
				return reject(err)
			}
		}
		if err := collaboration.ValidateTarget(cmd, base); err != nil {
			return reject(err)
		}
	}
	result, err := document.Apply(base, cmd)
	if err != nil {
		return reject(err)
	}
	if collaborative {
		if err := document.Validate(result); err != nil {
			return reject(err)
		}
	}

	var legacyKey string
	if !collaborative {
		legacyKey = key
	}
	written, _, err := s.writeCommand(tx, commandWrite{
		head: locked, baseID: baseID, actor: actor, source: "editor", key: legacyKey,
		command: cmd, snapshot: result,
	})
	if err != nil {
		var validation *document.Error
		if errors.As(err, &validation) {
			return reject(validation)
		}
		return nil, err
	}
	if collaborative {
		if err := recordCollaboration(tx, docID, actor, key, fingerprint, "accepted", written.Revision, nil, nil); err != nil {
			return nil, err
		}
		written.TextEdit = acceptedTextEdit(cmd, base)
	}
	if err := s.transformOpenAnnotations(tx, locked, base, result, cmd); err != nil {
		return nil, err
	}
	if err := s.commitAnnotationWrite(tx); err != nil {
		return nil, err
	}
	return written, nil
}

func collaborationFingerprint(baseRevision int64, payload []byte) string {
	sum := sha256.Sum256(append([]byte(strconv.FormatInt(baseRevision, 10)+":"), payload...))
	return hex.EncodeToString(sum[:])
}

type commandHead struct {
	documentID string
	tenantID   string
	revision   int64
}

// lockCommandHead serializes command writers per document. SQLite acquires
// the writer lock when opening the transaction.
func lockCommandHead(tx *storeTx, docID string) (commandHead, error) {
	return lockSnapshotHead(tx, docID, document.SchemaName)
}

func lockSnapshotHead(tx *storeTx, docID, schema string) (commandHead, error) {
	query := "SELECT head_revision, tenant_id FROM unit WHERE id=? AND schema_id=? AND deleted_at IS NULL"
	if tx.postgres {
		query += " FOR UPDATE"
	}
	head := commandHead{documentID: docID}
	err := tx.QueryRow(query, docID, schema).Scan(&head.revision, &head.tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return commandHead{}, ErrNotFound
	}
	return head, err
}

type commandWrite struct {
	head     commandHead
	baseID   string
	actor    string
	source   string
	key      string
	command  document.Command
	snapshot *document.Envelope
}

// writeCommand saves the snapshot, operation, and updated head. Its caller
// commits these together with any records specific to its submission path.
// Typed document errors are returned before any writes.
func (s *Store) writeCommand(tx *storeTx, w commandWrite) (*SubmitResult, string, error) {
	snapshot, hash, err := document.EncodeSnapshot(w.snapshot)
	if err != nil {
		return nil, "", err
	}
	payload, err := json.Marshal(w.command)
	if err != nil {
		return nil, "", err
	}
	if w.command.Type == document.CmdInsertImage {
		if err := s.pinImageAsset(tx, w.head.tenantID, w.head.documentID, w.command.AssetID, w.command.NewID); err != nil {
			return nil, "", err
		}
	}
	revision, operationID, err := s.appendCommand(tx, acceptedCommand{
		head: w.head, baseID: w.baseID, actor: w.actor, source: w.source, key: w.key,
		kind: w.command.Type, payload: payload, snapshot: snapshot, hash: hash,
		schemaVersion: w.snapshot.SchemaVersion,
	})
	if err != nil {
		return nil, "", err
	}
	return &SubmitResult{Revision: revision, Hash: hash, Snapshot: w.snapshot}, operationID, nil
}

type acceptedCommand struct {
	head                       commandHead
	baseID, actor, source, key string
	kind                       string
	payload, snapshot          []byte
	hash                       string
	schemaVersion              int // zero preserves the document's existing version
}

// appendCommand records an already validated, canonical change under the
// locked product head. All content types share the same atomic CAS and audit.
func (s *Store) appendCommand(tx *storeTx, w acceptedCommand) (int64, string, error) {
	revision := w.head.revision + 1
	versionID, operationID := s.nextID(), s.nextID()
	now := time.Now()
	if _, err := tx.Exec(`INSERT INTO document_version (id,document_id,tenant_id,revision,parent_version_id,author_id,source,content_snapshot,content_hash,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, versionID, w.head.documentID, w.head.tenantID, revision, w.baseID, w.actor, w.source, string(w.snapshot), w.hash, now); err != nil {
		return 0, "", err
	}
	var key any
	if w.key != "" {
		key = w.key
	}
	if _, err := tx.Exec(`INSERT INTO document_operation (id,document_id,tenant_id,base_version_id,resulting_version_id,actor_id,operation_type,payload,idempotency_key,outcome,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, operationID, w.head.documentID, w.head.tenantID, w.baseID, versionID, w.actor, w.kind, string(w.payload), key, "accepted", now); err != nil {
		return 0, "", err
	}
	updated, err := tx.Exec(`UPDATE unit SET head_revision=?, updated_at=?,
		schema_version=COALESCE(NULLIF(?,0),schema_version) WHERE id=? AND head_revision=?`,
		revision, now, w.schemaVersion, w.head.documentID, w.head.revision)
	if err != nil {
		return 0, "", err
	}
	n, err := updated.RowsAffected()
	if err != nil {
		return 0, "", err
	}
	if n != 1 {
		return 0, "", ErrConflict
	}
	return revision, operationID, nil
}

func loadRevision(tx *storeTx, docID string, revision int64) (string, *document.Envelope, error) {
	id, data, err := loadRevisionSnapshot(tx, docID, revision)
	if err != nil {
		return "", nil, err
	}
	env, err := document.DecodeSnapshot(data)
	if err != nil {
		return "", nil, err
	}
	return id, env, nil
}

func loadRevisionSnapshot(tx *storeTx, docID string, revision int64) (string, []byte, error) {
	var id, snapshot string
	if err := tx.QueryRow("SELECT id, content_snapshot FROM document_version WHERE document_id=? AND revision=?", docID, revision).
		Scan(&id, &snapshot); err != nil {
		return "", nil, err
	}
	return id, []byte(snapshot), nil
}

func rebaseCommand(tx *storeTx, docID string, baseRevision, head int64, cmd document.Command) (document.Command, error) {
	_, before, err := loadRevision(tx, docID, baseRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return cmd, collaboration.ErrConflict
	}
	if err != nil {
		return cmd, err
	}
	err = walkCommittedCommands(tx, docID, baseRevision, head, func(snapshot, payload []byte) error {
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
		cmd, err = collaboration.Rebase(cmd, []collaboration.Transition{{Before: before, After: after, Command: committed}})
		before = after
		return err
	})
	return cmd, err
}

// walkCommittedCommands requires an accepted operation for each intervening
// version, so neither content type can rebase against an incomplete log.
func walkCommittedCommands(tx *storeTx, docID string, baseRevision, head int64, visit func(snapshot, payload []byte) error) error {
	rows, err := tx.Query(`SELECT v.revision, v.content_snapshot, o.payload
		FROM document_version v JOIN document_operation o ON o.resulting_version_id=v.id AND o.document_id=v.document_id
		WHERE v.document_id=? AND v.revision>? AND v.revision<=? AND o.outcome='accepted' ORDER BY v.revision`,
		docID, baseRevision, head)
	if err != nil {
		return err
	}
	defer rows.Close()
	revision := baseRevision
	for rows.Next() {
		var next int64
		var snapshot, payload string
		if err := rows.Scan(&next, &snapshot, &payload); err != nil {
			return err
		}
		if next != revision+1 {
			return collaboration.ErrConflict
		}
		if err := visit([]byte(snapshot), []byte(payload)); err != nil {
			return err
		}
		revision = next
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if revision != head {
		return collaboration.ErrConflict
	}
	return nil
}

func replayCollaboration(tx *storeTx, docID, actor, key, fingerprint string) (*SubmitResult, error) {
	record, err := readCollaborationSubmission(tx, docID, actor, key, fingerprint)
	if err != nil || record == nil {
		return nil, err
	}
	if record.rejected {
		return nil, &document.Error{Code: record.code, Message: record.message}
	}
	return replayVersion(tx.QueryRow("SELECT revision,content_hash,content_snapshot FROM document_version WHERE document_id=? AND revision=?", docID, record.revision))
}

type recordedSubmission struct {
	revision      int64
	rejected      bool
	code, message string
}

func readCollaborationSubmission(tx *storeTx, docID, actor, key, fingerprint string) (*recordedSubmission, error) {
	var storedHash, outcome string
	var revision sql.NullInt64
	var code, message sql.NullString
	err := tx.QueryRow(`SELECT request_hash, outcome, result_revision, error_code, error_message FROM collaboration_submission
		WHERE document_id=? AND actor_id=? AND idempotency_key=?`, docID, actor, key).Scan(&storedHash, &outcome, &revision, &code, &message)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if storedHash != fingerprint {
		return nil, ErrIdempotencyMismatch
	}
	switch outcome {
	case "conflict":
		return nil, ErrConflict
	case "rejected":
		return &recordedSubmission{rejected: true, code: code.String, message: message.String}, nil
	case "accepted":
		if revision.Valid {
			return &recordedSubmission{revision: revision.Int64}, nil
		}
	}
	return nil, errors.New("invalid recorded collaboration outcome")
}

func recordCollaboration(tx *storeTx, docID, actor, key, fingerprint, outcome string, revision, code, message any) error {
	_, err := tx.Exec(`INSERT INTO collaboration_submission (document_id,actor_id,idempotency_key,request_hash,outcome,result_revision,error_code,error_message)
		VALUES (?,?,?,?,?,?,?,?)`, docID, actor, key, fingerprint, outcome, revision, code, message)
	return err
}

type commandRejection struct {
	BaseRevision int64            `json:"baseRevision"`
	Command      document.Command `json:"command"`
	Outcome      string           `json:"outcome"`
	Code         string           `json:"errorCode,omitempty"`
	Message      string           `json:"errorMessage,omitempty"`
}

func (s *Store) recordCommandRejection(tx *storeTx, head commandHead, actor, key string, rejected commandRejection) error {
	payload, err := json.Marshal(rejected)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO document_operation (id, document_id, tenant_id, base_version_id, actor_id, operation_type, payload, idempotency_key, outcome, created_at)
		VALUES (?, ?, ?, (SELECT id FROM document_version WHERE document_id=? AND revision=?), ?, ?, ?, ?, 'rejected', ?)`,
		s.nextID(), head.documentID, head.tenantID, head.documentID, rejected.BaseRevision, actor, rejected.Command.Type, string(payload), key, time.Now())
	return err
}

func replayCommand(tx *storeTx, docID, key string) (*SubmitResult, error) {
	var resultingID sql.NullString
	var outcome, payload string
	err := tx.QueryRow("SELECT resulting_version_id, outcome, payload FROM document_operation WHERE document_id=? AND idempotency_key=?", docID, key).
		Scan(&resultingID, &outcome, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if outcome == "rejected" {
		var rejected commandRejection
		if err := json.Unmarshal([]byte(payload), &rejected); err != nil {
			return nil, err
		}
		if rejected.Outcome == "conflict" {
			return nil, ErrConflict
		}
		return nil, &document.Error{Code: rejected.Code, Message: rejected.Message}
	}
	if !resultingID.Valid {
		return nil, errors.New("missing version for accepted document operation")
	}
	return replayVersion(tx.QueryRow("SELECT revision,content_hash,content_snapshot FROM document_version WHERE id=?", resultingID.String))
}

func replayVersion(row *sql.Row) (*SubmitResult, error) {
	var snapshot string
	res := SubmitResult{Replayed: true}
	if err := row.Scan(&res.Revision, &res.Hash, &snapshot); err != nil {
		return nil, err
	}
	env, err := document.DecodeSnapshot([]byte(snapshot))
	if err != nil {
		return nil, err
	}
	res.Snapshot = env
	return &res, nil
}
