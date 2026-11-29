package conformance_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bmeddeb/grove/core/conformance"
)

// GROVE-121: regenerating expectations must preserve the authored wire input for
// each base and command. Typed struct round-tripping erases omitted vs explicit
// coordinates and null vs empty vs absent metadata; the loader/saver keep the
// original JSON so the binding corpus still tests those distinctions.
func TestWorkbookCorpusPreservesWireInputs(t *testing.T) {
	authored := `{"cases":[
{"name":"empty metadata","base":{"schema":"grove.workbook","schemaVersion":1,"content":{"sheets":[{"id":"s1","name":"Sheet1","cells":[]}]},"metadata":{}},"command":{"type":"workbook.read","target":{}}},
{"name":"null metadata","base":{"schema":"grove.workbook","schemaVersion":1,"content":{"sheets":[{"id":"s1","name":"Sheet1","cells":[]}]},"metadata":null},"command":{"type":"workbook.read","target":{}}},
{"name":"absent metadata","base":{"schema":"grove.workbook","schemaVersion":1,"content":{"sheets":[{"id":"s1","name":"Sheet1","cells":[]}]}},"command":{"type":"workbook.read","target":{}}},
{"name":"omitted coordinates","base":{"schema":"grove.workbook","schemaVersion":1,"content":{"sheets":[{"id":"s1","name":"Sheet1","cells":[{"value":"old"}]}]}},"command":{"type":"workbook.setCell","target":{"sheetId":"s1"},"value":9}}
]}`
	dir := t.TempDir()
	src := filepath.Join(dir, "in.json")
	if err := os.WriteFile(src, []byte(authored), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := conformance.LoadWorkbook(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := conformance.GenerateWorkbook(c); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.json")
	if err := c.Save(out); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []map[string]json.RawMessage `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Cases) != 4 {
		t.Fatalf("got %d cases, want 4", len(doc.Cases))
	}
	baseOf := func(i int) map[string]json.RawMessage {
		var b map[string]json.RawMessage
		if err := json.Unmarshal(doc.Cases[i]["base"], &b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Empty metadata stays an authored empty map.
	if md, ok := baseOf(0)["metadata"]; !ok || string(md) != "{}" {
		t.Fatalf("empty metadata eroded: %s", md)
	}
	// Null metadata stays an authored null (key present).
	if md, ok := baseOf(1)["metadata"]; !ok || string(md) != "null" {
		t.Fatalf("null metadata eroded: %s", md)
	}
	// Absent metadata stays absent.
	if _, ok := baseOf(2)["metadata"]; ok {
		t.Fatal("absent metadata gained a key")
	}
	// Omitted cell coordinates stay omitted in the base input.
	var base3 struct {
		Content struct {
			Sheets []struct {
				Cells []map[string]json.RawMessage `json:"cells"`
			} `json:"sheets"`
		} `json:"content"`
	}
	if err := json.Unmarshal(doc.Cases[3]["base"], &base3); err != nil {
		t.Fatal(err)
	}
	cell := base3.Content.Sheets[0].Cells[0]
	if _, ok := cell["row"]; ok {
		t.Fatal("omitted cell row gained a key")
	}
	if _, ok := cell["col"]; ok {
		t.Fatal("omitted cell col gained a key")
	}
	// Omitted command target coordinates stay omitted.
	var cmd struct {
		Target map[string]json.RawMessage `json:"target"`
	}
	if err := json.Unmarshal(doc.Cases[3]["command"], &cmd); err != nil {
		t.Fatal(err)
	}
	if _, ok := cmd.Target["row"]; ok {
		t.Fatal("omitted target row gained a key")
	}
	// Execution still ran on the decoded inputs: the mutation replaced the cell.
	if c.Cases[3].Expect == nil || c.Cases[3].Expect.Snapshot == nil {
		t.Fatal("mutation case has no snapshot expectation")
	}
	got := c.Cases[3].Expect.Snapshot.Content.Sheets[0].Cells
	if len(got) != 1 || got[0].Row != 0 || got[0].Col != 0 || got[0].Value != float64(9) {
		t.Fatalf("mutation expectation = %+v, want single cell (0,0)=9", got)
	}
	// Regeneration is idempotent: a second load/generate/save is byte-identical.
	c2, err := conformance.LoadWorkbook(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := conformance.GenerateWorkbook(c2); err != nil {
		t.Fatal(err)
	}
	out2 := filepath.Join(dir, "out2.json")
	if err := c2.Save(out2); err != nil {
		t.Fatal(err)
	}
	raw2, err := os.ReadFile(out2)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(raw2) {
		t.Fatal("regeneration is not idempotent")
	}
}