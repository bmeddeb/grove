// TypeScript port of the Go collaboration core (core/collaboration/anchor.go
// and rebase.go). It follows annotation anchors through accepted content
// transitions and rebases pending suggestions against the authoritative order,
// byte-for-byte with the Go implementation (GROVE-41 S5). The shared corpus
// (core/annotation/testdata/corpus.json) binds both implementations.
//
// Offsets are mapped against the executor's per-mark-run normalization, not a
// whole-block NFC, reusing the stream-safe NFC span mapper from unicode.ts
// (which mirrors collaboration.nfcSpan). Overlapping anchor edits never conflict
// — the annotation stays readable; overlapping suggestion rebases do conflict
// and leave the held command intact for the client to resolve.
import {
  type Envelope,
  type GNode,
  type Command,
  type Target,
  type Mark,
  GroveError,
  canonicalJSON,
  validLinkHref,
} from "./document.js";
import { nfcSpan, normalizeString, isStarter as isStarterRune } from "./unicode.js";

// Anchor locates an annotation within one text block: a stable block ID and
// code-point offsets with an exclusive end. A collapsed anchor (from == to)
// marks an insertion point.
export interface Anchor {
  nodeId: string;
  from: number;
  to: number;
}

// Transition describes one accepted command and its actual effect. Rebase and
// TransformAnchor take a contiguous sequence of transitions, oldest first.
export interface Transition {
  before: Envelope;
  after: Envelope;
  command: Command;
}

// ConflictError means the pending command needs a new target or user review.
// It carries the intact held command (rebase) so the client can resolve it,
// mirroring Go's collaboration.ErrConflict which returns the original command.
export class ConflictError extends Error {
  constructor(message: string, public readonly command?: Command) {
    super(message);
    this.name = "ConflictError";
  }
}

const conflict = (reason: string): ConflictError => new ConflictError(reason);

// Command type constants (wire-contract stable, namespaced).
const CMD = {
  read: "document.read",
  insertText: "document.insertText",
  replaceText: "document.replaceText",
  formatRange: "document.formatRange",
  setLink: "document.setLink",
  removeLink: "document.removeLink",
  setBlockType: "document.setBlockType",
  splitBlock: "document.splitBlock",
  mergeWithPrevious: "document.mergeWithPrevious",
  toggleList: "document.toggleList",
  insertTable: "document.insertTable",
  removeTable: "document.removeTable",
  insertImage: "document.insertImage",
  removeImage: "document.removeImage",
  setPageSetup: "document.setPageSetup",
} as const;

const STRUCTURAL = new Set<string>([
  CMD.setBlockType, CMD.splitBlock, CMD.mergeWithPrevious, CMD.toggleList,
  CMD.insertTable, CMD.removeTable, CMD.insertImage, CMD.removeImage, CMD.setPageSetup,
]);

const isTextCommand = (kind: string) => kind === CMD.insertText || kind === CMD.replaceText;
const isMarkCommand = (kind: string) => kind === CMD.formatRange || kind === CMD.setLink || kind === CMD.removeLink;

// ---- node helpers (mirror document.Node.ID / IsBlock / IsList) ----

const nodeID = (n: GNode | null | undefined): string =>
  typeof n?.attrs?.id === "string" ? (n.attrs.id as string) : "";
const isBlockNode = (n: GNode | null | undefined): boolean =>
  !!n && (n.type === "paragraph" || n.type === "heading");
const isListType = (t: string) => t === "bulletList" || t === "orderedList";

const runesEqual = (a: readonly number[], b: readonly number[]): boolean =>
  a.length === b.length && a.every((r, i) => r === b[i]);

// toRunes splits a string into code points (mirrors Go []rune(string)).
const toRunes = (s: string): number[] => Array.from(s, (ch) => ch.codePointAt(0)!);

const attrsEqual = (a: unknown, b: unknown): boolean =>
  canonicalJSON(a ?? null) === canonicalJSON(b ?? null);

// findBlock mirrors collaboration.findBlock: it walks the snapshot descending
// only into non-block containers, and reports ambiguity when two blocks share
// the ID. document.findBlock does not report ambiguity, so the port needs its own.
function findBlock(snapshot: Envelope | null | undefined, id: string): { block: GNode | null; ambiguous: boolean } {
  if (!snapshot || id === "") return { block: null, ambiguous: false };
  let found: GNode | null = null;
  const walk = (node: GNode | null | undefined): boolean => {
    if (!node) return false;
    if (isBlockNode(node)) {
      if (nodeID(node) === id) {
        if (found) return true;
        found = node;
      }
      return false;
    }
    for (const child of node.content ?? []) {
      if (walk(child)) return true;
    }
    return false;
  };
  const ambiguous = walk(snapshot.content);
  return { block: found, ambiguous };
}

// blockParent finds the container holding the block and its index within it.
function blockParent(snapshot: Envelope, id: string): { parent: GNode | null; idx: number } {
  let parent: GNode | null = null;
  let idx = 0;
  const walk = (node: GNode | null | undefined): boolean => {
    if (!node) return false;
    const content = node.content ?? [];
    for (let i = 0; i < content.length; i++) {
      const child = content[i];
      if (!child) continue;
      if (isBlockNode(child)) {
        if (nodeID(child) === id) {
          parent = node;
          idx = i;
          return true;
        }
        continue;
      }
      if (walk(child)) return true;
    }
    return false;
  };
  walk(snapshot.content);
  return { parent, idx };
}

// mergeDestination resolves the previous sibling a merge appends into, following
// list boundaries to the deepest last block like document.lastBlock.
function mergeDestination(parent: GNode, idx: number): GNode | null {
  if (idx === 0) return null;
  let prev: GNode | null | undefined = (parent.content ?? [])[idx - 1];
  while (prev && !isBlockNode(prev)) {
    if (!(isListType(prev.type) || prev.type === "listItem") || (prev.content ?? []).length === 0) return null;
    prev = (prev.content ?? [])[(prev.content ?? []).length - 1];
  }
  return prev ?? null;
}

// readInlineText returns the concatenated text runes of a block's inline text
// nodes (document.Node.TextRunes).
function readInlineText(block: GNode): number[] {
  const out: number[] = [];
  for (const c of block.content ?? []) {
    if (c && c.type === "text") for (const r of toRunes(c.text ?? "")) out.push(r);
  }
  return out;
}

// ---- mark helpers ----

// sameMarks mirrors collaboration.sameMarks: type plus deep-equal attrs, in
// list order. canonicalJSON makes the attrs comparison key-order independent,
// matching reflect.DeepEqual.
function sameMarks(a: readonly Mark[], b: readonly Mark[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i].type !== b[i].type) return false;
    if (canonicalJSON(a[i].attrs ?? null) !== canonicalJSON(b[i].attrs ?? null)) return false;
  }
  return true;
}

const hasRunMarkType = (marks: readonly Mark[], t: string) => marks.some((m) => m.type === t);
const addRunMarkType = (marks: Mark[], t: string): Mark[] =>
  hasRunMarkType(marks, t) ? marks : [...marks, { type: t }];
const removeRunMarkType = (marks: Mark[], t: string): Mark[] => marks.filter((m) => m.type !== t);

// canonicalMarks mirrors document.sortMarks (type, then href) so runs whose
// marks are the same set in a different order compare equal and compose.
function canonicalMarks(marks: Mark[]): Mark[] {
  if (marks.length < 2) return marks;
  return [...marks].sort((x, y) => {
    if (x.type !== y.type) return x.type < y.type ? -1 : 1;
    const xh = (x.attrs?.href as string) ?? "";
    const yh = (y.attrs?.href as string) ?? "";
    return xh < yh ? -1 : xh > yh ? 1 : 0;
  });
}

// ---- run segments (mirror document.segment at run granularity) ----

interface RunSegment {
  marks: Mark[];
  text: number[];
}

function blockRuns(block: GNode): RunSegment[] {
  const runs: RunSegment[] = [];
  for (const c of block.content ?? []) {
    if (c && c.type === "text") runs.push({ marks: c.marks ?? [], text: toRunes(c.text ?? "") });
  }
  return runs;
}

const runsLen = (runs: readonly RunSegment[]) => runs.reduce((a, r) => a + r.text.length, 0);
const concatRuns = (a: readonly RunSegment[], b: readonly RunSegment[]): RunSegment[] => [...a, ...b];

// sliceRuns mirrors document.sliceSegments: the runs overlapping [start,end).
function sliceRuns(runs: readonly RunSegment[], start: number, end: number): RunSegment[] {
  const out: RunSegment[] = [];
  let pos = 0;
  for (const r of runs) {
    const segStart = pos;
    const segEnd = pos + r.text.length;
    const lo = Math.max(start, segStart);
    const hi = Math.min(end, segEnd);
    if (lo < hi) out.push({ marks: r.marks, text: r.text.slice(lo - segStart, hi - segStart) });
    pos = segEnd;
  }
  return out;
}

// inheritedRunMarks mirrors document.inheritedMarks: the marks of the character
// left of the insertion offset; at offset 0 the first character's marks; none in
// an empty block.
function inheritedRunMarks(runs: readonly RunSegment[], from: number, total: number): Mark[] {
  if (total === 0) return [];
  const idx = from === 0 ? 0 : from - 1;
  let pos = 0;
  for (const r of runs) {
    if (idx < pos + r.text.length) return r.marks;
    pos += r.text.length;
  }
  return [];
}

// ---- per-run normalization (mirror document.normalizeInline) ----

interface NormalizedRuns {
  accepted: number[];
  startBounds: number[];
  endBounds: number[];
}

// normalizeRuns mirrors document.normalizeInline: NFC each run, drop empties,
// and merge adjacent equal-mark runs (compared in canonical sort order) with
// re-NFC of the joined text. startBounds[k] is the accepted left edge of code
// point k (startBounds[n] is the accepted length); endBounds[k] is the accepted
// right edge of code point k-1 (endBounds[0] is 0).
function normalizeRuns(runs: readonly RunSegment[]): NormalizedRuns {
  const nonEmpty = runs.filter((r) => r.text.length > 0);
  const total = runsLen(nonEmpty);
  const canon = nonEmpty.map((r) => canonicalMarks(r.marks));
  const startBounds = new Array<number>(total + 1);
  const endBounds = new Array<number>(total + 1);
  const out: number[] = [];
  let rawPos = 0;
  let i = 0;
  while (i < nonEmpty.length) {
    let j = i;
    const group: RunSegment[] = [];
    let groupLen = 0;
    while (j < nonEmpty.length && sameMarks(canon[i], canon[j])) {
      group.push(nonEmpty[j]);
      groupLen += nonEmpty[j].text.length;
      j++;
    }
    const { accepted: acc, spans } = normalizeGroup(group);
    const { sb, eb } = boundsFromSpans(spans, acc.length);
    for (let k = 0; k <= groupLen; k++) {
      startBounds[rawPos + k] = out.length + sb[k];
      endBounds[rawPos + k] = out.length + eb[k];
    }
    for (const r of acc) out.push(r);
    rawPos += groupLen;
    i = j;
  }
  return { accepted: out, startBounds, endBounds };
}

// normalizeGroup reproduces document.normalizeInline within one equal-mark
// group as an incremental open-tail fold: joining the next run can only change
// the last open NFC segment of the accumulated prefix. Everything before
// tailStart is finalized and carried over untouched; only the open tail is
// joined and re-NFC-ed, and only spans landing in that tail are remapped
// (GROVE-170/177/182). Stream-safe NFC is not confluent between a single
// whole-group pass and this pairwise fold once CGJ fences are generated.
function normalizeGroup(group: readonly RunSegment[]): { accepted: number[]; spans: Array<[number, number]> } {
  let acc: number[] = [];
  let spans: Array<[number, number]> = [];
  let tailStart = 0;
  let tailInput = 0;
  for (let gi = 0; gi < group.length; gi++) {
    const { accepted: rn, spans: rs } = nfcSpan(group[gi].text);
    if (gi === 0) {
      acc = [...rn];
      spans = rs;
      tailStart = lastSegmentStart(acc);
      while (tailInput < spans.length && spans[tailInput][1] <= tailStart) tailInput++;
      continue;
    }
    const oldAccLen = acc.length;
    const tailRaw = [...acc.slice(tailStart), ...rn];
    const { accepted: newTail, spans: jt } = nfcSpan(tailRaw);
    const newAccLen = tailStart + newTail.length;
    for (let k = tailInput; k < spans.length; k++) spans[k] = remapSpanJoin(spans[k], tailStart, jt, newAccLen);
    for (const sp of rs) {
      const shifted: [number, number] = [sp[0] + oldAccLen, sp[1] + oldAccLen];
      spans.push(remapSpanJoin(shifted, tailStart, jt, newAccLen));
    }
    acc = [...acc.slice(0, tailStart), ...newTail];
    tailStart += lastSegmentStart(newTail);
    while (tailInput < spans.length && spans[tailInput][1] <= tailStart) tailInput++;
  }
  return { accepted: acc, spans };
}

// lastSegmentStart returns the accepted index where the last NFC segment begins:
// the greatest position p > 0 that is a segmentation starter, or 0.
function lastSegmentStart(rs: readonly number[]): number {
  for (let p = rs.length - 1; p > 0; p--) {
    if (isStarterRune(rs[p])) return p;
  }
  return 0;
}

// remapSpanJoin maps an accepted [start,end) span through an open-tail join.
// Each edge is mapped independently so a span straddling tailStart (one input
// rune decomposing into several NFC segments) stays correct (GROVE-182).
function remapSpanJoin(span: [number, number], tailStart: number, jt: ReadonlyArray<[number, number]>, newAccLen: number): [number, number] {
  const [s, e] = span;
  if (s === e) {
    const ns = joinLeft(s, tailStart, jt, newAccLen);
    return [ns, ns];
  }
  return [joinLeft(s, tailStart, jt, newAccLen), joinRight(e - 1, tailStart, jt, newAccLen)];
}

function joinLeft(p: number, tailStart: number, jt: ReadonlyArray<[number, number]>, newAccLen: number): number {
  if (p < tailStart) return p;
  const q = p - tailStart;
  if (q >= jt.length) return newAccLen;
  return tailStart + jt[q][0];
}

function joinRight(p: number, tailStart: number, jt: ReadonlyArray<[number, number]>, newAccLen: number): number {
  if (p < tailStart) return p + 1;
  const q = p - tailStart;
  if (q >= jt.length) return newAccLen;
  return tailStart + jt[q][1];
}

// boundsFromSpans derives the start/end boundary tables from per-code-point
// accepted spans.
function boundsFromSpans(spans: ReadonlyArray<[number, number]>, accLen: number): { sb: number[]; eb: number[] } {
  const n = spans.length;
  const sb = new Array<number>(n + 1);
  const eb = new Array<number>(n + 1);
  for (let k = 0; k <= n; k++) {
    sb[k] = k === n ? accLen : spans[k][0];
    eb[k] = k === 0 ? 0 : spans[k - 1][1];
  }
  return { sb, eb };
}

// ---- anchor offset mapping ----

const runePrefix = (text: readonly number[], prefix: readonly number[]): boolean =>
  text.length >= prefix.length && runesEqual(text.slice(0, prefix.length), prefix);

// coverRange returns the smallest contiguous accepted range covering the original
// code points [from,to): the minimum accepted left edge and maximum accepted
// right edge across them (GROVE-167). It reports orphaning when no code point
// survives (an empty span).
function coverRange(from: number, to: number, startBounds: readonly number[], endBounds: readonly number[]): { from: number; to: number; orphaned: boolean } {
  let lo = -1;
  let hi = -1;
  for (let k = from; k < to; k++) {
    const s = startBounds[k];
    const e = endBounds[k + 1];
    if (lo < 0 || s < lo) lo = s;
    if (e > hi) hi = e;
  }
  if (lo < 0 || lo >= hi) return { from: 0, to: 0, orphaned: true };
  return { from: lo, to: hi, orphaned: false };
}

// remapByOffsets maps an anchor through a raw->accepted boundary table. A
// collapsed point takes the accepted left edge of its code point; a range becomes
// the smallest contiguous accepted span covering every surviving code point.
function remapByOffsets(anchor: Anchor, startBounds: readonly number[], endBounds: readonly number[]): { anchor: Anchor; orphaned: boolean } {
  if (anchor.from === anchor.to) {
    const p = startBounds[anchor.from];
    return { anchor: { ...anchor, from: p, to: p }, orphaned: false };
  }
  const { from, to, orphaned } = coverRange(anchor.from, anchor.to, startBounds, endBounds);
  if (orphaned) return { anchor, orphaned: true };
  return { anchor: { ...anchor, from, to }, orphaned: false };
}

// clampAnchorToPrefix maps an anchor through a truncation to the surviving prefix
// of length n (GROVE-179).
function clampAnchorToPrefix(anchor: Anchor, n: number): { anchor: Anchor; orphaned: boolean } {
  if (anchor.from === anchor.to) {
    if (anchor.from > n) return { anchor, orphaned: true };
    return { anchor, orphaned: false };
  }
  if (anchor.from >= n) return { anchor, orphaned: true };
  const to = anchor.to > n ? n : anchor.to;
  return { anchor: { ...anchor, to }, orphaned: false };
}

// ---- anchor validation and transform ----

// validateAnchor checks an anchor against a snapshot: the block must exist
// unambiguously and the range must lie within its text. Collapsed ranges allowed.
export function validateAnchor(anchor: Anchor, base: Envelope): void {
  if (anchor.nodeId === "") throw new GroveError("invalid_command", "anchor requires a nodeId");
  const block = targetBlock(base, anchor.nodeId, true);
  const size = readInlineText(block).length;
  if (anchor.from < 0 || anchor.to < anchor.from || anchor.to > size)
    throw new GroveError("invalid_offset", "anchor range is outside the block text");
}

interface AnchorResult {
  anchor: Anchor;
  orphaned: boolean;
}

// transformAnchor follows an anchor through accepted transitions, oldest first.
// An orphaned anchor freezes at its last valid range and ignores the rest.
// Overlapping edits never conflict. Errors (inconsistent transitions or an anchor
// invalid at the base) throw and leave the original anchor unchanged.
export function transformAnchor(anchor: Anchor, transitions: readonly Transition[]): AnchorResult {
  if (transitions.length === 0) return { anchor, orphaned: false };
  validateAnchor(anchor, transitions[0].before);
  const before = targetBlock(transitions[0].before, anchor.nodeId, true);
  let oldText = readInlineText(before);
  let current = anchor;
  for (const transition of transitions) {
    const { anchor: next, orphaned } = transformAnchorStep(current, oldText, transition);
    if (orphaned) return { anchor: current, orphaned: true };
    current = next;
    const { block, ambiguous } = findBlock(transition.after, current.nodeId);
    if (ambiguous || !block) throw conflict("anchor block lost after transform");
    oldText = readInlineText(block);
  }
  return { anchor: current, orphaned: false };
}

function transformAnchorStep(anchor: Anchor, oldText: readonly number[], transition: Transition): AnchorResult {
  const cmd = transition.command;
  const afterRes = findBlock(transition.after, anchor.nodeId);
  if (afterRes.ambiguous) throw conflict("anchor ID is ambiguous");
  const after = afterRes.block;
  const beforeRes = findBlock(transition.before, anchor.nodeId);
  if (beforeRes.ambiguous) throw conflict("anchor ID is ambiguous");
  const beforeBlock = beforeRes.block;

  if (cmd.target.nodeId === anchor.nodeId) {
    if (isTextCommand(cmd.type)) {
      if (!after || !beforeBlock) throw conflict("accepted text edit removed its block");
      return transformAnchorThroughText(anchor, beforeBlock, after, transition);
    }
    if (isMarkCommand(cmd.type)) {
      if (!after || !beforeBlock) throw conflict("formatting also changed text offsets");
      return transformAnchorThroughMark(anchor, beforeBlock, after, transition);
    }
    if (cmd.type === CMD.splitBlock) return transformAnchorThroughSplit(anchor, beforeBlock, after, cmd);
    if (cmd.type === CMD.mergeWithPrevious) return transformAnchorThroughMerge(anchor, beforeBlock, transition);
  }

  // Commands aimed elsewhere: the anchor block may be untouched, appended to (a
  // merge destination), normalized, or removed.
  if (!after) return { anchor, orphaned: true };
  const newText = readInlineText(after);
  if (runesEqual(oldText, newText) || runePrefix(newText, oldText)) return { anchor, orphaned: false };

  if (cmd.type === CMD.mergeWithPrevious) {
    const srcRes = findBlock(transition.before, cmd.target.nodeId);
    const src = srcRes.block;
    if (!srcRes.ambiguous && src && beforeBlock) {
      const { parent, idx } = blockParent(transition.before, cmd.target.nodeId);
      if (parent) {
        const dest = mergeDestination(parent, idx);
        if (dest && nodeID(dest) === anchor.nodeId) {
          const { accepted, startBounds, endBounds } = normalizeRuns(concatRuns(blockRuns(dest), blockRuns(src)));
          if (runesEqual(accepted, newText)) return remapByOffsets(anchor, startBounds, endBounds);
        }
      }
    }
  }
  if (beforeBlock) {
    const { accepted, startBounds, endBounds } = normalizeRuns(blockRuns(beforeBlock));
    if (runesEqual(accepted, newText)) return remapByOffsets(anchor, startBounds, endBounds);
  }
  if (runePrefix(oldText, newText)) {
    return clampAnchorToPrefix(anchor, newText.length);
  }
  return { anchor, orphaned: true };
}

function transformAnchorThroughText(anchor: Anchor, beforeBlock: GNode, after: GNode, transition: Transition): AnchorResult {
  const cmd = transition.command;
  const start = cmd.target.from;
  const end = cmd.target.to;
  const runs = blockRuns(beforeBlock);
  const total = runsLen(runs);
  if (start < 0 || end < start || end > total) throw conflict("committed text range is invalid");
  if (cmd.type === CMD.insertText && start !== end) throw conflict("committed insertion is not collapsed");
  const replacement = toRunes(normalizeString(cmd.text ?? ""));
  let splice = sliceRuns(runs, 0, start);
  if (replacement.length > 0) splice = [...splice, { marks: inheritedRunMarks(runs, start, total), text: replacement }];
  splice = [...splice, ...sliceRuns(runs, end, total)];
  const { accepted, startBounds, endBounds } = normalizeRuns(splice);
  if (!runesEqual(accepted, readInlineText(after))) throw conflict("committed text change does not match its recorded splice");
  if (start === end && replacement.length === 0) return { anchor, orphaned: false };
  const replLen = replacement.length;
  if (anchor.from === anchor.to) {
    const k = anchor.from;
    let p: number;
    if (k < start) p = startBounds[k];
    else if (k === start && start === end) p = startBounds[start + replLen];
    else if (k === start) p = endBounds[k];
    else if (k <= end) p = startBounds[start + replLen];
    else p = startBounds[start + replLen + (k - end)];
    return { anchor: { ...anchor, from: p, to: p }, orphaned: false };
  }
  let lo = -1;
  let hi = -1;
  for (let k = anchor.from; k < anchor.to; k++) {
    if (k >= start && k < end) continue;
    const p = k >= end ? start + replLen + (k - end) : k;
    const s = startBounds[p];
    const e = endBounds[p + 1];
    if (lo < 0 || s < lo) lo = s;
    if (e > hi) hi = e;
  }
  if (lo < 0 || lo >= hi) return { anchor, orphaned: true };
  return { anchor: { ...anchor, from: lo, to: hi }, orphaned: false };
}

function transformAnchorThroughMark(anchor: Anchor, beforeBlock: GNode, after: GNode, transition: Transition): AnchorResult {
  if (runesEqual(readInlineText(beforeBlock), readInlineText(after))) return { anchor, orphaned: false };
  const edited = markEditRuns(blockRuns(beforeBlock), transition.command);
  const { accepted, startBounds, endBounds } = normalizeRuns(edited);
  if (!runesEqual(accepted, readInlineText(after))) throw conflict("formatting also changed text offsets");
  return remapByOffsets(anchor, startBounds, endBounds);
}

// markEditRuns mirrors document.editMarks: split the target range out, transform
// its marks, and reassemble.
function markEditRuns(runs: RunSegment[], cmd: Command): RunSegment[] {
  const total = runsLen(runs);
  const from = cmd.target.from;
  const to = cmd.target.to;
  if (from < 0 || to > total || from >= to) throw conflict("committed mark range is invalid");
  const mid = sliceRuns(runs, from, to);
  const transform = markRunTransform(cmd, mid);
  for (const s of mid) s.marks = transform(s.marks);
  return [...sliceRuns(runs, 0, from), ...mid, ...sliceRuns(runs, to, total)];
}

// markRunTransform mirrors document.markTransform, resolving toggle against the
// current range content.
function markRunTransform(cmd: Command, mid: readonly RunSegment[]): (m: Mark[]) => Mark[] {
  if (cmd.type === CMD.formatRange) {
    const mark = cmd.mark ?? "";
    if (mark !== "bold" && mark !== "italic" && mark !== "code") throw conflict("committed formatRange mark is invalid");
    let action = cmd.action;
    if (action === "toggle") action = mid.every((s) => hasRunMarkType(s.marks, mark)) ? "remove" : "add";
    if (action !== "add" && action !== "remove") throw conflict("committed formatRange action is invalid");
    return action === "add" ? (m) => addRunMarkType(m, mark) : (m) => removeRunMarkType(m, mark);
  }
  if (cmd.type === CMD.setLink) {
    const href = cmd.href;
    if (!validLinkHref(href)) throw conflict("committed setLink href is invalid");
    return (m) => [...removeRunMarkType(m, "link"), { type: "link", attrs: { href } }];
  }
  if (cmd.type === CMD.removeLink) return (m) => removeRunMarkType(m, "link");
  throw conflict("not a mark command");
}

function transformAnchorThroughSplit(anchor: Anchor, beforeBlock: GNode | null, after: GNode | null, cmd: Command): AnchorResult {
  const split = cmd.target.from;
  if (!beforeBlock || !after) throw conflict("committed split does not match its recorded offset");
  const runs = blockRuns(beforeBlock);
  if (split < 0 || split > runsLen(runs)) throw conflict("committed split does not match its recorded offset");
  const { accepted: retained, startBounds, endBounds } = normalizeRuns(sliceRuns(runs, 0, split));
  if (!runesEqual(retained, readInlineText(after))) throw conflict("retained block does not match the split prefix");
  if (anchor.from >= split) return { anchor, orphaned: true };
  const to = anchor.to > split ? split : anchor.to;
  if (anchor.from === anchor.to) {
    const p = startBounds[anchor.from];
    return { anchor: { ...anchor, from: p, to: p }, orphaned: false };
  }
  const { from, to: newTo, orphaned } = coverRange(anchor.from, to, startBounds, endBounds);
  if (orphaned) return { anchor, orphaned: true };
  return { anchor: { ...anchor, from, to: newTo }, orphaned: false };
}

function transformAnchorThroughMerge(anchor: Anchor, beforeBlock: GNode | null, transition: Transition): AnchorResult {
  if (!beforeBlock) throw conflict("merge target has no parent container");
  const { parent, idx } = blockParent(transition.before, anchor.nodeId);
  if (!parent) throw conflict("merge target has no parent container");
  const dest = mergeDestination(parent, idx);
  if (!dest) throw conflict("merge has no destination block");
  const mergedRes = findBlock(transition.after, nodeID(dest));
  if (mergedRes.ambiguous || !mergedRes.block) throw conflict("merge destination missing after acceptance");
  const merged = mergedRes.block;
  const destRuns = blockRuns(dest);
  const { accepted, startBounds, endBounds } = normalizeRuns(concatRuns(destRuns, blockRuns(beforeBlock)));
  if (!runesEqual(accepted, readInlineText(merged))) throw conflict("merged block does not match the recorded append");
  const destLen = runsLen(destRuns);
  const fi = destLen + anchor.from;
  const ti = destLen + anchor.to;
  if (anchor.from === anchor.to) {
    const p = startBounds[fi];
    return { anchor: { nodeId: nodeID(dest), from: p, to: p }, orphaned: false };
  }
  const { from, to, orphaned } = coverRange(fi, ti, startBounds, endBounds);
  if (orphaned) return { anchor, orphaned: true };
  return { anchor: { nodeId: nodeID(dest), from, to }, orphaned: false };
}

// ---- rebase (mirror core/collaboration/rebase.go) ----

interface MarkRun {
  end: number;
  marks: Mark[];
}

interface Inline {
  text: number[];
  runs: MarkRun[];
}

// readInline mirrors collaboration.readInline: the block text plus its mark runs.
function readInline(block: GNode): Inline {
  const content = block.content ?? [];
  if (content.length === 1) {
    const node = content[0];
    if (node && node.type === "text" && (node.marks ?? []).length === 0)
      return { text: toRunes(node.text ?? ""), runs: [] };
  }
  const text = readInlineText(block);
  const runs: MarkRun[] = [];
  let end = 0;
  for (const node of content) {
    if (!node || node.type !== "text" || (node.text ?? "") === "") continue;
    end += toRunes(node.text ?? "").length;
    const last = runs.length - 1;
    if (last >= 0 && sameMarks(runs[last].marks, node.marks ?? [])) runs[last].end = end;
    else runs.push({ end, marks: node.marks ?? [] });
  }
  if (runs.length === 1 && runs[0].marks.length === 0) runs.length = 0;
  return { text, runs };
}

function inheritedMarks(text: Inline, offset: number): Mark[] {
  if (text.runs.length === 0) return [];
  const index = Math.max(0, offset - 1);
  for (const run of text.runs) {
    if (index < run.end) return run.marks;
  }
  return [];
}

function runAt(runs: readonly MarkRun[], index: number, offset: number, end: number): { marks: Mark[]; end: number; index: number } {
  while (index < runs.length) {
    const run = runs[index];
    if (run.end > offset) return { marks: run.marks, end: run.end, index };
    index++;
  }
  return { marks: [], end, index };
}

function equalMarks(a: Inline, ai: number, b: Inline, bi: number, length: number): boolean {
  if (a.runs.length === 0 && b.runs.length === 0) return true;
  let ar = 0;
  let br = 0;
  while (length > 0) {
    const aRes = runAt(a.runs, ar, ai, ai + length);
    ar = aRes.index;
    const bRes = runAt(b.runs, br, bi, bi + length);
    br = bRes.index;
    if (!sameMarks(aRes.marks, bRes.marks)) return false;
    const step = Math.min(aRes.end - ai, bRes.end - bi, length);
    length -= step;
    ai += step;
    bi += step;
  }
  return true;
}

// validateTarget rejects ambiguous IDs in existing snapshots, including when
// there are no intervening revisions.
export function validateTarget(cmd: Command, base: Envelope): void {
  if (cmd.type === CMD.read || cmd.type === CMD.setPageSetup || cmd.target.nodeId === "") return;
  const { ambiguous } = findBlock(base, cmd.target.nodeId);
  if (ambiguous) throw conflict("target ID is ambiguous");
}

function targetBlock(snapshot: Envelope, id: string, initial: boolean): GNode {
  const { block, ambiguous } = findBlock(snapshot, id);
  if (ambiguous) throw conflict("target ID is ambiguous");
  if (block) return block;
  if (initial) throw new GroveError("node_not_found", "target block does not exist at the base revision");
  throw conflict("target block no longer exists");
}

function validateRange(cmd: Command, size: number): void {
  const from = cmd.target.from;
  const to = cmd.target.to;
  if (cmd.type === CMD.insertText && from !== to)
    throw new GroveError("invalid_command", "insertText requires from == to");
  if (from < 0 || to < from || to > size || (from === to && isMarkCommand(cmd.type)))
    throw new GroveError("invalid_offset", "target range is invalid at the base revision");
}

// rebase shifts inline commands through non-overlapping committed operations.
// The committed insertion comes first when both users insert at the same offset.
// Range endpoints exclude concurrent insertions at their boundaries. A structural
// command needs a fresh revision. Conflicts throw ConflictError carrying the
// intact held command for the client to resolve.
export function rebase(cmd: Command, transitions: readonly Transition[]): Command {
  if (transitions.length === 0 || cmd.type === CMD.read) return cmd;
  if (!isTextCommand(cmd.type) && !isMarkCommand(cmd.type)) {
    if (STRUCTURAL.has(cmd.type)) throw new ConflictError("structural command needs a current revision", cmd);
    throw new GroveError("invalid_command", "unknown command");
  }
  const original = cmd;
  try {
    let before = targetBlock(transitions[0].before, cmd.target.nodeId, true);
    let oldText = readInline(before);
    validateRange(cmd, oldText.text.length);
    let working = cmd;
    for (const transition of transitions) {
      const after = targetBlock(transition.after, working.target.nodeId, false);
      if (before.type !== after.type || !attrsEqual(before.attrs, after.attrs))
        throw conflict("target block changed type or attributes");
      const newText = readInline(after);
      const target = transformTarget(working, oldText, newText, transition.command);
      working = { ...working, target };
      before = after;
      oldText = newText;
    }
    return working;
  } catch (e) {
    if (e instanceof ConflictError) throw new ConflictError(e.message, original);
    throw e;
  }
}

function transformTarget(pending: Command, before: Inline, after: Inline, accepted: Command): Target {
  const target: Target = { ...pending.target };
  // Commands aimed elsewhere can still modify this block (a merge with the
  // preceding block, or normalization of a noncanonical snapshot).
  if (
    accepted.target.nodeId !== target.nodeId || accepted.type === CMD.read ||
    accepted.type === CMD.insertTable || accepted.type === CMD.insertImage || accepted.type === CMD.setPageSetup
  ) {
    if (!runesEqual(before.text, after.text) || !equalMarks(before, 0, after, 0, before.text.length))
      throw conflict("another command changed the target block");
    return target;
  }

  if (isTextCommand(accepted.type)) {
    const shifted = transformThroughText(target, before.text, after.text, accepted);
    target.from = shifted.from;
    target.to = shifted.to;
  } else if (isMarkCommand(accepted.type)) {
    const from = accepted.target.from;
    const to = accepted.target.to;
    if (from < 0 || to <= from || to > before.text.length || !runesEqual(before.text, after.text))
      throw conflict("formatting also changed text offsets");
    if (target.from < target.to && target.from < to && target.to > from)
      throw conflict("operations touch the same range");
  } else {
    throw conflict("target block was structurally edited");
  }

  const priorTarget = pending.target;
  if (!equalMarks(before, priorTarget.from, after, target.from, priorTarget.to - priorTarget.from))
    throw conflict("formatting changed within the target range");
  if (isTextCommand(pending.type) && (pending.text ?? "") !== "" &&
    !sameMarks(inheritedMarks(before, priorTarget.from), inheritedMarks(after, target.from)))
    throw conflict("formatting inherited by the inserted text changed");
  return target;
}

function transformThroughText(target: Target, before: readonly number[], after: readonly number[], accepted: Command): Target {
  const start = accepted.target.from;
  const end = accepted.target.to;
  const replacement = toRunes(normalizeString(accepted.text ?? ""));
  if (start < 0 || end < start || end > before.length) throw conflict("committed text range is invalid");
  if (accepted.type === CMD.insertText && start !== end) throw conflict("committed insertion is not collapsed");
  const delta = replacement.length - (end - start);
  if (
    before.length + delta !== after.length ||
    !runesEqual(before.slice(0, start), after.slice(0, start)) ||
    !runesEqual(replacement, after.slice(start, start + replacement.length)) ||
    !runesEqual(before.slice(end), after.slice(start + replacement.length))
  )
    throw conflict("committed text change does not match its recorded splice");

  const out: Target = { ...target };
  if (start === end && replacement.length === 0) {
    // An empty insertion occupies no range.
  } else if (out.from >= end) {
    out.from += delta;
    out.to += delta;
  } else if (out.to <= start) {
    // The range ends before the committed change.
  } else {
    throw conflict("text operations overlap");
  }
  return out;
}