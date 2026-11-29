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
The runtime requires unique block IDs across the tree.

### Content safety

Grove validates the supported node and mark types, fields, and attributes when
it creates a document from a supplied snapshot or an imported file.

| Node or mark | Allowed attributes |
| --- | --- |
| Paragraph | `id` |
| Heading | `id`, `level` |
| Ordered list | `start` |
| Link | `href` |
| Document, bullet list, list item, text, bold, italic, code | None |

The envelope's `metadata` object holds content metadata such as locale.
Link commands, new snapshots, and HTML conversions share one URL allowlist.
Grove accepts prefixes `http://`, `https://`, and `mailto:` regardless of case
and rejects ASCII control characters U+0000 through U+001F and U+007F anywhere
in a URL. The same rule governs clickable links in the editor and HTML export.
[Runtime validation](../../core/document/schema.go) · [Conversion boundaries](IMPORT_EXPORT.md)

Historical v1 snapshots can contain additional attribute keys and link
addresses accepted by the earlier case-insensitive `http:`, `https:`, and
`mailto:` checks. Grove treats additional keys as opaque data. The editor
and HTML export present link labels as text when their addresses fail the
current rule.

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
  base revision. New revisions store normalized snapshots and record the SHA-256
  hash of their RFC 8785 canonical JSON. PostgreSQL can reformat JSONB on read.
- Historical version reads retain the original snapshot and its recorded hash.
  Command execution and other materialized reads decode through the registered
  chain of version-specific upcasters. Version 1 is the first published schema,
  so the production chain has no upgrade steps yet. Each future schema version
  must supply and test the upgrade from its predecessor.

[Persistence model](ERD.md) · [Persistence schema](../../migrations/0001_init.sql) · [Hash implementation](../../core/document/canonical.go) · [Conformance fixtures](../../core/document/testdata/corpus.json)
