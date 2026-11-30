// Headless TypeScript implementation of the Grove document contract. It mirrors
// the authoritative Go core (core/document) and is conformance-tested against the
// same shared corpus, so both implementations must produce identical canonical
// snapshots and SHA-256 hashes.
import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex } from "@noble/hashes/utils.js";
import { normalizeString } from "./unicode.js";

export const SCHEMA_NAME = "grove.document";
export const SCHEMA_VERSION = 1;
export const TABLE_SCHEMA_VERSION = 2;
export const IMAGE_SCHEMA_VERSION = 3;
export const PAGE_SETUP_SCHEMA_VERSION = 4;
export const MAX_TABLE_ROWS = 64;
export const MAX_TABLE_COLS = 32;
export const TWIPS_PER_INCH = 1440;

export interface Mark {
  type: string;
  attrs?: Record<string, any>;
}

export interface GNode {
  type: string;
  text?: string;
  attrs?: Record<string, any>;
  marks?: Mark[];
  content?: GNode[];
}

export interface Envelope {
  schema: string;
  schemaVersion: number;
  content: GNode;
  metadata?: Record<string, unknown>;
  pageSetup?: PageSetup;
}

export interface PageSetup {
  widthTwips: number;
  heightTwips: number;
  marginTopTwips?: number;
  marginRightTwips?: number;
  marginBottomTwips?: number;
  marginLeftTwips?: number;
  header?: string;
  footer?: string;
}

export function defaultPageSetup(): PageSetup {
  return {
    widthTwips: 12240, heightTwips: 15840,
    marginTopTwips: TWIPS_PER_INCH, marginRightTwips: TWIPS_PER_INCH,
    marginBottomTwips: TWIPS_PER_INCH, marginLeftTwips: TWIPS_PER_INCH,
  };
}

export interface Target {
  nodeId: string;
  from: number;
  to: number;
}

export interface Command {
  type: string;
  target: Target;
  text?: string;
  mark?: string;
  action?: string;
  href?: string;
  blockType?: string;
  level?: number;
  newId?: string;
  listType?: string;
  rows?: number;
  cols?: number;
  assetId?: string;
  alt?: string;
  pageSetup?: PageSetup | null;
}

export class GroveError extends Error {
  constructor(public code: string, message: string) {
    super(message);
    this.name = "GroveError";
  }
}

const err = (code: string, message: string) => new GroveError(code, message);

const isList = (t: string) => t === "bulletList" || t === "orderedList";
const isTableCell = (t: string) => t === "tableCell" || t === "tableHeader";
const isBlock = (n: GNode | undefined) =>
  !!n && (n.type === "paragraph" || n.type === "heading");
const isIdentifiedNode = (n: GNode) => isBlock(n) || n.type === "table" || n.type === "image";
const validAssetID = (id: unknown): id is string => typeof id === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(id);
const LONE_SURROGATE = /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/g;

// Grove text normalization is stream-safe NFC, byte-identical to the Go core's
// norm.NFC.String (it inserts combining grapheme joiners after every 30
// consecutive non-starters, which JS String.normalize("NFC") does not).
export { normalizeString };

// Existing v1 snapshots retain their links. Go's original strings.ToLower
// also matched the dotted capital I in the stored mailto scheme.
export const validStoredLinkHref = (href: unknown): href is string =>
  typeof href === "string" && /^(https?:|ma[i\u0130]lto:)/i.test(href);

// New links and rendered HTML use the same scheme and character allowlist.
export const validLinkHref = (href: unknown): href is string =>
  typeof href === "string" && /^(https?:\/\/|mailto:)/i.test(href) && !/[\u0000-\u001f\u007f]/.test(href);

// ---- marks helpers ----

function marksEqual(a: Mark[] | undefined, b: Mark[] | undefined): boolean {
  const aa = a ?? [];
  const bb = b ?? [];
  if (aa.length !== bb.length) return false;
  for (let i = 0; i < aa.length; i++) {
    if (aa[i].type !== bb[i].type) return false;
    if (JSON.stringify(aa[i].attrs ?? null) !== JSON.stringify(bb[i].attrs ?? null))
      return false;
  }
  return true;
}

function sortMarks(marks: Mark[] | undefined): Mark[] | undefined {
  if (!marks || marks.length === 0) return undefined;
  return [...marks].sort((x, y) => {
    if (x.type !== y.type) return x.type < y.type ? -1 : 1;
    const xh = (x.attrs?.href as string) ?? "";
    const yh = (y.attrs?.href as string) ?? "";
    return xh < yh ? -1 : xh > yh ? 1 : 0;
  });
}

const hasMarkType = (marks: Mark[] | undefined, t: string) =>
  (marks ?? []).some((m) => m.type === t);

function addMarkType(marks: Mark[] | undefined, t: string): Mark[] {
  const m = marks ?? [];
  if (hasMarkType(m, t)) return m;
  return [...m, { type: t }];
}

function addMark(marks: Mark[] | undefined, mark: Mark): Mark[] {
  const m = marks ?? [];
  if (m.some((x) => marksEqual([x], [mark]))) return m;
  return [...m, mark];
}

function removeMarkType(marks: Mark[] | undefined, t: string): Mark[] | undefined {
  const out = (marks ?? []).filter((m) => m.type !== t);
  return out.length ? out : undefined;
}

// ---- normalization ----

function normalizeInline(nodes: GNode[] | undefined): GNode[] {
  const out: GNode[] = [];
  for (const n of nodes ?? []) {
    if (!n || n.type !== "text") continue;
    n.text = normalizeString(n.text ?? "");
    n.marks = sortMarks(n.marks);
    if (n.text === "") continue;
    const last = out[out.length - 1];
    if (last && marksEqual(last.marks, n.marks)) {
      // Re-normalize the joined text so concatenating NFC runs stays NFC across
      // the boundary (e + U+0301 -> é); split-run and single-run forms hash alike.
      last.text = normalizeString((last.text ?? "") + (n.text ?? ""));
      continue;
    }
    out.push(n);
  }
  return out;
}

function normalizeContainer(n: GNode): void {
  for (const child of n.content ?? []) {
    if (isBlock(child)) child.content = normalizeInline(child.content);
    else if (isList(child.type)) {
      for (const li of child.content ?? [])
        if (li.type === "listItem") normalizeContainer(li);
    } else if (child.type === "table") {
      for (const row of child.content ?? [])
        for (const cell of row.content ?? []) normalizeContainer(cell);
    } else if (child.type === "image" && typeof child.attrs?.alt === "string") {
      // Alt text preserves authored scalars. Match Go's JSON decoding for the
      // unpaired UTF-16 surrogates retained by JavaScript.
      if (child.attrs.alt) child.attrs.alt = child.attrs.alt.replace(LONE_SURROGATE, "\uFFFD");
      else delete child.attrs.alt;
    }
  }
}

export function normalize(e: Envelope): void {
  if (e?.content) {
    normalizeContainer(e.content);
    prune(e.content);
    if (e.pageSetup != null) e.pageSetup = normalizePageSetup(e.pageSetup);
    else delete e.pageSetup;
  }
}

function normalizePageSetup(setup: PageSetup): PageSetup {
  const { widthTwips, heightTwips, marginTopTwips, marginRightTwips, marginBottomTwips, marginLeftTwips, header, footer } = setup;
  // Keep running text representable in DOCX while preserving tabs and Unicode spelling.
  const text = (value: string) => value.replace(/\r\n?/g, "\n").replace(LONE_SURROGATE, "\uFFFD")
    .replace(/[\u0000-\u0008\u000B\u000C\u000E-\u001F\uFFFE\uFFFF]/g, "\uFFFD");
  return {
    widthTwips, heightTwips,
    ...(marginTopTwips ? { marginTopTwips } : {}), ...(marginRightTwips ? { marginRightTwips } : {}),
    ...(marginBottomTwips ? { marginBottomTwips } : {}), ...(marginLeftTwips ? { marginLeftTwips } : {}),
    ...(header ? { header: text(header) } : {}), ...(footer ? { footer: text(footer) } : {}),
  };
}

// prune mirrors Go's json omitempty: empty content/marks/attrs and empty text are
// omitted from the serialized snapshot so hashes match the Go core.
function prune(n: GNode): void {
  if (n.content) {
    for (const c of n.content) prune(c);
    if (n.content.length === 0) delete n.content;
  }
  if (n.marks && n.marks.length === 0) delete n.marks;
  if (n.attrs && Object.keys(n.attrs).length === 0) delete n.attrs;
  if (n.text === "") delete n.text;
}

// ---- canonical JSON (RFC 8785 subset) + hash ----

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

// ---- validation ----

export function validSchemaVersion(version: unknown): boolean {
  return typeof version === "number" && Number.isInteger(version)
    && version >= SCHEMA_VERSION && version <= PAGE_SETUP_SCHEMA_VERSION;
}

export function validate(e: Envelope): void {
  if (!e) throw err("invalid_schema", "nil envelope");
  if (e.schema !== SCHEMA_NAME) throw err("invalid_schema", `schema must be ${SCHEMA_NAME}`);
  if (!validSchemaVersion(e.schemaVersion))
    throw err("invalid_schema", "unsupported schemaVersion");
  if (!e.content || e.content.type !== "doc") throw err("invalid_schema", "content must be a doc node");
  if (e.pageSetup != null) {
    if (e.schemaVersion < PAGE_SETUP_SCHEMA_VERSION) throw err("invalid_schema", "pageSetup requires schema version 4");
    validatePageSetup(e.pageSetup, "invalid_schema");
  }
  validateContainer(e.content, e.schemaVersion);
  checkDuplicateIDs(e.content);
}

function validatePageSetup(setup: PageSetup, code: string): void {
  const isDimension = (value: number) => Number.isInteger(value) && value >= TWIPS_PER_INCH && value <= 22 * TWIPS_PER_INCH;
  if (typeof setup !== "object" || Array.isArray(setup) || !isDimension(setup.widthTwips) || !isDimension(setup.heightTwips)) {
    throw err(code, "page dimensions must be integers from 1440 to 31680 twips");
  }
  const top = setup.marginTopTwips ?? 0, right = setup.marginRightTwips ?? 0;
  const bottom = setup.marginBottomTwips ?? 0, left = setup.marginLeftTwips ?? 0;
  if ([top, right, bottom, left].some((value) => !Number.isInteger(value) || value < 0)
    || top + bottom >= setup.heightTwips || left + right >= setup.widthTwips) {
    throw err(code, "page margins must leave space within the page dimensions");
  }
  if ((setup.header != null && typeof setup.header !== "string") || (setup.footer != null && typeof setup.footer !== "string")) {
    throw err(code, "page header and footer must be text");
  }
}

function* identifiedNodes(n: GNode): Iterable<GNode> {
  for (const child of n.content ?? []) {
    if (!child) continue;
    if (isIdentifiedNode(child)) yield child;
    if (isList(child.type) || child.type === "listItem" || child.type === "table"
      || child.type === "tableRow" || isTableCell(child.type)) {
      yield* identifiedNodes(child);
    }
  }
}

// Text blocks, tables, and images share one stable ID namespace.
function checkDuplicateIDs(n: GNode): void {
  const seen = new Set<string>();
  for (const node of identifiedNodes(n)) {
    const id = node.attrs!.id;
    if (seen.has(id)) throw err("invalid_schema", `duplicate block id ${id}`);
    seen.add(id);
  }
}

function validateContainer(n: GNode, rootSchemaVersion = 0): void {
  for (const child of n.content ?? []) {
    if (!child) throw err("unknown_node", "nil child node");
    if (isBlock(child)) validateBlock(child);
    else if (isList(child.type)) validateList(child);
    else if (child.type === "table" && rootSchemaVersion >= TABLE_SCHEMA_VERSION) validateTable(child);
    else if (child.type === "image" && rootSchemaVersion >= IMAGE_SCHEMA_VERSION) validateImage(child);
    else throw err("unknown_node", `unsupported node type ${child.type} in container`);
  }
}

function validateImage(n: GNode): void {
  const attrs = n.attrs;
  if (typeof attrs?.id !== "string" || !attrs.id || !validAssetID(attrs.assetId))
    throw err("invalid_schema", "image requires a stable id and assetId");
  if (n.text || n.marks?.length || n.content?.length
    || (attrs.alt !== undefined && typeof attrs.alt !== "string")
    || Object.keys(attrs).some((key) => key !== "id" && key !== "assetId" && key !== "alt"))
    throw err("invalid_schema", "unsupported fields on image");
}

function validateTable(n: GNode): void {
  if (typeof n.attrs?.id !== "string" || !n.attrs.id)
    throw err("invalid_schema", "table missing stable id");
  validateTableFields(n);
  const rows = n.content ?? [];
  const cols = rows[0]?.content?.length ?? 0;
  if (!rows.length || rows.length > MAX_TABLE_ROWS)
    throw err("invalid_schema", "table row count out of bounds");
  for (const row of rows) {
    if (row?.type !== "tableRow") throw err("unknown_node", "table children must be tableRow");
    validateTableFields(row);
    if (cols === 0 || cols > MAX_TABLE_COLS || row.content?.length !== cols)
      throw err("invalid_schema", "table must have a bounded rectangular shape");
    for (const cell of row.content) {
      if (!cell || !isTableCell(cell.type)) throw err("unknown_node", "table row children must be cells");
      validateTableFields(cell);
      if (!cell.content?.length) throw err("invalid_schema", "table cell must contain a block");
      validateContainer(cell);
    }
  }
}

function validateTableFields(n: GNode): void {
  if (n.text || n.marks?.length || Object.keys(n.attrs ?? {}).some((key) => n.type !== "table" || key !== "id"))
    throw err("invalid_schema", `unsupported fields on ${n.type}`);
}
function validateBlock(n: GNode): void {
  if (typeof n.attrs?.id !== "string" || !n.attrs.id)
    throw err("invalid_schema", `block ${n.type} missing stable id`);
  if (n.type === "heading") {
    const level = n.attrs.level;
    if (!Number.isInteger(level) || level < 1 || level > 6)
      throw err("invalid_schema", "heading level must be 1-6");
  }
  for (const child of n.content ?? []) validateInline(child);
}

function validateList(n: GNode): void {
  if (!n.content || n.content.length === 0)
    throw err("invalid_schema", `${n.type} must contain at least one listItem`);
  if (n.type === "orderedList" && n.attrs && "start" in n.attrs) {
    const start = n.attrs.start;
    if (typeof start !== "number" || !Number.isInteger(start) || start < 0)
      throw err("invalid_schema", "orderedList start must be a non-negative integer");
  }
  for (const li of n.content) {
    if (!li || li.type !== "listItem") throw err("unknown_node", `${n.type} children must be listItem`);
    validateContainer(li);
  }
}

function validateInline(n: GNode): void {
  if (!n) throw err("unknown_node", "nil inline node");
  if (n.type !== "text") throw err("unknown_node", `unsupported inline type ${n.type}`);
  for (const m of n.marks ?? []) {
    if (m.type === "bold" || m.type === "italic" || m.type === "code") continue;
    if (m.type === "link") {
      const href = m.attrs?.href;
      if (!validStoredLinkHref(href))
        throw err("unknown_mark", "link mark requires an http, https, or mailto href");
      continue;
    }
    throw err("unknown_mark", `unsupported mark ${m.type}`);
  }
}

// ---- targeting ----

interface BlockLoc {
  parent: GNode;
  idx: number;
  list: GNode | null;
  listParent: GNode | null;
  listIdx: number;
}

function locateForList(e: Envelope, id: string): BlockLoc | null {
  const walk = (parent: GNode, list: GNode | null, listParent: GNode | null, listIdx: number): BlockLoc | null => {
    const content = parent.content ?? [];
    for (let i = 0; i < content.length; i++) {
      const child = content[i];
      if (isBlock(child) && child.attrs?.id === id)
        return { parent, idx: i, list, listParent, listIdx };
      if (isList(child.type))
        for (const li of child.content ?? [])
          if (li.type === "listItem") {
            const loc = walk(li, child, parent, i);
            if (loc) return loc;
          }
      if (child.type === "table")
        for (const row of child.content ?? [])
          for (const cell of row.content ?? []) {
            const loc = walk(cell, null, null, -1);
            if (loc) return loc;
          }
    }
    return null;
  };
  return walk(e.content, null, null, -1);
}

export function findBlock(e: Envelope, id: string): GNode | null {
  const loc = locateForList(e, id);
  return loc ? loc.parent.content![loc.idx] : null;
}

// ---- segments ----

interface Segment {
  marks: Mark[] | undefined;
  runes: string[];
}

const blockSegments = (n: GNode): Segment[] =>
  (n.content ?? [])
    .filter((c) => c.type === "text")
    .map((c) => ({ marks: c.marks, runes: Array.from(c.text ?? "") }));

const totalRunes = (segs: Segment[]) => segs.reduce((a, s) => a + s.runes.length, 0);

function sliceSegments(segs: Segment[], start: number, end: number): Segment[] {
  const out: Segment[] = [];
  let pos = 0;
  for (const s of segs) {
    const segStart = pos;
    const segEnd = pos + s.runes.length;
    const lo = Math.max(start, segStart);
    const hi = Math.min(end, segEnd);
    if (lo < hi) out.push({ marks: s.marks, runes: s.runes.slice(lo - segStart, hi - segStart) });
    pos = segEnd;
  }
  return out;
}

function inheritedMarks(segs: Segment[], from: number, total: number): Mark[] | undefined {
  if (total === 0) return undefined;
  let idx = from === 0 ? 0 : from - 1;
  let pos = 0;
  for (const s of segs) {
    if (idx < pos + s.runes.length) return s.marks;
    pos += s.runes.length;
  }
  return undefined;
}

const segmentsToNodes = (segs: Segment[]): GNode[] =>
  segs.map((s) => {
    const n: GNode = { type: "text", text: s.runes.join("") };
    if (s.marks && s.marks.length) n.marks = s.marks;
    return n;
  });

// ---- commands ----

export function apply(e: Envelope, cmd: Command): Envelope {
  validate(e);
  const out = structuredClone(e);
  switch (cmd.type) {
    case "document.read":
      normalize(out);
      return out;
    case "document.insertText":
      if (cmd.target.from !== cmd.target.to) throw err("invalid_command", "insertText requires from == to");
      editText(out, cmd);
      break;
    case "document.replaceText":
      editText(out, cmd);
      break;
    case "document.formatRange":
    case "document.setLink":
    case "document.removeLink":
      editMarks(out, cmd);
      break;
    case "document.setBlockType":
      setBlockType(out, cmd);
      break;
    case "document.splitBlock":
      splitBlock(out, cmd);
      break;
    case "document.mergeWithPrevious":
      mergeWithPrevious(out, cmd);
      break;
    case "document.toggleList":
      toggleList(out, cmd);
      break;
    case "document.insertTable":
      insertTable(out, cmd);
      break;
    case "document.removeTable":
      removeTable(out, cmd);
      break;
    case "document.insertImage":
      insertImage(out, cmd);
      break;
    case "document.removeImage":
      removeImage(out, cmd);
      break;
    case "document.setPageSetup":
      if (cmd.pageSetup == null) delete out.pageSetup;
      else {
        validatePageSetup(cmd.pageSetup, "invalid_command");
        out.pageSetup = cmd.pageSetup;
        out.schemaVersion = PAGE_SETUP_SCHEMA_VERSION;
      }
      break;
    default:
      throw err("invalid_command", `unknown command ${cmd.type}`);
  }
  normalize(out);
  return out;
}

function editText(e: Envelope, cmd: Command): void {
  const block = findBlock(e, cmd.target.nodeId);
  if (!block) throw err("node_not_found", `no block with id ${cmd.target.nodeId}`);
  const segs = blockSegments(block);
  const total = totalRunes(segs);
  const { from, to } = cmd.target;
  if (from < 0 || to < from || to > total)
    throw err("invalid_offset", `range [${from},${to}) out of bounds for ${total} code points`);
  const result: Segment[] = [
    ...sliceSegments(segs, 0, from),
    ...(normalizeString(cmd.text ?? "") !== ""
      ? [{ marks: inheritedMarks(segs, from, total), runes: Array.from(normalizeString(cmd.text ?? "")) }]
      : []),
    ...sliceSegments(segs, to, total),
  ];
  block.content = segmentsToNodes(result);
}

function editMarks(e: Envelope, cmd: Command): void {
  const block = findBlock(e, cmd.target.nodeId);
  if (!block) throw err("node_not_found", `no block with id ${cmd.target.nodeId}`);
  const segs = blockSegments(block);
  const total = totalRunes(segs);
  const { from, to } = cmd.target;
  if (from < 0 || to > total || from >= to)
    throw err("invalid_offset", `format range [${from},${to}) must be non-empty and within ${total} code points`);
  const mid = sliceSegments(segs, from, to);
  const transform = markTransform(cmd, mid);
  for (const s of mid) s.marks = transform(s.marks);
  block.content = segmentsToNodes([
    ...sliceSegments(segs, 0, from),
    ...mid,
    ...sliceSegments(segs, to, total),
  ]);
}

function markTransform(cmd: Command, mid: Segment[]): (m: Mark[] | undefined) => Mark[] | undefined {
  if (cmd.type === "document.formatRange") {
    if (!["bold", "italic", "code"].includes(cmd.mark ?? ""))
      throw err("invalid_command", `formatRange mark must be bold, italic, or code`);
    let action = cmd.action;
    if (action === "toggle")
      action = mid.every((s) => hasMarkType(s.marks, cmd.mark!)) ? "remove" : "add";
    if (action !== "add" && action !== "remove")
      throw err("invalid_command", `formatRange action must be add, remove, or toggle`);
    return action === "add"
      ? (m) => addMarkType(m, cmd.mark!)
      : (m) => removeMarkType(m, cmd.mark!);
  }
  if (cmd.type === "document.setLink") {
    const href = cmd.href;
    if (!validLinkHref(href))
      throw err("invalid_command", "setLink requires an http://, https://, or mailto: href without ASCII control characters");
    return (m) => addMark(removeMarkType(m, "link"), { type: "link", attrs: { href } });
  }
  return (m) => removeMarkType(m, "link");
}

function setBlockType(e: Envelope, cmd: Command): void {
  const block = findBlock(e, cmd.target.nodeId);
  if (!block) throw err("node_not_found", `no block with id ${cmd.target.nodeId}`);
  if (cmd.blockType === "paragraph") {
    block.type = "paragraph";
    delete block.attrs!.level;
  } else if (cmd.blockType === "heading") {
    if (!Number.isInteger(cmd.level) || (cmd.level ?? 0) < 1 || (cmd.level ?? 0) > 6)
      throw err("invalid_command", "heading level must be 1-6");
    block.type = "heading";
    block.attrs!.level = cmd.level;
  } else throw err("invalid_command", `blockType must be paragraph or heading`);
}

function newBlockLike(src: GNode, id: string): GNode {
  const n: GNode = { type: src.type, attrs: { id }, content: [] };
  if (src.type === "heading") n.attrs!.level = src.attrs?.level;
  return n;
}

function splitBlock(e: Envelope, cmd: Command): void {
  const loc = locateForList(e, cmd.target.nodeId);
  if (!loc) throw err("node_not_found", `no block with id ${cmd.target.nodeId}`);
  const block = loc.parent.content![loc.idx];
  if (!cmd.newId) throw err("invalid_command", "splitBlock requires newId");
  if (findBlock(e, cmd.newId) || topLevelIDIndex(e, cmd.newId) >= 0)
    throw err("invalid_command", `newId ${cmd.newId} already exists`);
  const segs = blockSegments(block);
  const total = totalRunes(segs);
  const from = cmd.target.from;
  if (from < 0 || from > total) throw err("invalid_offset", `split offset ${from} out of bounds`);
  const right = newBlockLike(block, cmd.newId);
  right.content = segmentsToNodes(sliceSegments(segs, from, total));
  block.content = segmentsToNodes(sliceSegments(segs, 0, from));
  const content = loc.parent.content!;
  loc.parent.content = [...content.slice(0, loc.idx + 1), right, ...content.slice(loc.idx + 1)];
}

function topLevelIDIndex(e: Envelope, id: string): number {
  return (e.content.content ?? []).findIndex((node) => isIdentifiedNode(node) && node.attrs?.id === id);
}

function topLevelInsertionIndex(e: Envelope, anchor: string | undefined): number {
  if (!anchor) return e.content.content?.length ?? 0;
  const index = topLevelIDIndex(e, anchor);
  if (index < 0) throw err("node_not_found", "insertion anchor must have a top-level stable id");
  return index + 1;
}

function insertTable(e: Envelope, cmd: Command): void {
  const { newId, rows, cols } = cmd;
  if (typeof newId !== "string" || !newId) throw err("invalid_command", "insertTable requires newId");
  if (typeof rows !== "number" || !Number.isInteger(rows) || rows < 1 || rows > MAX_TABLE_ROWS
    || typeof cols !== "number" || !Number.isInteger(cols) || cols < 1 || cols > MAX_TABLE_COLS)
    throw err("invalid_command", "table dimensions out of bounds");

  const blocks = e.content.content ?? [];
  const at = topLevelInsertionIndex(e, cmd.target?.nodeId);

  const ids = new Set(Array.from(identifiedNodes(e.content), (node) => node.attrs!.id));
  if (ids.has(newId)) throw err("invalid_command", `newId ${newId} already exists`);
  const table: GNode = { type: "table", attrs: { id: newId }, content: [] };
  for (let r = 0; r < rows; r++) {
    const row: GNode = { type: "tableRow", content: [] };
    for (let c = 0; c < cols; c++) {
      const id = `${newId}:${r * cols + c + 1}`;
      if (ids.has(id)) throw err("invalid_command", `cell block id ${id} already exists`);
      row.content!.push({ type: "tableCell", content: [{ type: "paragraph", attrs: { id } }] });
    }
    table.content!.push(row);
  }
  e.content.content = [...blocks.slice(0, at), table, ...blocks.slice(at)];
  e.schemaVersion = Math.max(e.schemaVersion, TABLE_SCHEMA_VERSION);
}

function removeTable(e: Envelope, cmd: Command): void {
  removeTopLevel(e, cmd.target?.nodeId ?? "", "table");
}

function insertImage(e: Envelope, cmd: Command): void {
  const { newId, assetId, alt } = cmd;
  if (typeof newId !== "string" || !newId || !validAssetID(assetId))
    throw err("invalid_command", "insertImage requires newId and assetId");
  if (alt != null && typeof alt !== "string")
    throw err("invalid_command", "image alt must be text");

  const at = topLevelInsertionIndex(e, cmd.target?.nodeId);
  for (const node of identifiedNodes(e.content)) {
    if (node.attrs!.id === newId) throw err("invalid_command", `newId ${newId} already exists`);
  }

  const blocks = e.content.content ?? [];
  const image: GNode = { type: "image", attrs: { id: newId, assetId, ...(alt ? { alt } : {}) } };
  e.content.content = [...blocks.slice(0, at), image, ...blocks.slice(at)];
  e.schemaVersion = Math.max(e.schemaVersion, IMAGE_SCHEMA_VERSION);
}

function removeImage(e: Envelope, cmd: Command): void {
  removeTopLevel(e, cmd.target?.nodeId ?? "", "image");
}

function removeTopLevel(e: Envelope, id: string, type: "image" | "table"): void {
  const index = topLevelIDIndex(e, id);
  if (index < 0 || e.content.content?.[index]?.type !== type)
    throw err("node_not_found", `${type} does not exist`);
  e.content.content.splice(index, 1);
}

function removeChild(parent: GNode, child: GNode): void {
  parent.content = (parent.content ?? []).filter((c) => c !== child);
}

// lastBlock descends a list/listItem structure to its deepest last block, used to
// find a schema-valid merge target at a list boundary. Returns null if none.
function lastBlock(n: GNode | null | undefined): GNode | null {
  if (!n) return null;
  if (isBlock(n)) return n;
  if ((isList(n.type) || n.type === "listItem") && (n.content ?? []).length > 0)
    return lastBlock(n.content![n.content!.length - 1]);
  return null;
}

function mergeWithPrevious(e: Envelope, cmd: Command): void {
  const loc = locateForList(e, cmd.target.nodeId);
  if (!loc) throw err("node_not_found", `no block with id ${cmd.target.nodeId}`);
  if (loc.idx === 0) throw err("invalid_command", "no previous block to merge into");
  const content = loc.parent.content!;
  const prev = content[loc.idx - 1];
  const cur = content[loc.idx];
  // The merge target must be a block. When the previous sibling is a list, merge
  // into the last block of its last listItem so the snapshot stays schema-valid.
  let target: GNode | null = prev;
  if (!isBlock(target)) {
    target = lastBlock(target);
    if (!target) throw err("invalid_command", `cannot merge into previous ${prev.type}: no block to merge into`);
  }
  target.content = [...(target.content ?? []), ...(cur.content ?? [])];
  loc.parent.content = [...content.slice(0, loc.idx), ...content.slice(loc.idx + 1)];
  if (loc.parent.type === "listItem" && (loc.parent.content ?? []).length === 0 && loc.list) {
    removeChild(loc.list, loc.parent);
    if ((loc.list.content ?? []).length === 0 && loc.listParent) removeChild(loc.listParent, loc.list);
  }
}

function toggleList(e: Envelope, cmd: Command): void {
  if (!isList(cmd.listType ?? "")) throw err("invalid_command", `listType must be bulletList or orderedList`);
  const loc = locateForList(e, cmd.target.nodeId);
  if (!loc) throw err("node_not_found", `no block with id ${cmd.target.nodeId}`);
  const block = loc.parent.content![loc.idx];
  if (!loc.list) {
    const li: GNode = { type: "listItem", content: [block] };
    const list: GNode = { type: cmd.listType!, content: [li] };
    loc.parent.content![loc.idx] = list;
    return;
  }
  if (loc.list.type === cmd.listType) {
    // Unwrap preserving reading order: split the list into the items before and
    // after the target listItem and place the bare block between them. Mirrors
    // the Go core; inserting before the whole list reordered middle/last items.
    const list = loc.list;
    const item = loc.parent;
    const liIdx = list.content!.indexOf(item);
    const before = (item.content ?? []).slice(0, loc.idx);
    const after = (item.content ?? []).slice(loc.idx + 1);
    const beforeItems: GNode[] = [...list.content!.slice(0, liIdx)];
    if (before.length) beforeItems.push({ type: "listItem", content: before });
    const afterItems: GNode[] = [];
    if (after.length) afterItems.push({ type: "listItem", content: after });
    for (const rest of list.content!.slice(liIdx + 1)) afterItems.push(rest);
    const replacement: GNode[] = [];
    if (beforeItems.length)
      replacement.push({ type: list.type, ...(list.attrs ? { attrs: { ...list.attrs } } : {}), content: beforeItems });
    replacement.push(block);
    if (afterItems.length) replacement.push({ type: list.type, content: afterItems });
    const lp = loc.listParent!;
    const lpc = lp.content!;
    lp.content = [...lpc.slice(0, loc.listIdx), ...replacement, ...lpc.slice(loc.listIdx + 1)];
    return;
  }
  loc.list.type = cmd.listType!;
  if (cmd.listType === "bulletList") delete loc.list.attrs?.start;
}
