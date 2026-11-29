// Focused parity tests for the GROVE-108/110/111/114 batch. The corpus runner binds
// recorded Go-authoritative snapshots; these guard the semantics and the runtime
// wire-shape validations that cannot be encoded as Go corpus cases (Go rejects them
// at JSON decode, before Apply).
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  apply,
  newEnvelope,
  canonicalJSON,
  contentHash,
  GroveError,
  MAX_COORDINATE,
  type Envelope,
} from "./workbook.js";
import { parseA1 } from "./formula.js";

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