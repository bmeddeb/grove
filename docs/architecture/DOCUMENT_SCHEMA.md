# Grove document snapshots

The [`grove.document@1` JSON Schema](../../core/document/schema_v1.json) defines
the supported snapshot shape for the Grove document editor and service. It uses
JSON Schema draft 2020-12 and identifies the versioned schema as
`urn:grove:schema:document:1`.

```json
{
  "schema": "grove.document",
  "schemaVersion": 1,
  "content": {
    "type": "doc",
    "content": [
      {
        "type": "paragraph",
        "attrs": { "id": "p-1" },
        "content": [{ "type": "text", "text": "Hello" }]
      }
    ]
  },
  "metadata": { "locale": "en-US" }
}
```

## Content and validation

The `doc` contains paragraphs, headings, and lists. Paragraphs and headings
carry a stable `attrs.id` and contain text runs. Headings also require a level
from 1 through 6. Lists contain one or more list items, which can contain
blocks and nested lists. An ordered list can specify a non-negative integer
`attrs.start`. Text runs support bold, italic, code, and link marks. A link
mark requires `attrs.href`. Encoders may omit empty arrays. Grove's
normalization removes empty runs and combines adjacent runs with equal marks.
[Go model](../../core/document/model.go) · [Normalization](../../core/document/normalize.go)

Use the JSON Schema for structural checks and the Go validator for acceptance.
The runtime verifies that block IDs are unique across the tree and that links
use HTTP, HTTPS, or mailto. Clipboard and file-import sanitization apply at
their own boundaries. Attribute maps preserve the current v1 compatibility
behavior of accepting additional keys. Only the documented attributes have
defined meaning. The complete attribute allowlist and content-safety contract
are tracked separately in GROVE-8.
[Runtime validation](../../core/document/schema.go) · [Conversion boundaries](IMPORT_EXPORT.md)

## Persistence and versioning

- Use the `schema` and `schemaVersion` pair to choose the snapshot schema.
  `schemaVersion` identifies the content format. The document revision is a
  separate counter maintained by the service. Version 1 is the current
  supported document format, and the Go validator rejects unsupported versions.
- The document row owns the title, product metadata, and head revision. The
  optional `metadata` object in the snapshot is for content-scoped data such
  as locale. The head read returns the document record, snapshot `envelope`,
  and `revision` separately.
- A document version row retains the complete envelope as `content_snapshot`
  and records its author, source, and `content_hash`. PostgreSQL stores the
  snapshot as JSONB. Revision 1 starts a new document. An accepted edit stores
  another immutable revision, and clients submit intent commands against the
  base revision. The hash is computed over the normalized snapshot using
  SHA-256 and RFC 8785 canonical JSON.
- Keep historical snapshots in their original format. A future schema version
  needs its own schema, fixtures, and a registered reader upcaster before it
  can be used with older snapshots. The upcaster implementation is tracked in
  GROVE-5.

[Persistence model](ERD.md) · [Persistence schema](../../migrations/0001_init.sql) · [Hash implementation](../../core/document/canonical.go) · [Conformance fixtures](../../core/document/testdata/corpus.json)
