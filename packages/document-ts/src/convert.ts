// Converters between the Grove envelope and the ProseMirror document. The
// projection includes supported fields. Opaque v1 attributes stay in the
// original Grove envelope.
import { Node as PMNode } from "prosemirror-model";
import { groveSchema } from "./schema.js";
import { IMAGE_SCHEMA_VERSION, PAGE_SETUP_SCHEMA_VERSION, SCHEMA_NAME, SCHEMA_VERSION, TABLE_SCHEMA_VERSION, validSchemaVersion, validStoredLinkHref, validate, type Envelope, type GNode, type Mark } from "./document.js";

export function toPM(env: Envelope): PMNode {
  validate(env);
  return groveSchema.node("doc", {
    metadata: env.metadata, schemaVersion: env.schemaVersion, pageSetup: env.pageSetup && { ...env.pageSetup },
  }, (env.content.content ?? []).map(nodeToPM));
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
  if (n.type === "image") return groveSchema.node("image", {
    id: n.attrs?.id, assetId: n.attrs?.assetId, alt: n.attrs?.alt ?? "",
  });
  if (n.type === "listItem" || n.type === "tableRow" || n.type === "tableCell" || n.type === "tableHeader")
    return groveSchema.node(n.type, null, (n.content ?? []).map(nodeToPM));
  const attrs =
    n.type === "heading" ? { id: n.attrs?.id, level: n.attrs?.level } : { id: n.attrs?.id };
  return groveSchema.node(n.type, attrs, (n.content ?? []).map(nodeToPM));
}

export function pmSchemaVersion(doc: PMNode): number {
  const current = doc.attrs.schemaVersion;
  let version = validSchemaVersion(current) ? Number(current) : SCHEMA_VERSION;
  if (doc.attrs.pageSetup != null) version = PAGE_SETUP_SCHEMA_VERSION;
  doc.forEach((node) => {
    if (node.type.name === "image") version = Math.max(version, IMAGE_SCHEMA_VERSION);
    else if (node.type.name === "table") version = Math.max(version, TABLE_SCHEMA_VERSION);
  });
  return version;
}

export function fromPM(doc: PMNode): Envelope {
  const env: Envelope = { schema: SCHEMA_NAME, schemaVersion: pmSchemaVersion(doc), content: nodeFromPM(doc) };
  if (doc.attrs.metadata != null) env.metadata = doc.attrs.metadata;
  if (doc.attrs.pageSetup != null) env.pageSetup = { ...doc.attrs.pageSetup };
  return env;
}

function nodeFromPM(n: PMNode): GNode {
  if (n.type.name === "text") {
    const g: GNode = { type: "text", text: n.text };
    const marks: Mark[] = [];
    for (const m of n.marks) {
      const type = m.type.name;
      if (type === "link") {
        const href = m.attrs.href;
        if (validStoredLinkHref(href)) marks.push({ type, attrs: { href } });
      } else if (type === "bold" || type === "italic" || type === "code") {
        marks.push({ type });
      }
    }
    if (marks.length) g.marks = marks;
    return g;
  }
  const g: GNode = { type: n.type.name };
  if (n.type.name === "paragraph" || n.type.name === "table") g.attrs = { id: n.attrs.id };
  else if (n.type.name === "heading") g.attrs = { id: n.attrs.id, level: n.attrs.level };
  else if (n.type.name === "orderedList" && n.attrs.start != null) g.attrs = { start: n.attrs.start };
  else if (n.type.name === "image") {
    const { id, assetId, alt } = n.attrs;
    g.attrs = { id, assetId, ...(alt ? { alt } : {}) };
  }
  if (n.childCount) {
    const kids: GNode[] = [];
    for (let i = 0; i < n.childCount; i++) kids.push(nodeFromPM(n.child(i)));
    g.content = kids;
  }
  return g;
}
