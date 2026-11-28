# Grove import/export fidelity notes

Status: Phase 5 baseline
Scope: HTML, plain text, and a native OOXML (DOCX) subset.

## Approach and library selection (GROVE-38)

- HTML parsing uses `golang.org/x/net/html` (BSD-licensed, reviewed).
- DOCX is implemented natively over `archive/zip` + `encoding/xml` against the open
  OOXML standard. No third-party DOCX library is used, avoiding additional license
  and fidelity risk. A richer converter can be selected later if requirements grow.
- Import is sanitized with a strict tag/mark allowlist; scripts, styles, and unsafe
  URL schemes are dropped (Phase 0 content-safety rules).

## Supported feature matrix

| Feature            | HTML import | HTML export | Text export | DOCX import | DOCX export |
|--------------------|:-----------:|:-----------:|:-----------:|:-----------:|:-----------:|
| Paragraph          | ✔ | ✔ | ✔ | ✔ | ✔ |
| Heading 1–6        | ✔ | ✔ | ✔ (plain) | ✔ | ✔ |
| Bold / italic / code | ✔ | ✔ | ✘ (plain) | ✔ | ✔ |
| Link (safe schemes)| ✔ | ✔ | ✘ | ✘ | ✘ |
| Bullet / ordered list | ✔ | ✔ | ✔ (prefixed) | ✔ | ✔ |
| Tables / images    | ✘ | ✘ | ✘ | ✘ | ✘ |
| Page layout / headers/footers | ✘ | ✘ | ✘ | ✘ | ✘ |

## Round-trip guarantees

- HTML: `export(import(export(doc))) == export(doc)` for the supported subset.
- DOCX: `export(import(export(doc))) == export(doc)` byte-for-byte for the subset
  (links excluded).
- Plain text is lossy by design (marks/structure flattened); it is an export-only
  convenience, not a round-trip format.

## Known boundaries / deferred (prioritized)

- Tables, images, page layout, headers/footers (GROVE-40) and comments/suggestions
  (GROVE-41) are prioritized future work, not part of this baseline.
- DOCX links, nested lists beyond one level, and rich styles are out of scope for
  the current subset; they are documented here so callers know the limits.