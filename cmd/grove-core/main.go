// Command grove-core is the headless harness for the Grove document core. It
// exercises the same model, commands, canonicalization, and hashing the service
// uses, without any editor or HTTP layer.
//
// Usage:
//
//	grove-core apply        # stdin {"base":<envelope>,"command":<cmd>} -> {"snapshot","hash"} or {"error"}
//	grove-core hash         # stdin <envelope> -> {"hash"}
//	grove-core gen-corpus <path>   # fill recorded expectations in a corpus file
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/bmeddeb/grove/core/conformance"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/workbook"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "apply":
		if err := runApply(); err != nil {
			fail(err)
		}
	case "hash":
		if err := runHash(); err != nil {
			fail(err)
		}
	case "gen-corpus":
		if len(os.Args) < 3 {
			usage()
			os.Exit(2)
		}
		if err := runGenCorpus(os.Args[2]); err != nil {
			fail(err)
		}
	case "gen-workbook-corpus":
		if len(os.Args) < 3 {
			usage()
			os.Exit(2)
		}
		if err := runGenWorkbookCorpus(os.Args[2]); err != nil {
			fail(err)
		}
	case "workbook-apply":
		if err := runWorkbookApply(); err != nil {
			fail(err)
		}
	case "workbook-hash":
		if err := runWorkbookHash(); err != nil {
			fail(err)
		}
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: grove-core <apply|hash|gen-corpus <path>|workbook-apply|workbook-hash|gen-workbook-corpus <path>>")
}

func fail(err error) {
	var de *document.Error
	if errorsAs(err, &de) {
		writeJSON(map[string]any{"error": map[string]string{"code": de.Code, "message": de.Message}})
	} else if we, ok := err.(*workbook.Error); ok {
		writeJSON(map[string]any{"error": map[string]string{"code": we.Code, "message": we.Message}})
	} else {
		writeJSON(map[string]any{"error": map[string]string{"code": "internal", "message": err.Error()}})
	}
	os.Exit(1)
}

func runApply() error {
	var req struct {
		Base    *document.Envelope `json:"base"`
		Command document.Command   `json:"command"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	result, err := document.Apply(req.Base, req.Command)
	if err != nil {
		return err
	}
	hash, err := document.ContentHash(result)
	if err != nil {
		return err
	}
	writeJSON(map[string]any{"snapshot": result, "hash": hash})
	return nil
}

func runHash() error {
	var env document.Envelope
	if err := json.NewDecoder(os.Stdin).Decode(&env); err != nil {
		return err
	}
	hash, err := document.ContentHash(&env)
	if err != nil {
		return err
	}
	writeJSON(map[string]any{"hash": hash})
	return nil
}

func runGenCorpus(path string) error {
	c, err := conformance.Load(path)
	if err != nil {
		return err
	}
	if err := conformance.Generate(c); err != nil {
		return err
	}
	if err := c.Save(path); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "recorded %d cases\n", len(c.Cases))
	return nil
}

func writeJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// errorsAs is a tiny wrapper to avoid importing errors in two places.
func errorsAs(err error, target **document.Error) bool {
	e, ok := err.(*document.Error)
	if ok {
		*target = e
	}
	return ok
}

func runGenWorkbookCorpus(path string) error {
	c, err := conformance.LoadWorkbook(path)
	if err != nil {
		return err
	}
	if err := conformance.GenerateWorkbook(c); err != nil {
		return err
	}
	if err := c.Save(path); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "recorded %d workbook cases\n", len(c.Cases))
	return nil
}

func runWorkbookApply() error {
	var req struct {
		Base    *workbook.Envelope `json:"base"`
		Command workbook.Command   `json:"command"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	result, err := workbook.Apply(req.Base, req.Command)
	if err != nil {
		return err
	}
	hash, err := workbook.ContentHash(result)
	if err != nil {
		return err
	}
	writeJSON(map[string]any{"snapshot": result, "hash": hash})
	return nil
}

func runWorkbookHash() error {
	var env workbook.Envelope
	if err := json.NewDecoder(os.Stdin).Decode(&env); err != nil {
		return err
	}
	hash, err := workbook.ContentHash(&env)
	if err != nil {
		return err
	}
	writeJSON(map[string]any{"hash": hash})
	return nil
}