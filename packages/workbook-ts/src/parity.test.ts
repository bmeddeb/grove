// Focused parity tests for the GROVE-108/110/111/114, GROVE-115/116/119, and
// GROVE-120 batches.
// The corpus runner binds recorded Go-authoritative snapshots; these guard the
// semantics and the runtime wire-shape validations that cannot be encoded as Go
// corpus cases (Go rejects them at JSON decode, before Apply).
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  apply,
  newEnvelope,
  canonicalJSON,
  contentHash,
  validate,
  GroveError,
  MAX_COORDINATE,
  type Envelope,
} from "./workbook.js";
import { parseA1, numericScanStats } from "./formula.js";

const setA1 = (e: Envelope, value: any) =>
  apply(e, { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value });

const isCode = (code: string) => (e: unknown) => e instanceof GroveError && e.code === code;

// GROVE-108: lexer accepts trailing/leading-dot literals like Go ParseFloat.
test("trailing and leading decimal literals", () => {
  assert.equal(setA1(newEnvelope(), "=1.+2").content.sheets[0].cells[0].value, 3);
  assert.equal(setA1(newEnvelope(), "=.5+1").content.sheets[0].cells[0].value, 1.5);
  for (const f of ["=.", "=1.2.3"]) assert.throws(() => setA1(newEnvelope(), f), isCode("invalid_command"), f);
});

// GROVE-108: numeric text coercion matches Go ParseFloat (underscores, exponent).
test("numeric text operands coerce like Go", () => {
  const e = newEnvelope();
  e.content.sheets[0].cells = [
    { row: 0, col: 0, value: "1_000" },
    { row: 1, col: 0, value: "1e3" },
    { row: 2, col: 0, value: " 42 " },
  ];
  const out = apply(e, {
    type: "workbook.setRange",
    target: { sheetId: "s1", row: 0, col: 1, toRow: 2, toCol: 1 },
    values: [["=A1+1"], ["=A2+1"], ["=A3+1"]],
  });
  const want: Record<number, any> = { 0: 1001, 1: 1001, 2: 43 };
  for (const c of out.content.sheets[0].cells) if (c.col === 1) assert.equal(c.value, want[c.row]);
  // Bad underscore placement is #VALUE!, as in Go.
  const bad = newEnvelope();
  bad.content.sheets[0].cells = [
    { row: 0, col: 0, value: "1__000" },
    { row: 0, col: 1, value: null, formula: "=A1+1" },
  ];
  const bout = apply(bad, { type: "workbook.read", target: { sheetId: "s1" } });
  assert.equal(bout.content.sheets[0].cells.find((c) => c.col === 1)!.value, "#VALUE!");
});

// GROVE-108: string comparison orders by code point, not UTF-16 code unit. A
// supplementary character (U+10000) sorts AFTER a BMP character (U+FFFF) in Go.
test("string comparison uses code point order", () => {
  const sup = String.fromCodePoint(0x10000);
  const bmp = String.fromCodePoint(0xffff);
  const e = newEnvelope();
  e.content.sheets[0].cells = [
    { row: 0, col: 0, value: sup },
    { row: 1, col: 0, value: bmp },
  ];
  const out = apply(e, {
    type: "workbook.setRange",
    target: { sheetId: "s1", row: 0, col: 1, toRow: 1, toCol: 1 },
    values: [["=A1<A2"], ["=A1>A2"]],
  });
  assert.equal(out.content.sheets[0].cells.find((c) => c.row === 0 && c.col === 1)!.value, false);
  assert.equal(out.content.sheets[0].cells.find((c) => c.row === 1 && c.col === 1)!.value, true);
});

// GROVE-111: empty/null metadata is absent from the canonical snapshot (Go omitempty);
// populated metadata is preserved. Hashes must match the Go core.
test("metadata omission matches Go omitempty", () => {
  for (const md of [{}, null, undefined]) {
    const e = newEnvelope();
    e.content.sheets[0].cells = [{ row: 0, col: 0, value: 1 }];
    if (md !== undefined) (e as any).metadata = md;
    const out = apply(e, { type: "workbook.read", target: { sheetId: "s1" } });
    assert.ok(!("metadata" in out) || out.metadata === undefined, "empty metadata omitted");
    assert.ok(!canonicalJSON(out).includes("metadata"));
  }
  const e = newEnvelope();
  e.content.sheets[0].cells = [{ row: 0, col: 0, value: 1 }];
  e.metadata = { author: "ben" };
  const out = apply(e, { type: "workbook.read", target: { sheetId: "s1" } });
  assert.deepEqual(out.metadata, { author: "ben" });
  assert.ok(canonicalJSON(out).includes('"metadata"'));
  // contentHash is stable regardless of an empty metadata map being present.
  const a = newEnvelope();
  const b = newEnvelope();
  (b as any).metadata = {};
  assert.equal(contentHash(a), contentHash(b));
});

// GROVE-110: omitted row/col default to zero, matching Go's int decoding.
test("omitted coordinates default to zero", () => {
  const e = newEnvelope();
  (e.content.sheets[0].cells as any) = [{ value: 5 }];
  const out = apply(e, { type: "workbook.read", target: { sheetId: "s1" } });
  assert.deepEqual(out.content.sheets[0].cells[0], { row: 0, col: 0, value: 5 });
});

// GROVE-110: runtime wire shapes are validated before optimistic application. Go
// rejects these at JSON decode; the TS core must reject them with a typed error.
test("malformed wire shapes rejected", () => {
  assert.throws(
    () => apply(newEnvelope(), { type: "workbook.setCell", target: { sheetId: 5 as any, row: 0, col: 0 }, value: 1 }),
    isCode("invalid_command"),
  );
  assert.throws(
    () => apply(newEnvelope(), { type: "workbook.setRange", target: { sheetId: "s1", row: 0, col: 0, toRow: 0, toCol: 0 }, values: "x" as any }),
    isCode("invalid_target"),
  );
  assert.throws(
    () => apply(newEnvelope(), { type: "workbook.setRange", target: { sheetId: "s1", row: 0, col: 0, toRow: 0, toCol: 0 }, values: ["x"] as any }),
    isCode("invalid_target"),
  );
  // Fractional and unsafe-integer coordinates are rejected.
  assert.throws(() => apply(newEnvelope(), { type: "workbook.setCell", target: { sheetId: "s1", row: 0.5, col: 0 }, value: 1 }), isCode("invalid_offset"));
  assert.throws(() => apply(newEnvelope(), { type: "workbook.setCell", target: { sheetId: "s1", row: MAX_COORDINATE + 1, col: 0 }, value: 1 }), isCode("invalid_offset"));
});

// GROVE-110: structural shifts preserve every cell or return a typed error; a shift
// that would push a coordinate past the safe-integer limit is rejected pre-mutation.
test("shift coordinate limit guards", () => {
  const e = newEnvelope();
  e.content.sheets[0].cells = [{ row: MAX_COORDINATE, col: 0, value: 1 }];
  assert.throws(() => apply(e, { type: "workbook.insertRows", target: { sheetId: "s1", row: 0, count: 1 } }), isCode("invalid_offset"));
  // The base is untouched after the rejected shift.
  assert.equal(e.content.sheets[0].cells[0].row, MAX_COORDINATE);
  // Unsafe counts are rejected.
  assert.throws(() => apply(newEnvelope(), { type: "workbook.insertRows", target: { sheetId: "s1", row: 0, count: MAX_COORDINATE + 1 } }), isCode("invalid_command"));
  assert.throws(() => apply(newEnvelope(), { type: "workbook.insertRows", target: { sheetId: "s1", row: 0, count: 1.5 } }), isCode("invalid_command"));
});

// GROVE-114: the coordinate contract is aligned at 2^53-1. The boundary reference is
// accepted; one past it is rejected, without iterating an unsafe range.
test("coordinate boundary aligned with Go", () => {
  assert.deepEqual(parseA1("A9007199254740992"), { row: MAX_COORDINATE, col: 0 });
  assert.equal(parseA1("A9007199254740993"), null);
  assert.equal(parseA1("A99999999999999999999"), null);
  const ok = setA1(newEnvelope(), "=A9007199254740992");
  assert.equal(ok.content.sheets[0].cells[0].value, null);
  assert.throws(() => setA1(newEnvelope(), "=A9007199254740993"), isCode("invalid_command"));
});

// colLetters renders a zero-based column as A1 letters. BigInt keeps the one-based
// value exact past 2^53 so the first illegal column can be constructed.
function colLetters(col: number | bigint): string {
  let n = BigInt(col) + 1n;
  let s = "";
  while (n > 0n) {
    n--;
    s = String.fromCharCode(65 + Number(n % 26n)) + s;
    n /= 26n;
  }
  return s;
}

// GROVE-115: omitted/null stored coordinates default to zero BEFORE the command,
// so set/clear/insert address the same cell Go does; the input stays untouched.
test("omitted and null coordinate cells are addressable", () => {
  for (const cell of [{ value: "old" }, { row: null, col: null, value: "old" }] as any[]) {
    const e = newEnvelope();
    e.content.sheets[0].cells = [structuredClone(cell)];
    const before = structuredClone(e);
    const set = apply(e, { type: "workbook.setCell", target: { sheetId: "s1" }, value: "new" });
    assert.deepEqual(set.content.sheets[0].cells, [{ row: 0, col: 0, value: "new" }]);
    const cleared = apply(e, { type: "workbook.clearCell", target: { sheetId: "s1" } });
    assert.deepEqual(cleared.content.sheets[0].cells, []);
    const moved = apply(e, { type: "workbook.insertRows", target: { sheetId: "s1", row: 0, count: 1 } });
    assert.deepEqual(moved.content.sheets[0].cells, [{ row: 1, col: 0, value: "old" }]);
    assert.deepEqual(e, before);
  }
});

// GROVE-119: the last legal column (one-based 2^53, an unsafe integer) is accepted;
// the next column and overflowing letter strings are rejected, matching Go.
test("last legal column aligned with Go", () => {
  const last = colLetters(MAX_COORDINATE);
  const next = colLetters(BigInt(MAX_COORDINATE) + 1n);
  assert.deepEqual(parseA1(last + "1"), { row: 0, col: MAX_COORDINATE });
  assert.equal(parseA1(next + "1"), null);
  assert.equal(parseA1("Z".repeat(40) + "1"), null);
  const e = newEnvelope();
  e.content.sheets[0].cells = [{ row: 0, col: MAX_COORDINATE, value: 7 }];
  const out = apply(e, { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: "=" + last + "1" });
  assert.equal(out.content.sheets[0].cells[0].value, 7);
  assert.throws(() => setA1(newEnvelope(), "=" + next + "1"), isCode("invalid_command"));
  assert.throws(() => setA1(newEnvelope(), "=" + "Z".repeat(40) + "1"), isCode("invalid_command"));
});

// GROVE-116: inserts shifting a blank-cell boundary reference past the limit reject
// pre-mutation, matching Go; the adjacent legal insert keeps a valid snapshot.
test("boundary insert guards formula references", () => {
  const mk = (formula: string) => {
    const e = newEnvelope();
    e.content.sheets[0].cells = [{ row: 0, col: 0, value: null, formula }];
    return e;
  };
  const last = colLetters(MAX_COORDINATE);
  assert.throws(
    () => apply(mk("=A9007199254740992"), { type: "workbook.insertRows", target: { sheetId: "s1", row: 0, count: 1 } }),
    isCode("invalid_offset"),
  );
  assert.throws(
    () => apply(mk("=" + last + "1"), { type: "workbook.insertCols", target: { sheetId: "s1", col: 0, count: 1 } }),
    isCode("invalid_offset"),
  );
  assert.throws(
    () => apply(mk("=A9007199254740991:A9007199254740992"), { type: "workbook.insertRows", target: { sheetId: "s1", row: 0, count: 1 } }),
    isCode("invalid_offset"),
  );
  const e = mk("=A1");
  const out = apply(e, { type: "workbook.insertRows", target: { sheetId: "s1", row: 1, count: 1 } });
  assert.doesNotThrow(() => validate(out));
  assert.equal(out.content.sheets[0].cells[0].formula, "=A1");
  assert.equal(e.content.sheets[0].cells[0].formula, "=A1");
});

// GROVE-120: numeric-text coercion mirrors strconv.ParseFloat(TrimSpace(x)) — hex
// floats with a required p exponent, Go underscore placement, unsigned NaN only,
// and Go's Unicode whitespace set (U+0085 trims, U+FEFF does not).
test("numeric text grammar aligned with Go", () => {
  const cases: Array<[string, any]> = [
    ["0x1p2", 4],
    ["0x1.8p2", 6],
    ["0x1p-2", 0.25],
    ["0x_1p2", 4],
    ["0x1p2_0", 1048576],
    ["0x1p-1075", 0],
    ["0x3p-1075", 1e-323],
    ["0x1p9999", "#VALUE!"],
    ["0x1_p2", "#VALUE!"],
    ["0x1", "#VALUE!"],
    ["+NaN", "#VALUE!"],
    ["-NaN", "#VALUE!"],
    ["NaN", "#NUM!"],
    ["+Inf", "#NUM!"],
    ["\u00855\u0085", 5],
    ["\ufeff5", "#VALUE!"],
    ["\u200b5", "#VALUE!"],
    ["1_000", 1000],
    ["1e-999", 0],
  ];
  for (const [text, want] of cases) {
    const e = newEnvelope();
    e.content.sheets[0].cells = [
      { row: 0, col: 0, value: text },
      { row: 0, col: 1, value: null, formula: "=A1*1" },
    ];
    const out = apply(e, { type: "workbook.read", target: {} });
    assert.deepEqual(out.content.sheets[0].cells.find((c) => c.col === 1)!.value, want, text);
  }
});

// GROVE-122: hex numeric text rounds directly to the final float64 grid (single
// rounding), so a value just above a subnormal midpoint rounds up to 5e-324 instead
// of collapsing to 0; exponent accumulation saturates like strconv's readFloat, so a
// long mantissa cannot offset a huge exponent. Mirrors the Go-authoritative corpus.
test("hex subnormal midpoints and exponent saturation aligned with Go", () => {
  const cases: Array<[string, any]> = [
    ["0x1p-1074", 5e-324],
    ["0x1p-1075", 0],
    ["0x20000000000001p-1128", 5e-324],
    ["0x1fffffffffffffp-1128", 0],
    ["-0x20000000000001p-1128", -5e-324],
    ["0x3p-1075", 1e-323],
    ["0x1p-1022", 2.2250738585072014e-308],
    ["0x0.fffffffffffffp-1022", 2.225073858507201e-308],
    ["0x1fffffffffffffp-1075", 2.2250738585072014e-308],
    ["0x1" + "0".repeat(25000) + "p-100000", "#VALUE!"],
    ["0x1p100000", "#VALUE!"],
    ["1" + "0".repeat(10018) + "e-100000", 1e18],
    ["1" + "0".repeat(25000) + "e-100000", 0],
    ["1e100000", "#VALUE!"],
    ["1e-100000", 0],
  ];
  for (const [text, want] of cases) {
    const e = newEnvelope();
    e.content.sheets[0].cells = [
      { row: 0, col: 0, value: text },
      { row: 0, col: 1, value: null, formula: "=A1*1" },
    ];
    const out = apply(e, { type: "workbook.read", target: {} });
    assert.deepEqual(out.content.sheets[0].cells.find((c) => c.col === 1)!.value, want, text.slice(0, 40));
  }
});

// GROVE-123: the hexadecimal mantissa is validated by a linear manual scan, not a
// backtracking regex. numericScanStats counts characters visited, so doubling the
// mantissa length must exactly double the count — a deterministic scaling check with
// no wall-clock threshold. Covers both a rejected input (no exponent) and an accepted
// one (balancing exponent), keeping Go-compatible acceptance/error behavior.
test("hex mantissa scan is linear (GROVE-123)", () => {
  const scan = (text: string) => {
    numericScanStats.hexChars = 0;
    const e = newEnvelope();
    e.content.sheets[0].cells = [
      { row: 0, col: 0, value: text },
      { row: 0, col: 1, value: null, formula: "=A1*1" },
    ];
    const out = apply(e, { type: "workbook.read", target: {} });
    return {
      chars: numericScanStats.hexChars,
      value: out.content.sheets[0].cells.find((c) => c.col === 1)!.value,
    };
  };
  const n = 4000;
  // Rejected: long hex mantissa without an exponent. Each mantissa char visited once.
  const r1 = scan("0x" + "a".repeat(n));
  const r2 = scan("0x" + "a".repeat(2 * n));
  assert.equal(r1.value, "#VALUE!");
  assert.equal(r2.value, "#VALUE!");
  assert.equal(r1.chars, n);
  assert.equal(r2.chars, 2 * n);
  // Accepted: long hex mantissa with a balancing exponent stays finite.
  const a1 = scan("0x" + "1".repeat(n) + "p-" + 4 * n);
  const a2 = scan("0x" + "1".repeat(2 * n) + "p-" + 8 * n);
  assert.equal(typeof a1.value, "number");
  assert.equal(typeof a2.value, "number");
  assert.equal(a1.chars, n + 1); // mantissa chars plus the 'p' terminator
  assert.equal(a2.chars, 2 * n + 1);
});