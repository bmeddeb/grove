# Workbook file conversion

Grove converts CSV and a values-only XLSX subset to and from the Go-authoritative
`grove.workbook@1` snapshot. Call `ImportCSV`, `ExportCSV`, `ImportXLSX`, or
`ExportXLSX` in `core/importexport`, or use the `grove-core` CLI.

```sh
grove-core workbook-import csv < budget.csv > budget.json
grove-core workbook-export xlsx < budget.json > budget.xlsx
grove-core workbook-import xlsx < budget.xlsx > budget.json
grove-core workbook-export csv s1 < budget.json > first-tab.csv
```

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
coordinate and text length limits. Oversized inputs return `payload_too_large`
at the CLI.
