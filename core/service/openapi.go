package service

// openapiSpec is the published OpenAPI 3.0 description of the Grove public API.
const openapiSpec = `{
  "openapi": "3.0.3",
  "info": { "title": "Grove API", "version": "1.0.0" },
  "paths": {
    "/v1/documents": {
      "post": { "summary": "Create document", "responses": { "201": { "description": "created" }, "403": { "$ref": "#/components/responses/Error" } } }
    },
    "/v1/documents/{id}": {
      "get": { "summary": "Read document + head snapshot", "responses": { "200": { "description": "ok" }, "404": { "$ref": "#/components/responses/Error" } } },
      "patch": { "summary": "Update title/metadata/status", "responses": { "200": { "description": "ok" } } },
      "delete": { "summary": "Soft delete", "responses": { "204": { "description": "deleted" } } }
    },
    "/v1/documents/{id}/commands": {
      "post": { "summary": "Submit intent-only command (CAS + idempotency)", "responses": { "200": { "description": "accepted/replayed" }, "409": { "$ref": "#/components/responses/Error" }, "400": { "$ref": "#/components/responses/Error" } } }
    },
    "/v1/documents/{id}/versions": { "get": { "summary": "Cursor-paginated version history", "responses": { "200": { "description": "ok" } } } },
    "/v1/documents/{id}/sync": {
      "get": {
        "summary": "Open a Grove collaboration WebSocket",
        "description": "Upgrade using the grove.sync.v1 subprotocol and a verified Grove token. See docs/architecture/COLLABORATION.md for message shapes and reconnect semantics.",
        "parameters": [{ "name": "id", "in": "path", "required": true, "schema": { "type": "string" } }],
        "responses": { "101": { "description": "WebSocket upgrade" }, "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" }, "403": { "$ref": "#/components/responses/Error" } }
      }
    },
    "/v1/documents/{id}/operations": { "get": { "summary": "Cursor-paginated audit log", "responses": { "200": { "description": "ok" } } } },
    "/v1/auth/exchange": { "post": {
      "summary": "Exchange a host-verified assertion for a Grove token",
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "additionalProperties": false, "required": ["assertion"],
        "properties": { "assertion": { "type": "string", "minLength": 1 } }
      } } } },
      "responses": { "200": { "description": "token" }, "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" } }
    } },
    "/v1/import": { "post": {
      "summary": "Create a document from HTML or DOCX",
      "description": "Requires tenant write access. HTML is limited to 4 MiB, DOCX archives to 16 MiB, aggregate DOCX XML to 32 MiB, and the JSON request to 22,435,160 bytes.",
      "security": [{ "BearerAuth": [] }],
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "oneOf": [
        { "$ref": "#/components/schemas/HTMLImportRequest" }, { "$ref": "#/components/schemas/DOCXImportRequest" }
      ] } } } },
      "responses": {
        "201": { "description": "Created at revision 1 with import provenance", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/ImportedDocument" } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "413": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/export": { "get": {
      "summary": "Export the latest document revision",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "format", "in": "query", "schema": { "type": "string", "enum": ["html", "text", "docx"], "default": "html" } }
      ],
      "responses": {
        "200": { "description": "Document content in the requested format", "content": { "application/json": { "schema": { "oneOf": [
          { "$ref": "#/components/schemas/TextExport" }, { "$ref": "#/components/schemas/DOCXExport" }
        ] } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/assets": { "post": { "summary": "Upload asset", "responses": { "201": { "description": "created" } } } },
    "/v1/assets/{id}": { "delete": { "summary": "Delete unreferenced asset", "responses": { "204": { "description": "deleted" }, "400": { "$ref": "#/components/responses/Error" } } } },
    "/v1/documents/{id}/assets/{assetId}/reference": { "post": { "summary": "Reference asset in document", "responses": { "201": { "description": "ok" } } } }
  },
  "components": {
    "securitySchemes": { "BearerAuth": { "type": "http", "scheme": "bearer" } },
    "responses": { "Error": { "description": "Typed error", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } } },
    "schemas": {
      "Error": { "type": "object", "properties": { "error": { "type": "object", "properties": { "code": { "type": "string", "enum": ["not_found", "conflict", "unauthenticated", "permission_denied", "idempotency_mismatch", "invalid_schema", "invalid_command", "invalid_offset", "invalid_target", "invalid_format", "payload_too_large", "node_not_found", "unknown_node", "unknown_mark", "asset_referenced", "unknown_identity", "unsafe_content", "rate_limited", "proposal_not_pending", "internal"] }, "message": { "type": "string" } } } } },
      "HTMLImportRequest": {
        "type": "object", "additionalProperties": false, "required": ["tenantId", "data"],
        "properties": { "tenantId": { "type": "string" }, "title": { "type": "string" },
          "format": { "type": "string", "enum": ["html"], "default": "html" }, "data": { "type": "string" } }
      },
      "DOCXImportRequest": {
        "type": "object", "additionalProperties": false, "required": ["tenantId", "format", "dataBase64"],
        "properties": { "tenantId": { "type": "string" }, "title": { "type": "string" },
          "format": { "type": "string", "enum": ["docx"] }, "dataBase64": { "type": "string", "format": "byte", "minLength": 1 } }
      },
      "ImportedDocument": {
        "type": "object", "required": ["ID", "TenantID", "Title", "HeadRevision"],
        "properties": { "ID": { "type": "string" }, "TenantID": { "type": "string" },
          "Title": { "type": "string" }, "HeadRevision": { "type": "integer", "enum": [1] } }
      },
      "TextExport": {
        "type": "object", "additionalProperties": false, "required": ["format", "content"],
        "properties": { "format": { "type": "string", "enum": ["html", "text"] }, "content": { "type": "string" } }
      },
      "DOCXExport": {
        "type": "object", "additionalProperties": false, "required": ["format", "dataBase64"],
        "properties": { "format": { "type": "string", "enum": ["docx"] }, "dataBase64": { "type": "string", "format": "byte" } }
      },
      "Command": { "type": "object", "properties": { "type": { "type": "string" }, "target": { "type": "object", "properties": { "nodeId": { "type": "string" }, "from": { "type": "integer" }, "to": { "type": "integer" } } }, "text": { "type": "string" } } }
    }
  }
}`
