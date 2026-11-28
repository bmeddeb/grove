import { test } from "node:test";
import assert from "node:assert/strict";
import { renderToString } from "react-dom/server";
import { GroveEditorView } from "./react.js";
import type { Envelope } from "./document.js";

const base: Envelope = {
  schema: "grove.document",
  schemaVersion: 1,
  content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "Hello" }] }] },
};

test("React wrapper renders the editor container", () => {
  const html = renderToString(<GroveEditorView doc={base} />);
  assert.ok(html.includes("grove-editor"));
});