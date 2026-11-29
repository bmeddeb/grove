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
    "/v1/auth/exchange": { "post": { "summary": "Exchange host identity assertion for Grove token", "responses": { "200": { "description": "token" }, "400": { "$ref": "#/components/responses/Error" } } } },
    "/v1/assets": { "post": { "summary": "Upload asset", "responses": { "201": { "description": "created" } } } },
    "/v1/assets/{id}": { "delete": { "summary": "Delete unreferenced asset", "responses": { "204": { "description": "deleted" }, "400": { "$ref": "#/components/responses/Error" } } } },
    "/v1/documents/{id}/assets/{assetId}/reference": { "post": { "summary": "Reference asset in document", "responses": { "201": { "description": "ok" } } } }
  },
  "components": {
    "responses": { "Error": { "description": "Typed error", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } } },
    "schemas": {
      "Error": { "type": "object", "properties": { "error": { "type": "object", "properties": { "code": { "type": "string", "enum": ["not_found", "conflict", "unauthenticated", "permission_denied", "idempotency_mismatch", "invalid_schema", "invalid_command", "invalid_offset", "node_not_found", "unknown_node", "unknown_mark", "asset_referenced", "unknown_identity", "internal"] }, "message": { "type": "string" } } } } },
      "Command": { "type": "object", "properties": { "type": { "type": "string" }, "target": { "type": "object", "properties": { "nodeId": { "type": "string" }, "from": { "type": "integer" }, "to": { "type": "integer" } } }, "text": { "type": "string" } } }
    }
  }
}`
