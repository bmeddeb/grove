# Grove import/export fidelity notes

Scope: HTML, plain text, Markdown, PDF, and a native OOXML (DOCX) subset.

## Approach and library selection (GROVE-38)

- HTML parsing uses `golang.org/x/net/html` (BSD-licensed, reviewed).
- DOCX is implemented natively over `archive/zip` + `encoding/xml` against the open
  OOXML standard. No third-party DOCX library is used, avoiding additional license
  and fidelity risk. A richer converter can be selected later if requirements grow.
- HTML import and browser paste convert supported HTML into Grove nodes and
  marks. Both drop subtrees rooted at `script`, `style`, `iframe`, `object`,
  `embed`, `link`, `meta`, or `template`, as well as foreign-namespace
  subtrees. Other unsupported HTML wrappers can contribute their text. Link
  labels remain as text when their addresses fail the URL allowlist.
  [Content safety rules](DOCUMENT_SCHEMA.md#content-safety)
- PDF export (GROVE-230) uses the MIT-licensed gopdf writer and embeds Go
  TrueType fonts from `golang.org/x/image/font/gofont`. Grove lays out the
  document envelope directly and loads raster bytes through the document's
  authorized asset references. [PDF dependency notices](../PDF_NOTICES.txt)

## Supported feature matrix

| Feature            | HTML import | HTML export | Text export | Markdown export | DOCX import | DOCX export | PDF export |
|--------------------|:-----------:|:-----------:|:-----------:|:---------------:|:-----------:|:-----------:|:----------:|
| Paragraph          | ✔ | ✔ | ✔ | ✔ | ✔ | ✔ | ✔ |
| Heading 1–6        | ✔ | ✔ | ✔ (plain) | ✔ (`#`) | ✔ | ✔ | ✔ |
| Bold / italic / code | ✔ | ✔ | ✘ (plain) | ✔ | ✔ | ✔ | ✔ |
| Link (safe schemes)| ✔ | ✔ | ✘ | ✔ | ✘ | ✘ | ✔ |
| Bullet / ordered list | ✔ | ✔ | ✔ (prefixed) | ✔ (nested) | ✔ | ✔ | ✔ (nested) |
| Rectangular tables | ✔ | ✔ | Cell content | ✔ (pipe) | ✘ | Cell content | Paginated rows |
| Images             | ✘ | Alt text | Alt text | Alt text | ✘ | Alt text | Embedded raster or alt text |
| Page layout / headers/footers | Grove page wrapper | Flowing page preview | Header/footer text | Header/footer text | Final section | Running header/footer | Saved dimensions, margins, and running text |

## Round-trip guarantees

- HTML: `export(import(export(doc))) == export(doc)` for the supported subset.
- DOCX: `export(import(export(doc))) == export(doc)` byte-for-byte for the subset
  (links excluded).
- Plain text is lossy by design (marks/structure flattened); it is an export-only
  convenience, not a round-trip format.
- Markdown (GROVE-229) is likewise an export-only convenience. It emits
  GitHub-flavored Markdown: `#` headings, `**bold**`/`*italic*`/`` `code` `` marks,
  `[label](href)` links bound by the same URL allowlist as HTML, nested `-`/`1.`
  lists (honoring ordered-list starts), pipe tables with the first row as header,
  and image alt text. Inline Markdown specials and table pipes are escaped; Grove
  newlines become hard breaks (two trailing spaces). There is no Markdown import.

## Known boundaries / deferred (prioritized)

- HTML import preserves rectangular tables up to 64 rows and 32 columns,
  including header cells. Tables with spans, captions, or uneven rows
  contribute their readable content. Text and DOCX exports emit cell content
  in row order.
- HTML, text, Markdown, and DOCX export image descriptions as text. PDF embeds
  PNG and JPEG assets and a still frame from GIF or WebP. It uses alt text when
  an image is missing, invalid, or exceeds the 16-megapixel decode limit.
- PDF uses a proportional font for prose and a monospace font for code.
  Unsupported glyphs appear as question marks. The renderer has no complex-script
  shaping. Running text is truncated to fit the available page space.
  Comments and suggestions are outside the PDF projection.
- DOCX uses one page setup and plain-text running header/footer. Import uses
  the final section's supported dimensions, margins, and default running
  text, including defaults inherited from earlier sections. Alternating and
  first-page variants are outside this subset. HTML
  restores page setup from Grove's own page wrapper. Plain-text export places
  the header and footer once around the body.
- DOCX import keeps hyperlink labels as text. The DOCX subset supports lists
  one level deep and the formatting shown in the feature matrix.
- HTML import preserves non-negative ordered-list starts within the JavaScript
  safe integer range. Other start values fall back to the default of 1.

## HTTP API

Use a verified Grove bearer token and tenant write permission to import with
`POST /v1/import`. Send `tenantId`, an optional `title`, and either `data` for
HTML or `format: "docx"` with `dataBase64` for a DOCX archive. Omit `format` to
import HTML. A successful import creates revision 1 with source `import`. The
response is the created document with its `ID` and `HeadRevision`.

Use `GET /v1/documents/{id}/export` with document read permission. Set
`format=html`, `format=text`, `format=markdown`, `format=docx`, or `format=pdf`.
HTML, text, and Markdown return `{ format, content }`. DOCX and PDF return
`{ format, dataBase64 }`.
Omit the query parameter to export HTML.

Explicit unknown formats return `400 invalid_format`. Invalid payload fields
and malformed documents return typed `400` errors. Imports are limited to
4 MiB of HTML or a 16 MiB DOCX archive with at most 32 MiB of parsed XML. Requests
that exceed the body or conversion limits return `413 payload_too_large`.
Both HTTP operations are described at `/v1/openapi.json`.
