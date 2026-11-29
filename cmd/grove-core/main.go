// Command grove-core is the headless harness for the Grove document core. It
// exercises the same model, commands, canonicalization, and hashing the service
// uses, without any editor or HTTP layer.
//
// Usage:
//
//	grove-core apply        # stdin {"base":<envelope>,"command":<cmd>} -> {"snapshot","hash"} or {"error"}
//	grove-core hash         # stdin <envelope> -> {"hash"}
//	grove-core gen-corpus <path>   # fill recorded expectations in a corpus file
//	grove-core workbook-import <csv|xlsx>  # stdin file -> workbook JSON snapshot
//	grove-core workbook-export <csv|xlsx> [sheetId]  # stdin workbook JSON -> file
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/bmeddeb/grove/core/conformance"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/importexport"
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
	case "workbook-import":
		if len(os.Args) != 3 {
			usage()
			os.Exit(2)
		}
		if err := runWorkbookImport(os.Args[2]); err != nil {
			fail(err)
		}
	case "workbook-export":
		if len(os.Args) < 3 || len(os.Args) > 4 || (len(os.Args) == 4 && os.Args[2] != "csv") {
			usage()
			os.Exit(2)
		}
		var sheetID string
		if len(os.Args) == 4 {
			sheetID = os.Args[3]
		}
		if err := runWorkbookExport(os.Args[2], sheetID); err != nil {
			fail(err)
		}
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: grove-core <apply|hash|gen-corpus <path>|workbook-apply|workbook-hash|gen-workbook-corpus <path>>")
	fmt.Fprintln(os.Stderr, "       grove-core workbook-import <csv|xlsx>")
	fmt.Fprintln(os.Stderr, "       grove-core workbook-export <csv [sheetId]|xlsx>")
}

func fail(err error) {
	var de *document.Error
	if errorsAs(err, &de) {
		writeJSON(map[string]any{"error": map[string]string{"code": de.Code, "message": de.Message}})
	} else if we, ok := err.(*workbook.Error); ok {
		writeJSON(map[string]any{"error": map[string]string{"code": we.Code, "message": we.Message}})
	} else if errors.Is(err, importexport.ErrInputTooLarge) {
		writeJSON(map[string]any{"error": map[string]string{"code": "payload_too_large", "message": err.Error()}})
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

func runWorkbookImport(format string) error {
	var convert func([]byte) (*workbook.Envelope, error)
	var limit int64
	switch format {
	case "csv":
		convert, limit = importexport.ImportCSV, importexport.MaxCSVBytes
	case "xlsx":
		convert, limit = importexport.ImportXLSX, importexport.MaxXLSXBytes
	default:
		return &workbook.Error{Code: "invalid_format", Message: "workbook import format must be csv or xlsx"}
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return importexport.ErrInputTooLarge
	}
	env, err := convert(data)
	if err != nil {
		if errors.Is(err, importexport.ErrInputTooLarge) {
			return err
		}
		return &workbook.Error{Code: workbook.CodeInvalidSchema, Message: err.Error()}
	}
	return json.NewEncoder(os.Stdout).Encode(env)
}

func runWorkbookExport(format, sheetID string) error {
	if format != "csv" && format != "xlsx" {
		return &workbook.Error{Code: "invalid_format", Message: "workbook export format must be csv or xlsx"}
	}
	var env workbook.Envelope
	decoder := json.NewDecoder(os.Stdin)
	decoder.UseNumber()
	if err := decoder.Decode(&env); err != nil {
		return &workbook.Error{Code: workbook.CodeInvalidSchema, Message: err.Error()}
	}
	var data []byte
	var err error
	if format == "csv" {
		data, err = importexport.ExportCSV(&env, sheetID)
	} else {
		data, err = importexport.ExportXLSX(&env)
	}
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(data)
	return err
}
