# Workbook file conversion

Grove converts CSV and a values-only XLSX subset to and from the Go-authoritative
`grove.workbook@1` snapshot. Use the workbook REST API for persisted workbooks.
The `grove-core` CLI and the functions in `core/importexport` also support
standalone file conversion.

```sh
grove-core workbook-import csv < budget.csv > budget.json
grove-core workbook-export xlsx < budget.json > budget.xlsx
grove-core workbook-import xlsx < budget.xlsx > budget.json
grove-core workbook-export csv s1 < budget.json > first-tab.csv
```

## HTTP API

Send a verified Grove bearer token with each request. `POST /v1/workbooks/import`
requires a human principal with tenant write access. The JSON request requires
`tenantId` and `format`, and accepts an optional `title`.

| Format | Payload field |
| --- | --- |
| `csv` | `data` contains the CSV text. An empty string creates an empty sheet. |
| `xlsx` | `dataBase64` contains the standard base64 encoding of the XLSX archive. |

Success returns `201 Created`, a `Location` header with the workbook path, and
the created workbook record. Revision 1 records `import` as its source. Use
the returned `ID` when opening a [collaboration session](COLLABORATION.md#workbook-collaboration).

`GET /v1/workbooks/{id}/export` requires workbook read access and converts the
current confirmed revision. The JSON response includes that `revision` and the
selected `format`.

| Query | Response data |
| --- | --- |
| `format=xlsx` or omitted format | `dataBase64` contains the encoded XLSX archive for all tabs. |
| `format=csv` | `content` contains the first tab as CSV text. |
| `format=csv&sheetId=s1` | `content` contains the tab with the supplied stable ID. |

The `sheetId` parameter accepts a nonempty ID with CSV. Unknown formats return
`400 invalid_format`. Invalid request fields or malformed files return typed
`400` errors. An unavailable workbook or CSV tab returns `404 not_found`.
Requests that exceed the body or converter limits return `413 payload_too_large`.
The JSON import body limit is 25,231,360 bytes. Both routes are described at
`/v1/openapi.json`.

## File fidelity and limits

CSV import reads UTF-8 and creates one sheet of literal strings. Leading zeros
and formula-looking text remain literal. CSV export selects the first sheet by
default or a sheet by its stable ID. Sparse positions are preserved within the
exported rectangle. CSV stores scalar values as text and prefixes strings that
spreadsheet readers could interpret as formulas with an apostrophe. A quoted
empty cell preserves an otherwise empty row in a single-column file.

XLSX preserves tab order, sheet names, sparse cell addresses, and scalar
types. Sheet IDs are assigned in tab order on import. XLSX transfers visible
values. Formula cells export their current calculated values, and an imported
formula contributes only its cached value when one is present. External
relationships, hyperlinks, macros, styles, and workbook metadata are outside
the supported subset. XLSX export requires valid, unique Excel sheet names.

CSV conversion allows up to 4 MiB and one million grid positions. XLSX import
allows a 16 MiB archive and up to 32 MiB of parsed XML, with a maximum of 256
sheets and 250,000 cell records. The converter also enforces XLSX worksheet
coordinate and text length limits. Oversized conversions return
`payload_too_large`.
