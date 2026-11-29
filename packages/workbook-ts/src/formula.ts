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
const isFE = (v: any): v is FormulaError => v instanceof FormulaError;

export const isFormula = (s: string): boolean => s.startsWith("=");

const MAX_RANGE_CELLS = 1 << 20;

// parseA1 converts an A1 reference (column letters + 1-based row) to zero-based
// (row, col), or null when malformed.
export function parseA1(ref: string): { row: number; col: number } | null {
  ref = ref.trim().toUpperCase();
  let i = 0;
  while (i < ref.length && ref[i] >= "A" && ref[i] <= "Z") i++;
  if (i === 0 || i === ref.length) return null;
  const letters = ref.slice(0, i);
  const digits = ref.slice(i);
  if (!/^\d+$/.test(digits)) return null;
  let c = 0;
  for (const ch of letters) c = c * 26 + (ch.charCodeAt(0) - 64);
  const r = parseInt(digits, 10);
  if (r < 1) return null;
  return { row: r - 1, col: c - 1 };
}

// ---- AST ----

type Node =
  | { kind: "num"; v: number }
  | { kind: "cell"; row: number; col: number }
  | { kind: "range"; r1: number; c1: number; r2: number; c2: number }
  | { kind: "unary"; op: string; x: Node }
  | { kind: "binary"; op: string; l: Node; r: Node }
  | { kind: "call"; name: string; args: Node[] };

type TokKind = "eof" | "number" | "cell" | "ident" | "op";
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
      if (!Number.isFinite(f) || !/^\d*\.?\d+$/.test(text)) throw new Error(`invalid number "${text}"`);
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
    result = evalNode(ast, (row, col) => {
      const ref = cells.get(`${row},${col}`);
      if (!ref) return null;
      return evalCell(ref);
    });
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

function evalNode(n: Node, resolve: Resolve): any {
  switch (n.kind) {
    case "num":
      return n.v;
    case "cell":
      return resolve(n.row, n.col);
    case "range": {
      let r1 = n.r1;
      let r2 = n.r2;
      let c1 = n.c1;
      let c2 = n.c2;
      if (r1 > r2) [r1, r2] = [r2, r1];
      if (c1 > c2) [c1, c2] = [c2, c1];
      if ((r2 - r1 + 1) * (c2 - c1 + 1) > MAX_RANGE_CELLS) return VALUE();
      const out: any[] = [];
      for (let r = r1; r <= r2; r++) for (let c = c1; c <= c2; c++) out.push(resolve(r, c));
      return out;
    }
    case "unary": {
      const v = evalNode(n.x, resolve);
      if (isFE(v)) return v;
      if (Array.isArray(v)) return VALUE();
      const [f, fe] = toNumber(v);
      if (fe) return fe;
      return n.op === "-" ? -f : f;
    }
    case "binary":
      return evalBinary(n, resolve);
    case "call":
      return evalCall(n, resolve);
  }
}

function evalBinary(n: { op: string; l: Node; r: Node }, resolve: Resolve): any {
  const l = evalNode(n.l, resolve);
  if (isFE(l)) return l;
  const r = evalNode(n.r, resolve);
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
    return compareOrder(op, l < r ? -1 : l > r ? 1 : 0, 0);
  return VALUE();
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

function evalCall(n: { name: string; args: Node[] }, resolve: Resolve): any {
  switch (n.name) {
    case "IF": {
      if (n.args.length !== 3) return VALUE();
      const cond = evalNode(n.args[0], resolve);
      if (isFE(cond)) return cond;
      if (Array.isArray(cond)) return VALUE();
      const [truthy, fe] = toBool(cond);
      if (fe) return fe;
      return evalNode(n.args[truthy ? 1 : 2], resolve);
    }
    case "SUM":
    case "AVERAGE":
    case "MIN":
    case "MAX":
    case "COUNT": {
      const [vals, fe] = flattenArgs(n.args, resolve);
      if (fe) return fe;
      return aggregate(n.name, vals);
    }
    case "ABS": {
      if (n.args.length !== 1) return VALUE();
      const [f, fe] = scalarArg(n.args[0], resolve);
      if (fe) return fe;
      return Math.abs(f);
    }
    case "ROUND": {
      if (n.args.length < 1 || n.args.length > 2) return VALUE();
      const [f, fe] = scalarArg(n.args[0], resolve);
      if (fe) return fe;
      let digits = 0;
      if (n.args.length === 2) {
        const [d, de] = scalarArg(n.args[1], resolve);
        if (de) return de;
        digits = Math.trunc(d);
      }
      return roundHalfAway(f, digits);
    }
    default:
      return NAME();
  }
}

function flattenArgs(args: Node[], resolve: Resolve): [any[], FormulaError | null] {
  const vals: any[] = [];
  for (const a of args) {
    const v = evalNode(a, resolve);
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

function scalarArg(n: Node, resolve: Resolve): [number, FormulaError | null] {
  const v = evalNode(n, resolve);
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
    const t = v.trim();
    if (t !== "" && /^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/.test(t)) {
      const f = Number(t);
      if (Number.isFinite(f)) return [f, null];
    }
    return [0, VALUE()];
  }
  return [0, VALUE()];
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