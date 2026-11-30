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
      "post": {
        "summary": "Submit a Grove document command",
        "description": "Apply an intent against the document head. A keyed editor submission replays its stored outcome by document and key. Agents use document-scoped tokens and keys bound to their principal, document, and request. See docs/architecture/DOCUMENT_COMMANDS.md for the revision rules and examples.",
        "security": [{ "BearerAuth": [] }],
        "parameters": [{ "name": "id", "in": "path", "required": true, "description": "Opaque document ID returned by Grove.", "schema": { "type": "string", "minLength": 1 } }],
        "requestBody": { "required": true, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/DocumentCommandRequestV1" } } } },
        "responses": {
          "200": { "description": "Accepted command or replay of an accepted result", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/DocumentCommandResultV1" } } } },
          "400": { "description": "Invalid command, snapshot, target range, or agent content", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } },
          "401": { "description": "A valid bearer token is required", "headers": { "WWW-Authenticate": { "schema": { "type": "string", "enum": ["Bearer"] } } }, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } },
          "403": { "description": "Principal lacks document write permission or the required credential scope", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } },
          "404": { "description": "Document not found", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } },
          "409": { "description": "conflict for a stale base revision, or idempotency_mismatch for a changed agent submission", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" }, "examples": {
            "conflict": { "value": { "error": { "code": "conflict", "message": "base revision does not match head" } } },
            "idempotencyMismatch": { "value": { "error": { "code": "idempotency_mismatch", "message": "the key already identifies a different submission" } } }
          } } } },
          "413": { "description": "Agent request exceeds the body limit", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } },
          "429": { "description": "Agent principal exceeds its write rate limit", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } },
          "500": { "description": "Internal service error", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } }
        }
      }
    },
    "/v1/documents/{id}/versions": { "get": {
      "summary": "Read cursor-paginated document revisions",
      "description": "With view=summary, return lightweight revision metadata in newest-first order for a human editor. Omit view for the legacy ascending snapshot list with read permission.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "view", "in": "query", "schema": { "type": "string", "enum": ["summary"] } },
        { "name": "before", "in": "query", "description": "Exclusive revision cursor for the summary view. Omit to start at the newest revision.", "schema": { "type": "integer", "format": "int64", "minimum": 1 } },
        { "name": "after", "in": "query", "description": "Exclusive revision cursor for the legacy snapshot list.", "schema": { "type": "integer", "format": "int64", "minimum": 0 } },
        { "name": "limit", "in": "query", "schema": { "type": "integer", "minimum": 1, "maximum": 200, "default": 50 } }
      ],
      "responses": {
        "200": { "description": "A revision page. The summary view includes nextBefore when older entries exist.", "content": { "application/json": { "schema": { "anyOf": [
          { "$ref": "#/components/schemas/DocumentVersionSummaryPage" },
          { "type": "object", "required": ["versions"], "properties": { "versions": { "type": "array", "nullable": true, "items": { "type": "object", "required": ["Revision", "Snapshot"] } } } }
        ] } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/versions/{revision}": { "get": {
      "summary": "Preview one immutable document revision",
      "description": "Requires a human editor. Images in the revision use the existing document asset endpoint and its document read policy.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "revision", "in": "path", "required": true, "schema": { "type": "integer", "format": "int64", "minimum": 1 } }
      ],
      "responses": {
        "200": { "description": "The selected immutable revision", "content": { "application/json": { "schema": {
          "type": "object", "required": ["revision", "contentHash", "snapshot"], "properties": {
            "revision": { "type": "integer", "format": "int64", "minimum": 1 },
            "contentHash": { "type": "string" }, "snapshot": { "$ref": "#/components/schemas/DocumentSnapshotV1" }
          }
        } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/versions/{revision}/restore": { "post": {
      "summary": "Restore a historical snapshot as a new document revision",
      "description": "Requires a human editor. Creates one attributed revision from the selected content, keeping the previous history and recording restoredFromRevision in the operation log.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "revision", "in": "path", "required": true, "schema": { "type": "integer", "format": "int64", "minimum": 1 } }
      ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "required": ["baseRevision", "idempotencyKey"], "additionalProperties": false,
        "properties": {
          "baseRevision": { "type": "integer", "format": "int64", "minimum": 1, "description": "The shared head reviewed before confirmation." },
          "idempotencyKey": { "type": "string", "minLength": 1, "maxLength": 128, "description": "1 to 128 bytes with a non-whitespace character and no NUL. Reuse only for the same source revision and reviewed head." }
        }
      } } } },
      "responses": {
        "200": { "description": "Accepted restore or replay of its original result", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/DocumentCommandResultV1" } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
        "409": { "description": "A stale restore includes the current revision and snapshot. A changed request with a reused key returns idempotency_mismatch.", "content": { "application/json": { "schema": { "allOf": [
          { "$ref": "#/components/schemas/Error" },
          { "type": "object", "properties": { "revision": { "type": "integer", "format": "int64", "minimum": 1 }, "snapshot": { "$ref": "#/components/schemas/DocumentSnapshotV1" } } }
        ] } } } },
        "413": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/sync": {
      "get": {
        "summary": "Open a Grove collaboration WebSocket",
        "description": "Upgrade using the grove.sync.v1 subprotocol and a verified Grove token. See docs/architecture/COLLABORATION.md for message shapes and reconnect semantics. The socket also broadcasts additive annotation events (see AnnotationEvent) for comment and suggestion lifecycle changes, including anchored events after a content acceptance; these carry no revision or snapshot.",
        "parameters": [{ "name": "id", "in": "path", "required": true, "schema": { "type": "string" } }],
        "responses": { "101": { "description": "WebSocket upgrade" }, "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" }, "403": { "$ref": "#/components/responses/Error" } }
      }
    },
    "/v1/documents/{id}/operations": { "get": { "summary": "Cursor-paginated audit log", "description": "Restore operations include restoredFromRevision.", "responses": { "200": { "description": "ok" } } } },
    "/v1/documents/{id}/comments": {
      "post": {
        "summary": "Create a comment thread",
        "description": "Requires comment permission (owner, editor, or commenter). An optional anchor addresses a text range; omit it for a document-level comment. A keyed create replays its stored thread. Annotations never advance the content revision.",
        "security": [{ "BearerAuth": [] }],
        "parameters": [{ "name": "id", "in": "path", "required": true, "schema": { "type": "string" } }],
        "requestBody": { "required": true, "content": { "application/json": { "schema": {
          "type": "object", "required": ["body"], "properties": {
            "anchor": { "$ref": "#/components/schemas/AnnotationAnchor" },
            "baseRevision": { "type": "integer", "format": "int64", "minimum": 0, "description": "Document revision the anchor was selected from. Omission or zero uses the locked head for legacy requests." },
            "body": { "type": "string", "minLength": 1, "description": "Up to 10000 Unicode code points after normalization." },
            "idempotencyKey": { "type": "string", "description": "Optional retry key; reuse only for the same request." }
          }
        } } } },
        "responses": {
          "201": { "description": "Created thread", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/CommentThread" } } } },
          "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
          "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
          "409": { "$ref": "#/components/responses/Error" }
        }
      },
      "get": {
        "summary": "List comment threads",
        "description": "Requires document read permission. Filter by status; an omitted filter returns all threads.",
        "security": [{ "BearerAuth": [] }],
        "parameters": [
          { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
          { "name": "status", "in": "query", "schema": { "type": "string", "enum": ["open", "resolved", "all"], "default": "all" } }
        ],
        "responses": {
          "200": { "description": "Threads with their messages", "content": { "application/json": { "schema": { "type": "object", "required": ["threads"], "properties": { "threads": { "type": "array", "items": { "$ref": "#/components/schemas/CommentThread" } } } } } } },
          "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
          "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" }
        }
      }
    },
    "/v1/documents/{id}/comments/{threadId}/messages": { "post": {
      "summary": "Reply to a comment thread",
      "description": "Requires comment permission. A keyed reply replays its stored reply-time state.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "threadId", "in": "path", "required": true, "schema": { "type": "string" } }
      ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "required": ["body"], "properties": {
          "body": { "type": "string", "minLength": 1 }, "idempotencyKey": { "type": "string" }
        }
      } } } },
      "responses": {
        "201": { "description": "Thread including the new reply", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/CommentThread" } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
        "409": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/comments/{threadId}/messages/{msgId}": {
      "patch": {
        "summary": "Edit a comment message",
        "description": "Only the message author with comment permission may edit. baseVersion must match the message version; a stale edit returns conflict with the current thread.",
        "security": [{ "BearerAuth": [] }],
        "parameters": [
          { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
          { "name": "threadId", "in": "path", "required": true, "schema": { "type": "string" } },
          { "name": "msgId", "in": "path", "required": true, "schema": { "type": "string" } }
        ],
        "requestBody": { "required": true, "content": { "application/json": { "schema": {
          "type": "object", "required": ["body", "baseVersion"], "properties": {
            "body": { "type": "string", "minLength": 1 }, "baseVersion": { "type": "integer", "format": "int64", "minimum": 1 }
          }
        } } } },
        "responses": {
          "200": { "description": "Updated thread", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/CommentThread" } } } },
          "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
          "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
          "409": { "description": "Stale baseVersion; the body includes the current thread.", "content": { "application/json": { "schema": { "allOf": [
            { "$ref": "#/components/schemas/Error" }, { "type": "object", "properties": { "thread": { "$ref": "#/components/schemas/CommentThread" } } }
          ] } } } }
        }
      },
      "delete": {
        "summary": "Delete a comment message",
        "description": "Only the message author with comment permission may delete. The message becomes a tombstone; the thread is retained.",
        "security": [{ "BearerAuth": [] }],
        "parameters": [
          { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
          { "name": "threadId", "in": "path", "required": true, "schema": { "type": "string" } },
          { "name": "msgId", "in": "path", "required": true, "schema": { "type": "string" } }
        ],
        "requestBody": { "required": true, "content": { "application/json": { "schema": {
          "type": "object", "required": ["baseVersion"], "properties": { "baseVersion": { "type": "integer", "format": "int64", "minimum": 1 } }
        } } } },
        "responses": {
          "200": { "description": "Updated thread", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/CommentThread" } } } },
          "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
          "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
          "409": { "$ref": "#/components/responses/Error" }
        }
      }
    },
    "/v1/documents/{id}/comments/{threadId}/resolve": { "post": {
      "summary": "Resolve a comment thread",
      "description": "The thread author or a principal with write permission (owner or editor) may resolve. baseVersion must match the thread version.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "threadId", "in": "path", "required": true, "schema": { "type": "string" } }
      ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "required": ["baseVersion"], "properties": { "baseVersion": { "type": "integer", "format": "int64", "minimum": 1 } }
      } } } },
      "responses": {
        "200": { "description": "Resolved thread", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/CommentThread" } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
        "409": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/comments/{threadId}/reopen": { "post": {
      "summary": "Reopen a resolved comment thread",
      "description": "The thread author or a principal with write permission may reopen. baseVersion must match the thread version.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "threadId", "in": "path", "required": true, "schema": { "type": "string" } }
      ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "required": ["baseVersion"], "properties": { "baseVersion": { "type": "integer", "format": "int64", "minimum": 1 } }
      } } } },
      "responses": {
        "200": { "description": "Reopened thread", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/CommentThread" } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
        "409": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/suggestions": {
      "post": {
        "summary": "Propose a suggestion",
        "description": "Requires write permission (owner or editor). A suggestion is one held document command plus the revision it was authored against; it does not change content until accepted.",
        "security": [{ "BearerAuth": [] }],
        "parameters": [{ "name": "id", "in": "path", "required": true, "schema": { "type": "string" } }],
        "requestBody": { "required": true, "content": { "application/json": { "schema": {
          "type": "object", "required": ["baseRevision", "command"], "properties": {
            "baseRevision": { "type": "integer", "format": "int64", "minimum": 1 },
            "idempotencyKey": { "type": "string" },
            "command": { "$ref": "#/components/schemas/Command" }
          }
        } } } },
        "responses": {
          "201": { "description": "Proposed suggestion", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Suggestion" } } } },
          "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
          "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
          "409": { "$ref": "#/components/responses/Error" }
        }
      },
      "get": {
        "summary": "List suggestions",
        "description": "Requires document read permission. Filter by status; an omitted filter returns all suggestions.",
        "security": [{ "BearerAuth": [] }],
        "parameters": [
          { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
          { "name": "status", "in": "query", "schema": { "type": "string", "enum": ["open", "accepted", "rejected", "withdrawn", "all"], "default": "all" } }
        ],
        "responses": {
          "200": { "description": "Suggestions", "content": { "application/json": { "schema": { "type": "object", "required": ["suggestions"], "properties": { "suggestions": { "type": "array", "items": { "$ref": "#/components/schemas/Suggestion" } } } } } } },
          "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
          "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" }
        }
      }
    },
    "/v1/documents/{id}/suggestions/{sid}/accept": { "post": {
      "summary": "Accept a suggestion",
      "description": "Requires write permission. Accepts through the ordinary command path with rebase. On a content conflict the suggestion stays open and the response carries the current suggestion and document head so the reviewer can rebase or reject. The acceptor is recorded as the operation actor; the proposer remains the suggestion author.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "sid", "in": "path", "required": true, "schema": { "type": "string" } }
      ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "required": ["baseVersion"], "properties": { "baseVersion": { "type": "integer", "format": "int64", "minimum": 1 } }
      } } } },
      "responses": {
        "200": { "description": "Accepted suggestion and the resulting document revision", "content": { "application/json": { "schema": {
          "type": "object", "required": ["suggestion", "revision", "hash", "snapshot"], "properties": {
            "suggestion": { "$ref": "#/components/schemas/Suggestion" },
            "revision": { "type": "integer", "format": "int64", "minimum": 1 },
            "hash": { "type": "string" }, "snapshot": { "$ref": "#/components/schemas/DocumentSnapshotV1" }
          }
        } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
        "409": { "description": "Content conflict; the suggestion stays open. The body includes the current suggestion and document head revision.", "content": { "application/json": { "schema": { "allOf": [
          { "$ref": "#/components/schemas/Error" },
          { "type": "object", "properties": { "suggestion": { "$ref": "#/components/schemas/Suggestion" }, "revision": { "type": "integer", "format": "int64", "minimum": 1 } } }
        ] } } } }
      }
    } },
    "/v1/documents/{id}/suggestions/{sid}/reject": { "post": {
      "summary": "Reject a suggestion",
      "description": "Requires write permission. baseVersion must match the suggestion version.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "sid", "in": "path", "required": true, "schema": { "type": "string" } }
      ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "required": ["baseVersion"], "properties": { "baseVersion": { "type": "integer", "format": "int64", "minimum": 1 } }
      } } } },
      "responses": {
        "200": { "description": "Rejected suggestion", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Suggestion" } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
        "409": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/suggestions/{sid}/withdraw": { "post": {
      "summary": "Withdraw a suggestion",
      "description": "Only the proposing author with write permission may withdraw. baseVersion must match the suggestion version.",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "sid", "in": "path", "required": true, "schema": { "type": "string" } }
      ],
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "required": ["baseVersion"], "properties": { "baseVersion": { "type": "integer", "format": "int64", "minimum": 1 } }
      } } } },
      "responses": {
        "200": { "description": "Withdrawn suggestion", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Suggestion" } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
        "409": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/workbooks": { "post": {
      "summary": "Create a workbook at revision 1",
      "description": "Requires a human principal with tenant write access. Omit the envelope to create a blank workbook. The request limit is 32 MiB.",
      "security": [{ "BearerAuth": [] }],
      "requestBody": { "required": true, "content": { "application/json": { "schema": {
        "type": "object", "additionalProperties": false, "required": ["tenantId"],
        "properties": { "tenantId": { "type": "string" }, "title": { "type": "string" }, "metadata": { "type": "object" }, "envelope": { "$ref": "#/components/schemas/WorkbookEnvelope" } }
      } } } },
      "responses": { "201": { "description": "Workbook created" }, "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" }, "403": { "$ref": "#/components/responses/Error" }, "413": { "$ref": "#/components/responses/Error" } }
    } },
    "/v1/workbooks/import": { "post": {
      "summary": "Create a workbook from CSV or XLSX",
      "description": "Requires a human principal with tenant write access. The workbook starts at revision 1 with import provenance. CSV is limited to 4 MiB and one million grid positions. XLSX archives are limited to 16 MiB and 32 MiB of parsed XML. The JSON request limit is 25,231,360 bytes.",
      "security": [{ "BearerAuth": [] }],
      "requestBody": { "required": true, "content": { "application/json": { "schema": { "oneOf": [
        { "$ref": "#/components/schemas/CSVWorkbookImportRequest" }, { "$ref": "#/components/schemas/XLSXWorkbookImportRequest" }
      ] } } } },
      "responses": {
        "201": { "description": "Workbook created at revision 1", "headers": {
          "Location": { "description": "Path of the created workbook", "schema": { "type": "string" } }
        }, "content": { "application/json": { "schema": { "$ref": "#/components/schemas/ImportedWorkbook" } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "413": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/workbooks/{id}": {
      "parameters": [{ "$ref": "#/components/parameters/WorkbookId" }],
      "get": {
        "summary": "Read a workbook and its confirmed head revision",
        "security": [{ "BearerAuth": [] }],
        "responses": { "200": { "description": "Workbook head", "content": { "application/json": { "schema": {
          "type": "object", "required": ["workbook", "envelope", "revision"],
          "properties": { "workbook": { "type": "object" }, "envelope": { "$ref": "#/components/schemas/WorkbookEnvelope" }, "revision": { "type": "integer", "minimum": 1 } }
        } } } }, "401": { "$ref": "#/components/responses/Error" }, "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" } }
      }
    },
    "/v1/workbooks/{id}/versions": {
      "parameters": [{ "$ref": "#/components/parameters/WorkbookId" }],
      "get": { "summary": "Read immutable workbook revision history", "security": [{ "BearerAuth": [] }],
        "parameters": [{ "name": "after", "in": "query", "schema": { "type": "integer", "minimum": 0 } }, { "name": "limit", "in": "query", "schema": { "type": "integer", "minimum": 1 } }],
        "responses": { "200": { "description": "Workbook revisions" }, "401": { "$ref": "#/components/responses/Error" }, "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" } }
      }
    },
    "/v1/workbooks/{id}/export": {
      "parameters": [{ "$ref": "#/components/parameters/WorkbookId" }],
      "get": {
        "summary": "Export the confirmed workbook head as XLSX or CSV",
        "description": "Requires workbook read access. The returned revision identifies the exact snapshot used for conversion. XLSX includes all tabs and transfers current values. CSV includes a single tab.",
        "security": [{ "BearerAuth": [] }],
        "parameters": [
          { "name": "format", "in": "query", "schema": { "type": "string", "enum": ["xlsx", "csv"], "default": "xlsx" } },
          { "name": "sheetId", "in": "query", "description": "Selects a CSV tab by its stable ID. Omit to use the first tab. Supply this parameter only for CSV.", "schema": { "type": "string", "minLength": 1 } }
        ],
        "responses": {
          "200": { "description": "Converted data and its source revision", "content": { "application/json": { "schema": { "oneOf": [
            { "$ref": "#/components/schemas/CSVWorkbookExport" }, { "$ref": "#/components/schemas/XLSXWorkbookExport" }
          ] } } } },
          "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
          "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" },
          "413": { "$ref": "#/components/responses/Error" }
        }
      }
    },
    "/v1/workbooks/{id}/commands": {
      "parameters": [{ "$ref": "#/components/parameters/WorkbookId" }],
      "post": {
        "summary": "Submit a workbook intent with a base revision and retry key",
        "description": "Requires a human editor. A stale intent may be rebased if the changes are disjoint and unambiguous. Retries must resend the original request with the same key.",
        "security": [{ "BearerAuth": [] }],
        "requestBody": { "required": true, "content": { "application/json": { "schema": {
          "type": "object", "additionalProperties": false, "required": ["baseRevision", "idempotencyKey", "command"],
          "properties": { "baseRevision": { "type": "integer", "minimum": 1 }, "idempotencyKey": { "type": "string", "minLength": 1, "description": "Nonblank retry key of at most 128 UTF-8 bytes. NUL is disallowed." }, "command": { "$ref": "#/components/schemas/WorkbookCommand" } }
        } } } },
        "responses": { "200": { "description": "Accepted workbook revision", "content": { "application/json": { "schema": {
          "type": "object", "required": ["revision", "hash", "snapshot", "replayed"],
          "properties": { "revision": { "type": "integer", "minimum": 1 }, "hash": { "type": "string" }, "snapshot": { "$ref": "#/components/schemas/WorkbookEnvelope" }, "replayed": { "type": "boolean" } }
        } } } }, "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" }, "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" }, "409": { "$ref": "#/components/responses/Error" }, "413": { "$ref": "#/components/responses/Error" } }
      }
    },
    "/v1/workbooks/{id}/sync": {
      "parameters": [{ "$ref": "#/components/parameters/WorkbookId" }],
      "get": {
        "summary": "Open a Grove workbook collaboration WebSocket",
        "description": "Upgrade with grove.sync.v1 and a verified Grove token. The socket sends workbook snapshots and accepts workbook commands and range presence.",
        "responses": { "101": { "description": "WebSocket upgrade" }, "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" }, "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" } }
      }
    },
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
        { "name": "format", "in": "query", "schema": { "type": "string", "enum": ["html", "text", "markdown", "docx", "pdf"], "default": "html" } }
      ],
      "responses": {
        "200": { "description": "Document content in the requested format", "content": { "application/json": { "schema": { "oneOf": [
          { "$ref": "#/components/schemas/TextExport" }, { "$ref": "#/components/schemas/DOCXExport" },
          { "$ref": "#/components/schemas/PDFExport" }
        ] } } } },
        "400": { "$ref": "#/components/responses/Error" }, "401": { "$ref": "#/components/responses/Error" },
        "403": { "$ref": "#/components/responses/Error" }, "404": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/assets": { "post": { "summary": "Upload asset", "responses": { "201": { "description": "created" } } } },
    "/v1/assets/{id}": { "delete": { "summary": "Delete unreferenced asset", "responses": { "204": { "description": "deleted" }, "400": { "$ref": "#/components/responses/Error" } } } },
    "/v1/documents/{id}/assets/{assetId}": { "get": {
      "summary": "Read a raster image pinned to a document revision",
      "security": [{ "BearerAuth": [] }],
      "parameters": [
        { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } },
        { "name": "assetId", "in": "path", "required": true, "schema": { "type": "string" } }
      ],
      "responses": {
        "200": { "description": "Image bytes", "content": {
          "image/png": { "schema": { "type": "string", "format": "binary" } },
          "image/jpeg": { "schema": { "type": "string", "format": "binary" } },
          "image/gif": { "schema": { "type": "string", "format": "binary" } },
          "image/webp": { "schema": { "type": "string", "format": "binary" } }
        } },
        "401": { "$ref": "#/components/responses/Error" }, "403": { "$ref": "#/components/responses/Error" },
        "404": { "$ref": "#/components/responses/Error" }
      }
    } },
    "/v1/documents/{id}/assets/{assetId}/reference": { "post": { "summary": "Reference asset in document", "responses": { "201": { "description": "ok" } } } }
  },
  "components": {
    "securitySchemes": { "BearerAuth": { "type": "http", "scheme": "bearer" } },
    "parameters": { "WorkbookId": { "name": "id", "in": "path", "required": true, "schema": { "type": "string" } } },
    "responses": { "Error": { "description": "Typed error", "content": { "application/json": { "schema": { "$ref": "#/components/schemas/Error" } } } } },
    "schemas": {
      "DocumentVersionSummaryPage": {
        "type": "object", "required": ["versions"], "properties": {
          "versions": { "type": "array", "items": { "type": "object", "required": ["revision"], "properties": {
            "revision": { "type": "integer", "format": "int64", "minimum": 1 },
            "authorId": { "type": "string" }, "authorName": { "type": "string" },
            "createdAt": { "type": "string", "format": "date-time" }, "source": { "type": "string" }
          } } },
          "nextBefore": { "type": "integer", "format": "int64", "minimum": 1 }
        }
      },
      "CSVWorkbookImportRequest": {
        "type": "object", "additionalProperties": false, "required": ["tenantId", "format", "data"],
        "properties": { "tenantId": { "type": "string", "minLength": 1 }, "title": { "type": "string" },
          "format": { "type": "string", "enum": ["csv"] }, "data": { "type": "string" } }
      },
      "XLSXWorkbookImportRequest": {
        "type": "object", "additionalProperties": false, "required": ["tenantId", "format", "dataBase64"],
        "properties": { "tenantId": { "type": "string", "minLength": 1 }, "title": { "type": "string" },
          "format": { "type": "string", "enum": ["xlsx"] }, "dataBase64": { "type": "string", "format": "byte", "minLength": 1 } }
      },
      "ImportedWorkbook": {
        "type": "object", "required": ["ID", "TenantID", "CreatedBy", "Kind", "Title", "HeadRevision", "Status"],
        "properties": {
          "ID": { "type": "string" }, "TenantID": { "type": "string" }, "CreatedBy": { "type": "string" },
          "Kind": { "type": "string", "enum": ["workbook"] }, "Title": { "type": "string" },
          "HeadRevision": { "type": "integer", "enum": [1] }, "Status": { "type": "string", "enum": ["active"] },
          "Metadata": { "type": "object", "nullable": true }, "DeletedAt": { "type": "string", "format": "date-time", "nullable": true }
        }
      },
      "CSVWorkbookExport": {
        "type": "object", "additionalProperties": false, "required": ["format", "revision", "content"],
        "properties": { "format": { "type": "string", "enum": ["csv"] },
          "revision": { "type": "integer", "format": "int64", "minimum": 1 }, "content": { "type": "string" } }
      },
      "XLSXWorkbookExport": {
        "type": "object", "additionalProperties": false, "required": ["format", "revision", "dataBase64"],
        "properties": { "format": { "type": "string", "enum": ["xlsx"] },
          "revision": { "type": "integer", "format": "int64", "minimum": 1 }, "dataBase64": { "type": "string", "format": "byte" } }
      },
      "WorkbookEnvelope": {
        "type": "object", "required": ["schema", "schemaVersion", "content"],
        "properties": {
          "schema": { "type": "string", "enum": ["grove.workbook"] },
          "schemaVersion": { "type": "integer", "enum": [1] },
          "metadata": { "type": "object" },
          "content": { "type": "object", "required": ["sheets"], "properties": {
            "sheets": { "type": "array", "minItems": 1, "items": { "type": "object", "required": ["id", "name", "cells"], "properties": {
              "id": { "type": "string" }, "name": { "type": "string" },
              "cells": { "type": "array", "items": { "type": "object", "required": ["row", "col", "value"], "properties": {
                "row": { "type": "integer", "minimum": 0 }, "col": { "type": "integer", "minimum": 0 },
                "value": { "description": "JSON scalar, including null" }, "formula": { "type": "string" }
              } } }
            } } }
          } }
        }
      },
      "WorkbookCommand": {
        "type": "object", "additionalProperties": false, "required": ["type"],
        "properties": {
          "type": { "type": "string", "enum": ["workbook.read", "workbook.setCell", "workbook.clearCell", "workbook.setRange", "workbook.clearRange", "workbook.insertRows", "workbook.deleteRows", "workbook.insertCols", "workbook.deleteCols", "workbook.addSheet", "workbook.removeSheet", "workbook.renameSheet"] },
          "target": { "type": "object", "additionalProperties": false, "properties": {
            "sheetId": { "type": "string" }, "row": { "type": "integer", "minimum": 0 }, "col": { "type": "integer", "minimum": 0 },
            "toRow": { "type": "integer", "minimum": 0 }, "toCol": { "type": "integer", "minimum": 0 }, "count": { "type": "integer", "minimum": 1 }
          } },
          "value": { "description": "JSON scalar, including null" },
          "values": { "type": "array", "items": { "type": "array", "items": { "description": "JSON scalar, including null" } } },
          "name": { "type": "string" }, "newId": { "type": "string" }
        }
      },
      "Error": { "type": "object", "required": ["error"], "properties": { "error": { "type": "object", "required": ["code", "message"], "properties": { "code": { "type": "string", "enum": ["not_found", "conflict", "unauthenticated", "permission_denied", "idempotency_mismatch", "invalid_schema", "invalid_command", "invalid_offset", "invalid_target", "invalid_value", "invalid_format", "payload_too_large", "node_not_found", "unknown_node", "unknown_mark", "asset_referenced", "unknown_identity", "unsafe_content", "rate_limited", "proposal_not_pending", "internal"] }, "message": { "type": "string" } } } } },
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
        "properties": { "format": { "type": "string", "enum": ["html", "text", "markdown"] }, "content": { "type": "string" } }
      },
      "DOCXExport": {
        "type": "object", "additionalProperties": false, "required": ["format", "dataBase64"],
        "properties": { "format": { "type": "string", "enum": ["docx"] }, "dataBase64": { "type": "string", "format": "byte" } }
      },
      "PDFExport": {
        "type": "object", "additionalProperties": false, "required": ["format", "dataBase64"],
        "properties": { "format": { "type": "string", "enum": ["pdf"] }, "dataBase64": { "type": "string", "format": "byte" } }
      },
      "DocumentCommandRequestV1": {
        "type": "object", "required": ["baseRevision", "command"],
        "properties": {
          "baseRevision": { "type": "integer", "format": "int64", "minimum": 1, "description": "The revision on which this intent is based." },
          "idempotencyKey": { "type": "string", "description": "Reuse the key when retrying the same submission. Optional for editor commands. Agents require 1 to 128 Unicode characters, including a non-whitespace character, with no NUL." },
          "command": { "$ref": "#/components/schemas/Command" }
        },
        "example": {
          "baseRevision": 1, "idempotencyKey": "edit-31",
          "command": { "type": "document.replaceText", "target": { "nodeId": "p-1", "from": 0, "to": 5 }, "text": "Welcome" }
        }
      },
      "DocumentCommandResultV1": {
        "type": "object", "required": ["revision", "hash", "snapshot", "replayed"],
        "properties": {
          "revision": { "type": "integer", "format": "int64", "minimum": 1, "description": "Revision created by the accepted command. A replay returns the original revision." },
          "hash": { "type": "string", "pattern": "^[0-9a-f]{64}$", "description": "SHA-256 content hash of the normalized canonical snapshot, in hexadecimal." },
          "snapshot": { "$ref": "#/components/schemas/DocumentSnapshotV1" },
          "replayed": { "type": "boolean", "description": "True if this is the stored result of a prior submission." }
        }
      },
      "DocumentSnapshotV1": {
        "type": "object", "required": ["schema", "schemaVersion", "content"],
        "description": "Grove document envelope. Versions 2, 3, and 4 add tables, images, and page setup respectively. See core/document/schema_v1.json through core/document/schema_v4.json for structural constraints.",
        "properties": {
          "schema": { "type": "string", "enum": ["grove.document"] },
          "schemaVersion": { "type": "integer", "enum": [1, 2, 3, 4] },
          "content": { "type": "object", "required": ["type"], "properties": {
            "type": { "type": "string", "enum": ["doc"] },
            "content": { "type": "array", "items": { "$ref": "#/components/schemas/DocumentNodeV1" } },
            "attrs": { "type": "object" }
          } },
          "metadata": { "type": "object", "description": "Content-scoped metadata. Product metadata belongs to the document record." },
          "pageSetup": { "$ref": "#/components/schemas/DocumentPageSetup" }
        }
      },
      "DocumentPageSetup": {
        "type": "object", "nullable": true, "additionalProperties": false,
        "description": "A document-wide page layout in twips (1,440 per inch). Opposing margins must leave room for the document body. Omitted margins are zero. Header and footer are plain text.",
        "required": ["widthTwips", "heightTwips"],
        "properties": {
          "widthTwips": { "type": "integer", "minimum": 1440, "maximum": 31680 },
          "heightTwips": { "type": "integer", "minimum": 1440, "maximum": 31680 },
          "marginTopTwips": { "type": "integer", "minimum": 0, "maximum": 31679 },
          "marginRightTwips": { "type": "integer", "minimum": 0, "maximum": 31679 },
          "marginBottomTwips": { "type": "integer", "minimum": 0, "maximum": 31679 },
          "marginLeftTwips": { "type": "integer", "minimum": 0, "maximum": 31679 },
          "header": { "type": "string" },
          "footer": { "type": "string" }
        }
      },
      "DocumentNodeV1": {
        "type": "object", "required": ["type"],
        "properties": {
          "type": { "type": "string", "enum": ["paragraph", "heading", "bulletList", "orderedList", "listItem", "table", "tableRow", "tableCell", "tableHeader", "image", "text"] },
          "content": { "type": "array", "items": { "$ref": "#/components/schemas/DocumentNodeV1" } },
          "attrs": { "type": "object" },
          "text": { "type": "string" },
          "marks": { "type": "array", "items": { "type": "object", "required": ["type"], "properties": {
            "type": { "type": "string", "enum": ["bold", "italic", "code", "link"] }, "attrs": { "type": "object" }
          } } }
        }
      },
      "DocumentTargetV1": {
        "type": "object",
        "description": "Addresses a text block or table by its stable ID. Text offsets count Unicode code points and the end offset is exclusive. Omitted offsets decode as zero. Block-only commands ignore unused offsets.",
        "properties": { "nodeId": { "type": "string" }, "from": { "type": "integer" }, "to": { "type": "integer" } }
      },
      "DocumentBlockTargetV1": {
        "allOf": [
          { "$ref": "#/components/schemas/DocumentTargetV1" },
          { "type": "object", "required": ["nodeId"], "properties": { "nodeId": { "type": "string", "minLength": 1 } } }
        ]
      },
      "DocumentTextRangeV1": {
        "allOf": [
          { "$ref": "#/components/schemas/DocumentBlockTargetV1" },
          { "type": "object", "properties": { "from": { "type": "integer", "minimum": 0 }, "to": { "type": "integer", "minimum": 0 } } }
        ]
      },
      "DocumentNonemptyRangeV1": {
        "allOf": [
          { "$ref": "#/components/schemas/DocumentTextRangeV1" },
          { "type": "object", "required": ["to"], "properties": { "to": { "type": "integer", "minimum": 1 } } }
        ]
      },
      "Command": {
        "type": "object", "required": ["type"],
        "properties": {
          "type": { "type": "string", "enum": ["document.read", "document.insertText", "document.replaceText", "document.formatRange", "document.setLink", "document.removeLink", "document.setBlockType", "document.splitBlock", "document.mergeWithPrevious", "document.toggleList", "document.insertTable", "document.removeTable", "document.insertImage", "document.removeImage", "document.setPageSetup"] },
          "target": { "$ref": "#/components/schemas/DocumentTargetV1" },
          "text": { "type": "string", "default": "", "description": "Inserted or replacement text. Empty replacement text deletes the selected range." },
          "mark": { "type": "string" },
          "action": { "type": "string" },
          "href": { "type": "string", "description": "Link URL. Use HTTP, HTTPS, or mailto. Agent HTTP and HTTPS links require // after the scheme." },
          "blockType": { "type": "string" },
          "level": { "type": "integer" },
          "newId": { "type": "string", "description": "Fresh ID for the trailing text block created by a split or a newly inserted table or image." },
          "listType": { "type": "string" },
          "rows": { "type": "integer", "minimum": 1, "maximum": 64 },
          "cols": { "type": "integer", "minimum": 1, "maximum": 32 },
          "assetId": { "type": "string", "pattern": "^[A-Za-z0-9_-]{1,128}$", "description": "Identifier of an uploaded raster asset in the document's tenant." },
          "alt": { "type": "string", "description": "Optional alternative text for the inserted image." },
          "pageSetup": { "$ref": "#/components/schemas/DocumentPageSetup" }
        },
        "oneOf": [
          { "type": "object", "properties": { "type": { "enum": ["document.read"] } } },
          { "type": "object", "required": ["target"], "properties": { "type": { "enum": ["document.insertText", "document.replaceText"] }, "target": { "$ref": "#/components/schemas/DocumentTextRangeV1" } } },
          { "type": "object", "required": ["target", "mark", "action"], "properties": { "type": { "enum": ["document.formatRange"] }, "target": { "$ref": "#/components/schemas/DocumentNonemptyRangeV1" }, "mark": { "enum": ["bold", "italic", "code"] }, "action": { "enum": ["add", "remove", "toggle"] } } },
          { "type": "object", "required": ["target", "href"], "properties": { "type": { "enum": ["document.setLink"] }, "target": { "$ref": "#/components/schemas/DocumentNonemptyRangeV1" }, "href": { "type": "string", "minLength": 1 } } },
          { "type": "object", "required": ["target"], "properties": { "type": { "enum": ["document.removeLink"] }, "target": { "$ref": "#/components/schemas/DocumentNonemptyRangeV1" } } },
          { "type": "object", "required": ["target", "blockType"], "properties": { "type": { "enum": ["document.setBlockType"] }, "target": { "$ref": "#/components/schemas/DocumentBlockTargetV1" }, "blockType": { "enum": ["paragraph"] } } },
          { "type": "object", "required": ["target", "blockType", "level"], "properties": { "type": { "enum": ["document.setBlockType"] }, "target": { "$ref": "#/components/schemas/DocumentBlockTargetV1" }, "blockType": { "enum": ["heading"] }, "level": { "type": "integer", "minimum": 1, "maximum": 6 } } },
          { "type": "object", "required": ["target", "newId"], "properties": { "type": { "enum": ["document.splitBlock"] }, "target": { "allOf": [{ "$ref": "#/components/schemas/DocumentBlockTargetV1" }, { "type": "object", "properties": { "from": { "type": "integer", "minimum": 0 } } }] }, "newId": { "type": "string", "minLength": 1 } } },
          { "type": "object", "required": ["target"], "properties": { "type": { "enum": ["document.mergeWithPrevious"] }, "target": { "$ref": "#/components/schemas/DocumentBlockTargetV1" } } },
          { "type": "object", "required": ["target", "listType"], "properties": { "type": { "enum": ["document.toggleList"] }, "target": { "$ref": "#/components/schemas/DocumentBlockTargetV1" }, "listType": { "enum": ["bulletList", "orderedList"] } } },
          { "type": "object", "required": ["newId", "rows", "cols"], "properties": { "type": { "enum": ["document.insertTable"] }, "newId": { "type": "string", "minLength": 1 }, "target": { "description": "Insert after the target root text block, table, or image. An omitted or empty node ID appends the table." } } },
          { "type": "object", "required": ["target"], "properties": { "type": { "enum": ["document.removeTable"] }, "target": { "$ref": "#/components/schemas/DocumentBlockTargetV1" } } },
          { "type": "object", "required": ["newId", "assetId"], "properties": { "type": { "enum": ["document.insertImage"] }, "newId": { "type": "string", "minLength": 1 }, "target": { "description": "Insert after the target root text block, table, or image. An omitted or empty node ID appends the image." } } },
          { "type": "object", "required": ["target"], "properties": { "type": { "enum": ["document.removeImage"] }, "target": { "$ref": "#/components/schemas/DocumentBlockTargetV1" } } },
          { "type": "object", "description": "Replace the page setup. Omit pageSetup or send null to restore default settings.", "properties": { "type": { "enum": ["document.setPageSetup"] } } }
        ]
      },
      "AnnotationAnchor": {
        "type": "object", "nullable": true,
        "description": "Addresses a text range by stable node ID. Offsets count Unicode code points; the end offset is exclusive. A null anchor marks a document-level comment. Reuses the collaboration addressing type.",
        "required": ["nodeId"], "properties": {
          "nodeId": { "type": "string", "minLength": 1 },
          "from": { "type": "integer", "minimum": 0 },
          "to": { "type": "integer", "minimum": 0 }
        }
      },
      "CommentMessage": {
        "type": "object", "required": ["id", "threadId", "authorId", "createdAt", "body", "deleted", "version"],
        "properties": {
          "id": { "type": "string" }, "threadId": { "type": "string" }, "tenantId": { "type": "string" },
          "authorId": { "type": "string" }, "createdAt": { "type": "string", "format": "date-time" },
          "editedAt": { "type": "string", "format": "date-time", "nullable": true },
          "body": { "type": "string", "description": "Empty for a deleted tombstone." },
          "deleted": { "type": "boolean" }, "version": { "type": "integer", "format": "int64", "minimum": 1 }
        }
      },
      "CommentThread": {
        "type": "object", "required": ["id", "documentId", "orphaned", "resolved", "createdBy", "createdAt", "version"],
        "properties": {
          "id": { "type": "string" }, "documentId": { "type": "string" }, "tenantId": { "type": "string" },
          "anchor": { "$ref": "#/components/schemas/AnnotationAnchor" },
          "anchorVersion": { "type": "integer", "format": "int64", "minimum": 1, "description": "Orders updates to the anchor and orphan flag independently of lifecycle version." },
          "orphaned": { "type": "boolean", "description": "True when the anchored range no longer exists; the frozen anchor is retained." },
          "resolved": { "type": "boolean" },
          "createdBy": { "type": "string" }, "createdAt": { "type": "string", "format": "date-time" },
          "resolvedBy": { "type": "string" }, "resolvedAt": { "type": "string", "format": "date-time", "nullable": true },
          "version": { "type": "integer", "format": "int64", "minimum": 1 },
          "messages": { "type": "array", "items": { "$ref": "#/components/schemas/CommentMessage" } }
        }
      },
      "Suggestion": {
        "type": "object", "required": ["id", "documentId", "command", "baseRevision", "orphaned", "status", "authorId", "createdAt", "version"],
        "properties": {
          "id": { "type": "string" }, "documentId": { "type": "string" }, "tenantId": { "type": "string" },
          "command": { "$ref": "#/components/schemas/Command" },
          "baseRevision": { "type": "integer", "format": "int64", "minimum": 1 },
          "anchor": { "$ref": "#/components/schemas/AnnotationAnchor" },
          "anchorVersion": { "type": "integer", "format": "int64", "minimum": 1, "description": "Orders updates to the anchor and orphan flag independently of lifecycle version." },
          "orphaned": { "type": "boolean" },
          "status": { "type": "string", "enum": ["open", "accepted", "rejected", "withdrawn"] },
          "authorId": { "type": "string", "description": "The proposer; retained after acceptance." },
          "createdAt": { "type": "string", "format": "date-time" },
          "decidedBy": { "type": "string", "description": "The acceptor, rejector, or withdrawer." },
          "decidedAt": { "type": "string", "format": "date-time", "nullable": true },
          "resultRevision": { "type": "integer", "format": "int64", "minimum": 1, "description": "Document revision created by acceptance." },
          "version": { "type": "integer", "format": "int64", "minimum": 1 }
        }
      },
      "AnnotationEvent": {
        "type": "object", "required": ["type", "kind", "action"],
        "description": "Additive collaboration socket broadcast for comment and suggestion lifecycle changes. Carries no revision or snapshot and never advances the client's confirmed content revision. Existing clients ignore unknown event types. Only the payload fields relevant to the action are set.",
        "properties": {
          "type": { "type": "string", "enum": ["annotation"] },
          "kind": { "type": "string", "enum": ["comment", "suggestion"] },
          "action": { "type": "string", "enum": ["created", "replied", "edited", "deleted", "resolved", "reopened", "proposed", "accepted", "rejected", "withdrawn", "anchored"] },
          "thread": { "$ref": "#/components/schemas/CommentThread" },
          "message": { "$ref": "#/components/schemas/CommentMessage" },
          "suggestion": { "$ref": "#/components/schemas/Suggestion" }
        }
      }
    }
  }
}`
