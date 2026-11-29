import "./domsetup.js";
import { test } from "node:test";
import assert from "node:assert/strict";
import { DOMParser as PMDOMParser, DOMSerializer } from "prosemirror-model";
import { NodeSelection, TextSelection } from "prosemirror-state";
import { splitBlock } from "prosemirror-commands";
import { createGroveEditor } from "./editor.js";
import { fromPM, toPM } from "./convert.js";
import { apply, canonicalJSON, defaultPageSetup, findBlock, IMAGE_SCHEMA_VERSION, PAGE_SETUP_SCHEMA_VERSION, TABLE_SCHEMA_VERSION, validate, validLinkHref } from "./document.js";
import { groveSchema } from "./schema.js";
import { createToolbar } from "./toolbar.js";
import { injectGroveStyles, groveCSS } from "./styles.js";
import { sanitizeHTML } from "./paste.js";
import type { Envelope, GrovePlugin } from "./index.js";

const base: Envelope = {
  schema: "grove.document",
  schemaVersion: 1,
  content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "Hello" }] }] },
};

test("page setup previews the paper and running text while preserving body editing and undo", (t) => {
  const host = document.body.appendChild(document.createElement("div"));
  const editor = createGroveEditor({ doc: base, element: host });
  t.after(() => { editor.destroy(); host.remove(); });
  editor.view!.setProps({ handleScrollToSelection: () => true });
  const setup = { ...defaultPageSetup(), widthTwips: 15840, heightTwips: 12240, header: "<strong>Heading</strong>\r\nSecond line", footer: "Footer" };
  const position = 3;
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, position)));
  editor.view!.focus();

  const saved = editor.setPageSetup(setup);
  assert.equal(saved.schemaVersion, PAGE_SETUP_SCHEMA_VERSION);
  assert.equal(saved.pageSetup?.header, "<strong>Heading</strong>\nSecond line");
  assert.equal(host.querySelector<HTMLElement>(".grove-page-preview")?.style.width, "792pt");
  assert.equal(host.querySelector<HTMLElement>(".grove-page-preview")?.style.minHeight, "612pt");
  assert.equal(host.querySelector<HTMLElement>(".grove-page-header")?.style.minHeight, "72pt");
  assert.equal(host.querySelector(".grove-page-header")?.textContent, "<strong>Heading</strong>\nSecond line");
  assert.equal(host.querySelector(".grove-page-footer")?.textContent, "Footer");
  assert.equal(host.querySelector(".grove-page-header strong"), null);
  assert.equal(editor.state.selection.from, position);
  assert.equal(document.activeElement, editor.view!.dom);
  assert.equal(canonicalJSON(fromPM(toPM(saved))), canonicalJSON(saved));

  editor.undo();
  assert.equal(editor.getEnvelope().pageSetup, undefined);
  assert.equal(host.querySelector(".grove-page-preview"), null);
  assert.equal(editor.getEnvelope().schemaVersion, PAGE_SETUP_SCHEMA_VERSION);
  editor.redo();
  assert.deepEqual(editor.getEnvelope().pageSetup, saved.pageSetup);
  editor.view!.dispatch(editor.state.tr.insertText("Hi ", 1));
  assert.equal(host.querySelector(".ProseMirror")?.textContent, "Hi Hello");
  assert.deepEqual(editor.getEnvelope().pageSetup, saved.pageSetup);
  assert.equal(editor.insertImage("asset-1").schemaVersion, PAGE_SETUP_SCHEMA_VERSION);
  assert.equal(editor.insertTable(1, 1).schemaVersion, PAGE_SETUP_SCHEMA_VERSION);
});

test("page setup form submits intentional changes and keeps a draft when its opening setup changed", (t) => {
  const host = document.body.appendChild(document.createElement("div"));
  const editor = createGroveEditor({ doc: base, element: host });
  const container = document.body.appendChild(document.createElement("div"));
  const toolbar = createToolbar(editor, container);
  t.after(() => { toolbar.destroy(); editor.destroy(); host.remove(); container.remove(); });
  const form = container.querySelector(".grove-page-setup") as HTMLFormElement;
  const formOpen = toolbar.buttons.get("page-setup")!;
  const submit = () => form.dispatchEvent(new document.defaultView!.Event("submit", { bubbles: true, cancelable: true }));
  const editHeader = () => form.querySelectorAll("textarea")[0];

  formOpen.click();
  assert.equal(form.hidden, false);
  submit();
  assert.equal(form.hidden, true);
  assert.deepEqual(editor.getEnvelope(), base);

  formOpen.click();
  const [paper, orientation] = form.querySelectorAll("select");
  paper.value = "a4";
  orientation.value = "landscape";
  form.querySelectorAll("input")[0].value = "0.5";
  editHeader().value = "First header";
  submit();
  assert.deepEqual(editor.getEnvelope().pageSetup, {
    widthTwips: 16838, heightTwips: 11906,
    marginTopTwips: 720, marginRightTwips: 1440, marginBottomTwips: 1440, marginLeftTwips: 1440,
    header: "First header",
  });

  formOpen.click();
  const current = editor.getEnvelope();
  editor.reset({ ...current, pageSetup: { ...current.pageSetup!, header: "Peer header" } });
  submit();
  assert.equal(form.hidden, true);
  assert.equal(editor.getEnvelope().pageSetup?.header, "Peer header");

  formOpen.click();
  editHeader().value = "Local draft";
  editor.reset({ ...current, pageSetup: { ...current.pageSetup!, header: "Latest header" } });
  submit();
  assert.equal(form.hidden, false);
  assert.match(form.querySelector("[role=alert]")?.textContent ?? "", /Page setup changed/);
  assert.equal(editHeader().value, "Local draft");
  assert.equal(editor.getEnvelope().pageSetup?.header, "Latest header");
});

test("inserts, renders and removes an image while retaining schema v3", async () => {
  const host = document.createElement("div");
  const alt = "Cafe\u0301 a" + "\u0301".repeat(31);
  const editor = createGroveEditor({
    doc: base, element: host,
    resolveImage: (id) => `https://grove.test/images/${id}`,
  });
  try {
    const inserted = editor.insertImage("illustration-1", alt);
    await Promise.resolve();
    assert.equal(inserted.schemaVersion, IMAGE_SCHEMA_VERSION);
    const node = inserted.content.content![1];
    assert.equal(node.type, "image");
    assert.deepEqual(node.attrs, { id: node.attrs!.id, assetId: "illustration-1", alt });
    assert.equal(host.querySelector("img")?.src, "https://grove.test/images/illustration-1");
    assert.equal(host.querySelector("img")?.alt, alt);
    assert.ok(editor.state.selection instanceof NodeSelection);
    assert.equal(canonicalJSON(fromPM(toPM(inserted))), canonicalJSON(inserted));

    editor.view!.dispatch(editor.state.tr.insertText("A ", 1));
    assert.equal(findBlock(editor.getEnvelope(), "p1")?.content?.[0].text, "A Hello");
    assert.equal(editor.getEnvelope().schemaVersion, IMAGE_SCHEMA_VERSION);
    editor.view!.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, editor.state.doc.child(0).nodeSize)));
    editor.removeSelectedImage();
    assert.equal(host.querySelector(".grove-doc-image"), null);
    assert.equal(editor.getEnvelope().schemaVersion, IMAGE_SCHEMA_VERSION);
    assert.equal(fromPM(editor.state.doc).schemaVersion, IMAGE_SCHEMA_VERSION);
    assert.equal(editor.insertTable(1, 1).schemaVersion, IMAGE_SCHEMA_VERSION);
  } finally {
    editor.destroy();
  }
});

test("image views disallow unsafe sources and ignore an aborted resolver", async () => {
  const host = document.createElement("div");
  let signal: AbortSignal | undefined;
  let finish!: (src: string) => void;
  const pending = new Promise<string>((resolve) => { finish = resolve; });
  const editor = createGroveEditor({
    doc: base, element: host,
    resolveImage: (assetId, request) => {
      if (assetId === "unsafe") return "javascript:alert(1)";
      signal = request;
      return pending;
    },
  });
  try {
    const alt = "<img src='https://outside.example/image.png'>";
    editor.insertImage("unsafe", alt);
    await Promise.resolve();
    assert.equal(host.querySelector("img"), null);
    assert.equal(host.querySelector(".grove-doc-image")?.textContent, alt);
    editor.removeSelectedImage();
    editor.insertImage("delayed");
    assert.equal(signal?.aborted, false);
    editor.removeSelectedImage();
    assert.equal(signal?.aborted, true);
    finish("https://grove.test/images/delayed");
    await pending;
    assert.equal(host.querySelector(".grove-doc-image"), null);

    editor.paste('<img src="https://outside.example/image.png" data-asset-id="injected">', null);
    assert.equal(host.querySelector("img"), null);
    assert.equal(editor.getEnvelope().content.content?.some((node) => node.type === "image"), false);
  } finally {
    editor.destroy();
  }
});

test("table toolbar creates editable cells and removes a table without reverting v2", () => {
  const host = document.createElement("div");
  const editor = createGroveEditor({ doc: base, element: host });
  const toolbar = createToolbar(editor, document.createElement("div"));
  try {
    toolbar.buttons.get("insert-table")!.click();
    const inserted = editor.getEnvelope();
    const table = inserted.content.content![1];
    assert.equal(inserted.schemaVersion, TABLE_SCHEMA_VERSION);
    assert.equal(base.schemaVersion, 1);
    assert.equal(table.type, "table");
    assert.equal(host.querySelectorAll("table > tbody > tr > td").length, 4);
    const cellId = `${table.attrs!.id}:1`;
    assert.equal(editor.selectionBlockTarget()?.nodeId, cellId);

    editor.view!.dispatch(editor.state.tr.insertText("🙂"));
    assert.equal(findBlock(editor.getEnvelope(), cellId)?.content?.[0].text, "🙂");
    assert.equal(host.querySelector("td")?.textContent, "🙂");
    assert.equal(canonicalJSON(fromPM(toPM(editor.getEnvelope()))), canonicalJSON(editor.getEnvelope()));

    toolbar.buttons.get("remove-table")!.click();
    assert.equal(editor.getEnvelope().schemaVersion, TABLE_SCHEMA_VERSION);
    assert.equal(fromPM(editor.state.doc).schemaVersion, TABLE_SCHEMA_VERSION);
    assert.equal(host.querySelector("table"), null);
    assert.equal(host.textContent, "Hello");
  } finally {
    toolbar.destroy();
    editor.destroy();
  }
});

test("table clipboard projection preserves headers and safe formatting", () => {
  const host = document.createElement("div");
  const editor = createGroveEditor({ doc: base, element: host });
  try {
    editor.paste(
      '<figure><table id="external"><thead><tr><th class="external">Name</th><th>Link</th></tr></thead>'
      + '<tbody><tr><td>A <em>label</em></td><td><a href="https://grove.test">Grove</a>'
      + '<script>hidden()</script></td></tr><tr><td><br></td><td></td></tr></tbody></table></figure>',
      null,
    );
    const pasted = editor.getEnvelope();
    const table = pasted.content.content![1];
    assert.equal(pasted.schemaVersion, TABLE_SCHEMA_VERSION);
    assert.equal(fromPM(editor.state.doc).schemaVersion, TABLE_SCHEMA_VERSION);
    assert.equal(table.type, "table");
    assert.notEqual(table.attrs!.id, "external");
    assert.deepEqual(Object.keys(table.attrs!), ["id"]);
    assert.equal(host.querySelector("th")?.textContent, "Name");
    assert.equal(host.querySelector("th")?.hasAttribute("class"), false);
    assert.equal(host.querySelector("td em")?.textContent, "label");
    assert.equal(host.querySelector("td a")?.getAttribute("href"), "https://grove.test");
    assert.equal(host.querySelector("script"), null);
    assert.equal(table.content![2].content![0].content![0].content![0].text, "\n");
    validate(pasted);
  } finally {
    editor.destroy();
  }
});

test("table clipboard fallback keeps cell text and rejects unsupported spans and nested tables", () => {
  const span = sanitizeHTML('<table><caption>Title</caption><tr><td colspan="2">A</td></tr><tr><td>B</td><td>C</td></tr></table>');
  assert.deepEqual(span.map((block) => [block.type, block.content?.[0]?.text]), [
    ["paragraph", "Title"], ["paragraph", "A"], ["paragraph", "B"], ["paragraph", "C"],
  ]);
  const nested = sanitizeHTML('<table><tr><td>Outer<table><tr><td>Inner</td></tr></table></td></tr></table>');
  const cell = nested[0].content![0].content![0];
  assert.deepEqual(cell.content!.map((block) => [block.type, block.content?.[0]?.text]), [
    ["paragraph", "Outer"], ["paragraph", "Inner"],
  ]);
});

test("table validation rejects ragged cells and v1 tables", () => {
  const table = apply(base, {
    type: "document.insertTable", target: { nodeId: "p1", from: 0, to: 0 },
    newId: "table-id", rows: 2, cols: 2,
  });
  assert.throws(() => validate({ ...table, schemaVersion: 1 }), { code: "unknown_node" });
  table.content.content![1].content![1].content!.pop();
  assert.throws(() => validate(table), { code: "invalid_schema" });
});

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

test("clipboard projects only supported HTML content and attributes", () => {
  const nodes = sanitizeHTML([
    '<title>document metadata</title>',
    '<a href="HTTPS://grove.test/ref" title="private">reference</a>',
    '<div><span class="opaque">label</span><svg><text>foreign text</text></svg>',
    '<template><p>template text</p></template>',
    '<a href="https:old.example/ref">legacy</a>',
    '<a href="https://grove.test/a&#9;b">control</a></div>',
    '<ol start="0" title="private"><li>first</li></ol>',
  ].join(""));
  assert.equal(nodes.length, 3);
  assert.deepEqual(nodes[0].content, [
    { type: "text", text: "reference", marks: [{ type: "link", attrs: { href: "HTTPS://grove.test/ref" } }] },
  ]);
  assert.deepEqual(nodes[1].content, [
    { type: "text", text: "label" },
    { type: "text", text: "legacy" },
    { type: "text", text: "control" },
  ]);
  assert.deepEqual(nodes[2].attrs, { start: 0 });
});

test("legacy link attributes still validate and render as inert styled text", () => {
  const legacy = structuredClone(base);
  const block = legacy.content.content![0];
  block.content![0].marks = [
    { type: "bold" },
    { type: "link", attrs: { href: "https:old.example/ref" } },
  ];
  validate(legacy);
  assert.equal(canonicalJSON(fromPM(toPM(legacy))), canonicalJSON(legacy));
  block.attrs!.class = "opaque";
  block.content![0].marks[1].attrs!.title = "private";
  const original = canonicalJSON(legacy);
  const element = document.body.appendChild(document.createElement("div"));
  const editor = createGroveEditor({ doc: legacy, element });
  try {
    assert.equal(editor.getEnvelope(), legacy);
    assert.equal(element.querySelector("strong")?.textContent, "Hello");
    assert.equal(element.querySelector("a"), null);
    assert.equal(element.querySelector("p")?.getAttribute("class"), null);
    assert.equal(element.querySelector("[title]"), null);
    assert.equal(canonicalJSON(legacy), original);
    editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 2)));
    assert.equal(editor.getEnvelope(), legacy);

    const invalid = structuredClone(legacy);
    invalid.content.content![0].content![0].marks![1].attrs!.href = "file:///notes.txt";
    assert.throws(() => editor.reset(invalid), { code: "unknown_mark" });
    assert.equal(editor.getEnvelope(), legacy);
    assert.equal(element.querySelector("strong")?.textContent, "Hello");
    const read = editor.apply({ type: "document.read", target: { nodeId: "p1", from: 0, to: 0 } });
    assert.equal(canonicalJSON(read), original);
  } finally {
    editor.destroy();
    element.remove();
  }
});

test("new link commands accept declared schemes and reject legacy or control-bearing hrefs", () => {
  const target = { nodeId: "p1", from: 0, to: 5 };
  for (const href of ["HtTp://grove.test", "hTTps://grove.test/ref", "MAILTO:team@grove.test"]) {
    const next = apply(base, { type: "document.setLink", target, href });
    assert.deepEqual(next.content.content![0].content![0].marks, [{ type: "link", attrs: { href } }]);
  }
  for (const href of ["https:old.example/ref", "https://grove.test/a\u0009b", "mailto:team@grove.test\u007f", "file:///notes.txt"]) {
    assert.throws(() => apply(base, { type: "document.setLink", target, href }), { code: "invalid_command" });
  }
  assert.equal(validLinkHref(["https://grove.test"]), false);
  const invalid = structuredClone(base);
  invalid.content.content![0].attrs!.id = 12;
  assert.throws(() => toPM(invalid), { code: "invalid_schema" });
});

test("direct ProseMirror parsing and serialization use the rendered attribute allowlist", () => {
  const html = document.createElement("div");
  html.innerHTML = '<a href="HTTPS://grove.test/review">external</a> <a href="https:local">legacy</a>';
  const parsed = PMDOMParser.fromSchema(groveSchema).parse(html);
  const fromDOM = html.cloneNode(false) as HTMLElement;
  const serializer = DOMSerializer.fromSchema(groveSchema);
  fromDOM.appendChild(serializer.serializeFragment(parsed.content, { document }));
  assert.deepEqual(Array.from(fromDOM.querySelectorAll("a"), (a) => a.getAttribute("href")), [
    "HTTPS://grove.test/review",
  ]);
  assert.equal(fromDOM.textContent, "external legacy");

  const native = groveSchema.node("doc", null, [
    groveSchema.node("heading", { id: "heading", level: "custom" }, [
      groveSchema.text("notes", [groveSchema.marks.link.create({ href: "file:///notes.txt" })]),
    ]),
  ]);
  const fromNative = html.cloneNode(false) as HTMLElement;
  fromNative.appendChild(serializer.serializeFragment(native.content, { document }));
  assert.equal(fromNative.querySelector("h1")?.textContent, "notes");
  assert.equal(fromNative.querySelector("a"), null);
  assert.deepEqual(fromPM(native).content.content![0].content, [{ type: "text", text: "notes" }]);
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
