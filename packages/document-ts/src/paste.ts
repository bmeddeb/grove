// Sanitizing clipboard conversion: pasted HTML/plain text becomes Grove nodes via
// a strict tag/mark allowlist (Phase 0 content-safety rules). No scripts, styles,
// or unknown tags survive.
import { validLinkHref, type GNode, type Mark } from "./document.js";

let idCounter = 0;
const newId = () =>
  (globalThis.crypto?.randomUUID?.() ?? `paste-${++idCounter}`) as string;

const BLOCK_TAGS = new Set(["P", "H1", "H2", "H3", "H4", "H5", "H6", "UL", "OL", "DIV"]);
const DROP_TAGS = new Set(["SCRIPT", "STYLE", "IFRAME", "OBJECT", "EMBED", "LINK", "META", "TEMPLATE"]);

export function plainTextNodes(text: string): GNode[] {
  return text.split(/\r?\n/).map((line) => ({
    type: "paragraph",
    attrs: { id: newId() },
    content: line ? [{ type: "text", text: line }] : [],
  }));
}

export function sanitizeHTML(html: string): GNode[] {
  const doc = new DOMParser().parseFromString(html, "text/html");
  const out: GNode[] = [];
  for (const child of Array.from(doc.body.childNodes)) blockFrom(child, out);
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
  if (DROP_TAGS.has(tag)) return;
  if (tag === "UL" || tag === "OL") {
    const items: GNode[] = [];
    for (const li of Array.from(el.children)) {
      if (li.tagName !== "LI") continue;
      const blocks: GNode[] = [];
      for (const c of Array.from(li.childNodes)) blockFrom(c, blocks);
      if (!blocks.length) blocks.push(para(inlineFrom(li, [])));
      items.push({ type: "listItem", content: blocks });
    }
    if (items.length) out.push({ type: tag === "UL" ? "bulletList" : "orderedList", content: items });
    return;
  }
  if (/^H[1-6]$/.test(tag)) {
    out.push({ type: "heading", attrs: { id: newId(), level: Number(tag[1]) }, content: inlineFrom(el, []) });
    return;
  }
  if (BLOCK_TAGS.has(tag)) {
    // A container may hold nested blocks or inline content.
    const hasBlockChild = Array.from(el.children).some((c) => BLOCK_TAGS.has(c.tagName) || c.tagName === "UL" || c.tagName === "OL" || /^H[1-6]$/.test(c.tagName));
    if (hasBlockChild) {
      for (const c of Array.from(el.childNodes)) blockFrom(c, out);
    } else {
      out.push(para(inlineFrom(el, [])));
    }
    return;
  }
  // Inline-only or unknown element: keep its sanitized text as a paragraph.
  const inline = inlineFrom(el, []);
  if (inline.length) out.push(para(inline));
}

const para = (content: GNode[]): GNode => ({ type: "paragraph", attrs: { id: newId() }, content });

function inlineFrom(node: Node, marks: Mark[]): GNode[] {
  const out: GNode[] = [];
  for (const child of Array.from(node.childNodes)) {
    if (child.nodeType === 3) {
      const text = child.textContent ?? "";
      if (text) out.push({ type: "text", text, ...(marks.length ? { marks } : {}) });
      continue;
    }
    if (child.nodeType !== 1) continue;
    const el = child as Element;
    const tag = el.tagName;
    if (DROP_TAGS.has(tag)) continue;
    if (tag === "BR") {
      out.push({ type: "text", text: "\n", ...(marks.length ? { marks } : {}) });
      continue;
    }
    let next = marks;
    if (tag === "STRONG" || tag === "B") next = [...marks, { type: "bold" }];
    else if (tag === "EM" || tag === "I") next = [...marks, { type: "italic" }];
    else if (tag === "CODE") next = [...marks, { type: "code" }];
    else if (tag === "A") {
      const href = el.getAttribute("href") ?? "";
      if (validLinkHref(href)) next = [...marks, { type: "link", attrs: { href } }];
    }
    // Unknown tags (script/style/etc.) contribute only their sanitized text.
    out.push(...inlineFrom(el, next));
  }
  return out;
}