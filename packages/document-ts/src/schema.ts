// ProseMirror schema mirroring the Grove node/mark contract. ProseMirror is the
// browser editing substrate; the Grove core remains the authoritative semantics.
import { Schema } from "prosemirror-model";

export const groveSchema = new Schema({
  nodes: {
    doc: { content: "block*", attrs: { metadata: { default: null } } },
    paragraph: {
      content: "inline*",
      group: "block",
      attrs: { id: { default: "" } },
      toDOM: (n) => ["p", { "data-id": n.attrs.id }, 0],
    },
    heading: {
      content: "inline*",
      group: "block",
      attrs: { id: { default: "" }, level: { default: 1 } },
      toDOM: (n) => ["h" + n.attrs.level, { "data-id": n.attrs.id }, 0],
    },
    bulletList: { content: "listItem+", group: "block", toDOM: () => ["ul", 0] },
    orderedList: {
      content: "listItem+",
      group: "block",
      attrs: { start: { default: null } },
      toDOM: (n) => ["ol", n.attrs.start ? { start: n.attrs.start } : {}, 0],
    },
    listItem: { content: "block+", toDOM: () => ["li", 0] },
    text: { group: "inline" },
  },
  marks: {
    bold: { toDOM: () => ["strong", 0] },
    italic: { toDOM: () => ["em", 0] },
    code: { toDOM: () => ["code", 0] },
    link: { attrs: { href: {} }, toDOM: (m) => ["a", { href: m.attrs.href }, 0] },
  },
});
