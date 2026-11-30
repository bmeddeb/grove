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
	editCommandTypes := []string{
		document.CmdInsertText, document.CmdReplaceText, document.CmdFormatRange,
		document.CmdSetLink, document.CmdRemoveLink, document.CmdSetBlockType, document.CmdSplitBlock,
		document.CmdMergeWithPrevious, document.CmdToggleList, document.CmdInsertTable, document.CmdRemoveTable,
		document.CmdInsertImage, document.CmdRemoveImage, document.CmdSetPageSetup,
	}
	commandProperties := func(types []string) map[string]any {
		return map[string]any{
			"type": map[string]any{"type": "string", "enum": types},
			"target": target, "text": text, "mark": text, "action": text, "href": text,
			"blockType": text, "level": map[string]any{"type": "integer"}, "newId": id, "listType": text,
			"rows":    map[string]any{"type": "integer", "minimum": 1, "maximum": document.MaxTableRows},
			"cols":    map[string]any{"type": "integer", "minimum": 1, "maximum": document.MaxTableCols},
			"assetId": map[string]any{"type": "string", "pattern": "^[A-Za-z0-9_-]{1,128}$"}, "alt": text,
			"pageSetup": pageSetup,
		}
	}
	command := toolObject(commandProperties(append([]string{document.CmdRead}, editCommandTypes...)), "type")
	// propose_suggestion holds a future content edit; document.read is a read
	// intent that the suggestion REST route rejects, so the proposal tool does
	// not advertise it (GROVE-212).
	editCommand := toolObject(commandProperties(editCommandTypes), "type")
	tool := func(name, description, method, path string, schema map[string]any) map[string]any {
		return map[string]any{"name": name, "description": description, "method": method, "path": path, "inputSchema": schema}
	}
	// Annotation tools (GROVE-41 S7) ride the document annotation REST routes
	// with a document-scoped agent credential. Creates require a stable retry
	// key, exactly like apply_command; decisions carry the entity's baseVersion.
	annotationAnchor := toolObject(map[string]any{"nodeId": id, "from": pos, "to": pos}, "nodeId", "from", "to")
	annotationAnchor["type"] = []string{"object", "null"}
	annotationAnchor["description"] = "Code-point range within one block, or null for a document-level comment."
	body := map[string]any{"type": "string", "minLength": 1, "maxLength": 10000,
		"description": "Plain text, 1 to 10000 Unicode code points after normalization."}
	key := map[string]any{"type": "string", "minLength": 1, "maxLength": 128,
		"description": "Include a non-whitespace character. NUL is disallowed. Reuse only for the same request."}
	baseVersion := map[string]any{"type": "integer", "minimum": 1, "description": "Current entity version; a stale value fails with conflict carrying the current entity."}
	createComment := toolObject(map[string]any{"documentId": id, "body": body, "anchor": annotationAnchor,
		"baseRevision":  map[string]any{"type": "integer", "minimum": 0, "description": "Revision the anchor was inspected at; required when an anchor is supplied. Omit for document-level comments."},
		"idempotencyKey": key}, "documentId", "body", "idempotencyKey")
	// An anchored create must name the inspected revision so the store rebases
	// the anchor deterministically instead of binding it to the current head
	// (GROVE-209). Document-level comments may omit it.
	createComment["allOf"] = []any{map[string]any{
		"if":   map[string]any{"properties": map[string]any{"anchor": map[string]any{"type": "object"}}, "required": []string{"anchor"}},
		"then": map[string]any{"required": []string{"baseRevision"}, "properties": map[string]any{"baseRevision": map[string]any{"minimum": 1}}},
	}}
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
		tool("list_comments", "List comment threads with their messages.", "GET", "/v1/documents/{documentId}/comments",
			toolObject(map[string]any{"documentId": id,
				"status": map[string]any{"type": "string", "enum": []string{"open", "resolved", "all"}}}, "documentId")),
		tool("create_comment", "Open a comment thread, optionally anchored to a reviewed code-point range.", "POST", "/v1/documents/{documentId}/comments",
			createComment),
		tool("reply_comment", "Append a message to a comment thread.", "POST", "/v1/documents/{documentId}/comments/{threadId}/messages",
			toolObject(map[string]any{"documentId": id, "threadId": id, "body": body, "idempotencyKey": key},
				"documentId", "threadId", "body", "idempotencyKey")),
		tool("resolve_comment", "Resolve a comment thread at its current version.", "POST", "/v1/documents/{documentId}/comments/{threadId}/resolve",
			toolObject(map[string]any{"documentId": id, "threadId": id, "baseVersion": baseVersion}, "documentId", "threadId", "baseVersion")),
		tool("list_suggestions", "List held suggestions and their decisions.", "GET", "/v1/documents/{documentId}/suggestions",
			toolObject(map[string]any{"documentId": id,
				"status": map[string]any{"type": "string", "enum": []string{"open", "accepted", "rejected", "withdrawn", "all"}}}, "documentId")),
		tool("propose_suggestion", "Hold a content edit for review against its authoring revision.", "POST", "/v1/documents/{documentId}/suggestions",
			toolObject(map[string]any{"documentId": id, "baseRevision": revision, "command": editCommand, "idempotencyKey": key},
				"documentId", "baseRevision", "command", "idempotencyKey")),
		tool("accept_suggestion", "Accept a held suggestion through the ordinary command path at the current head.", "POST", "/v1/documents/{documentId}/suggestions/{suggestionId}/accept",
			toolObject(map[string]any{"documentId": id, "suggestionId": id, "baseVersion": baseVersion}, "documentId", "suggestionId", "baseVersion")),
		tool("reject_suggestion", "Reject a held suggestion without applying it.", "POST", "/v1/documents/{documentId}/suggestions/{suggestionId}/reject",
			toolObject(map[string]any{"documentId": id, "suggestionId": id, "baseVersion": baseVersion}, "documentId", "suggestionId", "baseVersion")),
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
