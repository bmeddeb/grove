package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/canonical"
	"github.com/bmeddeb/grove/core/collaboration"
	"github.com/bmeddeb/grove/core/workbook"
)

// WorkbookSubmitResult contains the authoritative outcome of an accepted
// workbook command. A replay returns the original revision and hash.
type WorkbookSubmitResult struct {
	Revision int64
	Hash     string
	Snapshot *workbook.Envelope
	Replayed bool
}

// CreateWorkbook saves a normalized workbook and grants its creator ownership
// in the same transaction. Recalculation derives formula values from the input.
func (s *Store) CreateWorkbook(tenantID, creator, title string, metadata map[string]any, env *workbook.Envelope) (*Unit, error) {
	return s.CreateUnit(tenantID, creator, workbook.Kind, title, metadata, env)
}

// ImportWorkbook saves a converted workbook and its owner's grant together.
func (s *Store) ImportWorkbook(tenantID, creator, title string, env *workbook.Envelope) (*Unit, error) {
	return s.createWorkbookUnit(tenantID, creator, title, nil, env, "import")
}

func (s *Store) createWorkbookUnit(tenantID, creator, title string, metadata map[string]any, env *workbook.Envelope, source string) (*Unit, error) {
	current, err := workbook.Apply(env, workbook.Command{Type: workbook.CmdRead})
	if err != nil {
		return nil, err
	}
	data, hash, err := encodeWorkbookSnapshot(current)
	if err != nil {
		return nil, err
	}
	return s.createUnitRecord(tenantID, creator, workbook.Kind, title, metadata, initialSnapshot{
		schema: workbook.SchemaName, version: workbook.SchemaVersion, data: data, hash: hash,
		source: source, grantOwner: true,
	})
}

// WorkbookHead returns the current workbook snapshot and its revision. If
// after is the current revision, it returns a nil snapshot.
func (s *Store) WorkbookHead(id string, after int64) (*workbook.Envelope, int64, error) {
	data, rev, err := s.snapshotHead(id, after, workbook.SchemaName)
	if err != nil || data == nil {
		return nil, rev, err
	}
	env, err := decodeWorkbookSnapshot(data)
	if err != nil {
		return nil, 0, err
	}
	return env, rev, nil
}

// SubmitWorkbookCommand applies intent to the locked head, rebasing eligible
// stale commands. The key permanently identifies the original request and
// outcome for this workbook and actor.
func (s *Store) SubmitWorkbookCommand(id, actor string, baseRev int64, key string, cmd workbook.Command) (*WorkbookSubmitResult, error) {
	if !s.validID(id) {
		return nil, ErrNotFound
	}
	if actor == "" || !s.validID(actor) {
		return nil, &workbook.Error{Code: workbook.CodeInvalidCommand, Message: "a valid command actor is required"}
	}
	if baseRev < 1 || len(key) > 128 || !utf8.ValidString(key) || strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) {
		return nil, &workbook.Error{Code: workbook.CodeInvalidCommand, Message: "a positive base revision and a non-blank key of at most 128 UTF-8 bytes without NUL are required"}
	}
	payload, err := json.Marshal(cmd)
	if err != nil {
		return nil, &workbook.Error{Code: workbook.CodeInvalidValue, Message: "workbook command must be JSON serializable"}
	}
	fingerprint := collaborationFingerprint(baseRev, payload)
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	head, err := lockSnapshotHead(tx, id, workbook.SchemaName)
	if err != nil {
		return nil, err
	}
	res, err := replayWorkbookSubmission(tx, id, actor, key, fingerprint)
	if err != nil || res != nil {
		return res, err
	}

	reject := func(cause error) (*WorkbookSubmitResult, error) {
		var outcome string
		var code, message any
		var validation *workbook.Error
		switch {
		case errors.Is(cause, ErrConflict), errors.Is(cause, collaboration.ErrConflict):
			cause, outcome = ErrConflict, "conflict"
		case errors.As(cause, &validation):
			outcome, code, message = "rejected", validation.Code, validation.Message
		default:
			return nil, cause
		}
		if err := recordCollaboration(tx, id, actor, key, fingerprint, outcome, nil, code, message); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return nil, cause
	}

	if baseRev > head.revision || head.revision-baseRev > maxRebaseRevisions {
		return reject(ErrConflict)
	}
	baseID, base, err := loadWorkbookRevision(tx, id, head.revision)
	if err != nil {
		return nil, err
	}
	if baseRev != head.revision {
		cmd, err = rebaseWorkbookCommand(tx, id, baseRev, head.revision, cmd)
		if err != nil {
			return reject(err)
		}
		payload, err = json.Marshal(cmd)
		if err != nil {
			return nil, err
		}
	}
	result, err := workbook.ApplyStored(base, cmd)
	if err != nil {
		return reject(err)
	}
	if err := validateWorkbookCoordinateChanges(base, result); err != nil {
		return reject(err)
	}
	snapshot, hash, err := encodeWorkbookSnapshot(result)
	if err != nil {
		return reject(err)
	}
	revision, _, err := s.appendCommand(tx, acceptedCommand{
		head: head, baseID: baseID, actor: actor, source: "editor", kind: cmd.Type,
		payload: payload, snapshot: snapshot, hash: hash,
	})
	if err != nil {
		return nil, err
	}
	if err := recordCollaboration(tx, id, actor, key, fingerprint, "accepted", revision, nil, nil); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &WorkbookSubmitResult{Revision: revision, Hash: hash, Snapshot: result}, nil
}

type workbookAddress struct {
	sheetID  string
	row, col int
}

// Only addresses already present at the head can stay outside the shared
// coordinate limit. Canonical JSON may round a newly shifted legacy address.
func validateWorkbookCoordinateChanges(base, result *workbook.Envelope) error {
	legacy := legacyWorkbookAddresses(result)
	if len(legacy) == 0 {
		return nil
	}
	saved := legacyWorkbookAddresses(base)
	for address := range legacy {
		if _, ok := saved[address]; !ok {
			return &workbook.Error{Code: workbook.CodeInvalidOffset, Message: "workbook edit would create an out-of-range cell address"}
		}
	}
	return nil
}

func legacyWorkbookAddresses(env *workbook.Envelope) map[workbookAddress]struct{} {
	var addresses map[workbookAddress]struct{}
	for _, sheet := range env.Content.Sheets {
		for _, cell := range sheet.Cells {
			if workbook.ValidCoordinate(cell.Row) && workbook.ValidCoordinate(cell.Col) {
				continue
			}
			if addresses == nil {
				addresses = make(map[workbookAddress]struct{})
			}
			addresses[workbookAddress{sheet.ID, cell.Row, cell.Col}] = struct{}{}
		}
	}
	return addresses
}

// Both callers supply a freshly normalized and recalculated snapshot.
// Revisions of an existing workbook can retain legacy coordinates.
func encodeWorkbookSnapshot(env *workbook.Envelope) ([]byte, string, error) {
	if err := workbook.ValidateStoredSnapshot(env); err != nil {
		return nil, "", err
	}
	data, err := canonical.CanonicalJSON(env)
	if err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256(data)
	return data, hex.EncodeToString(digest[:]), nil
}

func decodeWorkbookSnapshot(data []byte) (*workbook.Envelope, error) {
	var env workbook.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, &workbook.Error{Code: workbook.CodeInvalidSchema, Message: fmt.Sprintf("decode workbook snapshot: %v", err)}
	}
	if err := workbook.ValidateStoredSnapshot(&env); err != nil {
		return nil, err
	}
	return &env, nil
}

func loadWorkbookRevision(tx *storeTx, id string, revision int64) (string, *workbook.Envelope, error) {
	versionID, data, err := loadRevisionSnapshot(tx, id, revision)
	if err != nil {
		return "", nil, err
	}
	env, err := decodeWorkbookSnapshot(data)
	if err != nil {
		return "", nil, err
	}
	return versionID, env, nil
}

func rebaseWorkbookCommand(tx *storeTx, id string, base, head int64, cmd workbook.Command) (workbook.Command, error) {
	_, before, err := loadWorkbookRevision(tx, id, base)
	if errors.Is(err, sql.ErrNoRows) {
		return cmd, collaboration.ErrConflict
	}
	if err != nil {
		return cmd, err
	}
	err = walkCommittedCommands(tx, id, base, head, func(snapshot, payload []byte) error {
		after, err := decodeWorkbookSnapshot(snapshot)
		if err != nil {
			return err
		}
		var committed workbook.Command
		if err := json.Unmarshal(payload, &committed); err != nil {
			return err
		}
		cmd, err = collaboration.RebaseWorkbook(cmd, []collaboration.WorkbookTransition{{Before: before, After: after, Command: committed}})
		before = after
		return err
	})
	return cmd, err
}

func replayWorkbookSubmission(tx *storeTx, id, actor, key, fingerprint string) (*WorkbookSubmitResult, error) {
	record, err := readCollaborationSubmission(tx, id, actor, key, fingerprint)
	if err != nil || record == nil {
		return nil, err
	}
	if record.rejected {
		return nil, &workbook.Error{Code: record.code, Message: record.message}
	}
	var snapshot string
	res := WorkbookSubmitResult{Revision: record.revision, Replayed: true}
	if err := tx.QueryRow("SELECT content_hash,content_snapshot FROM document_version WHERE document_id=? AND revision=?", id, record.revision).
		Scan(&res.Hash, &snapshot); err != nil {
		return nil, err
	}
	res.Snapshot, err = decodeWorkbookSnapshot([]byte(snapshot))
	if err != nil {
		return nil, err
	}
	return &res, nil
}
