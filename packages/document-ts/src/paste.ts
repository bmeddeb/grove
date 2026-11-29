// Sanitizing clipboard conversion: pasted HTML/plain text becomes Grove nodes via
// a strict tag/mark allowlist (Phase 0 content-safety rules). No scripts, styles,
// or unknown tags survive.
import { validLinkHref, type GNode, type Mark } from "./document.js";

let idCounter = 0;
const newId = () =>
  (globalThis.crypto?.randomUUID?.() ?? `paste-${++idCounter}`) as string;

const HTML_NAMESPACE = "http://www.w3.org/1999/xhtml";
const BLOCK_TAGS = new Set(["P", "H1", "H2", "H3", "H4", "H5", "H6", "UL", "OL", "DIV"]);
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

function blockFrom(node: Node, out: GNode[]): void {
  if (node.nodeType === 3) {
    const text = node.textContent ?? "";
    if (text.trim()) out.push(para([{ type: "text", text }]));
    return;
  }
  if (node.nodeType !== 1) return;
  const el = node as Element;
  const tag = el.tagName;
  if (dropElement(el)) return;
  if (tag === "UL" || tag === "OL") {
    const items: GNode[] = [];
    for (const li of Array.from(el.children)) {
      if (dropElement(li) || li.tagName !== "LI") continue;
      const blocks: GNode[] = [];
      for (const c of Array.from(li.childNodes)) blockFrom(c, blocks);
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
      for (const c of Array.from(el.childNodes)) blockFrom(c, out);
    } else {
      out.push(para(inlineFrom(el, [])));
    }
    return;
  }
  // Keep projected inline nodes and transparent wrappers inside a paragraph.
  const inline: GNode[] = [];
  appendInline(el, [], inline);
  if (inline.length) out.push(para(inline));
}

const para = (content: GNode[]): GNode => ({ type: "paragraph", attrs: { id: newId() }, content });

function inlineFrom(node: Node, marks: Mark[]): GNode[] {
  const out: GNode[] = [];
  for (const child of Array.from(node.childNodes)) appendInline(child, marks, out);
  return out;
}

function appendInline(node: Node, marks: Mark[], out: GNode[]): void {
  if (node.nodeType === 3) {
    const text = node.textContent ?? "";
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
  for (const child of Array.from(el.childNodes)) appendInline(child, next, out);
}
