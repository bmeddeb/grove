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

// WorkbookCase is a single workbook conformance case.
type WorkbookCase struct {
	Name    string            `json:"name"`
	Base    *workbook.Envelope `json:"base"`
	Command workbook.Command  `json:"command"`
	Expect  *WorkbookExpect   `json:"expect,omitempty"`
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