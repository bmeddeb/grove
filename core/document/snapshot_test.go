package document

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
)

func TestEncodeSnapshotHashesNormalizedCanonicalBytes(t *testing.T) {
	env := NewEnvelope()
	p := NewParagraph("p1")
	p.Content = []*Node{NewText("Cafe"), NewText("\u0301")}
	env.Content.Content = []*Node{p}
	env.Metadata = map[string]any{"sample": 1e-5}

	raw, hash, err := EncodeSnapshot(env)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"content":{"content":[{"attrs":{"id":"p1"},"content":[{"text":"Café","type":"text"}],"type":"paragraph"}],"type":"doc"},"metadata":{"sample":0.00001},"schema":"grove.document","schemaVersion":1}`
	if string(raw) != want {
		t.Fatalf("snapshot = %s, want %s", raw, want)
	}
	digest := sha256.Sum256(raw)
	if hash != hex.EncodeToString(digest[:]) {
		t.Fatalf("hash %q does not match the encoded snapshot", hash)
	}
	existingHash, err := ContentHash(env)
	if err != nil || existingHash != hash {
		t.Fatalf("content hash = %q, %v; want %q", existingHash, err, hash)
	}
	if len(p.Content) != 2 || p.Content[0].Text != "Cafe" || p.Content[1].Text != "\u0301" {
		t.Fatalf("snapshot encoding mutated the input: %v", p.Content)
	}
}

func TestDecodeSnapshotPreservesCurrentSchemaOffsets(t *testing.T) {
	raw := []byte(`{"schema":"grove.document","schemaVersion":1,"content":{"type":"doc","content":[{"type":"paragraph","attrs":{"id":"p1"},"content":[{"type":"text","text":"e"},{"type":"text","text":"\u0301"}]}]}}`)
	env, err := DecodeSnapshot(raw)
	if err != nil {
		t.Fatal(err)
	}
	p := env.FindBlock("p1")
	if p == nil || len(p.Content) != 2 || string(p.TextRunes()) != "e\u0301" {
		t.Fatalf("decoded snapshot changed current-schema offsets: %+v", p)
	}
}

func TestDecodeSnapshotAppliesContiguousSyntheticUpcasters(t *testing.T) {
	raw := []byte(`{"schema":"grove.document","schemaVersion":1,"body":"seed"}`)
	saved := bytes.Clone(raw)
	upcasters := map[int]snapshotUpcaster{
		1: func(snapshot json.RawMessage) (json.RawMessage, error) {
			var old struct {
				Body string `json:"body"`
			}
			if err := json.Unmarshal(snapshot, &old); err != nil {
				return nil, err
			}
			// The registry may hand an upcaster mutable scratch storage.
			snapshot[0] = '!'
			return json.Marshal(map[string]any{"schema": SchemaName, "schemaVersion": 2, "text": old.Body + " upgraded"})
		},
		2: func(snapshot json.RawMessage) (json.RawMessage, error) {
			var old struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(snapshot, &old); err != nil {
				return nil, err
			}
			p := NewParagraph("p1")
			p.Content = []*Node{NewText(old.Text)}
			doc := NewEnvelope()
			doc.SchemaVersion = 3
			doc.Content.Content = []*Node{p}
			return json.Marshal(doc)
		},
	}
	env, err := decodeSnapshot(raw, 3, upcasters)
	if err != nil {
		t.Fatal(err)
	}
	if env.SchemaVersion != 3 || string(env.FindBlock("p1").TextRunes()) != "seed upgraded" {
		t.Fatalf("unexpected materialization: %+v", env)
	}
	if !bytes.Equal(raw, saved) {
		t.Fatalf("upcasting changed original snapshot: %s", raw)
	}
}

func TestDecodeSnapshotRejectsInvalidSchemaAndUpcasters(t *testing.T) {
	const base = `{"schema":"grove.document","schemaVersion":1,"content":{"type":"doc"}}`
	for _, tc := range []struct {
		name     string
		data     string
		version  int
		upcaster snapshotUpcaster
	}{
		{"malformed JSON", "{", 1, nil},
		{"unknown schema", `{"schema":"grove.workbook","schemaVersion":1}`, 1, nil},
		{"missing version", `{"schema":"grove.document"}`, 1, nil},
		{"unpublished zero version", `{"schema":"grove.document","schemaVersion":0}`, 1, nil},
		{"future version", `{"schema":"grove.document","schemaVersion":2}`, 1, nil},
		{"missing step", base, 2, nil},
		{"failed step", base, 2, func(json.RawMessage) (json.RawMessage, error) {
			return nil, errors.New("synthetic failure")
		}},
		{"non advancing step", base, 2, func(snapshot json.RawMessage) (json.RawMessage, error) {
			return snapshot, nil
		}},
		{"skipped version", base, 3, func(json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"schema":"grove.document","schemaVersion":3,"content":{"type":"doc"}}`), nil
		}},
		{"changed schema family", base, 2, func(json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"schema":"grove.workbook","schemaVersion":2}`), nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeSnapshot([]byte(tc.data), tc.version, map[int]snapshotUpcaster{1: tc.upcaster})
			var invalid *Error
			if !errors.As(err, &invalid) || invalid.Code != CodeInvalidSchema {
				t.Fatalf("decode error = %v, want %s", err, CodeInvalidSchema)
			}
		})
	}
	_, err := DecodeSnapshot([]byte(`{"schema":"grove.document","schemaVersion":1,"content":{"type":"workbook"}}`))
	var invalid *Error
	if !errors.As(err, &invalid) || invalid.Code != CodeInvalidSchema {
		t.Fatalf("invalid current content error = %v, want %s", err, CodeInvalidSchema)
	}
}
