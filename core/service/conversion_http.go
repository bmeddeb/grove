package service

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/importexport"
)

const maxHTMLImportBytes = 4 << 20
const maxImportRequestBytes = ((importexport.MaxDOCXBytes + 2) / 3 * 4) + (64 << 10)

func (s *Service) exportDocument(w http.ResponseWriter, r *http.Request) {
	docID := r.PathValue("id")
	identity, err := s.documentIdentity(r, docID)
	if err != nil {
		writeErr(w, err)
		return
	}
	doc, env, _, err := s.Get(docID, identity.Principal)
	if err != nil {
		writeErr(w, err)
		return
	}
	format := "html"
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeErr(w, invalidFormat("invalid export query"))
		return
	}
	if values, specified := query["format"]; specified {
		if len(values) != 1 {
			writeErr(w, invalidFormat("provide exactly one export format"))
			return
		}
		format = values[0]
	}
	switch format {
	case "html":
		writeJSON(w, map[string]string{"format": "html", "content": importexport.ExportHTML(env)})
	case "text":
		writeJSON(w, map[string]string{"format": "text", "content": importexport.ExportText(env)})
	case "markdown":
		writeJSON(w, map[string]string{"format": "markdown", "content": importexport.ExportMarkdown(env)})
	case "docx":
		data, err := importexport.ExportDOCX(env)
		if err != nil {
			writeErr(w, wrap(err))
			return
		}
		writeJSON(w, map[string]string{"format": "docx", "dataBase64": base64.StdEncoding.EncodeToString(data)})
	case "pdf":
		data, err := importexport.ExportPDF(env, func(assetID string) ([]byte, error) {
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
			if doc == nil {
				return nil, nil
			}
			data, _, err := s.loadDocumentImage(doc.TenantID, docID, assetID)
			var apiErr *Error
			if errors.As(err, &apiErr) && apiErr.Code == "not_found" {
				return nil, nil
			}
			return data, err
		})
		if err != nil {
			writeErr(w, wrap(err))
			return
		}
		writeJSON(w, map[string]string{"format": "pdf", "dataBase64": base64.StdEncoding.EncodeToString(data)})
	default:
		writeErr(w, invalidFormat("export format must be html, text, markdown, docx, or pdf"))
	}
}

func (s *Service) importDocument(w http.ResponseWriter, r *http.Request) {
	identity, err := s.verifiedIdentity(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if identity.AgentDocument != "" {
		writeErr(w, &Error{Code: "permission_denied", Message: "a document-scoped credential cannot create documents"})
		return
	}
	var req struct {
		TenantID   string          `json:"tenantId"`
		Title      string          `json:"title"`
		Format     json.RawMessage `json:"format"`
		Data       json.RawMessage `json:"data"`
		DataBase64 json.RawMessage `json:"dataBase64"`
	}
	if err := readJSONBody(w, r, &req, maxImportRequestBytes); err != nil {
		writeErr(w, err)
		return
	}
	role, err := s.Store.MembershipRole(req.TenantID, identity.Principal)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	if !canWrite(role) {
		writeErr(w, &Error{Code: "permission_denied", Message: "tenant write permission is required"})
		return
	}
	format := "html"
	if len(req.Format) > 0 {
		if err := json.Unmarshal(req.Format, &format); err != nil || string(req.Format) == "null" {
			writeErr(w, invalidFormat("import format must be html or docx"))
			return
		}
	}
	var env *document.Envelope
	switch format {
	case "html":
		var data *string
		if req.DataBase64 != nil || json.Unmarshal(req.Data, &data) != nil || data == nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "HTML import requires only the data field"})
			return
		}
		if len(*data) > maxHTMLImportBytes {
			writeErr(w, &Error{Code: "payload_too_large", Message: "HTML exceeds the import size limit"})
			return
		}
		env, err = importexport.ImportHTML(*data)
	case "docx":
		var data *string
		if req.Data != nil || json.Unmarshal(req.DataBase64, &data) != nil || data == nil || *data == "" {
			writeErr(w, &Error{Code: "invalid_command", Message: "DOCX import requires only the dataBase64 field"})
			return
		}
		if len(*data) > base64.StdEncoding.EncodedLen(importexport.MaxDOCXBytes) {
			writeErr(w, &Error{Code: "payload_too_large", Message: "DOCX archive exceeds the import size limit"})
			return
		}
		var raw []byte
		raw, err = base64.StdEncoding.Strict().DecodeString(*data)
		if err != nil {
			writeErr(w, &Error{Code: "invalid_command", Message: "bad base64 data"})
			return
		}
		env, err = importexport.ImportDOCX(raw)
	default:
		writeErr(w, invalidFormat("import format must be html or docx"))
		return
	}
	if err != nil {
		if errors.Is(err, importexport.ErrInputTooLarge) {
			writeErr(w, &Error{Code: "payload_too_large", Message: "DOCX content exceeds the import size limit"})
		} else {
			writeErr(w, &Error{Code: "invalid_schema", Message: "could not read the selected document format"})
		}
		return
	}
	doc, err := s.Store.ImportDocument(req.TenantID, identity.Principal, req.Title, env)
	if err != nil {
		writeErr(w, wrap(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, doc)
}

func invalidFormat(message string) *Error {
	return &Error{Code: "invalid_format", Message: message}
}
