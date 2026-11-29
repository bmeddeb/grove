import "./domsetup.js";
import { test } from "node:test";
import assert from "node:assert/strict";
import { TextSelection } from "prosemirror-state";
import { splitBlock } from "prosemirror-commands";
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

test("toolbar bold toggles only the selected range", () => {
  const editor = createGroveEditor({ doc: base });
  // Select "el" (positions 2..4) within "Hello"; inline actions must target the
  // selection, not the whole block.
  editor.state = editor.state.apply(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 2, 4)));
  const container = document.createElement("div");
  const toolbar = createToolbar(editor, container);
  toolbar.buttons.get("bold")!.click();
  const inline = editor.getEnvelope().content.content![0].content!;
  const boldText = inline.filter((n) => n.marks?.some((m) => m.type === "bold")).map((n) => n.text).join("");
  const plainText = inline.filter((n) => !n.marks?.some((m) => m.type === "bold")).map((n) => n.text).join("");
  assert.equal(boldText, "el");
  assert.equal(plainText, "Hlo");
  // Re-select the same range and toggle bold back off.
  editor.state = editor.state.apply(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 2, 4)));
  toolbar.buttons.get("bold")!.click();
  const after = editor.getEnvelope().content.content![0].content!;
  assert.ok(!after.some((n) => n.marks?.some((m) => m.type === "bold")));
  assert.equal(after.map((n) => n.text).join(""), "Hello");
  toolbar.destroy();
});

test("inline toolbar range uses code-point offsets with emoji", () => {
  const doc: Envelope = {
    schema: "grove.document", schemaVersion: 1,
    content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "a🌱bc" }] }] },
  };
  const editor = createGroveEditor({ doc });
  // "a🌱bc": code points a(0) 🌱(1) b(2) c(3). Select "b" (code point 2..3).
  // PM positions: a=1..2, 🌱=2..4 (surrogate pair), b=4..5, c=5..6.
  editor.state = editor.state.apply(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 4, 5)));
  const t = editor.selectionRangeTarget();
  assert.deepEqual(t, { nodeId: "p1", from: 2, to: 3 });
  const container = document.createElement("div");
  const toolbar = createToolbar(editor, container);
  toolbar.buttons.get("bold")!.click();
  const inline = editor.getEnvelope().content.content![0].content!;
  const boldText = inline.filter((n) => n.marks?.some((m) => m.type === "bold")).map((n) => n.text).join("");
  assert.equal(boldText, "b");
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

test("native Enter/split keeps the original block ID and assigns a unique new ID", () => {
  const editor = createGroveEditor({ doc: base });
  // Place the cursor mid-paragraph, then run the native split (Enter) command
  // through the editor's native dispatch path.
  const pos = 3; // inside "Hello"
  const sel = TextSelection.create(editor.state.doc, pos);
  editor.state = editor.state.apply(editor.state.tr.setSelection(sel));
  splitBlock(editor.state, (tr) => (editor as any).dispatchNative(tr));
  const blocks = editor.getEnvelope().content.content!;
  assert.equal(blocks.length, 2);
  const ids = blocks.map((b) => b.attrs!.id);
  assert.equal(ids[0], "p1", "original block keeps its stable ID");
  assert.ok(ids[1] && ids[1] !== "p1", "split block gets a fresh unique ID");
  assert.equal(new Set(ids).size, 2, "no duplicate IDs");
});

test("selection-only transactions preserve metadata and never trigger a save", () => {
  const doc: Envelope = {
    schema: "grove.document", schemaVersion: 1, metadata: { locale: "en-US" },
    content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "Hello" }] }] },
  };
  let saves = 0;
  const editor = createGroveEditor({ doc, onChange: () => { saves++; } });
  (editor as any).dispatchNative(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 3)));
  assert.equal(saves, 0, "selection-only change must not save");
  assert.equal(editor.getEnvelope().metadata?.locale, "en-US");
  (editor as any).dispatchNative(editor.state.tr.insertText("!", 6));
  assert.equal(saves, 1, "content edit saves once");
  assert.equal(editor.getEnvelope().metadata?.locale, "en-US", "metadata survives edits");
  assert.equal(editor.getEnvelope().content.content![0].content!.map((n) => n.text).join(""), "Hello!");
});

function firePaste(editor: ReturnType<typeof createGroveEditor>, html: string, text: string): void {
  const event: any = new (globalThis as any).window.Event("paste", { bubbles: true, cancelable: true });
  event.clipboardData = {
    getData: (type: string) => (type === "text/html" ? html : type === "text/plain" ? text : ""),
  };
  editor.view!.dom.dispatchEvent(event);
}

test("native clipboard paste routes through the Grove sanitizer", () => {
  const element = document.body.appendChild(document.createElement("div"));
  const editor = createGroveEditor({ doc: base, element });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 1)));
  firePaste(editor, `<p>Hi <strong>bold</strong><script>alert(1)</script><a href="https://x.com">link</a> <a href="javascript:alert(1)">bad</a></p>`, "");
  const env = editor.getEnvelope();
  assert.ok(!JSON.stringify(env).includes("alert"), "script content stripped");
  const inline: any[] = [];
  for (const b of env.content.content!) for (const n of b.content ?? []) inline.push(n);
  assert.ok(inline.some((n) => n.text === "bold" && n.marks?.some((m: any) => m.type === "bold")), "bold survives");
  assert.ok(inline.some((n) => n.text === "link" && n.marks?.some((m: any) => m.type === "link" && m.attrs?.href === "https://x.com")), "safe link survives");
  const bad = inline.find((n) => (n.text ?? "").includes("bad"));
  assert.ok(bad && !bad.marks?.some((m: any) => m.type === "link"), "javascript link stripped");
  editor.destroy();
  element.remove();
});

test("native plain-text paste still works", () => {
  const element = document.body.appendChild(document.createElement("div"));
  const editor = createGroveEditor({ doc: base, element });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 1)));
  firePaste(editor, "", "plain text");
  const text = editor.getEnvelope().content.content!
    .map((b) => (b.content ?? []).map((n) => n.text ?? "").join("")).join("");
  assert.ok(text.includes("plain text"));
  editor.destroy();
  element.remove();
});