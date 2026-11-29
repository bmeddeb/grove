package service

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/importexport"
	"github.com/bmeddeb/grove/core/workbook"
)

const maxXLSXBase64Bytes = (importexport.MaxXLSXBytes + 2) / 3 * 4

// A UTF-8 CSV byte can occupy up to six bytes in a JSON escape.
const workbookImportLimit = max(importexport.MaxCSVBytes*6, maxXLSXBase64Bytes) + (64 << 10)

func (s *Service) importWorkbook(w http.ResponseWriter, r *http.Request) {
	if _, err := s.workbookPrincipal(r, true); err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		TenantID   string          `json:"tenantId"`
		Title      string          `json:"title"`
		Format     string          `json:"format"`
		Data       json.RawMessage `json:"data"`
		DataBase64 json.RawMessage `json:"dataBase64"`
	}
	if err := readJSONBody(w, r, &req, workbookImportLimit); err != nil {
		writeErr(w, err)
		return
	}
	if _, err := s.workbookTenantWriter(r, req.TenantID); err != nil {
		writeErr(w, err)
		return
	}
	env, err := decodeWorkbookFile(req.Format, req.Data, req.DataBase64)
	if err != nil {
		writeErr(w, err)
		return
	}
	// Conversion may take time, so use current credentials and membership for creation.
	principal, err := s.workbookTenantWriter(r, req.TenantID)
	if err != nil {
		writeErr(w, err)
		return
	}
	record, err := s.Store.ImportWorkbook(req.TenantID, principal, req.Title, env)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	w.Header().Set("Location", "/v1/workbooks/"+record.ID)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, record)
}

func decodeWorkbookFile(format string, data, dataBase64 json.RawMessage) (*workbook.Envelope, error) {
	var env *workbook.Envelope
	var err error
	switch format {
	case "csv":
		var text *string
		if dataBase64 != nil || !utf8.Valid(data) || json.Unmarshal(data, &text) != nil || text == nil {
			return nil, &Error{Code: "invalid_command", Message: "CSV import requires only the UTF-8 data string"}
		}
		env, err = importexport.ImportCSV([]byte(*text))
	case "xlsx":
		var encoded *string
		if data != nil || json.Unmarshal(dataBase64, &encoded) != nil || encoded == nil || *encoded == "" {
			return nil, &Error{Code: "invalid_command", Message: "XLSX import requires only the dataBase64 string"}
		}
		if len(*encoded) > maxXLSXBase64Bytes {
			return nil, workbookFileError(importexport.ErrInputTooLarge)
		}
		var raw []byte
		raw, err = base64.StdEncoding.Strict().DecodeString(*encoded)
		if err != nil {
			return nil, &Error{Code: "invalid_command", Message: "bad base64 data"}
		}
		env, err = importexport.ImportXLSX(raw)
	default:
		return nil, invalidFormat("workbook import format must be csv or xlsx")
	}
	if err != nil {
		return nil, workbookFileError(err)
	}
	return env, nil
}

func (s *Service) exportWorkbook(w http.ResponseWriter, r *http.Request) {
	principal, err := s.workbookPrincipal(r, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	if _, err := s.authorizeWorkbook(id, principal, false); err != nil {
		writeErr(w, err)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeErr(w, invalidFormat("invalid workbook export query"))
		return
	}
	format := "xlsx"
	if formats, specified := query["format"]; specified {
		if len(formats) != 1 || (formats[0] != "csv" && formats[0] != "xlsx") {
			writeErr(w, invalidFormat("provide exactly one workbook export format, csv or xlsx"))
			return
		}
		format = formats[0]
	}
	var sheetID string
	if sheets, specified := query["sheetId"]; specified {
		if format != "csv" || len(sheets) != 1 || sheets[0] == "" {
			writeErr(w, &Error{Code: "invalid_command", Message: "provide one nonempty sheetId for CSV only"})
			return
		}
		sheetID = sheets[0]
	}
	env, revision, err := s.Store.WorkbookHead(id, 0)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	result := map[string]any{"format": format, "revision": revision}
	if format == "csv" {
		data, err := importexport.ExportCSV(env, sheetID)
		if err != nil {
			writeErr(w, workbookFileError(err))
			return
		}
		result["content"] = string(data)
	} else {
		data, err := importexport.ExportXLSX(env)
		if err != nil {
			writeErr(w, workbookFileError(err))
			return
		}
		result["dataBase64"] = base64.StdEncoding.EncodeToString(data)
	}
	writeJSON(w, result)
}

func workbookFileError(err error) *Error {
	if errors.Is(err, importexport.ErrInputTooLarge) {
		return &Error{Code: "payload_too_large", Message: "workbook exceeds the conversion size limit"}
	}
	var typed *workbook.Error
	if errors.As(err, &typed) {
		if typed.Code == workbook.CodeNodeNotFound {
			return &Error{Code: "not_found", Message: typed.Message}
		}
		return &Error{Code: typed.Code, Message: typed.Message}
	}
	return &Error{Code: "invalid_schema", Message: err.Error()}
}
