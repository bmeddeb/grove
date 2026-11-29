package conformance

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/bmeddeb/grove/core/workbook"
)

// WorkbookExpect is the recorded outcome of a workbook case.
type WorkbookExpect struct {
	Snapshot *workbook.Envelope `json:"snapshot,omitempty"`
	Hash     string             `json:"hash,omitempty"`
	Error    string             `json:"error,omitempty"`
}

// WorkbookCase is a single workbook conformance case. Base and Command retain
// their original wire JSON so regeneration preserves authored distinctions —
// omitted vs explicit coordinates, null vs empty vs absent metadata — that a
// typed struct round-trip would erase (GROVE-121).
type WorkbookCase struct {
	Name    string             `json:"name"`
	Base    *workbook.Envelope `json:"base"`
	Command workbook.Command   `json:"command"`
	Expect  *WorkbookExpect    `json:"expect,omitempty"`

	rawBase    json.RawMessage
	rawCommand json.RawMessage
}

type workbookCaseWire struct {
	Name    string          `json:"name"`
	Base    json.RawMessage `json:"base"`
	Command json.RawMessage `json:"command"`
	Expect  *WorkbookExpect `json:"expect,omitempty"`
}

// UnmarshalJSON decodes the typed fields used for execution while keeping the
// authored wire bytes for base and command.
func (c *WorkbookCase) UnmarshalJSON(data []byte) error {
	var w workbookCaseWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*c = WorkbookCase{Name: w.Name, Expect: w.Expect, rawBase: w.Base, rawCommand: w.Command}
	if len(w.Base) > 0 {
		var env workbook.Envelope
		if err := json.Unmarshal(w.Base, &env); err != nil {
			return err
		}
		c.Base = &env
	}
	if len(w.Command) > 0 {
		if err := json.Unmarshal(w.Command, &c.Command); err != nil {
			return err
		}
	}
	return nil
}

// MarshalJSON re-emits the authored wire input when present, falling back to the
// typed fields for programmatically constructed cases.
func (c WorkbookCase) MarshalJSON() ([]byte, error) {
	base := c.rawBase
	if len(base) == 0 && c.Base != nil {
		b, err := json.Marshal(c.Base)
		if err != nil {
			return nil, err
		}
		base = b
	}
	cmd := c.rawCommand
	if len(cmd) == 0 {
		b, err := json.Marshal(c.Command)
		if err != nil {
			return nil, err
		}
		cmd = b
	}
	return json.Marshal(workbookCaseWire{Name: c.Name, Base: base, Command: cmd, Expect: c.Expect})
}

// WorkbookCorpus is the full set of workbook cases. Like the document corpus, it is
// the binding contract between the authoritative Go core and any conforming client
// implementation (e.g. a future TypeScript grid adapter).
type WorkbookCorpus struct {
	Cases []WorkbookCase `json:"cases"`
}

// LoadWorkbook reads a workbook corpus from a JSON file.
func LoadWorkbook(path string) (*WorkbookCorpus, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c WorkbookCorpus
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// Save writes the corpus as indented JSON.
func (c *WorkbookCorpus) Save(path string) error {
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// GenerateWorkbook fills each case's Expect by executing its command against its
// base. Successful cases record the resulting snapshot and hash; failing cases
// record the stable error code.
func GenerateWorkbook(c *WorkbookCorpus) error {
	for i := range c.Cases {
		case_ := &c.Cases[i]
		result, err := workbook.Apply(case_.Base, case_.Command)
		if err != nil {
			var we *workbook.Error
			if errors.As(err, &we) {
				case_.Expect = &WorkbookExpect{Error: we.Code}
			} else {
				case_.Expect = &WorkbookExpect{Error: err.Error()}
			}
			continue
		}
		hash, err := workbook.ContentHash(result)
		if err != nil {
			return err
		}
		case_.Expect = &WorkbookExpect{Snapshot: result, Hash: hash}
	}
	return nil
}