package store

import (
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/bmeddeb/grove/core/document"
)

// AcceptedTextEdit describes the committed text splice and its input block.
// Its target addresses the previous authoritative revision, after any rebase.
type AcceptedTextEdit struct {
	Target document.Target `json:"target"`
	Before *document.Node  `json:"before"`
}

func isTextEdit(cmd document.Command) bool {
	return cmd.Type == document.CmdInsertText || cmd.Type == document.CmdReplaceText
}

func acceptedTextEdit(cmd document.Command, base *document.Envelope) *AcceptedTextEdit {
	if !isTextEdit(cmd) {
		return nil
	}
	block := base.FindBlock(cmd.Target.NodeID)
	if block == nil {
		return nil
	}
	return &AcceptedTextEdit{Target: cmd.Target, Before: block}
}

func replayAcceptedTextEdit(tx *storeTx, docID string, revision int64) (*AcceptedTextEdit, error) {
	var payload, snapshot string
	err := tx.QueryRow(`SELECT o.payload, base.content_snapshot
		FROM document_version v
		JOIN document_operation o ON o.resulting_version_id=v.id AND o.document_id=v.document_id
		JOIN document_version base ON base.id=o.base_version_id AND base.document_id=v.document_id
		WHERE v.document_id=? AND v.revision=? AND o.outcome='accepted'`, docID, revision).Scan(&payload, &snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		// An older receipt without audit data remains replayable without undo.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cmd document.Command
	if err := json.Unmarshal([]byte(payload), &cmd); err != nil {
		return nil, err
	}
	base, err := document.DecodeSnapshot([]byte(snapshot))
	if err != nil {
		return nil, err
	}
	return acceptedTextEdit(cmd, base), nil
}
