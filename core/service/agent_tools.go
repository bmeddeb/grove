package service

import (
	"net/http"
	"strconv"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

func toolObject(properties map[string]any, required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": properties, "additionalProperties": false, "required": required}
}

func AgentTools() []map[string]any {
	text := map[string]any{"type": "string"}
	id := map[string]any{"type": "string", "minLength": 1}
	pos := map[string]any{"type": "integer", "minimum": 0}
	revision := map[string]any{"type": "integer", "minimum": 1}
	target := toolObject(map[string]any{"nodeId": id, "from": pos, "to": pos}, "nodeId", "from", "to")
	pageDimension := map[string]any{"type": "integer", "minimum": 1440, "maximum": 31680}
	pageMargin := map[string]any{"type": "integer", "minimum": 0, "maximum": 31679}
	pageSetup := toolObject(map[string]any{
		"widthTwips": pageDimension, "heightTwips": pageDimension,
		"marginTopTwips": pageMargin, "marginRightTwips": pageMargin,
		"marginBottomTwips": pageMargin, "marginLeftTwips": pageMargin,
		"header": text, "footer": text,
	}, "widthTwips", "heightTwips")
	pageSetup["type"] = []string{"object", "null"}
	pageSetup["description"] = "Replace document-wide dimensions, margins, and plain-text running header and footer. Omit pageSetup or use null to restore defaults."
	command := toolObject(map[string]any{
		"type": map[string]any{"type": "string", "enum": []string{
			document.CmdRead, document.CmdInsertText, document.CmdReplaceText, document.CmdFormatRange,
			document.CmdSetLink, document.CmdRemoveLink, document.CmdSetBlockType, document.CmdSplitBlock,
			document.CmdMergeWithPrevious, document.CmdToggleList, document.CmdInsertTable, document.CmdRemoveTable,
			document.CmdInsertImage, document.CmdRemoveImage, document.CmdSetPageSetup,
		}},
		"target": target, "text": text, "mark": text, "action": text, "href": text,
		"blockType": text, "level": map[string]any{"type": "integer"}, "newId": id, "listType": text,
		"rows":    map[string]any{"type": "integer", "minimum": 1, "maximum": document.MaxTableRows},
		"cols":    map[string]any{"type": "integer", "minimum": 1, "maximum": document.MaxTableCols},
		"assetId": map[string]any{"type": "string", "pattern": "^[A-Za-z0-9_-]{1,128}$"}, "alt": text,
		"pageSetup": pageSetup,
	}, "type")
	tool := func(name, description, method, path string, schema map[string]any) map[string]any {
		return map[string]any{"name": name, "description": description, "method": method, "path": path, "inputSchema": schema}
	}
	return []map[string]any{
		tool("read_document", "Read the current Grove snapshot and revision.", "GET", "/v1/documents/{documentId}",
			toolObject(map[string]any{"documentId": id}, "documentId")),
		tool("inspect_content", "Inspect a block or a code-point range within it at the head or a specific revision.",
			"GET", "/v1/agent/documents/{documentId}/inspect",
			toolObject(map[string]any{"documentId": id, "nodeId": id, "from": pos, "to": pos, "revision": revision}, "documentId", "nodeId")),
		tool("apply_command", "Execute an intent using a document-scoped agent credential and a stable retry key.", "POST", "/v1/agent/apply",
			toolObject(map[string]any{"documentId": id, "baseRevision": revision, "command": command, "toolsetVersion": text,
				"idempotencyKey": map[string]any{"type": "string", "minLength": 1, "maxLength": 128, "description": "Include a non-whitespace character. NUL is disallowed."}},
				"documentId", "baseRevision", "idempotencyKey", "command")),
		tool("get_version", "Retrieve a specific immutable document revision.", "GET", "/v1/agent/documents/{documentId}/versions/{revision}",
			toolObject(map[string]any{"documentId": id, "revision": revision}, "documentId", "revision")),
	}
}

func (s *Service) agentVersion(docID, principal string, revision int64) (*store.Version, error) {
	if _, err := s.authorize(docID, principal, false); err != nil {
		return nil, err
	}
	v, err := s.Store.GetVersion(docID, revision)
	return v, wrap(err)
}

func (s *Service) inspectAgentContent(w http.ResponseWriter, r *http.Request) {
	principal, err := s.agentReadPrincipal(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	query := r.URL.Query()
	nodeID := query.Get("nodeId")
	if nodeID == "" {
		writeErr(w, &Error{Code: "invalid_target", Message: "nodeId is required"})
		return
	}
	docID := r.PathValue("id")
	var envelope *document.Envelope
	var revision int64
	if query.Has("revision") {
		revision, err = strconv.ParseInt(query.Get("revision"), 10, 64)
		if err != nil || revision < 1 {
			writeErr(w, &Error{Code: "invalid_command", Message: "revision must be a positive integer"})
			return
		}
		v, err := s.agentVersion(docID, principal, revision)
		if err != nil {
			writeErr(w, err)
			return
		}
		envelope, err = document.DecodeSnapshot(v.Snapshot)
		if err != nil {
			writeErr(w, wrap(err))
			return
		}
	} else {
		_, envelope, revision, err = s.Get(docID, principal)
		if err != nil {
			writeErr(w, err)
			return
		}
	}
	node := envelope.FindBlock(nodeID)
	if node == nil {
		writeErr(w, &Error{Code: "node_not_found", Message: "target block was not found"})
		return
	}
	runes := node.TextRunes()
	from, to := 0, len(runes)
	if query.Has("from") || query.Has("to") {
		rangeFrom, fromErr := strconv.Atoi(query.Get("from"))
		rangeTo, toErr := strconv.Atoi(query.Get("to"))
		if fromErr != nil || toErr != nil || rangeFrom < 0 || rangeTo < rangeFrom || rangeTo > len(runes) {
			writeErr(w, &Error{Code: "invalid_offset", Message: "from and to must delimit a code-point range in the block"})
			return
		}
		from, to = rangeFrom, rangeTo
	}
	writeInspection(w, node, revision, runes, from, to)
}

func writeInspection(w http.ResponseWriter, node *document.Node, revision int64, runes []rune, from, to int) {
	writeJSON(w, map[string]any{
		"revision": revision, "blockType": node.Type, "length": len(runes), "text": string(runes[from:to]),
		"target": document.Target{NodeID: node.ID(), From: from, To: to},
	})
}
