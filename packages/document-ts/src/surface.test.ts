import "./domsetup.js";
import { test } from "node:test";
import assert from "node:assert/strict";
import { createGroveEditor } from "./editor.js";
import { createToolbar } from "./toolbar.js";
import { injectGroveStyles, groveCSS } from "./styles.js";
import { sanitizeHTML } from "./paste.js";
import type { Envelope, GrovePlugin } from "./index.js";

const base: Envelope = {
  schema: "grove.document",
  schemaVersion: 1,
  content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "Hello" }] }] },
};

test("toolbar bold toggles the selected block", () => {
  const editor = createGroveEditor({ doc: base });
  const container = document.createElement("div");
  const toolbar = createToolbar(editor, container);
  toolbar.buttons.get("bold")!.click();
  const marks = editor.getEnvelope().content.content![0].content![0].marks;
  assert.ok(marks?.some((m) => m.type === "bold"));
  toolbar.buttons.get("bold")!.click();
  const after = editor.getEnvelope().content.content![0].content![0].marks;
  assert.ok(!after?.some((m) => m.type === "bold"));
  toolbar.destroy();
});

test("paste sanitizes: drops scripts, keeps allowlisted marks and safe links", () => {
  const nodes = sanitizeHTML(
    `<p>Hi <strong>bold</strong> <script>alert(1)</script><a href="https://x.com">link</a> <a href="javascript:alert(1)">bad</a></p>`,
  );
  assert.equal(nodes.length, 1);
  const inline = nodes[0].content!;
  const all = inline.map((n) => n.text ?? "").join("");
  assert.ok(!all.includes("alert"));
  assert.ok(inline.some((n) => n.text === "bold" && n.marks?.some((m) => m.type === "bold")));
  assert.ok(inline.some((n) => n.text === "link" && n.marks?.some((m) => m.type === "link" && m.attrs?.href === "https://x.com")));
  const bad = inline.find((n) => n.text === "bad");
  assert.ok(bad && !bad.marks?.some((m) => m.type === "link"));
});

test("styles inject once", () => {
  injectGroveStyles(document);
  injectGroveStyles(document);
  const el = document.getElementById("grove-styles");
  assert.ok(el);
  assert.equal(el!.textContent, groveCSS);
});

test("plugins contribute toolbar items and chrome", () => {
  const editor = createGroveEditor({ doc: base });
  const container = document.createElement("div");
  let ran = false;
  const plugin: GrovePlugin = {
    id: "test",
    toolbarItems: [{ id: "custom", label: "Custom", run: () => { ran = true; } }],
    chrome: (c) => c.appendChild(document.createElement("span")),
  };
  const toolbar = createToolbar(editor, container, { plugins: [plugin] });
  toolbar.buttons.get("custom")!.click();
  assert.ok(ran);
  assert.equal(container.querySelectorAll("span").length, 1);
  toolbar.destroy();
});