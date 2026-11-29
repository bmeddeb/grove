# Grove document commands

Send an intent to `POST /v1/documents/{id}/commands`. Use the server-issued
document ID in the path and provide the revision on which the command is
based. The service exposes the versioned request, result, and error shapes
at `GET /v1/openapi.json`. [OpenAPI contract](../../core/service/openapi.go)

```json
{
  "baseRevision": 1,
  "idempotencyKey": "edit-31",
  "command": {
    "type": "document.replaceText",
    "target": { "nodeId": "p-1", "from": 0, "to": 5 },
    "text": "Welcome"
  }
}
```

Use a Grove bearer token with document write access. Agent and service
principals use a document-scoped token. They also supply an idempotency key
of 1 to 128 Unicode characters that contains a non-whitespace character and
excludes NUL. The ordinary editor path accepts an omitted or empty key as an
unkeyed submission. [Credential contract](AGENT_API.md)

## Targets and command types

Treat document IDs as opaque strings. A command target identifies an existing
paragraph or heading by its nonempty `attrs.id`, which is unique within the
document. Preserve that ID across edits to the block. For `splitBlock`, retain
the existing ID for the first block and supply a fresh `newId` for the second.
The core checks that the new ID is unused in the snapshot.
[Document schema](DOCUMENT_SCHEMA.md) · [Split behavior](../../core/document/commands_edit.go)

Offsets start at zero and count Unicode code points across a block's text runs.
Ranges are start-inclusive and end-exclusive. An insertion has equal `from`
and `to` values. A formatting or link range must contain at least one code
point. An omitted offset decodes as zero. Block-only commands ignore offsets,
and a split uses `from`. The core checks ranges against the actual block text.
[Target and text editing](../../core/document/command.go)

| Command type | Parameters and behavior |
| --- | --- |
| `document.read` | No target. Runs the core's read operation. Submission through the command endpoint follows normal revision rules. Use the document `GET` route for a read without creating a revision. |
| `document.insertText` | `target` and optional `text`. Insert at the collapsed range. Empty text produces no text change. |
| `document.replaceText` | `target` and optional `text`. Replace the specified range. An omitted or empty `text` deletes it. |
| `document.formatRange` | Nonempty `target` range, `mark` of `bold`, `italic`, or `code`, and `action` of `add`, `remove`, or `toggle`. Toggle removes the mark if the entire range has it and adds it otherwise. |
| `document.setLink` | Nonempty `target` range and `href`. Replace the link on the range. The accepted schemes are HTTP, HTTPS, and mailto. Agent HTTP and HTTPS URLs require `//` after the scheme. |
| `document.removeLink` | Nonempty `target` range. Remove its link marks. |
| `document.setBlockType` | `target.nodeId` and `blockType` of `paragraph` or `heading`. For a heading, supply an integer `level` from 1 through 6. |
| `document.splitBlock` | `target.nodeId`, `target.from`, and `newId`. Split at the offset and insert the new block immediately after the original in the same container. |
| `document.mergeWithPrevious` | `target.nodeId`. Append the block's text to the preceding sibling block and remove the target block. If the preceding sibling is a list, the core follows its last children to find the merge target. |
| `document.toggleList` | `target.nodeId` and `listType` of `bulletList` or `orderedList`. Wrap a block, unwrap it from a matching list while preserving reading order, or change the type of its enclosing list. |
| `document.insertTable` | Fresh table `newId`, `rows` from 1 through 64, and `cols` from 1 through 32. Inserts after the root paragraph, heading, table, or image named by `target.nodeId`. An omitted or empty ID appends. |
| `document.removeTable` | `target.nodeId` identifies the table to remove, including its cells. |
| `document.insertImage` | Fresh image `newId`, a raster `assetId` from the document's tenant, and optional `alt` text. Inserts after the root paragraph, heading, table, or image named by `target.nodeId`. An omitted or empty ID appends. |
| `document.removeImage` | `target.nodeId` identifies the image to remove from the next revision. |
| `document.setPageSetup` | Supply the complete `pageSetup` with dimensions, margins, and optional header and footer text. Omit it or send `null` to restore defaults. |

Inserted and replacement text inherit the marks immediately before the start
offset. At offset zero they inherit the first character's marks if the block
has text. Successful operations normalize the snapshot.
[Command implementation](../../core/document/command.go) · [Formatting and block edits](../../core/document/commands_edit.go) · [List commands](../../core/document/list.go) · [Conformance corpus](../../core/document/testdata/corpus.json)

An inserted table starts with an empty paragraph in each cell. Its paragraph
IDs are the table ID followed by a colon and the one-based cell number in
row order. Use the ordinary document commands to edit and format those
paragraphs. Table insertion and removal require the current revision in a
collaboration session. [Table commands](../../core/document/table.go)

Image insertion and removal also require the current collaboration revision.
Upload PNG, JPEG, GIF, or WebP bytes through `POST /v1/assets` before inserting
the returned asset ID. Successful insertion pins the asset in the same
transaction as the new revision. [Image model](../../core/document/image.go) · [Editor integration](DOCUMENT_FEATURES.md#document-images)

Page setup is a document-wide edit and requires the current collaboration
revision. A simultaneous body edit may still rebase through the settings
change. [Page setup schema](DOCUMENT_SCHEMA.md)

## Revisions and retries

New documents start at revision 1. A fresh submission must match the current
head revision. Acceptance commits one new revision and advances the head in
the same transaction. A rejected command leaves the head unchanged. The
success response includes the resulting `revision`, the SHA-256 content `hash`,
the authoritative `snapshot` envelope, and a boolean `replayed`. The hash and
snapshot refer to the returned revision even when the head has advanced.
[Persistence and snapshot format](DOCUMENT_SCHEMA.md)

For a keyed editor submission, Grove stores the first acceptance, stale-base
conflict, or typed core rejection under the document and key. Retrying with the
same key returns its original outcome. An accepted replay returns the original
revision, hash, and snapshot with `replayed: true`. A rejected replay returns
the original typed error. Use a new key for a new intent, including a retry
that changes the command or its base revision after a conflict. Authentication,
authorization, malformed requests, and storage failures leave a new key
unreserved.
[Editor submission store](../../core/store/commands.go)

Agent keys are scoped to the principal and document and bound to the original
request. Changing the request while using the same key returns
`idempotency_mismatch`. Agent request size and policy errors that occur before
the command is applied also leave a new key unreserved.
[Agent submission store](../../core/store/agent_workflow.go)

## Typed errors

Errors return `{ "error": { "code": "…", "message": "…" } }`. Branch on the
stable code and use the human-readable message for diagnostics.

| HTTP status | Codes and meaning |
| --- | --- |
| `400` | `invalid_command` for malformed input or unsupported command parameters, `invalid_offset` for a range outside the command's bounds, `node_not_found` for an absent target block, `invalid_schema`, `unknown_node`, or `unknown_mark` for invalid snapshot content, and `unsafe_content` for a rejected agent URL. |
| `401` | `unauthenticated` when bearer authentication is required and no valid credential was verified. |
| `403` | `permission_denied` when the principal lacks write access or the required credential scope. |
| `404` | `not_found` when the document is unavailable. |
| `409` | `conflict` when the base revision differs from the head, or `idempotency_mismatch` for a changed agent request using an existing key. Refetch the head before rebasing an edit after a conflict. |
| `413` | `payload_too_large` for an agent request above the body limit. |
| `429` | `rate_limited` when the agent principal exceeds its write budget. |
| `500` | `internal` for an unexpected service or storage failure. |

[HTTP error mapping](../../core/service/http.go) · [Core error codes](../../core/document/errors.go)
