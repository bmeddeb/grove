// Package conformance holds the Grove conformance corpus: recorded command cases
// with their expected resulting snapshot and content hash (or expected error
// code). The corpus is the binding contract between the authoritative Go core
// and any conforming client implementation (e.g. the TypeScript editor adapter).
package conformance

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/bmeddeb/grove/core/document"
)

// Expect is the recorded outcome of a case.
type Expect struct {
	Snapshot *document.Envelope `json:"snapshot,omitempty"`
	Hash     string             `json:"hash,omitempty"`
	Error    string             `json:"error,omitempty"`
}

// Case is a single conformance case.
type Case struct {
	Name    string           `json:"name"`
	Base    *document.Envelope `json:"base"`
	Command document.Command `json:"command"`
	Expect  *Expect          `json:"expect,omitempty"`
}

// Corpus is the full set of cases.
type Corpus struct {
	Cases []Case `json:"cases"`
}

// Load reads a corpus from a JSON file.
func Load(path string) (*Corpus, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Corpus
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// Save writes the corpus as indented JSON.
func (c *Corpus) Save(path string) error {
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// Generate fills each case's Expect by executing its command against its base.
// Successful cases record the resulting snapshot and hash; failing cases record
// the stable error code.
func Generate(c *Corpus) error {
	for i := range c.Cases {
		case_ := &c.Cases[i]
		result, err := document.Apply(case_.Base, case_.Command)
		if err != nil {
			var de *document.Error
			if errors.As(err, &de) {
				case_.Expect = &Expect{Error: de.Code}
			} else {
				case_.Expect = &Expect{Error: err.Error()}
			}
			continue
		}
		hash, err := document.ContentHash(result)
		if err != nil {
			return err
		}
		case_.Expect = &Expect{Snapshot: result, Hash: hash}
	}
	return nil
}