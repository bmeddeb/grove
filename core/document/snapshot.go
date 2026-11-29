package document

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// EncodeSnapshot serializes a normalized copy of the current document schema
// with JCS. It hashes the exact bytes it returns for immutable storage.
func EncodeSnapshot(env *Envelope) (snapshot []byte, hash string, err error) {
	return encodeSnapshot(env, false)
}

// EncodeNewSnapshot applies the content allowlist at document creation and
// import. Existing revision reads and edits use the persisted v1 contract.
func EncodeNewSnapshot(env *Envelope) (snapshot []byte, hash string, err error) {
	return encodeSnapshot(env, true)
}

func encodeSnapshot(env *Envelope, authored bool) (snapshot []byte, hash string, err error) {
	if err := Validate(env); err != nil {
		return nil, "", err
	}
	if authored {
		if err := validateAuthoredNode(env.Content); err != nil {
			return nil, "", err
		}
	}
	normalized := env.Clone()
	Normalize(normalized)
	snapshot, err = CanonicalJSON(normalized)
	if err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256(snapshot)
	return snapshot, hex.EncodeToString(digest[:]), nil
}

type snapshotUpcaster func(json.RawMessage) (json.RawMessage, error)

// DecodeSnapshot materializes stored JSON at the current document schema. A
// version upgrade changes only this in-memory view, leaving the stored revision
// and its published hash intact. Current-version offsets remain unchanged.
func DecodeSnapshot(snapshot []byte) (*Envelope, error) {
	// Register each published upgrade by the version it consumes. Version 1
	// is the first published schema, so there are no production steps yet.
	upcasters := map[int]snapshotUpcaster{}
	env, err := decodeSnapshot(snapshot, SchemaVersion, upcasters)
	if err != nil {
		return nil, err
	}
	if err := Validate(env); err != nil {
		return nil, err
	}
	return env, nil
}

func decodeSnapshot(snapshot []byte, currentVersion int, upcasters map[int]snapshotUpcaster) (*Envelope, error) {
	version, err := snapshotVersion(snapshot)
	if err != nil {
		return nil, err
	}
	if version > currentVersion {
		return nil, errf(CodeInvalidSchema, "unsupported snapshot schemaVersion %d", version)
	}
	if version < currentVersion {
		snapshot = bytes.Clone(snapshot)
	}
	for version < currentVersion {
		step := upcasters[version]
		if step == nil {
			return nil, errf(CodeInvalidSchema, "no snapshot upcaster from schemaVersion %d", version)
		}
		snapshot, err = step(snapshot)
		if err != nil {
			return nil, errf(CodeInvalidSchema, "upcast snapshot schemaVersion %d: %v", version, err)
		}
		next, err := snapshotVersion(snapshot)
		if err != nil {
			return nil, err
		}
		if next != version+1 {
			return nil, errf(CodeInvalidSchema, "snapshot upcaster from schemaVersion %d produced schemaVersion %d", version, next)
		}
		version = next
	}

	var env Envelope
	if err := json.Unmarshal(snapshot, &env); err != nil {
		return nil, errf(CodeInvalidSchema, "decode document snapshot: %v", err)
	}
	return &env, nil
}

func snapshotVersion(snapshot []byte) (int, error) {
	var header struct {
		Schema  string `json:"schema"`
		Version int    `json:"schemaVersion"`
	}
	if err := json.Unmarshal(snapshot, &header); err != nil {
		return 0, errf(CodeInvalidSchema, "decode snapshot schema: %v", err)
	}
	if header.Schema != SchemaName {
		return 0, errf(CodeInvalidSchema, "snapshot schema must be %q, got %q", SchemaName, header.Schema)
	}
	if header.Version < 1 {
		return 0, errf(CodeInvalidSchema, "invalid snapshot schemaVersion %d", header.Version)
	}
	return header.Version, nil
}
