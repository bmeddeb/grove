// Headless TypeScript implementation of the Grove workbook contract. It mirrors
// the authoritative Go core (core/workbook) and is conformance-tested against the
// same shared corpus, so both implementations must produce identical canonical
// snapshots and SHA-256 hashes. Spreadsheet data uses its own grove.workbook@1
// schema; it is never forced into the document node tree.
import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex } from "@noble/hashes/utils.js";
import { isFormula, parseFormula, recalculate, rewriteFormulas, shiftedInsertExceeds } from "./formula.js";

export const SCHEMA_NAME = "grove.workbook";
export const SCHEMA_VERSION = 1;

// KIND is the canonical unit-type name, mirroring the Go core's workbook.Kind. It
// is the discriminator the platform stores beside the snapshot, so schema id,
// routes, package, and persisted kind all agree on "workbook" (GROVE-52).
export const KIND = "workbook";

export interface Cell {
  row: number;
  col: number;
  value: any;
  formula?: string;
}

export interface Sheet {
  id: string;
  name: string;
  cells: Cell[];
}

export interface Workbook {
  sheets: Sheet[];
}

export interface Envelope {
  schema: string;
  schemaVersion: number;
  content: Workbook;
  metadata?: Record<string, unknown>;
}

// Target addresses a sheet and a cell, rectangular range, or row/column band using
// the workbook unit-type scheme: zero-based cell coordinates with inclusive range
// ends. This differs from the document unit type's Unicode code-point text offsets
// with an exclusive end (GROVE-52).
export interface Target {
  sheetId?: string;
  row?: number;
  col?: number;
  toRow?: number;
  toCol?: number;
  count?: number;
}

export interface Command {
  type: string;
  target: Target;
  value?: any;
  values?: any[][];
  name?: string;
  newId?: string;
}

export class GroveError extends Error {
  constructor(public code: string, message: string) {
    super(message);
    this.name = "GroveError";
  }
}

const err = (code: string, message: string) => new GroveError(code, message);

// MAX_COORDINATE bounds zero-based row/column indices and shift counts to the
// largest integer both Go and JavaScript represent and increment exactly (2^53-1).
// It mirrors the Go core's maxCoordinate so the coordinate/range contract stays
// aligned and client range loops never stall at unsafe numbers (GROVE-114/110).
export const MAX_COORDINATE = Number.MAX_SAFE_INTEGER;

const validCoord = (v: number): boolean => Number.isSafeInteger(v) && v >= 0 && v <= MAX_COORDINATE;

// Go's encoding/json decoder and norm.NFC replace invalid UTF-8 (an unpaired
// surrogate) with U+FFFD, while JavaScript's JSON.parse and String.prototype.normalize
// retain it. Coerce unpaired surrogates before NFC so the TS stored model and canonical
// snapshot match the Go core byte-for-byte; valid surrogate pairs (astral characters)
// are preserved (GROVE-132).
const LONE_SURROGATE = /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/g;
export const normalizeString = (s: string) => s.replace(LONE_SURROGATE, "\uFFFD").normalize("NFC");

// ---- canonical JSON (RFC 8785 subset) + hash ----
// Number formatting uses String(n), which is the ES Number::toString algorithm the
// Go core reproduces; key order uses the default UTF-16 sort, matching JCS.

function jcsString(s: string): string {
  let out = '"';
  for (const ch of s) {
    const c = ch.codePointAt(0)!;
    if (ch === '"') out += '\\"';
    else if (ch === "\\") out += "\\\\";
    else if (c === 8) out += "\\b";
    else if (c === 12) out += "\\f";
    else if (c === 10) out += "\\n";
    else if (c === 13) out += "\\r";
    else if (c === 9) out += "\\t";
    else if (c < 0x20) out += "\\u" + c.toString(16).padStart(4, "0");
    else out += ch;
  }
  return out + '"';
}

function canonical(v: any): string {
  if (v === null || v === undefined) return "null";
  if (typeof v === "boolean") return v ? "true" : "false";
  if (typeof v === "number") return String(v);
  if (typeof v === "string") return jcsString(v);
  if (Array.isArray(v)) return "[" + v.map(canonical).join(",") + "]";
  const keys = Object.keys(v)
    .filter((k) => v[k] !== undefined)
    .sort();
  return "{" + keys.map((k) => jcsString(k) + ":" + canonical(v[k])).join(",") + "}";
}

export function canonicalJSON(v: any): string {
  return canonical(v);
}

export function contentHash(e: Envelope): string {
  const n = structuredClone(e);
  normalize(n);
  return bytesToHex(sha256(new TextEncoder().encode(canonical(n))));
}

// ---- model helpers ----

export function newSheet(id: string, name: string): Sheet {
  return { id, name, cells: [] };
}

export function newEnvelope(): Envelope {
  return {
    schema: SCHEMA_NAME,
    schemaVersion: SCHEMA_VERSION,
    content: { sheets: [newSheet("s1", "Sheet1")] },
  };
}

export function findSheet(e: Envelope, id: string): Sheet | null {
  for (const s of e.content?.sheets ?? []) if (s && s.id === id) return s;
  return null;
}

function sheetIndex(e: Envelope, id: string): number {
  const sheets = e.content?.sheets ?? [];
  for (let i = 0; i < sheets.length; i++) if (sheets[i] && sheets[i].id === id) return i;
  return -1;
}

const isEmptyValue = (v: any): boolean => v === null || v === undefined || v === "";

// cellSearch returns the index of (row, col) and whether it exists; when absent the
// index is the insertion point that keeps (row, col) order. Cells are kept sorted.
function cellSearch(s: Sheet, row: number, col: number): [number, boolean] {
  let lo = 0;
  let hi = s.cells.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    const c = s.cells[mid];
    if (c.row < row || (c.row === row && c.col < col)) lo = mid + 1;
    else hi = mid;
  }
  if (lo < s.cells.length && s.cells[lo].row === row && s.cells[lo].col === col) return [lo, true];
  return [lo, false];
}

function setCellLiteral(s: Sheet, row: number, col: number, value: any): void {
  const [idx, found] = cellSearch(s, row, col);
  if (isEmptyValue(value)) {
    if (found) s.cells.splice(idx, 1);
    return;
  }
  const c: Cell = { row, col, value };
  if (found) s.cells[idx] = c;
  else s.cells.splice(idx, 0, c);
}

function setFormulaCell(s: Sheet, row: number, col: number, formula: string): void {
  const [idx, found] = cellSearch(s, row, col);
  const c: Cell = { row, col, value: null, formula };
  if (found) s.cells[idx] = c;
  else s.cells.splice(idx, 0, c);
}

// ---- normalization ----

export function normalize(e: Envelope): void {
  // Go encodes Metadata with `omitempty`, so a nil or empty map is absent from the
  // canonical snapshot. Drop it here so the TS object and hash match (GROVE-111).
  if (e && (e.metadata == null || Object.keys(e.metadata).length === 0)) delete e.metadata;
  if (!e?.content) return;
  for (const s of e.content.sheets) {
    if (!s) continue;
    s.name = normalizeString(s.name);
    s.cells = normalizeCells(s.cells ?? []);
  }
}

function normalizeCells(cells: Cell[]): Cell[] {
  const out: Cell[] = [];
  for (const c of cells) {
    if (!c) continue;
    // Go decodes omitted/null row/col into 0; default them so canonical form matches.
    if (c.row == null) c.row = 0;
    if (c.col == null) c.col = 0;
    if (typeof c.value === "string") c.value = normalizeString(c.value);
    if (c.formula) c.formula = normalizeString(c.formula);
    else delete c.formula;
    if (!c.formula && isEmptyValue(c.value)) continue;
    if (c.value === undefined) c.value = null;
    out.push(c);
  }
  out.sort((a, b) => (a.row !== b.row ? a.row - b.row : a.col - b.col));
  const dedup: Cell[] = [];
  for (const c of out) {
    const n = dedup.length;
    if (n > 0 && dedup[n - 1].row === c.row && dedup[n - 1].col === c.col) dedup[n - 1] = c;
    else dedup.push(c);
  }
  return dedup;
}

// ---- validation ----

export function validate(e: Envelope): void {
  if (!e) throw err("invalid_schema", "nil envelope");
  if (e.schema !== SCHEMA_NAME) throw err("invalid_schema", `schema must be ${SCHEMA_NAME}`);
  if (e.schemaVersion !== SCHEMA_VERSION) throw err("invalid_schema", "unsupported schemaVersion");
  if (!e.content) throw err("invalid_schema", "content must be a workbook");
  if (!e.content.sheets || e.content.sheets.length === 0)
    throw err("invalid_schema", "workbook must contain at least one sheet");
  const seen = new Set<string>();
  for (const s of e.content.sheets) {
    if (!s) throw err("invalid_schema", "nil sheet");
    if (!s.id) throw err("invalid_schema", "sheet missing stable id");
    if (seen.has(s.id)) throw err("invalid_schema", `duplicate sheet id ${s.id}`);
    seen.add(s.id);
    if (!s.name) throw err("invalid_schema", `sheet ${s.id} missing name`);
    validateCells(s);
  }
}

function validateCells(s: Sheet): void {
  let prev: { row: number; col: number } | null = null;
  for (const c of s.cells ?? []) {
    if (!c) throw err("invalid_schema", `nil cell in sheet ${s.id}`);
    const row = c.row ?? 0;
    const col = c.col ?? 0;
    if (!validCoord(row) || !validCoord(col))
      throw err("invalid_offset", `cell address (${row},${col}) out of range`);
    if (!validValue(c.value))
      throw err("invalid_value", `cell (${row},${col}) value must be a string, number, bool, or null`);
    if (c.formula) {
      if (!isFormula(c.formula))
        throw err("invalid_schema", `cell (${row},${col}) formula must start with '='`);
      try {
        parseFormula(c.formula);
      } catch (e) {
        throw err("invalid_schema", `cell (${row},${col}) invalid formula: ${(e as Error).message}`);
      }
    }
    if (prev && prev.row === row && prev.col === col)
      throw err("invalid_schema", `duplicate cell address (${row},${col}) in sheet ${s.id}`);
    prev = { row, col };
  }
}

// validValue reports whether v is an allowed cell value: a JSON scalar (string,
// finite number, bool) or null. Objects and arrays are rejected.
export function validValue(v: any): boolean {
  if (v === null || v === undefined) return true;
  const t = typeof v;
  if (t === "string" || t === "boolean") return true;
  if (t === "number") return Number.isFinite(v);
  return false;
}

// ---- commands ----

export function apply(e: Envelope, cmd: Command): Envelope {
  validate(e);
  // Validate runtime wire shapes before optimistic application (GROVE-110): Go
  // decodes sheetId as a string and values as [][]any, rejecting other shapes.
  if (cmd.target?.sheetId !== undefined && typeof cmd.target.sheetId !== "string")
    throw err("invalid_command", "sheetId must be a string");
  const out = structuredClone(e);
  for (const s of out.content.sheets) {
    if (!s) continue;
    if (!s.cells) s.cells = [];
    // Go decodes omitted/null cell coordinates to zero BEFORE executing, so a
    // stored {value:"old"} cell lives at A1. Default them on the clone here too,
    // or set/clear/insert would address a different cell than Go (GROVE-115).
    for (const c of s.cells) {
      if (!c) continue;
      if (c.row == null) c.row = 0;
      if (c.col == null) c.col = 0;
    }
  }
  switch (cmd.type) {
    case "workbook.read":
      return finish(out);
    case "workbook.setCell":
      setCell(out, cmd);
      break;
    case "workbook.clearCell":
      clearCell(out, cmd);
      break;
    case "workbook.setRange":
      setRange(out, cmd);
      break;
    case "workbook.clearRange":
      clearRange(out, cmd);
      break;
    case "workbook.insertRows":
      shiftRows(out, cmd, true);
      break;
    case "workbook.deleteRows":
      shiftRows(out, cmd, false);
      break;
    case "workbook.insertCols":
      shiftCols(out, cmd, true);
      break;
    case "workbook.deleteCols":
      shiftCols(out, cmd, false);
      break;
    case "workbook.addSheet":
      addSheet(out, cmd);
      break;
    case "workbook.removeSheet":
      removeSheet(out, cmd);
      break;
    case "workbook.renameSheet":
      renameSheet(out, cmd);
      break;
    default:
      throw err("invalid_command", `unknown command ${cmd.type}`);
  }
  return finish(out);
}

// finish normalizes, recomputes every formula cell, and normalizes again so the
// result is canonical and stable.
function finish(out: Envelope): Envelope {
  normalize(out);
  recalculate(out);
  normalize(out);
  return out;
}

function requireSheet(e: Envelope, id: string | undefined): Sheet {
  const s = findSheet(e, id ?? "");
  if (!s) throw err("node_not_found", `no sheet with id ${id}`);
  return s;
}

const normalizeValue = (v: any): any => (typeof v === "string" ? normalizeString(v) : v);

// applyCellValue stores a cell value, treating a "=" -prefixed string as a formula
// (validated for syntax here; its value is computed by recalculation).
function applyCellValue(s: Sheet, row: number, col: number, value: any): void {
  if (typeof value === "string" && isFormula(value)) {
    const f = normalizeString(value);
    try {
      parseFormula(f);
    } catch (e) {
      throw err("invalid_command", `invalid formula: ${(e as Error).message}`);
    }
    setFormulaCell(s, row, col, f);
    return;
  }
  setCellLiteral(s, row, col, normalizeValue(value));
}

function setCell(e: Envelope, cmd: Command): void {
  const t = cmd.target;
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  if (!validCoord(row) || !validCoord(col)) throw err("invalid_offset", `cell address (${row},${col}) out of range`);
  if (!validValue(cmd.value)) throw err("invalid_value", "cell value must be a string, number, bool, or null");
  const s = requireSheet(e, t.sheetId);
  applyCellValue(s, row, col, cmd.value);
}

function clearCell(e: Envelope, cmd: Command): void {
  const t = cmd.target;
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  if (!validCoord(row) || !validCoord(col)) throw err("invalid_offset", `cell address (${row},${col}) out of range`);
  const s = requireSheet(e, t.sheetId);
  setCellLiteral(s, row, col, null);
}

function validateRange(t: Target): void {
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  const toRow = t.toRow ?? 0;
  const toCol = t.toCol ?? 0;
  if (!validCoord(row) || !validCoord(col)) throw err("invalid_offset", `range start (${row},${col}) out of range`);
  if (!validCoord(toRow) || !validCoord(toCol)) throw err("invalid_offset", `range end (${toRow},${toCol}) out of range`);
  if (toRow < row || toCol < col)
    throw err("invalid_target", `range end (${toRow},${toCol}) must be at or after start (${row},${col})`);
}

function setRange(e: Envelope, cmd: Command): void {
  const t = cmd.target;
  validateRange(t);
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  const rows = (t.toRow ?? 0) - row + 1;
  const cols = (t.toCol ?? 0) - col + 1;
  const values = cmd.values;
  if (!Array.isArray(values)) throw err("invalid_target", "setRange values must be an array of rows");
  if (values.length !== rows)
    throw err("invalid_target", `setRange expects ${rows} rows of values, got ${values.length}`);
  for (let i = 0; i < values.length; i++) {
    if (!Array.isArray(values[i])) throw err("invalid_target", `setRange row ${i} must be an array`);
    if (values[i].length !== cols)
      throw err("invalid_target", `setRange row ${i} expects ${cols} values, got ${values[i].length}`);
    for (const v of values[i])
      if (!validValue(v)) throw err("invalid_value", "range value must be a string, number, bool, or null");
  }
  const s = requireSheet(e, t.sheetId);
  for (let r = 0; r < rows; r++)
    for (let c = 0; c < cols; c++) applyCellValue(s, row + r, col + c, values[r][c]);
}

function clearRange(e: Envelope, cmd: Command): void {
  const t = cmd.target;
  validateRange(t);
  const s = requireSheet(e, t.sheetId);
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  const toRow = t.toRow ?? 0;
  const toCol = t.toCol ?? 0;
  s.cells = s.cells.filter((c) => !(c.row >= row && c.row <= toRow && c.col >= col && c.col <= toCol));
}

function shiftRows(e: Envelope, cmd: Command, insert: boolean): void {
  const t = cmd.target;
  const count = t.count ?? 0;
  const row = t.row ?? 0;
  if (count < 1 || !validCoord(count)) throw err("invalid_command", "row count must be in [1, 2^53-1]");
  if (!validCoord(row)) throw err("invalid_offset", `row index ${row} out of range`);
  const s = requireSheet(e, t.sheetId);
  if (insert) {
    // Reject before mutating if a shifted cell would leave the coordinate contract,
    // so distinct addresses never round together at unsafe numbers (GROVE-110).
    for (const c of s.cells) if (c.row >= row && c.row + count > MAX_COORDINATE)
      throw err("invalid_offset", "row insert would exceed the coordinate limit");
    if (shiftedInsertExceeds(s, "row", row, count))
      throw err("invalid_offset", "row insert would exceed the coordinate limit");
    for (const c of s.cells) if (c.row >= row) c.row += count;
    rewriteFormulas(s, "row", row, count, true);
    return;
  }
  if (row + count > MAX_COORDINATE) throw err("invalid_offset", "row delete band exceeds the coordinate limit");
  const kept: Cell[] = [];
  for (const c of s.cells) {
    if (c.row >= row && c.row < row + count) continue;
    if (c.row >= row + count) c.row -= count;
    kept.push(c);
  }
  s.cells = kept;
  rewriteFormulas(s, "row", row, count, false);
}

function shiftCols(e: Envelope, cmd: Command, insert: boolean): void {
  const t = cmd.target;
  const count = t.count ?? 0;
  const col = t.col ?? 0;
  if (count < 1 || !validCoord(count)) throw err("invalid_command", "column count must be in [1, 2^53-1]");
  if (!validCoord(col)) throw err("invalid_offset", `column index ${col} out of range`);
  const s = requireSheet(e, t.sheetId);
  if (insert) {
    for (const c of s.cells) if (c.col >= col && c.col + count > MAX_COORDINATE)
      throw err("invalid_offset", "column insert would exceed the coordinate limit");
    if (shiftedInsertExceeds(s, "col", col, count))
      throw err("invalid_offset", "column insert would exceed the coordinate limit");
    for (const c of s.cells) if (c.col >= col) c.col += count;
    rewriteFormulas(s, "col", col, count, true);
    return;
  }
  if (col + count > MAX_COORDINATE) throw err("invalid_offset", "column delete band exceeds the coordinate limit");
  const kept: Cell[] = [];
  for (const c of s.cells) {
    if (c.col >= col && c.col < col + count) continue;
    if (c.col >= col + count) c.col -= count;
    kept.push(c);
  }
  s.cells = kept;
  rewriteFormulas(s, "col", col, count, false);
}

function addSheet(e: Envelope, cmd: Command): void {
  if (!cmd.newId) throw err("invalid_command", "addSheet requires newId");
  if (!cmd.name) throw err("invalid_command", "addSheet requires a name");
  if (findSheet(e, cmd.newId)) throw err("invalid_command", `sheet id ${cmd.newId} already exists`);
  e.content.sheets.push(newSheet(cmd.newId, normalizeString(cmd.name)));
}

function removeSheet(e: Envelope, cmd: Command): void {
  const idx = sheetIndex(e, cmd.target.sheetId ?? "");
  if (idx < 0) throw err("node_not_found", `no sheet with id ${cmd.target.sheetId}`);
  if (e.content.sheets.length === 1) throw err("invalid_command", "cannot remove the last sheet");
  e.content.sheets.splice(idx, 1);
}

function renameSheet(e: Envelope, cmd: Command): void {
  if (!cmd.name) throw err("invalid_command", "renameSheet requires a name");
  const s = requireSheet(e, cmd.target.sheetId);
  s.name = normalizeString(cmd.name);
}