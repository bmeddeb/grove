// Formula engine for the Grove workbook core: a deterministic, cycle-detecting
// evaluator mirroring core/workbook/formula*.go. References are same-sheet A1
// cells/ranges. Cell-level errors are values (stored as their token string), not
// command failures, so a circular reference still yields an accepted snapshot.
import type { Cell, Envelope, Sheet } from "./workbook.js";

// FormulaError is a cell-level evaluation error that propagates through dependents.
export class FormulaError {
  constructor(public token: string) {}
}
const DIV0 = () => new FormulaError("#DIV/0!");
const CYCLE = () => new FormulaError("#CYCLE!");
const REF = () => new FormulaError("#REF!");
const VALUE = () => new FormulaError("#VALUE!");
const NAME = () => new FormulaError("#NAME?");
const NUM = () => new FormulaError("#NUM!");
const isFE = (v: any): v is FormulaError => v instanceof FormulaError;
const isCycle = (v: any): boolean => isFE(v) && v.token === "#CYCLE!";

export const isFormula = (s: string): boolean => s.startsWith("=");

const MAX_RANGE_CELLS = 1 << 20;

// MAX_COORDINATE mirrors the Go core's maxCoordinate (2^53-1): the largest integer
// both runtimes represent and increment exactly. References beyond it are rejected
// so range loops never stall at unsafe JavaScript numbers (GROVE-114).
const MAX_COORDINATE = Number.MAX_SAFE_INTEGER;

// sanitizeResult coerces a raw evaluation result into the scalar cell-value contract:
// a range-valued result becomes #VALUE! and a non-finite arithmetic result becomes
// #NUM!, so an accepted snapshot always validates, hashes, round-trips, and stays
// editable. Mirrors core/workbook sanitizeResult.
function sanitizeResult(v: any): any {
  if (isFE(v)) return v;
  if (Array.isArray(v)) return VALUE();
  if (typeof v === "number" && !Number.isFinite(v)) return NUM();
  return v;
}

// goTrimSpace mirrors strings.TrimSpace / unicode.IsSpace: the ASCII whitespace
// Go trims plus U+0085, U+00A0 and the Unicode space separators. It deliberately
// differs from String.prototype.trim, which also strips U+FEFF but not U+0085
// (GROVE-120).
const GO_SPACE = /[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]/;
export function goTrimSpace(s: string): string {
  let start = 0;
  let end = s.length;
  while (start < end && GO_SPACE.test(s[start])) start++;
  while (end > start && GO_SPACE.test(s[end - 1])) end--;
  return s.slice(start, end);
}

// parseA1 converts an A1 reference (column letters + 1-based row) to zero-based
// (row, col), or null when malformed or beyond MAX_COORDINATE.
export function parseA1(ref: string): { row: number; col: number } | null {
  ref = goTrimSpace(ref).toUpperCase();
  let i = 0;
  while (i < ref.length && ref[i] >= "A" && ref[i] <= "Z") i++;
  if (i === 0 || i === ref.length) return null;
  const letters = ref.slice(0, i);
  const digits = ref.slice(i);
  if (!/^\d+$/.test(digits)) return null;
  // Accumulate the one-based column with checked arithmetic, mirroring Go: reject
  // as soon as the next digit would pass 2^53 (the largest accepted one-based
  // column). The final legal zero-based column is MAX_COORDINATE, whose one-based
  // value 2^53 is NOT a safe integer — so bound the accumulation instead of
  // checking Number.isSafeInteger on the result (GROVE-119).
  const maxCol1 = MAX_COORDINATE + 1;
  let c = 0;
  for (const ch of letters) {
    const d = ch.charCodeAt(0) - 64;
    if (c > (maxCol1 - d) / 26) return null;
    c = c * 26 + d;
  }
  if (c - 1 > MAX_COORDINATE) return null;
  // Compare the row digits precisely against 2^53 (the largest accepted 1-based
  // row) so parseInt rounding cannot admit an unsafe coordinate at the boundary.
  const d = digits.replace(/^0+/, "") || "0";
  const maxRow = String(MAX_COORDINATE + 1);
  if (d.length > maxRow.length || (d.length === maxRow.length && d > maxRow)) return null;
  const r = parseInt(d, 10);
  if (r < 1) return null;
  return { row: r - 1, col: c - 1 };
}

// colName renders a zero-based column index as A1-style letters (0->A, 25->Z, 26->AA).
export function colName(col: number): string {
  let n = col + 1;
  let s = "";
  while (n > 0) {
    n--;
    s = String.fromCharCode(65 + (n % 26)) + s;
    n = Math.floor(n / 26);
  }
  return s;
}

// ---- AST ----

type Node =
  | { kind: "num"; v: number }
  | { kind: "str"; v: string }
  | { kind: "bool"; v: boolean }
  | { kind: "cell"; row: number; col: number }
  | { kind: "range"; r1: number; c1: number; r2: number; c2: number }
  | { kind: "unary"; op: string; x: Node }
  | { kind: "binary"; op: string; l: Node; r: Node }
  | { kind: "call"; name: string; args: Node[] }
  | { kind: "referr" };

type TokKind = "eof" | "number" | "string" | "cell" | "ident" | "op" | "referr";
interface Token {
  kind: TokKind;
  text: string;
  num: number;
}

export function parseFormula(formula: string): Node {
  const body = formula.startsWith("=") ? formula.slice(1) : formula;
  const toks = lexFormula(body);
  const p = new Parser(toks);
  const n = p.parseExpr();
  if (p.cur().kind !== "eof") throw new Error(`unexpected token "${p.cur().text}"`);
  return n;
}

function lexFormula(s: string): Token[] {
  const toks: Token[] = [];
  let i = 0;
  const isDigit = (ch: string) => ch >= "0" && ch <= "9";
  const isLetter = (ch: string) => (ch >= "A" && ch <= "Z") || (ch >= "a" && ch <= "z");
  while (i < s.length) {
    const ch = s[i];
    if (ch === " " || ch === "\t" || ch === "\n" || ch === "\r") {
      i++;
    } else if (isDigit(ch) || ch === ".") {
      let j = i;
      while (j < s.length && (isDigit(s[j]) || s[j] === ".")) j++;
      const text = s.slice(i, j);
      const f = Number(text);
      // Go scans digits/dots then ParseFloat, which accepts trailing-dot ("1.") and
      // leading-dot (".5") literals; reject only what ParseFloat rejects (GROVE-108).
      if (!Number.isFinite(f) || !/^(\d+\.?\d*|\.\d+)$/.test(text)) throw new Error(`invalid number "${text}"`);
      toks.push({ kind: "number", text, num: f });
      i = j;
    } else if (ch === '"') {
      // A string literal runs to the next unescaped quote; a doubled quote ("") is
      // an embedded literal quote. The token text holds the decoded value.
      let j = i + 1;
      let val = "";
      while (j < s.length) {
        if (s[j] === '"') {
          if (j + 1 < s.length && s[j + 1] === '"') {
            val += '"';
            j += 2;
            continue;
          }
          break;
        }
        val += s[j];
        j++;
      }
      if (j >= s.length) throw new Error("unterminated string literal");
      toks.push({ kind: "string", text: val, num: 0 });
      i = j + 1;
    } else if (isLetter(ch)) {
      let j = i;
      while (j < s.length && isLetter(s[j])) j++;
      const letters = s.slice(i, j);
      let k = j;
      while (k < s.length && isDigit(s[k])) k++;
      if (k > j) {
        toks.push({ kind: "cell", text: s.slice(i, k), num: 0 });
        i = k;
      } else {
        toks.push({ kind: "ident", text: letters.toUpperCase(), num: 0 });
        i = j;
      }
    } else if ("+-*/(),:".includes(ch)) {
      toks.push({ kind: "op", text: ch, num: 0 });
      i++;
    } else if (ch === "<" || ch === ">" || ch === "=") {
      if (i + 1 < s.length && (s[i + 1] === "=" || (ch === "<" && s[i + 1] === ">"))) {
        toks.push({ kind: "op", text: s.slice(i, i + 2), num: 0 });
        i += 2;
      } else {
        toks.push({ kind: "op", text: ch, num: 0 });
        i++;
      }
    } else if (ch === "#") {
      if (s.startsWith("#REF!", i)) {
        toks.push({ kind: "referr", text: "#REF!", num: 0 });
        i += "#REF!".length;
      } else {
        throw new Error(`unexpected character "${ch}"`);
      }
    } else {
      throw new Error(`unexpected character "${ch}"`);
    }
  }
  toks.push({ kind: "eof", text: "", num: 0 });
  return toks;
}

const isComparison = (op: string) => ["=", "<>", "<", ">", "<=", ">="].includes(op);

class Parser {
  pos = 0;
  constructor(public toks: Token[]) {}
  cur(): Token {
    return this.toks[this.pos];
  }
  next(): Token {
    return this.toks[this.pos++];
  }
  isOp(op: string): boolean {
    const t = this.cur();
    return t.kind === "op" && t.text === op;
  }
  parseExpr(): Node {
    return this.parseComparison();
  }
  parseComparison(): Node {
    let l = this.parseAdditive();
    while (this.cur().kind === "op" && isComparison(this.cur().text)) {
      const op = this.next().text;
      const r = this.parseAdditive();
      l = { kind: "binary", op, l, r };
    }
    return l;
  }
  parseAdditive(): Node {
    let l = this.parseMultiplicative();
    while (this.isOp("+") || this.isOp("-")) {
      const op = this.next().text;
      const r = this.parseMultiplicative();
      l = { kind: "binary", op, l, r };
    }
    return l;
  }
  parseMultiplicative(): Node {
    let l = this.parseUnary();
    while (this.isOp("*") || this.isOp("/")) {
      const op = this.next().text;
      const r = this.parseUnary();
      l = { kind: "binary", op, l, r };
    }
    return l;
  }
  parseUnary(): Node {
    if (this.isOp("+") || this.isOp("-")) {
      const op = this.next().text;
      const x = this.parseUnary();
      return { kind: "unary", op, x };
    }
    return this.parsePrimary();
  }
  parsePrimary(): Node {
    const t = this.cur();
    if (t.kind === "referr") {
      this.next();
      return { kind: "referr" };
    }
    if (t.kind === "number") {
      this.next();
      return { kind: "num", v: t.num };
    }
    if (t.kind === "string") {
      this.next();
      return { kind: "str", v: t.text };
    }
    if (t.kind === "cell") {
      this.next();
      const a = parseA1(t.text);
      if (!a) throw new Error(`invalid reference "${t.text}"`);
      if (this.isOp(":")) {
        this.next();
        const end = this.cur();
        if (end.kind !== "cell") throw new Error("range end must be a cell reference");
        this.next();
        const b = parseA1(end.text);
        if (!b) throw new Error(`invalid reference "${end.text}"`);
        return { kind: "range", r1: a.row, c1: a.col, r2: b.row, c2: b.col };
      }
      return { kind: "cell", row: a.row, col: a.col };
    }
    if (t.kind === "ident") {
      this.next();
      if (!this.isOp("(")) {
        // Bare TRUE/FALSE are boolean literals; a name followed by "(" stays a
        // function call (so TRUE() is still an unknown function, #NAME?).
        if (t.text === "TRUE") return { kind: "bool", v: true };
        if (t.text === "FALSE") return { kind: "bool", v: false };
        throw new Error(`unknown name "${t.text}"`);
      }
      this.next();
      const args: Node[] = [];
      if (!this.isOp(")")) {
        for (;;) {
          args.push(this.parseExpr());
          if (this.isOp(",")) {
            this.next();
            continue;
          }
          break;
        }
      }
      if (!this.isOp(")")) throw new Error("expected ) after arguments");
      this.next();
      return { kind: "call", name: t.text, args };
    }
    if (t.kind === "op" && t.text === "(") {
      this.next();
      const n = this.parseExpr();
      if (!this.isOp(")")) throw new Error("expected )");
      this.next();
      return n;
    }
    throw new Error(`unexpected token "${t.text}"`);
  }
}

// ---- recalculation ----

export function recalculate(e: Envelope): void {
  if (!e?.content) return;
  for (const s of e.content.sheets) if (s) recalcSheet(s);
}

function recalcSheet(s: Sheet): void {
  const cells = new Map<string, Cell>();
  for (const c of s.cells ?? []) cells.set(`${c.row},${c.col}`, c);
  const memo = new Map<string, any>();
  const visiting = new Set<string>();

  const evalCell = (c: Cell): any => {
    const k = `${c.row},${c.col}`;
    if (memo.has(k)) return memo.get(k);
    if (!c.formula) {
      memo.set(k, c.value);
      return c.value;
    }
    if (visiting.has(k)) return CYCLE();
    visiting.add(k);
    let result: any;
    let ast: Node;
    try {
      ast = parseFormula(c.formula);
    } catch {
      result = REF();
      visiting.delete(k);
      memo.set(k, result);
      return result;
    }
    const ctx: EvalCtx = {
      budget: MAX_RANGE_CELLS,
      resolve: (row, col) => {
        const ref = cells.get(`${row},${col}`);
        if (!ref) return null;
        return evalCell(ref);
      },
    };
    result = sanitizeResult(evalNode(ast, ctx));
    visiting.delete(k);
    memo.set(k, result);
    return result;
  };

  for (const c of s.cells ?? []) {
    if (!c.formula) continue;
    const v = evalCell(c);
    c.value = isFE(v) ? v.token : v === undefined ? null : v;
  }
}

type Resolve = (row: number, col: number) => any;

// EvalCtx carries the resolver and a remaining range-cell budget that bounds the
// cumulative cells expanded across all ranges in one formula.
interface EvalCtx {
  resolve: Resolve;
  budget: number;
}

function evalNode(n: Node, ctx: EvalCtx): any {
  switch (n.kind) {
    case "num":
      return n.v;
    case "str":
      return n.v;
    case "bool":
      return n.v;
    case "cell":
      return ctx.resolve(n.row, n.col);
    case "referr":
      return REF();
    case "range": {
      let r1 = n.r1;
      let r2 = n.r2;
      let c1 = n.c1;
      let c2 = n.c2;
      if (r1 > r2) [r1, r2] = [r2, r1];
      if (c1 > c2) [c1, c2] = [c2, c1];
      // Overflow-safe span check: compare against the limit by division before any
      // multiplication, iteration, or allocation.
      const rows = r2 - r1 + 1;
      const cols = c2 - c1 + 1;
      if (rows < 1 || cols < 1) return VALUE();
      if (rows > MAX_RANGE_CELLS || cols > MAX_RANGE_CELLS || rows > Math.floor(MAX_RANGE_CELLS / cols))
        return VALUE();
      const cost = rows * cols; // safe: <= MAX_RANGE_CELLS after the guard
      if (ctx.budget < cost) return VALUE();
      ctx.budget -= cost;
      const out: any[] = [];
      for (let r = r1; r <= r2; r++) for (let c = c1; c <= c2; c++) out.push(ctx.resolve(r, c));
      return out;
    }
    case "unary": {
      const v = evalNode(n.x, ctx);
      if (isFE(v)) return v;
      if (Array.isArray(v)) return VALUE();
      const [f, fe] = toNumber(v);
      if (fe) return fe;
      return n.op === "-" ? -f : f;
    }
    case "binary":
      return evalBinary(n, ctx);
    case "call":
      return evalCall(n, ctx);
  }
}

function evalBinary(n: { op: string; l: Node; r: Node }, ctx: EvalCtx): any {
  // Evaluate both operands even when the left errors so a circular reference on the
  // right is still discovered (#CYCLE!) rather than masked. IF stays lazy.
  const l = evalNode(n.l, ctx);
  const r = evalNode(n.r, ctx);
  if (isCycle(l) || isCycle(r)) return CYCLE();
  if (isFE(l)) return l;
  if (isFE(r)) return r;
  if (Array.isArray(l) || Array.isArray(r)) return VALUE();
  if (isComparison(n.op)) return evalComparison(n.op, l, r);
  const [lf, le] = toNumber(l);
  if (le) return le;
  const [rf, re] = toNumber(r);
  if (re) return re;
  switch (n.op) {
    case "+":
      return lf + rf;
    case "-":
      return lf - rf;
    case "*":
      return lf * rf;
    case "/":
      return rf === 0 ? DIV0() : lf / rf;
    default:
      return VALUE();
  }
}

function evalComparison(op: string, l: any, r: any): any {
  if (op === "=") return equalValues(l, r);
  if (op === "<>") return !equalValues(l, r);
  const ln = numericOnly(l);
  const rn = numericOnly(r);
  if (ln !== null && rn !== null) return compareOrder(op, ln, rn);
  if (typeof l === "string" && typeof r === "string")
    return compareOrder(op, compareStrings(l, r), 0);
  return VALUE();
}

// compareStrings orders strings by Unicode code point, matching Go strings.Compare
// (UTF-8 byte order). JS `<` orders by UTF-16 code unit, which misorders supplementary
// characters relative to the BMP (GROVE-108).
function compareStrings(a: string, b: string): number {
  const ai = Array.from(a);
  const bi = Array.from(b);
  const n = Math.min(ai.length, bi.length);
  for (let i = 0; i < n; i++) {
    const x = ai[i].codePointAt(0)!;
    const y = bi[i].codePointAt(0)!;
    if (x !== y) return x < y ? -1 : 1;
  }
  return ai.length < bi.length ? -1 : ai.length > bi.length ? 1 : 0;
}

function compareOrder(op: string, l: number, r: number): boolean {
  switch (op) {
    case "<":
      return l < r;
    case ">":
      return l > r;
    case "<=":
      return l <= r;
    case ">=":
      return l >= r;
    default:
      return false;
  }
}

function equalValues(l: any, r: any): boolean {
  if (l === null || l === undefined || r === null || r === undefined)
    return (l === null || l === undefined) && (r === null || r === undefined);
  const ln = numericOnly(l);
  const rn = numericOnly(r);
  if (ln !== null && rn !== null) return ln === rn;
  if (typeof l === "boolean" && typeof r === "boolean") return l === r;
  if (typeof l === "string" && typeof r === "string") return l === r;
  return false;
}

function evalCall(n: { name: string; args: Node[] }, ctx: EvalCtx): any {
  switch (n.name) {
    case "IF": {
      if (n.args.length !== 3) return VALUE();
      const cond = evalNode(n.args[0], ctx);
      if (isFE(cond)) return cond;
      if (Array.isArray(cond)) return VALUE();
      const [truthy, fe] = toBool(cond);
      if (fe) return fe;
      return evalNode(n.args[truthy ? 1 : 2], ctx);
    }
    case "SUM":
    case "AVERAGE":
    case "MIN":
    case "MAX":
    case "COUNT": {
      const [vals, fe] = flattenArgs(n.args, ctx);
      if (fe) return fe;
      return aggregate(n.name, vals);
    }
    case "ABS": {
      if (n.args.length !== 1) return VALUE();
      const [f, fe] = scalarArg(n.args[0], ctx);
      if (fe) return fe;
      return Math.abs(f);
    }
    case "ROUND": {
      if (n.args.length < 1 || n.args.length > 2) return VALUE();
      const [f, fe] = scalarArg(n.args[0], ctx);
      if (fe) return fe;
      let digits = 0;
      if (n.args.length === 2) {
        const [d, de] = scalarArg(n.args[1], ctx);
        if (de) return de;
        digits = Math.trunc(d);
      }
      return roundHalfAway(f, digits);
    }
    default:
      return NAME();
  }
}

function flattenArgs(args: Node[], ctx: EvalCtx): [any[], FormulaError | null] {
  const vals: any[] = [];
  for (const a of args) {
    const v = evalNode(a, ctx);
    if (isFE(v)) return [[], v];
    if (Array.isArray(v)) {
      for (const rv of v) {
        if (isFE(rv)) return [[], rv];
        vals.push(rv);
      }
      continue;
    }
    vals.push(v);
  }
  return [vals, null];
}

function scalarArg(n: Node, ctx: EvalCtx): [number, FormulaError | null] {
  const v = evalNode(n, ctx);
  if (isFE(v)) return [0, v];
  if (Array.isArray(v)) return [0, VALUE()];
  return toNumber(v);
}

function aggregate(name: string, vals: any[]): any {
  let sum = 0;
  let count = 0;
  let min = 0;
  let max = 0;
  for (const v of vals) {
    const f = numericOnly(v);
    if (f === null) continue;
    if (count === 0) {
      min = f;
      max = f;
    } else {
      min = Math.min(min, f);
      max = Math.max(max, f);
    }
    sum += f;
    count++;
  }
  switch (name) {
    case "SUM":
      return sum;
    case "COUNT":
      return count;
    case "AVERAGE":
      return count === 0 ? DIV0() : sum / count;
    case "MIN":
      return min;
    case "MAX":
      return max;
    default:
      return NAME();
  }
}

function toBool(v: any): [boolean, FormulaError | null] {
  if (typeof v === "boolean") return [v, null];
  if (v === null || v === undefined) return [false, null];
  if (isFE(v)) return [false, v];
  const [f, fe] = toNumber(v);
  if (fe) return [false, fe];
  return [f !== 0, null];
}

// toNumber coerces a value to a number for arithmetic. Empty cells count as 0,
// booleans as 1/0, numeric strings parse; other text is #VALUE!. Errors propagate.
function toNumber(v: any): [number, FormulaError | null] {
  if (v === null || v === undefined) return [0, null];
  if (typeof v === "number") return [v, null];
  if (typeof v === "boolean") return [v ? 1 : 0, null];
  if (isFE(v)) return [0, v];
  if (typeof v === "string") {
    const f = parseGoFloat(goTrimSpace(v));
    if (f !== null) return [f, null];
    return [0, VALUE()];
  }
  return [0, VALUE()];
}

// parseGoFloat mirrors strconv.ParseFloat(s, 64) for the text Go coerces in cells:
// optional sign, digit underscores, decimal fraction/exponent, hexadecimal floats
// (0x mantissa with a required p exponent), and Inf/NaN. NaN is accepted only
// unsigned; signed NaN is a syntax error in Go. It returns null when Go returns an
// error (syntax or overflow), so toNumber yields #VALUE! identically. Underflow
// rounds to 0 without error, matching Go (GROVE-108, GROVE-120, GROVE-122).
function parseGoFloat(s: string): number | null {
  if (s === "") return null;
  let sign = 1;
  let t = s;
  let hadSign = false;
  if (t[0] === "+" || t[0] === "-") {
    hadSign = true;
    if (t[0] === "-") sign = -1;
    t = t.slice(1);
  }
  const lower = t.toLowerCase();
  if (lower === "inf" || lower === "infinity") return sign * Infinity;
  if (lower === "nan") return hadSign ? null : NaN;
  const hex = /^0[xX]/.test(t);
  if (!underscoreOK(t, hex)) return null;
  const cleaned = t.replace(/_/g, "");
  if (hex) return parseGoHexFloat(cleaned, sign < 0);
  return parseGoDecimalFloat(cleaned, sign);
}

// underscoreOK mirrors strconv.underscoreOK: each '_' must separate successive
// digits (hex digits when a 0x prefix is present); the prefix itself counts as a
// digit, so "0x_1p2" is legal but "0x1_p2" is not.
function underscoreOK(s: string, hex: boolean): boolean {
  let saw = "^";
  let i = 0;
  if (s.length >= 2 && s[0] === "0" && (s[1] === "x" || s[1] === "X")) {
    i = 2;
    saw = "0";
  }
  for (; i < s.length; i++) {
    const c = s[i];
    const digit =
      (c >= "0" && c <= "9") ||
      (hex && ((c >= "a" && c <= "f") || (c >= "A" && c <= "F")));
    if (digit) {
      saw = "0";
      continue;
    }
    if (c === "_") {
      if (saw !== "0") return false;
      saw = "_";
      continue;
    }
    if (saw === "_") return false;
    saw = c;
  }
  return saw !== "_";
}

// numericScanStats counts characters visited by the hexadecimal mantissa scan.
// It exists so tests can assert the scan is linear (each character visited once)
// rather than relying on wall-clock timing (GROVE-123).
export const numericScanStats = { hexChars: 0 };

// parseGoHexFloat ports the hexadecimal path of strconv's readFloat: a linear
// scan accumulating the first 16 significant hex digits into a 64-bit mantissa
// window; later nonzero digits set a sticky truncation bit (later zeros do not),
// and leading zeros are skipped. The required p exponent accumulates with Go's
// `e < 10000` saturation, so a long mantissa cannot offset a huge exponent the
// way exact arithmetic would (GROVE-122). The result is rounded once by atofHex.
function parseGoHexFloat(s: string, neg: boolean): number | null {
  let i = 2;
  let mantissa = 0n;
  let nd = 0; // significant digits seen
  let ndMant = 0; // digits accumulated into the mantissa (<= 16)
  let dp = 0; // dot position, in significant digits
  let sawdot = false;
  let sawdigits = false;
  let trunc = false;
  for (; i < s.length; i++) {
    numericScanStats.hexChars++;
    const c = s[i];
    if (c === ".") {
      if (sawdot) break;
      sawdot = true;
      dp = nd;
      continue;
    }
    let d: number;
    if (c >= "0" && c <= "9") d = c.charCodeAt(0) - 48;
    else if (c >= "a" && c <= "f") d = c.charCodeAt(0) - 87;
    else if (c >= "A" && c <= "F") d = c.charCodeAt(0) - 55;
    else break;
    sawdigits = true;
    if (d === 0 && nd === 0) {
      dp--; // ignore leading zeros
      continue;
    }
    nd++;
    if (ndMant < 16) {
      mantissa = mantissa * 16n + BigInt(d);
      ndMant++;
    } else if (d !== 0) {
      trunc = true;
    }
  }
  if (!sawdigits) return null;
  if (!sawdot) dp = nd;
  dp *= 4;
  ndMant *= 4;
  // A hexadecimal float must carry a p exponent.
  if (i >= s.length || (s[i] !== "p" && s[i] !== "P")) return null;
  i++;
  let esign = 1;
  if (i < s.length && (s[i] === "+" || s[i] === "-")) {
    if (s[i] === "-") esign = -1;
    i++;
  }
  if (i >= s.length || s[i] < "0" || s[i] > "9") return null;
  let e = 0;
  for (; i < s.length && s[i] >= "0" && s[i] <= "9"; i++) {
    if (e < 10000) e = e * 10 + (s.charCodeAt(i) - 48);
  }
  if (i !== s.length) return null;
  dp += e * esign;
  const exp = mantissa !== 0n ? dp - ndMant : 0;
  return atofHex(mantissa, exp, neg, trunc);
}

// atofHex ports strconv's atofHex for float64: it derives the binary exponent from
// the parsed mantissa and rounds once via roundFloat64 (GROVE-122).
function atofHex(mantissa: bigint, exp: number, neg: boolean, trunc: boolean): number | null {
  return roundFloat64(mantissa, exp, neg, trunc);
}

// roundFloat64 rounds mantissa * 2^exp to a float64 exactly as strconv's atofHex:
// normalize to a leading 1-bit plus 52 mantissa bits plus two rounding bits (the
// lowest is sticky), denormalize toward the subnormal grid when the exponent is
// too small, then round to nearest-even exactly once. Rounding directly to the
// final grid avoids the double-rounding error of normalizing to 53 bits first
// (GROVE-122). Overflow returns null (Go ErrRange → #VALUE!); underflow yields 0.
function roundFloat64(mantissa: bigint, exp: number, neg: boolean, trunc: boolean): number | null {
  exp += 52; // mantissa is implicitly divided by 2^52
  while (mantissa !== 0n && mantissa >> 54n === 0n) {
    mantissa <<= 1n;
    exp--;
  }
  if (trunc) mantissa |= 1n;
  while (mantissa >> 55n !== 0n) {
    mantissa = (mantissa >> 1n) | (mantissa & 1n);
    exp++;
  }
  while (mantissa > 1n && exp < -1024) {
    mantissa = (mantissa >> 1n) | (mantissa & 1n);
    exp++;
  }
  let round = mantissa & 3n;
  mantissa >>= 2n;
  round |= mantissa & 1n; // round to even
  exp += 2;
  if (round === 3n) {
    mantissa++;
    if (mantissa === 1n << 53n) {
      mantissa >>= 1n;
      exp++;
    }
  }
  if (mantissa >> 52n === 0n) exp = -1023; // denormal or zero
  if (exp > 1023) return null; // infinity and range error
  let bits = mantissa & ((1n << 52n) - 1n);
  bits |= BigInt(exp + 1023) << 52n;
  if (neg) bits |= 1n << 63n;
  const dv = new DataView(new ArrayBuffer(8));
  dv.setBigUint64(0, bits);
  return dv.getFloat64(0);
}

// roundDecimal rounds M * 10^k to a float64 with round-to-nearest-even and a sticky
// truncation bit, reproducing strconv's decimal.floatBits slow path. It scales the
// exact rational M * 10^k into a 55-bit integer plus a remainder (the remainder and
// trunc form the sticky bit), then rounds once via roundFloat64.
function roundDecimal(M: bigint, k: number, trunc: boolean, neg: boolean): number | null {
  if (M === 0n) return neg ? -0 : 0;
  let num: bigint;
  let den: bigint;
  if (k >= 0) {
    num = M * 10n ** BigInt(k);
    den = 1n;
  } else {
    num = M;
    den = 10n ** BigInt(-k);
  }
  const bln = num.toString(2).length;
  const bld = den.toString(2).length;
  let s = 54 - (bln - bld);
  const qr = (sh: number): [bigint, bigint] => {
    const N = sh >= 0 ? num << BigInt(sh) : num;
    const D = sh >= 0 ? den : den << BigInt(-sh);
    return [N / D, N % D];
  };
  let [q, rem] = qr(s);
  while (q < 1n << 54n) {
    s++;
    [q, rem] = qr(s);
  }
  while (q >= 1n << 55n) {
    s--;
    [q, rem] = qr(s);
  }
  return roundFloat64(q, -s, neg, trunc || rem !== 0n);
}

// parseGoDecimalFloat ports the decimal path of strconv's readFloat plus the
// fast-path decision in atof64 and the decimal.floatBits slow path. Digits
// accumulate into a 19-digit fast mantissa window and an 800-digit slow window
// (later nonzero digits set sticky truncation bits), and the exponent saturates
// at Go's `e < 10000` bound. Without saturation Go's fast and slow paths both
// round the true value correctly, so Number() reproduces them exactly. When a
// long mantissa offsets a saturated exponent, Go's fast path can instead return
// mantissa * 10^saturatedExp; that decision is replayed with the same acceptance
// predicates (atof64exact / Eisel-Lemire). If the fast path declines, the slow
// path rounds the 800-digit mantissa at the saturated exponent, with obvious
// overflow (dp > 310) and underflow (dp < -330) bounds (GROVE-122).
function parseGoDecimalFloat(s: string, sign: number): number | null {
  let i = 0;
  let mantissa = 0n; // 19-digit fast window
  let ndMant = 0;
  let slow = 0n; // 800-digit slow window
  let ndSlow = 0;
  let nd = 0;
  let dp = 0;
  let dpSlow = 0; // decimal.set tracks the decimal point against its 800-digit count
  let sawdot = false;
  let sawdigits = false;
  let trunc = false;
  let truncSlow = false;
  for (; i < s.length; i++) {
    const c = s[i];
    if (c === ".") {
      if (sawdot) break;
      sawdot = true;
      dp = nd;
      dpSlow = ndSlow;
      continue;
    }
    if (c < "0" || c > "9") break;
    const d = c.charCodeAt(0) - 48;
    sawdigits = true;
    if (d === 0 && nd === 0) {
      dp--;
      dpSlow--;
      continue;
    }
    nd++;
    if (ndMant < 19) {
      mantissa = mantissa * 10n + BigInt(d);
      ndMant++;
    } else if (d !== 0) {
      trunc = true;
    }
    if (ndSlow < 800) {
      slow = slow * 10n + BigInt(d);
      ndSlow++;
    } else if (d !== 0) {
      truncSlow = true;
    }
  }
  if (!sawdigits) return null;
  if (!sawdot) {
    dp = nd;
    dpSlow = ndSlow;
  }
  let saturated = false;
  if (i < s.length && (s[i] === "e" || s[i] === "E")) {
    i++;
    let esign = 1;
    if (i < s.length && (s[i] === "+" || s[i] === "-")) {
      if (s[i] === "-") esign = -1;
      i++;
    }
    if (i >= s.length || s[i] < "0" || s[i] > "9") return null;
    let e = 0;
    for (; i < s.length && s[i] >= "0" && s[i] <= "9"; i++) {
      if (e < 10000) e = e * 10 + (s.charCodeAt(i) - 48);
      else saturated = true;
    }
    dp += e * esign;
    dpSlow += e * esign;
  }
  if (i !== s.length) return null;
  if (mantissa === 0n) return sign * 0;
  if (!saturated) {
    const f = Number(s);
    return Number.isFinite(f) ? sign * f : null; // overflow → Go ErrRange → #VALUE!
  }
  const exp = dp - ndMant;
  const fast = Number(mantissa.toString() + "e" + exp);
  if (!trunc) {
    if (atof64ExactOk(mantissa, exp) || el64Ok(mantissa, exp)) {
      return Number.isFinite(fast) ? sign * fast : null;
    }
  } else if (el64Ok(mantissa, exp) && el64Ok(mantissa + 1n, exp)) {
    const fastUp = Number((mantissa + 1n).toString() + "e" + exp);
    if (fast === fastUp) return Number.isFinite(fast) ? sign * fast : null;
  }
  // Slow path: decimal.floatBits at the saturated exponent, with the decimal point
  // tracked against the 800-digit window (decimal.set caps its digit count).
  if (ndSlow === 0) return sign * 0;
  if (dpSlow > 310) return null; // obvious overflow → ErrRange
  if (dpSlow < -330) return sign * 0; // obvious underflow
  return roundDecimal(slow, dpSlow - ndSlow, truncSlow, sign < 0);
}

// atof64ExactOk reports whether strconv's atof64exact fast path accepts the
// mantissa/exponent: an exact integer times an exact power of ten. When it
// accepts, its result is the correctly rounded mantissa * 10^exp.
function atof64ExactOk(m: bigint, exp: number): boolean {
  if (m >> 53n !== 0n) return false;
  if (exp === 0) return true;
  if (exp > 0 && exp <= 37) {
    if (exp > 22) {
      const f = Number(m) * Math.pow(10, exp - 22);
      if (f > 1e15) return false;
    }
    return true;
  }
  return exp < 0 && exp >= -22;
}

const mask64 = (1n << 64n) - 1n;
const pow10Cache = new Map<number, { hi: bigint; lo: bigint; exp2: number }>();

// pow10Entry reproduces strconv's pow10 table entry for 10^e (e in [-348, 347]):
// the exact rational scaled by a power of two into [2^127, 2^128) and truncated to
// 128 bits, with binary exponent 1 + floor(e * log2(10)) (Go's integer
// approximation mulLog2_10). Entries are computed lazily and cached.
function pow10Entry(e: number): { hi: bigint; lo: bigint; exp2: number } | null {
  if (e < -348 || e > 347) return null;
  let entry = pow10Cache.get(e);
  if (!entry) {
    const n = 10n ** BigInt(Math.abs(e));
    const k = BigInt(n.toString(2).length - 1);
    let mant: bigint;
    if (e >= 0) {
      const shift = 127n - k;
      mant = shift >= 0n ? n << shift : n >> -shift;
    } else {
      mant = (1n << (128n + k)) / n;
    }
    entry = { hi: mant >> 64n, lo: mant & mask64, exp2: 1 + Math.floor((e * 108853) / 32768) };
    pow10Cache.set(e, entry);
  }
  return entry;
}

// el64Ok reproduces the acceptance of strconv's eiselLemire64 fast path. When it
// accepts, the result is the correctly rounded mantissa * 10^exp (which Number()
// also produces), so only the accept/reject decision needs replaying here.
function el64Ok(m: bigint, exp10: number): boolean {
  if (m === 0n) return true;
  const p = pow10Entry(exp10);
  if (!p) return false;
  const clz = 64 - m.toString(2).length;
  const mn = m << BigInt(clz);
  let retExp2 = p.exp2 + 63 + 1023 - clz;
  const x = mn * p.hi;
  let xHi = x >> 64n;
  let xLo = x & mask64;
  if ((xHi & 0x1ffn) === 0x1ffn && xLo + mn > mask64) {
    const y = mn * p.lo;
    const yHi = y >> 64n;
    const yLo = y & mask64;
    let mergedHi = xHi;
    let mergedLo = xLo + yHi;
    if (mergedLo > mask64) {
      mergedLo -= 1n << 64n;
      mergedHi++;
    }
    if ((mergedHi & 0x1ffn) === 0x1ffn && mergedLo === mask64 && yLo + mn > mask64) return false;
    xHi = mergedHi;
    xLo = mergedLo;
  }
  const msb = xHi >> 63n;
  let retMantissa = xHi >> (msb + 9n);
  retExp2 -= Number(1n ^ msb);
  if (xLo === 0n && (xHi & 0x1ffn) === 0n && (retMantissa & 3n) === 1n) return false;
  retMantissa += retMantissa & 1n;
  retMantissa >>= 1n;
  if (retMantissa >> 53n > 0n) {
    retMantissa >>= 1n;
    retExp2++;
  }
  return retExp2 > 0 && retExp2 < 0x7ff;
}

// numericOnly returns the number when v is a number (not bool/text/empty), else null.
function numericOnly(v: any): number | null {
  return typeof v === "number" ? v : null;
}

// roundHalfAway rounds to digits decimal places, halves away from zero.
function roundHalfAway(f: number, digits: number): number {
  const shift = Math.pow(10, digits);
  if (f < 0) return -Math.floor(-f * shift + 0.5) / shift;
  return Math.floor(f * shift + 0.5) / shift;
}

// ---- structural reference shifting (GROVE-99) ----

// formatNumberPlain renders a number as a shortest round-trip decimal without
// exponent notation, matching Go strconv.FormatFloat(v, 'f', -1, 64).
function formatNumberPlain(v: number): string {
  const s = String(v);
  if (!s.includes("e") && !s.includes("E")) return s;
  const neg = s.startsWith("-");
  const body = neg ? s.slice(1) : s;
  const [mant, expStr] = body.split(/e/i);
  const exp = parseInt(expStr, 10);
  const digits = mant.replace(".", "");
  let point = mant.indexOf(".");
  if (point === -1) point = mant.length;
  point += exp;
  let out: string;
  if (point <= 0) out = "0." + "0".repeat(-point) + digits;
  else if (point >= digits.length) out = digits + "0".repeat(point - digits.length);
  else out = digits.slice(0, point) + "." + digits.slice(point);
  return (neg ? "-" : "") + out;
}

// renderNode serializes an AST back to formula text (without the leading "=").
// Binary subexpressions are always parenthesized so the result reparses to the same
// tree regardless of precedence. Mirrors core/workbook renderNode.
function renderNode(n: Node): string {
  switch (n.kind) {
    case "num":
      return formatNumberPlain(n.v);
    case "str":
      return '"' + n.v.replace(/"/g, '""') + '"';
    case "bool":
      return n.v ? "TRUE" : "FALSE";
    case "cell":
      return colName(n.col) + String(n.row + 1);
    case "range":
      return colName(n.c1) + String(n.r1 + 1) + ":" + colName(n.c2) + String(n.r2 + 1);
    case "referr":
      return "#REF!";
    case "unary":
      return n.op + renderNode(n.x);
    case "binary":
      return "(" + renderNode(n.l) + n.op + renderNode(n.r) + ")";
    case "call":
      return n.name + "(" + n.args.map(renderNode).join(",") + ")";
  }
}

// shiftFormula rewrites a formula's references to follow a structural row/column
// insert/delete. A reference into a deleted band becomes #REF!.
export function shiftFormula(formula: string, axis: "row" | "col", index: number, count: number, insert: boolean): string {
  let ast: Node;
  try {
    ast = parseFormula(formula);
  } catch {
    return formula;
  }
  return "=" + renderNode(shiftNode(ast, axis, index, count, insert));
}

function shiftNode(n: Node, axis: "row" | "col", index: number, count: number, insert: boolean): Node {
  switch (n.kind) {
    case "cell": {
      if (axis === "row") {
        const [nr, del] = mapCoord(n.row, index, count, insert);
        return del ? { kind: "referr" } : { kind: "cell", row: nr, col: n.col };
      }
      const [nc, del] = mapCoord(n.col, index, count, insert);
      return del ? { kind: "referr" } : { kind: "cell", row: n.row, col: nc };
    }
    case "range": {
      let r1 = n.r1;
      let c1 = n.c1;
      let r2 = n.r2;
      let c2 = n.c2;
      if (r1 > r2) [r1, r2] = [r2, r1];
      if (c1 > c2) [c1, c2] = [c2, c1];
      if (axis === "row") {
        const [nr1, nr2, del] = mapRange(r1, r2, index, count, insert);
        return del ? { kind: "referr" } : { kind: "range", r1: nr1, c1, r2: nr2, c2 };
      }
      const [nc1, nc2, del] = mapRange(c1, c2, index, count, insert);
      return del ? { kind: "referr" } : { kind: "range", r1, c1: nc1, r2, c2: nc2 };
    }
    case "unary":
      return { kind: "unary", op: n.op, x: shiftNode(n.x, axis, index, count, insert) };
    case "binary":
      return {
        kind: "binary",
        op: n.op,
        l: shiftNode(n.l, axis, index, count, insert),
        r: shiftNode(n.r, axis, index, count, insert),
      };
    case "call":
      return { kind: "call", name: n.name, args: n.args.map((a) => shiftNode(a, axis, index, count, insert)) };
    default:
      return n;
  }
}

function mapCoord(v: number, index: number, count: number, insert: boolean): [number, boolean] {
  if (insert) return v >= index ? [v + count, false] : [v, false];
  if (v < index) return [v, false];
  if (v < index + count) return [index, true];
  return [v - count, false];
}

function mapRange(a: number, b: number, index: number, count: number, insert: boolean): [number, number, boolean] {
  if (insert) {
    const na = a >= index ? a + count : a;
    const nb = b >= index ? b + count : b;
    return [na, nb, false];
  }
  let na = a;
  if (a >= index) na = a < index + count ? index : a - count;
  let nb = b;
  if (b >= index) nb = b < index + count ? index - 1 : b - count;
  if (na > nb) return [0, 0, true];
  return [na, nb, false];
}

// rewriteFormulas shifts every formula cell's references in a sheet after a
// structural row/column edit. Mirrors core/workbook rewriteFormulas.
export function rewriteFormulas(s: Sheet, axis: "row" | "col", index: number, count: number, insert: boolean): void {
  for (const c of s.cells ?? []) {
    if (c.formula) c.formula = shiftFormula(c.formula, axis, index, count, insert);
  }
}

// shiftedInsertExceeds reports whether any formula reference in the sheet —
// including references to blank cells — would move beyond MAX_COORDINATE under an
// insert band. Callers reject the insert before mutating so an accepted snapshot
// always stays valid and editable, matching Go (GROVE-116).
export function shiftedInsertExceeds(s: Sheet, axis: "row" | "col", index: number, count: number): boolean {
  for (const c of s.cells ?? []) {
    if (!c.formula) continue;
    let ast: Node;
    try {
      ast = parseFormula(c.formula);
    } catch {
      continue; // stored formulas are already schema-validated
    }
    if (nodeInsertExceeds(ast, axis, index, count)) return true;
  }
  return false;
}

function nodeInsertExceeds(n: Node, axis: "row" | "col", index: number, count: number): boolean {
  switch (n.kind) {
    case "cell": {
      if (axis === "row") {
        const [nr] = mapCoord(n.row, index, count, true);
        return nr > MAX_COORDINATE;
      }
      const [nc] = mapCoord(n.col, index, count, true);
      return nc > MAX_COORDINATE;
    }
    case "range": {
      let r1 = n.r1;
      let c1 = n.c1;
      let r2 = n.r2;
      let c2 = n.c2;
      if (r1 > r2) [r1, r2] = [r2, r1];
      if (c1 > c2) [c1, c2] = [c2, c1];
      if (axis === "row") {
        const [nr1, nr2] = mapRange(r1, r2, index, count, true);
        return nr1 > MAX_COORDINATE || nr2 > MAX_COORDINATE;
      }
      const [nc1, nc2] = mapRange(c1, c2, index, count, true);
      return nc1 > MAX_COORDINATE || nc2 > MAX_COORDINATE;
    }
    case "unary":
      return nodeInsertExceeds(n.x, axis, index, count);
    case "binary":
      return nodeInsertExceeds(n.l, axis, index, count) || nodeInsertExceeds(n.r, axis, index, count);
    case "call":
      return n.args.some((a) => nodeInsertExceeds(a, axis, index, count));
    default:
      return false;
  }
}