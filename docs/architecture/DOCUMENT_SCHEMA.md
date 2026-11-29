# Grove document snapshots

Grove supports schema [version 1](../../core/document/schema_v1.json) for
text and lists, [version 2](../../core/document/schema_v2.json) for tables,
[version 3](../../core/document/schema_v3.json) for images, and
[version 4](../../core/document/schema_v4.json) for page setup. The schemas use
JSON Schema draft 2020-12.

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

Version 2 adds top-level tables. A `table` has a stable ID and between 1
and 64 `tableRow` children. Each row has the same number of cells, from 1
through 32. A `tableCell` or `tableHeader` contains one or more paragraphs,
headings, or lists. The runtime requires unique table and text block IDs
across the document. Use the JSON Schema for structural checks and the Go
validator for acceptance.

Version 3 adds top-level `image` blocks alongside tables. An image carries a
unique stable `id`, the uploaded asset's `assetId`, and optional `alt` text.
Grove preserves the authored alt text. The snapshot stores the reference and
description, while the object store holds the raster bytes.

Version 4 adds the optional envelope field `pageSetup`. `widthTwips` and
`heightTwips` specify paper dimensions from 1,440 through 31,680 twips, with
1,440 twips per inch. The four `marginTopTwips`, `marginRightTwips`,
`marginBottomTwips`, and `marginLeftTwips` fields default to zero within an
explicit setup. Opposing margins must leave space for the body. Optional
`header` and `footer` contain document-wide plain text. Grove stores their
line breaks as LF and preserves Unicode spelling. Characters that XML cannot
represent are stored as U+FFFD so the text survives DOCX export.

An absent `pageSetup` uses the default Letter page with one-inch margins and
empty running text. [Editor settings](DOCUMENT_FEATURES.md#page-setup)

### Content safety

Grove validates the supported node and mark types, fields, and attributes when
it creates a document from a supplied snapshot or an imported file.

| Node or mark | Allowed attributes |
| --- | --- |
| Paragraph | `id` |
| Heading | `id`, `level` |
| Ordered list | `start` |
| Table | `id` |
| Image | `id`, `assetId`, `alt` |
| Link | `href` |
| Document, bullet list, list item, table row, table cell, table header, text, bold, italic, code | None |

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
  separate counter maintained by the service. The first table insertion or
  an import containing a table uses at least version 2. Inserting an image
  uses at least version 3. Applying a page setup upgrades the document to
  version 4. Later revisions retain the upgraded schema after content or
  page setup is removed.
- The unit row owns the title, product metadata, and head revision. The
  optional `metadata` object in the snapshot is for content-scoped data such
  as locale. The head read returns the document record, snapshot `envelope`,
  and `revision` separately.
- A document version row retains the complete envelope as `content_snapshot`
  and records its author, source, and `content_hash`. PostgreSQL stores the
  snapshot as JSONB. Revision 1 starts a new document. An accepted edit stores
  another immutable revision, and clients submit intent commands against the
  base revision. New revisions store normalized snapshots and record the SHA-256
  hash of their RFC 8785 canonical JSON. PostgreSQL can reformat JSONB on read.
- Historical reads and accepted retries return the snapshot in its original
  schema version with its recorded hash. A document can have snapshots from
  all four schema versions in its immutable revision history. Each image
  reference pins the asset for its historical revisions.

[Persistence model](ERD.md) · [Base schema](../../migrations/0001_init.sql) · [Unit migration](../../migrations/0004_units.sql) · [Hash implementation](../../core/document/canonical.go) · [Conformance fixtures](../../core/document/testdata/corpus.json)
