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
