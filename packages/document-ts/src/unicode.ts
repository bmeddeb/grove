// Stream-safe NFC mirroring golang.org/x/text/unicode/norm (the Go core's
// normalizer), including the combining grapheme joiners it inserts after every
// 30 consecutive non-starters. JavaScript's String.normalize("NFC") is NOT
// stream-safe, so Grove text normalization and anchor offset mapping use this
// implementation to stay byte-identical with the authoritative Go snapshots.
// Property tables are generated from the exact x/text version (unicode-data.ts).
import { cccData, nonStarterData, decompData, compData } from "./unicode-data.js";

const cccMap = new Map<number, number>();
for (let i = 0; i < cccData.length; i += 2) cccMap.set(cccData[i], cccData[i + 1]);
const nonStarter = new Set<number>(nonStarterData);
const decomp = new Map<number, number[]>();
for (const row of decompData) decomp.set(row[0], row.slice(1));
const comp = new Map<number, number>();
for (const [a, b, r] of compData) comp.set(a * 0x110000 + b, r);

export const CGJ = 0x034f;
const maxNonStarters = 30;

export const ccc = (r: number): number => cccMap.get(r) ?? 0;

// isStarter matches norm.Properties.BoundaryBefore: ccc == 0 and not combining
// backward. Hangul Jamo V/T have ccc 0 yet combine backward, so they are
// non-starters for segmentation and joiner counting (GROVE-180).
export const isStarter = (r: number): boolean => ccc(r) === 0 && !nonStarter.has(r);

const isHangulSyllable = (r: number) => r >= 0xac00 && r <= 0xd7a3;
const isJamoL = (r: number) => r >= 0x1100 && r <= 0x1112;
const isJamoV = (r: number) => r >= 0x1161 && r <= 0x1175;
const isJamoT = (r: number) => r >= 0x11a8 && r <= 0x11c2;

// nfdRune returns the full canonical decomposition of one code point.
export function nfdRune(r: number): number[] {
  if (isHangulSyllable(r)) {
    const s = r - 0xac00;
    const l = 0x1100 + Math.floor(s / 588);
    const v = 0x1161 + Math.floor((s % 588) / 28);
    const t = s % 28;
    return t === 0 ? [l, v] : [l, v, 0x11a7 + t];
  }
  return decomp.get(r) ?? [r];
}

// isJamoVT mirrors norm.isJamoVT: (rune & 0xff00) == 0x1100, i.e. the whole
// U+1100..U+11FF Jamo block (L, V, T and fillers). Seeing one switches the
// recomposer into Hangul mode for the rest of the segment.
const isJamoVT = (r: number) => (r & 0xff00) === 0x1100;

// combinesBackward is a safe superset of norm.Properties.combinesBackward: every
// ccc>0 mark and every ccc-0 non-starter. The extra candidates only ever fail the
// composition lookup, so the output is identical to x/text.
const combinesBackward = (r: number) => ccc(r) > 0 || nonStarter.has(r);

// combine is the canonical recomposition table only (Hangul is handled
// algorithmically in combineHangul, exactly as in x/text).
const combine = (a: number, b: number): number => comp.get(a * 0x110000 + b) ?? 0;

interface Atom {
  r: number;
  src: number;
  ccc: number;
}

function decomposeAtoms(rs: readonly number[], srcBase = 0): Atom[] {
  const out: Atom[] = [];
  for (let i = 0; i < rs.length; i++) {
    for (const a of nfdRune(rs[i])) out.push({ r: a, src: srcBase + i, ccc: ccc(a) });
  }
  return out;
}

// insertCGJFences mirrors norm.streamSafe at SOURCE-rune granularity: the
// counter adds a source rune's whole leading non-starter run (nLeadingNonStarters)
// and, when that would exceed 30, fences BEFORE the rune's entire decomposition —
// exactly as decomposeSegment inserts CGJ before consuming the overflowing source
// rune (GROVE-197). A starter resets the count to its decomposition's trailing
// non-starters (nTrailingNonStarters), e.g. a Hangul syllable contributes V/T.
// Counting decomposed atoms individually would split a decomposable mark such as
// U+0344 across the fence and diverge from the authoritative Go text and hash.
function insertCGJFences(rs: readonly number[], srcBase = 0): Atom[] {
  const out: Atom[] = [];
  let ss = 0;
  for (let i = 0; i < rs.length; i++) {
    const dec = nfdRune(rs[i]);
    let lead = 0;
    while (lead < dec.length && !isStarter(dec[lead])) lead++;
    if (lead < dec.length) lead = 0; // decomposition starts with a starter
    let trail = 0;
    for (let j = dec.length - 1; j >= 0 && !isStarter(dec[j]); j--) trail++;
    ss += lead;
    if (ss > maxNonStarters) {
      out.push({ r: CGJ, src: -1, ccc: 0 });
      ss = trail; // streamSafe.first for the segment starting at this rune
    } else if (lead === 0) {
      ss = trail;
    }
    for (const a of dec) out.push({ r: a, src: srcBase + i, ccc: ccc(a) });
  }
  return out;
}

// orderAtoms puts atoms into canonical order: combining marks (ccc > 0) sort
// stably by class within each ccc-0-delimited run. Already-ordered runs are
// left untouched.
function orderAtoms(atoms: Atom[]): void {
  let i = 0;
  while (i < atoms.length) {
    if (atoms[i].ccc === 0) {
      i++;
      continue;
    }
    let j = i;
    let ordered = true;
    while (j < atoms.length && atoms[j].ccc > 0) {
      if (j > i && atoms[j].ccc < atoms[j - 1].ccc) ordered = false;
      j++;
    }
    if (!ordered) {
      const run = atoms.slice(i, j).sort((a, b) => a.ccc - b.ccc);
      for (let k = 0; k < run.length; k++) atoms[i + k] = run[k];
    }
    i = j;
  }
}

// composeAtoms is a literal port of norm.reorderBuffer.compose: b[0..k) is the
// committed output, s the starter-candidate index, k the output length. ANY
// ccc-0 output rune (including ccc-0 non-starters such as Jamo V/T) becomes the
// new starter candidate; a mark is blocked when s is not the last output rune
// and the last output rune's class is >= its own. A successful composition
// replaces the candidate in place. The first U+11xx atom switches to Hangul mode.
function composeAtoms(atoms: readonly Atom[]): number[] {
  const bn = atoms.length;
  if (bn === 0) return [];
  const b: Atom[] = atoms.map((a) => ({ ...a }));
  let k = 1;
  let s = 0;
  for (let i = 1; i < bn; i++) {
    if (isJamoVT(b[i].r)) {
      k = combineHangul(b, s, i, k);
      break;
    }
    const cccB = b[k - 1].ccc;
    const cccC = b[i].ccc;
    let blocked = false;
    if (cccB === 0) {
      s = k - 1;
    } else {
      blocked = s !== k - 1 && cccB >= cccC;
    }
    if (combinesBackward(b[i].r) && !blocked) {
      const combined = combine(b[s].r, b[i].r);
      if (combined !== 0) {
        b[s] = { r: combined, src: b[s].src, ccc: ccc(combined) };
        continue;
      }
    }
    b[k] = b[i];
    k++;
  }
  return b.slice(0, k).map((a) => a.r);
}

// combineHangul ports norm.reorderBuffer.combineHangul: Hangul L+V and LV+T
// compose algorithmically; everything else falls back to the composition table
// under the same blocking rule.
function combineHangul(b: Atom[], s: number, i: number, k: number): number {
  const bn = b.length;
  for (; i < bn; i++) {
    const cccB = b[k - 1].ccc;
    const cccC = b[i].ccc;
    if (cccB === 0) s = k - 1;
    if (s !== k - 1 && cccB >= cccC) {
      b[k] = b[i];
      k++;
      continue;
    }
    const l = b[s].r;
    const v = b[i].r;
    if (isJamoL(l) && isJamoV(v)) {
      b[s] = { r: 0xac00 + (l - 0x1100) * 588 + (v - 0x1161) * 28, src: b[s].src, ccc: 0 };
    } else if (isHangulSyllable(l) && (l - 0xac00) % 28 === 0 && isJamoT(v)) {
      b[s] = { r: l + v - 0x11a7, src: b[s].src, ccc: 0 };
    } else {
      if (combinesBackward(v)) {
        const combined = combine(l, v);
        if (combined !== 0) {
          b[s] = { r: combined, src: b[s].src, ccc: ccc(combined) };
          continue;
        }
      }
      b[k] = b[i];
      k++;
    }
  }
  return k;
}

const runesToString = (rs: readonly number[]): string => rs.map((r) => String.fromCodePoint(r)).join("");

function normalizeSegment(rs: readonly number[]): number[] {
  const atoms = insertCGJFences(rs);
  orderAtoms(atoms);
  return composeAtoms(atoms);
}

// needsWork reports whether any code point can change under stream-safe NFC:
// combining marks, ccc-0 non-starters (Jamo V/T), and canonical decomposables.
function needsWork(s: string): boolean {
  for (const ch of s) {
    const r = ch.codePointAt(0)!;
    if (r < 0x300) continue;
    if (cccMap.has(r) || nonStarter.has(r) || decomp.has(r)) return true;
  }
  return false;
}

// normalizeString is Grove's NFC: stream-safe, byte-identical to
// norm.NFC.String in the Go core.
export function normalizeString(s: string): string {
  if (!needsWork(s)) return s;
  const rs = Array.from(s, (ch) => ch.codePointAt(0)!);
  const out: number[] = [];
  let segStart = 0;
  for (let i = 1; i <= rs.length; i++) {
    if (i === rs.length || isStarter(rs[i])) {
      for (const r of normalizeSegment(rs.slice(segStart, i))) out.push(r);
      segStart = i;
    }
  }
  return runesToString(out);
}

export interface SpanResult {
  accepted: number[];
  spans: Array<[number, number]>;
}

// nfcSpan normalizes raw to stream-safe NFC and returns, for each input code
// point, the [start,end) span of accepted positions it maps to. It mirrors
// collaboration.nfcSpan: segmentation at canonical boundaries, provenance
// through canonically ordered decomposition atoms on both sides, generated
// joiner fences skipped on the accepted side and source fences skipped on the
// raw side, and a conservative single-position fallback (GROVE-162/165/168/169/
// 170/171).
export function nfcSpan(raw: readonly number[]): SpanResult {
  const spans: Array<[number, number]> = new Array(raw.length);
  const text = runesToString(raw);
  if (normalizeString(text) === text) {
    for (let i = 0; i < raw.length; i++) spans[i] = [i, i + 1];
    return { accepted: raw.slice(), spans };
  }
  const accepted: number[] = [];
  let segStart = 0;
  const flush = (end: number) => {
    const seg = raw.slice(segStart, end);
    if (seg.length === 0) return;
    const base = accepted.length;
    const acc = Array.from(normalizeString(runesToString(seg)), (ch) => ch.codePointAt(0)!);
    if (seg.length === 1) {
      spans[segStart] = [base, base + acc.length];
      for (const r of acc) accepted.push(r);
      segStart = end;
      return;
    }
    const rawAtoms = insertCGJFences(seg);
    orderAtoms(rawAtoms);
    const accAtoms = decomposeAtoms(acc);
    orderAtoms(accAtoms);
    const minAcc = new Array<number>(seg.length).fill(acc.length);
    const maxAcc = new Array<number>(seg.length).fill(-1);
    let ri = 0;
    let ai = 0;
    while (ri < rawAtoms.length && ai < accAtoms.length) {
      if (rawAtoms[ri].src < 0) {
        ri++;
        continue;
      }
      if (rawAtoms[ri].r === accAtoms[ai].r) {
        const aj = accAtoms[ai].src;
        const src = rawAtoms[ri].src;
        if (aj < minAcc[src]) minAcc[src] = aj;
        if (aj > maxAcc[src]) maxAcc[src] = aj;
        ri++;
        ai++;
      } else if (accAtoms[ai].r === CGJ) {
        ai++;
      } else {
        ri = rawAtoms.length;
      }
    }
    for (let i = 0; i < seg.length; i++) {
      spans[segStart + i] = maxAcc[i] < 0 ? [base, base + 1] : [base + minAcc[i], base + maxAcc[i] + 1];
    }
    for (const r of acc) accepted.push(r);
    segStart = end;
  };
  for (let i = 1; i < raw.length; i++) {
    if (isStarter(raw[i])) flush(i);
  }
  flush(raw.length);
  return { accepted, spans };
}