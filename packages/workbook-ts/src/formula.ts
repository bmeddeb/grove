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
  | { kind: "cell"; row: number; col: number }
  | { kind: "range"; r1: number; c1: number; r2: number; c2: number }
  | { kind: "unary"; op: string; x: Node }
  | { kind: "binary"; op: string; l: Node; r: Node }
  | { kind: "call"; name: string; args: Node[] }
  | { kind: "referr" };

type TokKind = "eof" | "number" | "cell" | "ident" | "op" | "referr";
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
      if (!this.isOp("(")) throw new Error(`unknown name "${t.text}"`);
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
// rounds to 0 without error, matching Go (GROVE-108, GROVE-120).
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
  if (hex) {
    const m = /^0[xX]([0-9a-fA-F]*)\.?([0-9a-fA-F]*)[pP]([+-]?\d+)$/.exec(cleaned);
    if (!m) return null;
    if (m[1] === "" && m[2] === "") return null;
    const mant = BigInt("0x" + m[1] + m[2]);
    const exp = parseInt(m[3], 10) - 4 * m[2].length;
    const f = scalePow2(mant, exp);
    if (f === null) return null;
    return sign * f;
  }
  if (!/^(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/.test(cleaned)) return null;
  const f = Number(cleaned);
  if (!Number.isFinite(f)) return null; // overflow → Go ErrRange → #VALUE!
  return sign * f;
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

// scalePow2 converts mantissa * 2^exp to a float64 with Go's round-to-nearest-even
// semantics: normalize the BigInt mantissa to 53 bits, round subnormal shifts the
// same way, overflow returns null (Go ErrRange), underflow returns 0.
function scalePow2(m: bigint, exp: number): number | null {
  if (m === 0n) return 0;
  let e = exp;
  const bits = m.toString(2).length;
  if (bits > 53) {
    const shift = BigInt(bits - 53);
    const rem = m & ((1n << shift) - 1n);
    const half = 1n << (shift - 1n);
    m >>= shift;
    e += bits - 53;
    if (rem > half || (rem === half && (m & 1n) === 1n)) m += 1n;
    if (m === 1n << 53n) {
      m >>= 1n;
      e += 1;
    }
  }
  if (e < -1074) {
    const shift = -1074 - e;
    if (shift > m.toString(2).length) return 0;
    const sb = BigInt(shift);
    const rem = m & ((1n << sb) - 1n);
    const half = 1n << (sb - 1n);
    m >>= sb;
    e = -1074;
    if (rem > half || (rem === half && (m & 1n) === 1n)) m += 1n;
  }
  if (e > 1023) return null;
  const f = Number(m) * Math.pow(2, e);
  return Number.isFinite(f) ? f : null;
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