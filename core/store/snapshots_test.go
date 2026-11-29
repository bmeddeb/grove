package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	"github.com/bmeddeb/grove/core/document"
)

func snapshotStoreFixture(t *testing.T) (*Store, string, string, *document.Envelope) {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "snapshots.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tenant, err := st.CreateTenant("snapshot tests")
	if err != nil {
		t.Fatal(err)
	}
	actor, err := st.CreatePrincipal("human", "author")
	if err != nil {
		t.Fatal(err)
	}
	env := document.NewEnvelope()
	p := document.NewParagraph("p1")
	p.Content = []*document.Node{document.NewText("Cafe"), document.NewText("\u0301")}
	env.Content.Content = []*document.Node{p}
	env.Metadata = map[string]any{"example": 1e-5}
	return st, tenant, actor, env
}

func TestInitialSnapshotsStoreTheBytesThatWereHashed(t *testing.T) {
	for _, mode := range []string{"create", "import"} {
		t.Run(mode, func(t *testing.T) {
			st, tenant, actor, env := snapshotStoreFixture(t)
			var doc *Document
			var err error
			if mode == "import" {
				doc, err = st.ImportDocument(tenant, actor, mode, env)
			} else {
				doc, err = st.CreateDocument(tenant, actor, "document", mode, nil, env)
			}
			if err != nil {
				t.Fatal(err)
			}
			v, err := st.GetVersion(doc.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(v.Snapshot)
			if v.ContentHash != hex.EncodeToString(digest[:]) {
				t.Fatalf("stored hash %q does not match snapshot bytes %s", v.ContentHash, v.Snapshot)
			}
			if !bytes.Contains(v.Snapshot, []byte(`"text":"Café"`)) || !bytes.Contains(v.Snapshot, []byte(`"example":0.00001`)) {
				t.Fatalf("stored snapshot is missing NFC or JCS text: %s", v.Snapshot)
			}
			head, revision, err := st.HeadSnapshot(doc.ID)
			if err != nil || revision != 1 {
				t.Fatalf("head = %v at %d, %v", head, revision, err)
			}
			if got := string(head.FindBlock("p1").TextRunes()); got != "Café" || len(env.FindBlock("p1").Content) != 2 {
				t.Fatalf("head = %q, original input = %+v", got, env.FindBlock("p1").Content)
			}
		})
	}
}

func TestNewDocumentSnapshotRejectsUnsupportedContent(t *testing.T) {
	st, tenant, actor, env := snapshotStoreFixture(t)
	for _, tc := range []struct {
		name   string
		code   string
		change func(*document.Envelope)
	}{
		{"node attribute", document.CodeInvalidSchema, func(e *document.Envelope) {
			e.FindBlock("p1").Attrs["displayHint"] = "opaque"
		}},
		{"mark attribute", document.CodeInvalidSchema, func(e *document.Envelope) {
			e.FindBlock("p1").Content[0].Marks = []document.Mark{{Type: document.MarkBold, Attrs: map[string]any{"label": "opaque"}}}
		}},
		{"marks on a block", document.CodeInvalidSchema, func(e *document.Envelope) {
			e.FindBlock("p1").Marks = []document.Mark{{Type: document.MarkBold}}
		}},
		{"legacy-only link", document.CodeUnknownMark, func(e *document.Envelope) {
			e.FindBlock("p1").Content[0].Marks = []document.Mark{{Type: document.MarkLink, Attrs: map[string]any{"href": "https:example.test"}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := env.Clone()
			tc.change(input)
			_, err := st.CreateDocument(tenant, actor, "document", "new snapshot", nil, input)
			var invalid *document.Error
			if !errors.As(err, &invalid) || invalid.Code != tc.code {
				t.Fatalf("new document error = %v, want %s", err, tc.code)
			}
		})
	}
}

func TestStoredV1ContentAndRetrySurviveAuthoredPolicies(t *testing.T) {
	st, tenant, actor, env := snapshotStoreFixture(t)
	const href = "https:example.test"
	p := env.FindBlock("p1")
	p.Attrs["displayHint"] = "opaque"
	p.Content[0].Marks = []document.Mark{{Type: document.MarkLink, Attrs: map[string]any{"href": href}}}
	env.Content.Content = append(env.Content.Content, document.NewParagraph("p2"))
	data, hash, err := document.EncodeSnapshot(env)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := st.createSnapshotRecord(tenant, actor, "document", "stored v1", nil, initialSnapshot{
		schema: document.SchemaName, version: document.SchemaVersion, data: data, hash: hash, source: "system",
	})
	if err != nil {
		t.Fatal(err)
	}
	head, revision, err := st.HeadSnapshot(doc.ID)
	if err != nil || revision != 1 {
		t.Fatalf("historical head = %v at %d, %v", head, revision, err)
	}
	block := head.FindBlock("p1")
	if block.Attrs["displayHint"] != "opaque" || block.Content[0].Marks[0].Attrs["href"] != href {
		t.Fatalf("historical fields changed: %+v", block)
	}
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p2"}, Text: "ordinary edit"}
	accepted, err := st.SubmitCollaborativeCommand(doc.ID, actor, 1, "edit", cmd)
	if err != nil {
		t.Fatal(err)
	}
	block = accepted.Snapshot.FindBlock("p1")
	if block.Attrs["displayHint"] != "opaque" || block.Content[0].Marks[0].Attrs["href"] != href {
		t.Fatalf("unrelated edit changed historical fields: %+v", block)
	}
	policyError := errors.New("new submission rejected by ingress policy")
	policy := func() error { return policyError }
	replay, err := st.SubmitCollaborativeCommandWithPolicy(doc.ID, actor, 1, "edit", cmd, policy)
	if err != nil || !replay.Replayed || replay.Revision != accepted.Revision || replay.Hash != accepted.Hash {
		t.Fatalf("matching retry = %+v, %v; want revision %d with same hash", replay, err, accepted.Revision)
	}
	if _, err := st.SubmitCollaborativeCommandWithPolicy(doc.ID, actor, 2, "fresh", cmd, policy); !errors.Is(err, policyError) {
		t.Fatalf("fresh request policy error = %v, want %v", err, policyError)
	}
	stored, err := st.GetVersion(doc.ID, 1)
	if err != nil || stored.ContentHash != hash || !bytes.Equal(stored.Snapshot, data) {
		t.Fatalf("historical bytes or recorded hash changed: %+v, %v", stored, err)
	}
}

func TestMaterializingLegacySnapshotPreservesOffsetsAndHistory(t *testing.T) {
	st, tenant, actor, env := snapshotStoreFixture(t)
	doc, err := st.CreateDocument(tenant, actor, "document", "legacy", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := st.GetVersion(doc.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	// An earlier writer could persist split runs and only normalize for hashing.
	old := []byte(`{"schema":"grove.document","schemaVersion":1, "metadata":{"example":0.00001}, "content":{"type":"doc","content":[{"type":"paragraph","attrs":{"id":"p1"},"content":[{"type":"text","text":"Cafe"},{"type":"text","text":"\u0301"}]}]}}`)
	if _, err := st.db.Exec("UPDATE document_version SET content_snapshot=? WHERE document_id=? AND revision=1", string(old), doc.ID); err != nil {
		t.Fatal(err)
	}
	head, _, err := st.HeadSnapshot(doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if text := head.FindBlock("p1").TextRunes(); len(text) != 5 {
		t.Fatalf("materializing the old head changed code-point offsets: %q", text)
	}
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 5, To: 5}, Text: "!"}
	accepted, err := st.SubmitCommand(doc.ID, actor, 1, "legacy-edit", cmd)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(accepted.Snapshot.FindBlock("p1").TextRunes()); accepted.Revision != 2 || got != "Café!" {
		t.Fatalf("new revision = %d, text = %q", accepted.Revision, got)
	}
	replayed, err := st.SubmitCommand(doc.ID, actor, 1, "legacy-edit", cmd)
	if err != nil || !replayed.Replayed || replayed.Hash != accepted.Hash || replayed.Revision != 2 {
		t.Fatalf("replay = %+v, %v; want stored hash %s", replayed, err, accepted.Hash)
	}
	versions, err := st.ListVersions(doc.ID, 0, 10)
	if err != nil || len(versions) != 2 {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	if !bytes.Equal(versions[0].Snapshot, old) || versions[0].ContentHash != v1.ContentHash {
		t.Fatalf("materialization changed the first stored revision: %+v", versions[0])
	}
	digest := sha256.Sum256(versions[1].Snapshot)
	if versions[1].ContentHash != hex.EncodeToString(digest[:]) {
		t.Fatalf("the new revision hash does not match its stored bytes: %+v", versions[1])
	}
}

func TestCommandRebaseAndReplayCheckSnapshotVersions(t *testing.T) {
	st, tenant, actor, env := snapshotStoreFixture(t)
	doc, err := st.CreateDocument(tenant, actor, "document", "history", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	cmd := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1"}, Text: "new "}
	v2, err := st.SubmitCommand(doc.ID, actor, 1, "v2", cmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SubmitCommand(doc.ID, actor, 2, "v3", cmd); err != nil {
		t.Fatal(err)
	}

	raw, err := document.CanonicalJSON(v2.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	future := bytes.Replace(raw, []byte(`"schemaVersion":1`), []byte(`"schemaVersion":9`), 1)
	if bytes.Equal(raw, future) {
		t.Fatal("test fixture did not change the version")
	}
	if _, err := st.db.Exec("UPDATE document_version SET content_snapshot=? WHERE document_id=? AND revision=2", string(future), doc.ID); err != nil {
		t.Fatal(err)
	}
	_, replayErr := st.SubmitCommand(doc.ID, actor, 1, "v2", cmd)
	_, rebaseErr := st.SubmitCollaborativeCommand(doc.ID, actor, 1, "rebase", cmd)
	for _, err := range []error{replayErr, rebaseErr} {
		var invalid *document.Error
		if !errors.As(err, &invalid) || invalid.Code != document.CodeInvalidSchema {
			t.Fatalf("historical materialization error = %v; want invalid_schema", err)
		}
	}
	rawHistory, err := st.GetVersion(doc.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if rawHistory.ContentHash != v2.Hash || !bytes.Equal(rawHistory.Snapshot, future) {
		t.Fatalf("stored version changed: %+v", rawHistory)
	}
	if _, revision, err := st.HeadSnapshot(doc.ID); err != nil || revision != 3 {
		t.Fatalf("head advanced after failed materialization: %d, %v", revision, err)
	}
}

func TestDocumentTablePersistsAndRebases(t *testing.T) {
	st, tenant, actor, env := snapshotStoreFixture(t)
	doc, err := st.CreateDocument(tenant, actor, "document", "Tables", nil, env)
	if err != nil {
		t.Fatal(err)
	}
	before, err := st.GetVersion(doc.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	insert := document.Command{
		Type: document.CmdInsertTable, Target: document.Target{NodeID: "p1"}, NewID: "table-a", Rows: 2, Cols: 3,
	}
	table, err := st.SubmitCollaborativeCommand(doc.ID, actor, 1, "table", insert)
	if err != nil || table.Revision != 2 || table.Snapshot.SchemaVersion != 2 {
		t.Fatalf("table insertion = %+v, %v", table, err)
	}
	var schemaVersion int
	var headRevision int64
	err = st.db.QueryRow("SELECT schema_version, head_revision FROM document WHERE id=?", doc.ID).Scan(&schemaVersion, &headRevision)
	if err != nil || schemaVersion != 2 || headRevision != 2 {
		t.Fatalf("table record = schema %d at head %d, %v", schemaVersion, headRevision, err)
	}
	stale := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "p1", From: 4, To: 4}, Text: "!"}
	edited, err := st.SubmitCollaborativeCommand(doc.ID, actor, 1, "stale-text", stale)
	if err != nil || string(edited.Snapshot.FindBlock("p1").TextRunes()) != "Café!" {
		t.Fatalf("text edit across the schema change = %+v, %v", edited, err)
	}
	cell := document.Command{Type: document.CmdInsertText, Target: document.Target{NodeID: "table-a:6"}, Text: "Totals"}
	written, err := st.SubmitCollaborativeCommand(doc.ID, actor, 3, "edit-cell", cell)
	if err != nil || written.Revision != 4 || string(written.Snapshot.FindBlock("table-a:6").TextRunes()) != "Totals" {
		t.Fatalf("table cell edit = %+v, %v", written, err)
	}
	replay, err := st.SubmitCollaborativeCommand(doc.ID, actor, 1, "table", insert)
	if err != nil || !replay.Replayed || replay.Hash != table.Hash || replay.Revision != 2 {
		t.Fatalf("table insertion retry = %+v, %v", replay, err)
	}
	remove := document.Command{Type: document.CmdRemoveTable, Target: document.Target{NodeID: "table-a"}}
	if _, err := st.SubmitCollaborativeCommand(doc.ID, actor, 2, "stale-remove", remove); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale table removal = %v, want conflict", err)
	}
	removed, err := st.SubmitCollaborativeCommand(doc.ID, actor, 4, "remove", remove)
	if err != nil || removed.Revision != 5 || removed.Snapshot.SchemaVersion != 2 || removed.Snapshot.FindBlock("table-a:6") != nil {
		t.Fatalf("table removal = %+v, %v", removed, err)
	}
	after, err := st.GetVersion(doc.ID, 1)
	if err != nil || before.ContentHash != after.ContentHash || !bytes.Equal(before.Snapshot, after.Snapshot) {
		t.Fatalf("table edits changed version 1: %+v, %v", after, err)
	}
}
