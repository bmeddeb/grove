// Focused formula unit tests mirroring core/workbook/formula_test.go. The corpus
// runner guards recorded fixtures; these guard the semantics directly.
import { test } from "node:test";
import assert from "node:assert/strict";
import { apply, newEnvelope, normalizeString, GroveError, type Envelope, type Cell } from "./workbook.js";

function evalFormula(formula: string): any {
  const out = apply(newEnvelope(), {
    type: "workbook.setCell",
    target: { sheetId: "s1", row: 0, col: 0 },
    value: formula,
  });
  return out.content.sheets[0].cells[0].value;
}

test("formula arithmetic", () => {
  const cases: Array<[string, any]> = [
    ["=1+2*3", 7],
    ["=(1+2)*3", 9],
    ["=-5+3", -2],
    ["=10/4", 2.5],
    ["=1/0", "#DIV/0!"],
    ["=2>1", true],
    ["=2<=1", false],
    ["=ABS(-7)", 7],
    ["=ROUND(2.5,0)", 3],
    ["=ROUND(-2.5,0)", -3],
    ["=ROUND(2.345,2)", 2.35],
    ["=IF(1>0,10,20)", 10],
    ["=IF(1<0,10,20)", 20],
    ["=FOO(1)", "#NAME?"],
  ];
  for (const [f, want] of cases) assert.equal(evalFormula(f), want, f);
});

test("formula references and aggregates", () => {
  const e = newEnvelope();
  e.content.sheets[0].cells = [
    { row: 0, col: 0, value: 1 },
    { row: 1, col: 0, value: 2 },
    { row: 2, col: 0, value: 3 },
    { row: 3, col: 0, value: "x" },
  ];
  const out = apply(e, {
    type: "workbook.setRange",
    target: { sheetId: "s1", row: 0, col: 1, toRow: 3, toCol: 1 },
    values: [["=SUM(A1:A4)"], ["=COUNT(A1:A4)"], ["=AVERAGE(A1:A3)"], ["=A1+A3"]],
  });
  const want: Record<number, any> = { 0: 6, 1: 3, 2: 2, 3: 4 };
  for (const c of out.content.sheets[0].cells) {
    if (c.col !== 1) continue;
    assert.equal(c.value, want[c.row], `B${c.row + 1}`);
  }
});

test("formula cycle", () => {
  const out = apply(newEnvelope(), {
    type: "workbook.setRange",
    target: { sheetId: "s1", row: 0, col: 0, toRow: 0, toCol: 1 },
    values: [["=B1", "=A1"]],
  });
  for (const c of out.content.sheets[0].cells) assert.equal(c.value, "#CYCLE!");
});

test("formula recomputes on dependency edit", () => {
  const e = newEnvelope();
  e.content.sheets[0].cells = [
    { row: 0, col: 0, value: 2 },
    { row: 0, col: 1, value: null, formula: "=A1*3" },
  ];
  const out = apply(e, { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 5 });
  const b1 = out.content.sheets[0].cells.find((c) => c.col === 1)!;
  assert.equal(b1.value, 15);
  assert.equal(b1.formula, "=A1*3");
});

test("formula literal set clears formula", () => {
  const e = newEnvelope();
  e.content.sheets[0].cells = [{ row: 0, col: 0, value: null, formula: "=1+1" }];
  const out = apply(e, { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 42 });
  const c = out.content.sheets[0].cells[0];
  assert.equal(c.formula, undefined);
  assert.equal(c.value, 42);
});

test("formula invalid syntax rejected", () => {
  for (const f of ["=1+", "=SUM(", "=A1:", "=)", "=*2", '="abc', '="a""']) {
    assert.throws(
      () => apply(newEnvelope(), { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: f }),
      (e: unknown) => e instanceof GroveError && e.code === "invalid_command",
      f,
    );
  }
});

// GROVE-132: string literals (with "" escaping) and bare TRUE/FALSE boolean literals,
// mirroring TestFormulaStringAndBoolLiterals in core/workbook/formula_test.go.
test("formula string and bool literals", () => {
  const cases: Array<[string, any]> = [
    ['="hello"', "hello"],
    ['=""', ""],
    ['="say ""hi"""', 'say "hi"'],
    ["=TRUE", true],
    ["=FALSE", false],
    ["=true", true],
    ["=False", false],
    ['="a"="a"', true],
    ['="a"<>"b"', true],
    ['="a"<"b"', true],
    ['="b">="a"', true],
    ["=TRUE<>FALSE", true],
    ["=TRUE=1", false],
    ['="1"=1', false],
    ["=TRUE<FALSE", "#VALUE!"],
    ['="2"+3', 5],
    ["=TRUE+1", 2],
    ["=FALSE*5", 0],
    ['="abc"+1', "#VALUE!"],
    ['=-"3"', -3],
    ['=IF(1>0,"yes","no")', "yes"],
    ['=IF(1<0,"yes","no")', "no"],
    ["=IF(0,TRUE,FALSE)", false],
    ["=IF(TRUE,TRUE,FALSE)", true],
    ["=TRUE()", "#NAME?"],
    ["=FALSE(1)", "#NAME?"],
    ['=SUM("2",3)', 3],
    ['=COUNT("2",TRUE,3)', 1],
    ['="Inf"+0', "#NUM!"],
    ['="1e308"*10', "#NUM!"],
    ['=-"Infinity"', "#NUM!"],
    ['=SUM("NaN")', 0],
  ];
  for (const [f, want] of cases) assert.equal(evalFormula(f), want, f);
});

// GROVE-132: literals are leaves under structural reference rewriting; doubled-quote
// escaping renders byte-identically after a shift.
test("formula literals survive structural shift", () => {
  const e = newEnvelope();
  e.content.sheets[0].cells = [
    { row: 0, col: 0, value: 5 },
    { row: 0, col: 1, value: null, formula: '=IF(A1>0,"say ""hi""","no")' },
    { row: 0, col: 2, value: null, formula: "=TRUE" },
  ];
  const out = apply(e, { type: "workbook.insertRows", target: { sheetId: "s1", row: 0, count: 1 } });
  const b2 = out.content.sheets[0].cells.find((c) => c.row === 1 && c.col === 1)!;
  assert.equal(b2.formula, '=IF((A2>0),"say ""hi""","no")');
  assert.equal(b2.value, 'say "hi"');
  const c2 = out.content.sheets[0].cells.find((c) => c.row === 1 && c.col === 2)!;
  assert.equal(c2.formula, "=TRUE");
  assert.equal(c2.value, true);
});

// GROVE-132: an unpaired surrogate in a string literal decodes to U+FFFD, matching
// Go's encoding/json coercion; a valid surrogate pair (an astral character) is
// preserved. normalizeString must coerce before NFC because JavaScript's JSON.parse
// and String.prototype.normalize retain lone surrogates.
test("formula string literal invalid surrogate", () => {
  assert.equal(normalizeString("\ud800"), "\uFFFD");
  assert.equal(normalizeString("\udc00"), "\uFFFD");
  assert.equal(normalizeString("a\ud800b"), "a\uFFFDb");
  assert.equal(normalizeString("\ud83d\ude00"), "\ud83d\ude00");
  assert.equal(normalizeString("\uFFFD"), "\uFFFD");
  const cases: Array<[string, string, string]> = [
    [String.raw`{"type":"workbook.setCell","target":{"sheetId":"s1","row":0,"col":0},"value":"=\"\ud800\""}`, "\uFFFD", '="\uFFFD"'],
    [String.raw`{"type":"workbook.setCell","target":{"sheetId":"s1","row":0,"col":0},"value":"=\"\udc00\""}`, "\uFFFD", '="\uFFFD"'],
    [String.raw`{"type":"workbook.setCell","target":{"sheetId":"s1","row":0,"col":0},"value":"=\"a\ud800b\""}`, "a\uFFFDb", '="a\uFFFDb"'],
    [String.raw`{"type":"workbook.setCell","target":{"sheetId":"s1","row":0,"col":0},"value":"=\"\ud83d\ude00\""}`, "\ud83d\ude00", '="\ud83d\ude00"'],
  ];
  for (const [wire, wantValue, wantFormula] of cases) {
    const cmd = JSON.parse(wire);
    const out = apply(newEnvelope(), cmd);
    const c = out.content.sheets[0].cells[0];
    assert.equal(c.value, wantValue, wire);
    assert.equal(c.formula, wantFormula, wire);
  }
});

// GROVE-139: Go's norm.NFC applies the UAX #15 Stream-Safe Text Format, inserting a
// Combining Grapheme Joiner (U+034F) before a rune that would push a run of consecutive
// non-starters past 30. JavaScript's normalize("NFC") does not, so normalizeString mirrors
// the server by counting INPUT runes (lead/trail non-starters) and inserting CGJ before
// composition. Covers non-composing runs, composition-shortened runs, and Hangul's
// algorithmic trailing-Jamo accounting (a syllable trails 1 non-starter, LV).
test("formula string literal stream-safe combining marks", () => {
  const m = "\u0350";
  assert.equal(normalizeString("x" + m.repeat(30)), "x" + m.repeat(30));
  assert.equal(normalizeString("x" + m.repeat(31)), "x" + m.repeat(30) + "\u034F" + m);
  assert.equal(normalizeString("x" + m.repeat(61)), "x" + m.repeat(30) + "\u034F" + m.repeat(30) + "\u034F" + m);
  // Composition shortens the run (a + acute -> á) but Go counts the 31 INPUT acutes.
  assert.equal(normalizeString("a" + "\u0301".repeat(31)), "\u00E1" + "\u0301".repeat(29) + "\u034F" + "\u0301");
  // Hangul syllable GA (LV) trails 1 non-starter, so the 30th following mark overflows.
  assert.equal(normalizeString("\uAC00" + m.repeat(30)), "\uAC00" + m.repeat(29) + "\u034F" + m);
  const out = apply(newEnvelope(), {
    type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 },
    value: '="x' + m.repeat(31) + '"',
  });
  const c = out.content.sheets[0].cells[0];
  assert.equal(c.value, "x" + m.repeat(30) + "\u034F" + m);
  assert.equal(c.formula, '="x' + m.repeat(30) + "\u034F" + m + '"');
});

// GROVE-97: range-valued and non-finite results stay within the scalar contract and
// the snapshot remains editable.
test("formula scalar contract and editability", () => {
  const base = newEnvelope();
  base.content.sheets[0].cells = [
    { row: 0, col: 0, value: 1 },
    { row: 1, col: 0, value: 2 },
  ];
  for (const f of ["=A1:A2", "=IF(1>0,A1:A2,0)"]) {
    const out = apply(base, { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 1 }, value: f });
    assert.equal(out.content.sheets[0].cells.find((c) => c.col === 1)!.value, "#VALUE!", f);
    apply(out, { type: "workbook.clearCell", target: { sheetId: "s1", row: 0, col: 1 } });
  }
  const big = newEnvelope();
  big.content.sheets[0].cells = [{ row: 0, col: 0, value: 1e308 }];
  const out = apply(big, { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 1 }, value: "=A1*A1" });
  assert.equal(out.content.sheets[0].cells.find((c) => c.col === 1)!.value, "#NUM!");
});

// GROVE-98: oversized ranges rejected before iteration; cumulative budget bounded.
test("formula oversized and cumulative ranges", () => {
  for (const f of ["=SUM(A1:A2000000)", "=SUM(A1:XFD1048576)"]) {
    const out = apply(newEnvelope(), { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 1 }, value: f });
    assert.equal(out.content.sheets[0].cells[0].value, "#VALUE!", f);
  }
  const out = apply(newEnvelope(), {
    type: "workbook.setCell",
    target: { sheetId: "s1", row: 0, col: 1 },
    value: "=SUM(A1:A600000)+SUM(A1:A600000)",
  });
  assert.equal(out.content.sheets[0].cells[0].value, "#VALUE!");
});

// GROVE-99: structural edits keep formulas attached to surviving references.
test("formula shifts with structural edits", () => {
  const base = newEnvelope();
  base.content.sheets[0].cells = [
    { row: 0, col: 0, value: 7 },
    { row: 0, col: 1, value: null, formula: "=A1+1" },
  ];
  const ins = apply(base, { type: "workbook.insertRows", target: { sheetId: "s1", row: 0, count: 1 } });
  const b2 = ins.content.sheets[0].cells.find((c) => c.row === 1 && c.col === 1)!;
  assert.equal(b2.value, 8);
  assert.equal(b2.formula, "=(A2+1)");

  const del = newEnvelope();
  del.content.sheets[0].cells = [
    { row: 0, col: 0, value: 7 },
    { row: 1, col: 1, value: null, formula: "=A1+1" },
  ];
  const out = apply(del, { type: "workbook.deleteRows", target: { sheetId: "s1", row: 0, count: 1 } });
  const b1 = out.content.sheets[0].cells.find((c) => c.row === 0 && c.col === 1)!;
  assert.equal(b1.value, "#REF!");
  assert.equal(b1.formula, "=(#REF!+1)");
});

// GROVE-101: a cycle on one operand is detected despite an error on the other.
test("formula masked cycle", () => {
  const out = apply(newEnvelope(), {
    type: "workbook.setRange",
    target: { sheetId: "s1", row: 0, col: 0, toRow: 0, toCol: 2 },
    values: [["=B1+C1", "=1/0", "=A1"]],
  });
  const cells = out.content.sheets[0].cells;
  assert.equal(cells.find((c) => c.col === 0)!.value, "#CYCLE!");
  assert.equal(cells.find((c) => c.col === 1)!.value, "#DIV/0!");
  assert.equal(cells.find((c) => c.col === 2)!.value, "#CYCLE!");
});