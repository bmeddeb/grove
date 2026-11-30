// Sanitizing clipboard conversion: pasted HTML/plain text becomes Grove nodes via
// a strict tag/mark allowlist (Phase 0 content-safety rules). No scripts, styles,
// or unknown tags survive.
import { MAX_TABLE_COLS, MAX_TABLE_ROWS, validLinkHref, type GNode, type Mark } from "./document.js";

let idCounter = 0;
const newId = () =>
  (globalThis.crypto?.randomUUID?.() ?? `paste-${++idCounter}`) as string;

const HTML_NAMESPACE = "http://www.w3.org/1999/xhtml";
const CONTAINER_TAGS = new Set([
  "ADDRESS", "ARTICLE", "ASIDE", "BLOCKQUOTE", "DIV", "FIGCAPTION", "FIGURE",
  "FOOTER", "HEADER", "MAIN", "NAV", "SECTION",
]);
const BLOCK_TAGS = new Set(["P", "H1", "H2", "H3", "H4", "H5", "H6", "UL", "OL", "TABLE", ...CONTAINER_TAGS]);
const ROW_GROUP_TAGS = new Set(["THEAD", "TBODY", "TFOOT"]);
const DROP_TAGS = new Set(["SCRIPT", "STYLE", "IFRAME", "OBJECT", "EMBED", "LINK", "META", "BASE", "TITLE", "TEMPLATE"]);

function dropElement(el: Element): boolean {
  return el.namespaceURI !== HTML_NAMESPACE || DROP_TAGS.has(el.tagName);
}

export function plainTextNodes(text: string): GNode[] {
  return text.split(/\r?\n/).map((line) => ({
    type: "paragraph",
    attrs: { id: newId() },
    content: line ? [{ type: "text", text: line }] : [],
  }));
}

export function sanitizeHTML(html: string): GNode[] {
  // Template content is inert. Only the projected Grove nodes leave it.
  const template = document.createElement("template");
  template.innerHTML = html;
  const out: GNode[] = [];
  for (const child of Array.from(template.content.childNodes)) blockFrom(child, out);
  return out;
}

function blockFrom(node: Node, out: GNode[], allowTables = true): void {
  if (node.nodeType === 3) {
    const text = node.textContent ?? "";
    if (text.trim()) out.push(para([{ type: "text", text }]));
    return;
  }
  if (node.nodeType !== 1) return;
  const el = node as Element;
  const tag = el.tagName;
  if (dropElement(el)) return;
  if (tag === "TABLE") {
    tableFrom(el, out, allowTables);
    return;
  }
  if (tag === "UL" || tag === "OL") {
    const items: GNode[] = [];
    for (const li of Array.from(el.children)) {
      if (dropElement(li) || li.tagName !== "LI") continue;
      const blocks: GNode[] = [];
      for (const c of Array.from(li.childNodes)) blockFrom(c, blocks, false);
      if (!blocks.length) blocks.push(para(inlineFrom(li, [])));
      items.push({ type: "listItem", content: blocks });
    }
    if (items.length) {
      const list: GNode = { type: tag === "UL" ? "bulletList" : "orderedList", content: items };
      if (tag === "OL") {
        const raw = el.getAttribute("start")?.trim();
        if (raw && /^[+-]?\d+$/.test(raw)) {
          const start = Number(raw);
          if (Number.isSafeInteger(start) && start >= 0) list.attrs = { start };
        }
      }
      out.push(list);
    }
    return;
  }
  if (/^H[1-6]$/.test(tag)) {
    out.push({ type: "heading", attrs: { id: newId(), level: Number(tag[1]) }, content: inlineFrom(el, []) });
    return;
  }
  if (BLOCK_TAGS.has(tag)) {
    // A container may hold nested blocks or inline content.
    const hasBlockChild = Array.from(el.children).some((c) => !dropElement(c) && BLOCK_TAGS.has(c.tagName));
    if (hasBlockChild) {
      for (const c of Array.from(el.childNodes)) blockFrom(c, out, allowTables);
    } else {
      const inline = inlineFrom(el, []);
      if (inline.length || tag === "P" || tag === "DIV") out.push(para(inline));
    }
    return;
  }
  // Keep projected inline nodes and transparent wrappers inside a paragraph.
  const inline: GNode[] = [];
  appendInline(el, [], inline);
  if (inline.length) out.push(para(inline));
}

const para = (content: GNode[]): GNode => ({ type: "paragraph", attrs: { id: newId() }, content });

function tableFrom(table: Element, out: GNode[], allowTables: boolean): void {
  const children = Array.from(table.children).filter((el) => !dropElement(el));
  const captions = children.filter((el) => el.tagName === "CAPTION");
  const rows = children.flatMap((el) => {
    if (el.tagName === "TR") return [el];
    if (!ROW_GROUP_TAGS.has(el.tagName)) return [];
    return Array.from(el.children).filter((row) => !dropElement(row) && row.tagName === "TR");
  });
  const rowCells = rows.map((row) => Array.from(row.children).filter((el) =>
    !dropElement(el) && (el.tagName === "TD" || el.tagName === "TH")));
  const cols = rowCells[0]?.length ?? 0;
  if (!allowTables || captions.length || !rows.length || rows.length > MAX_TABLE_ROWS
    || !cols || cols > MAX_TABLE_COLS
    || rowCells.some((cells) => cells.length !== cols || cells.some(hasCellSpan))) {
    for (const caption of captions) for (const b of tableCellBlocks(caption)) out.push(b);
    for (const cells of rowCells) {
      for (const cell of cells) for (const b of tableCellBlocks(cell)) out.push(b);
    }
    return;
  }
  out.push({
    type: "table",
    attrs: { id: newId() },
    content: rowCells.map((cells) => ({
      type: "tableRow",
      content: cells.map((cell) => {
        const blocks = tableCellBlocks(cell);
        return {
          type: cell.tagName === "TH" ? "tableHeader" : "tableCell",
          content: blocks.length ? blocks : [para([])],
        };
      }),
    })),
  });
}

function hasCellSpan(cell: Element): boolean {
  return ["colspan", "rowspan"].some((name) => {
    const value = cell.getAttribute(name);
    return value !== null && !/^\+?0*1$/.test(value.trim());
  });
}

function tableCellBlocks(cell: Element): GNode[] {
  const blocks: GNode[] = [];
  let inline: GNode[] = [];
  const flush = () => {
    if (inline.some((node) => /[^ ]/.test(node.text ?? ""))) blocks.push(para(inline));
    inline = [];
  };
  for (const child of Array.from(cell.childNodes)) {
    if (child.nodeType === 1 && BLOCK_TAGS.has((child as Element).tagName)) {
      flush();
      blockFrom(child, blocks, false);
    } else {
      appendInline(child, [], inline, true);
    }
  }
  flush();
  return blocks;
}

function inlineFrom(node: Node, marks: Mark[]): GNode[] {
  const out: GNode[] = [];
  for (const child of Array.from(node.childNodes)) appendInline(child, marks, out);
  return out;
}

function appendInline(node: Node, marks: Mark[], out: GNode[], collapseWhitespace = false): void {
  if (node.nodeType === 3) {
    const raw = node.textContent ?? "";
    const text = collapseWhitespace ? raw.replace(/[\r\n\t\f]/g, " ") : raw;
    if (text) out.push({ type: "text", text, ...(marks.length ? { marks } : {}) });
    return;
  }
  if (node.nodeType !== 1) return;
  const el = node as Element;
  if (dropElement(el)) return;
  const tag = el.tagName;
  if (tag === "BR") {
    out.push({ type: "text", text: "\n", ...(marks.length ? { marks } : {}) });
    return;
  }
  let next = marks;
  if (tag === "STRONG" || tag === "B") next = [...marks, { type: "bold" }];
  else if (tag === "EM" || tag === "I") next = [...marks, { type: "italic" }];
  else if (tag === "CODE") next = [...marks, { type: "code" }];
  else if (tag === "A") {
    const href = el.getAttribute("href");
    if (validLinkHref(href)) next = [...marks, { type: "link", attrs: { href } }];
  }
  for (const child of Array.from(el.childNodes)) appendInline(child, next, out, collapseWhitespace);
}
