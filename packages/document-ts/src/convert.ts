// Converters between the Grove envelope and the ProseMirror document. Round-trips
// are canonical-faithful: fromPM(toPM(env)) normalizes to the same snapshot/hash.
import { Node as PMNode } from "prosemirror-model";
import { groveSchema } from "./schema.js";
import { SCHEMA_NAME, SCHEMA_VERSION, type Envelope, type GNode, type Mark } from "./document.js";

export function toPM(env: Envelope): PMNode {
  return groveSchema.node("doc", { metadata: env.metadata }, (env.content.content ?? []).map(nodeToPM));
}

function nodeToPM(n: GNode): PMNode {
  if (n.type === "text") {
    const marks = (n.marks ?? []).map((m) =>
      groveSchema.marks[m.type].create(m.type === "link" ? { href: m.attrs?.href } : null),
    );
    return groveSchema.text(n.text ?? "", marks);
  }
  if (n.type === "bulletList") return groveSchema.node("bulletList", null, (n.content ?? []).map(nodeToPM));
  if (n.type === "orderedList")
    return groveSchema.node("orderedList", { start: n.attrs?.start ?? null }, (n.content ?? []).map(nodeToPM));
  if (n.type === "listItem") return groveSchema.node("listItem", null, (n.content ?? []).map(nodeToPM));
  const attrs =
    n.type === "heading" ? { id: n.attrs?.id, level: n.attrs?.level } : { id: n.attrs?.id };
  return groveSchema.node(n.type, attrs, (n.content ?? []).map(nodeToPM));
}

export function fromPM(doc: PMNode): Envelope {
  const env: Envelope = { schema: SCHEMA_NAME, schemaVersion: SCHEMA_VERSION, content: nodeFromPM(doc) };
  if (doc.attrs.metadata != null) env.metadata = doc.attrs.metadata;
  return env;
}

function nodeFromPM(n: PMNode): GNode {
  if (n.type.name === "text") {
    const g: GNode = { type: "text", text: n.text };
    if (n.marks.length)
      g.marks = n.marks.map((m) => {
        const mk: Mark = { type: m.type.name };
        if (m.type.name === "link") mk.attrs = { href: m.attrs.href };
        return mk;
      });
    return g;
  }
  const g: GNode = { type: n.type.name };
  if (n.type.name === "paragraph") g.attrs = { id: n.attrs.id };
  else if (n.type.name === "heading") g.attrs = { id: n.attrs.id, level: n.attrs.level };
  else if (n.type.name === "orderedList" && n.attrs.start != null) g.attrs = { start: n.attrs.start };
  if (n.childCount) {
    const kids: GNode[] = [];
    for (let i = 0; i < n.childCount; i++) kids.push(nodeFromPM(n.child(i)));
    g.content = kids;
  }
  return g;
}
