// ProseMirror schema mirroring the Grove node/mark contract. ProseMirror is the
// browser editing substrate; the Grove core remains the authoritative semantics.
import { Schema } from "prosemirror-model";
import { SCHEMA_VERSION, validLinkHref } from "./document.js";

export const groveSchema = new Schema({
  nodes: {
    doc: { content: "(block | table | image)*", attrs: {
      metadata: { default: null },
      schemaVersion: { default: SCHEMA_VERSION },
      pageSetup: { default: null },
    } },
    paragraph: {
      content: "inline*",
      group: "block",
      attrs: { id: { default: "" } },
      toDOM: (n) => ["p", { "data-id": typeof n.attrs.id === "string" ? n.attrs.id : "" }, 0],
    },
    heading: {
      content: "inline*",
      group: "block",
      attrs: { id: { default: "" }, level: { default: 1 } },
      toDOM: (n) => {
        const { id, level } = n.attrs;
        const tag = Number.isInteger(level) && level >= 1 && level <= 6 ? "h" + level : "h1";
        return [tag, { "data-id": typeof id === "string" ? id : "" }, 0];
      },
    },
    bulletList: { content: "listItem+", group: "block", toDOM: () => ["ul", 0] },
    orderedList: {
      content: "listItem+",
      group: "block",
      attrs: { start: { default: null } },
      toDOM: (n) => {
        const start = n.attrs.start;
        return ["ol", Number.isInteger(start) && start >= 0 ? { start } : {}, 0];
      },
    },
    listItem: { content: "block+", toDOM: () => ["li", 0] },
    table: {
      content: "tableRow+",
      isolating: true,
      attrs: { id: { default: "" } },
      toDOM: (n) => ["table", { "data-id": typeof n.attrs.id === "string" ? n.attrs.id : "" }, ["tbody", 0]],
    },
    tableRow: { content: "(tableCell | tableHeader)+", toDOM: () => ["tr", 0] },
    tableCell: { content: "block+", isolating: true, toDOM: () => ["td", 0] },
    tableHeader: { content: "block+", isolating: true, toDOM: () => ["th", 0] },
    image: {
      atom: true,
      attrs: { id: {}, assetId: {}, alt: { default: "" } },
      toDOM: (n) => ["figure", { class: "grove-doc-image", "data-id": n.attrs.id }, n.attrs.alt || "Image unavailable"],
    },
    text: { group: "inline" },
  },
  marks: {
    bold: { toDOM: () => ["strong", 0] },
    italic: { toDOM: () => ["em", 0] },
    code: { toDOM: () => ["code", 0] },
    link: {
      attrs: { href: {} },
      parseDOM: [{
        tag: "a[href]",
        namespace: "http://www.w3.org/1999/xhtml",
        getAttrs: (el) => {
          const href = el.getAttribute("href");
          return validLinkHref(href) ? { href } : false;
        },
      }],
      // Keep historical link attributes in the model while rendering their
      // text without an active link when they fall outside the current policy.
      toDOM: (m) => validLinkHref(m.attrs.href) ? ["a", { href: m.attrs.href }, 0] : ["span", 0],
    },
  },
});
