import "./domsetup.js";
import assert from "node:assert/strict";
import { test } from "node:test";
import { TextSelection } from "prosemirror-state";
import { createAnnotationClient, type AnnotationClient } from "./annotation-client.js";
import { mountCollaborativeEditor } from "./collaborative-editor.js";
import type { CollaborationSession, CollaborationState } from "./collaboration.js";
import { groveSchema } from "./schema.js";
import { apply, canonicalJSON, defaultPageSetup, IMAGE_SCHEMA_VERSION, PAGE_SETUP_SCHEMA_VERSION, type Command, type Envelope, type Target } from "./document.js";
import type { GroveEditor, ImageAssetResolver } from "./editor.js";

function snapshot(text: string): Envelope {
  return {
    schema: "grove.document", schemaVersion: 1, metadata: { locale: "en-US" },
    content: { type: "doc", content: [
      { type: "paragraph", attrs: { id: "p" }, content: [{ type: "text", text }] },
    ] },
  };
}

function stub(resolveImage?: ImageAssetResolver, env = snapshot("a🌱bc"), history?: { undo: () => boolean; redo: () => boolean }, annotations?: AnnotationClient) {
  let state: CollaborationState = {
    connection: "connected", confirmed: { revision: 1, snapshot: env },
    optimistic: env, pending: [], peers: [], draft: null,
  };
  const commands: Command[] = [];
  const selections: Array<Target | null> = [];
  const listeners = new Set<(state: CollaborationState) => void>();
  const update = (patch: Partial<CollaborationState>) => {
    state = { ...state, ...patch };
    for (const listener of listeners) listener(state);
  };
  const session: CollaborationSession = {
    ...history,
    get state() { return state; },
    subscribe(listener) {
      listeners.add(listener);
      listener(state);
      return () => listeners.delete(listener);
    },
    submit(cmd) {
      commands.push(cmd);
      update({ optimistic: apply(state.optimistic!, cmd) });
      return "edit";
    },
    retry: () => { throw new Error("unexpected retry"); },
    discard: () => { throw new Error("unexpected discard"); },
    reconnect: () => { throw new Error("unexpected reconnect"); },
    setSelection: (selection) => { selections.push(selection); },
    destroy: () => update({ connection: "closed" }),
  };
  const element = document.body.appendChild(document.createElement("div"));
  const mounted = mountCollaborativeEditor({ session, element, resolveImage, annotations });
  return { session, mounted, editor: mounted.editor!, commands, selections, update, element };
}

test("GROVE-149: editor undo and redo still use the collaboration session after a peer update", (t) => {
  const actions: string[] = [];
  const { mounted, editor, commands, update, element } = stub(undefined, snapshot("original"), {
    undo: () => { actions.push("undo"); return true; },
    redo: () => { actions.push("redo"); return true; },
  });
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.undo();
  editor.redo();

  const peer = snapshot("peer edit");
  update({ confirmed: { revision: 2, snapshot: peer }, optimistic: peer });
  const mac = typeof navigator !== "undefined" && /Mac|iP(hone|[oa]d)/.test(navigator.platform);
  const modifier = mac ? { metaKey: true } : { ctrlKey: true };
  for (const [key, shiftKey] of [["z", false], ["y", false], ["z", true]] as const) {
    const event = new window.KeyboardEvent("keydown", { ...modifier, key, shiftKey, bubbles: true, cancelable: true });
    editor.view!.dom.dispatchEvent(event);
    assert.equal(event.defaultPrevented, true);
  }
  for (const inputType of ["historyUndo", "historyRedo"]) {
    const event = new window.InputEvent("beforeinput", { inputType, bubbles: true, cancelable: true });
    editor.view!.dom.dispatchEvent(event);
    assert.equal(event.defaultPrevented, true);
  }
  assert.deepEqual(actions, ["undo", "redo", "undo", "redo", "redo", "undo", "redo"]);
  assert.equal(editor.state.doc.textContent, "peer edit");
  assert.deepEqual(commands, []);
});

function firePaste(editor: GroveEditor, text: string, html = ""): void {
  const event = new window.Event("paste", { bubbles: true, cancelable: true });
  Object.defineProperty(event, "clipboardData", {
    value: { getData: (type: string) => type === "text/plain" ? text : type === "text/html" ? html : "" },
  });
  editor.view!.dom.dispatchEvent(event);
  assert.equal(event.defaultPrevented, true);
}

test("submits native edits at exact Unicode code-point offsets and publishes presence", (t) => {
  const { mounted, editor, commands, selections, update, element } = stub();
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 4)));
  assert.deepEqual(selections.at(-1), { nodeId: "p", from: 2, to: 2 });
  editor.view!.dispatch(editor.state.tr.insertText("!", 4));
  assert.deepEqual(commands, [{ type: "document.insertText", target: { nodeId: "p", from: 2, to: 2 }, text: "!" }]);
  assert.equal(editor.state.doc.textContent, "a🌱!bc");
  assert.equal(editor.getEnvelope().metadata?.locale, "en-US");

  update({ optimistic: snapshot("a🌱!bc?") });
  assert.equal(editor.state.doc.textContent, "a🌱!bc?");
  assert.equal(commands.length, 1);
});

test("GROVE-148: native plain-text paste submits an inline insertion at a Unicode offset", (t) => {
  const { mounted, editor, commands, element } = stub();
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 4)));

  firePaste(editor, "MID");

  assert.deepEqual(commands, [{ type: "document.insertText", target: { nodeId: "p", from: 2, to: 2 }, text: "MID" }]);
  assert.equal(canonicalJSON(editor.getEnvelope()), canonicalJSON(snapshot("a🌱MIDbc")));
  assert.equal(editor.state.selection.from, 7);
  assert.equal(mounted.unsupportedDraft, null);
});

test("GROVE-148: native paste replaces the selected range with Grove's inherited marks", (t) => {
  const marked = snapshot("a🌱bc");
  marked.content.content![0].content = [
    { type: "text", text: "a🌱", marks: [{ type: "bold" }] },
    { type: "text", text: "b", marks: [{ type: "italic" }] },
    { type: "text", text: "c" },
  ];
  const { mounted, editor, commands, element } = stub(undefined, marked);
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 4, 5)));

  firePaste(editor, "MID");

  assert.deepEqual(commands, [{ type: "document.replaceText", target: { nodeId: "p", from: 2, to: 3 }, text: "MID" }]);
  assert.equal(canonicalJSON(editor.getEnvelope().content.content![0].content), canonicalJSON([
    { type: "text", text: "a🌱MID", marks: [{ type: "bold" }] }, { type: "text", text: "c" },
  ]));
  assert.equal(element.querySelector("strong")?.textContent, "a🌱MID");
  assert.equal(element.querySelector("em"), null);
  assert.equal(mounted.unsupportedDraft, null);
});

test("GROVE-148: composing at a paste boundary keeps the caret on the canonical text", (t) => {
  const { mounted, editor, commands, element } = stub(undefined, snapshot("ex"));
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 2)));

  firePaste(editor, "\u0301");
  assert.equal(editor.state.doc.textContent, "éx");
  assert.equal(editor.state.selection.from, 2);
  editor.view!.dispatch(editor.state.tr.insertText("!"));
  assert.deepEqual(commands.map((command) => command.target), [
    { nodeId: "p", from: 1, to: 1 }, { nodeId: "p", from: 1, to: 1 },
  ]);
  assert.equal(editor.state.doc.textContent, "é!x");
  assert.equal(mounted.unsupportedDraft, null);
});

test("GROVE-148: structural native paste keeps a draft alongside the confirmed peer edit", (t) => {
  const { mounted, editor, commands, element, session, update } = stub();
  t.after(() => { mounted.destroy(); element.remove(); });
  const peer = snapshot("a🌱bc peer");
  update({ confirmed: { revision: 2, snapshot: peer }, optimistic: peer });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 4)));

  firePaste(editor, "first\nsecond");

  assert.deepEqual(commands, []);
  assert.equal(editor.state.doc.textContent, "a🌱bc peer");
  assert.equal(session.state.confirmed?.revision, 2);
  assert.deepEqual(mounted.unsupportedDraft?.content.content?.map((node) => node.content?.[0].text),
    ["a🌱", "first", "second", "bc peer"]);

  firePaste(editor, "rich", "<p><strong>rich</strong></p>");

  assert.deepEqual(commands, []);
  assert.equal(editor.state.doc.textContent, "a🌱bc peer");
  assert.ok(mounted.unsupportedDraft?.content.content?.some((node) =>
    node.content?.[0].text === "rich" && node.content[0].marks?.[0].type === "bold"));
});

test("submits a native split with a distinct stable block ID", (t) => {
  const { mounted, editor, commands, element } = stub();
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.split(4));
  assert.equal(commands[0]?.type, "document.splitBlock");
  assert.deepEqual(commands[0]?.target, { nodeId: "p", from: 2, to: 2 });
  assert.ok(commands[0]?.newId);
  assert.equal(editor.state.doc.child(0).attrs.id, "p");
  assert.equal(editor.state.doc.child(1).attrs.id, commands[0].newId);
  assert.equal(editor.state.doc.child(1).textContent, "bc");
});

test("keeps native edits that cannot be represented as a single intent", (t) => {
  const { mounted, editor, commands, element, session } = stub();
  t.after(() => { session.destroy(); mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.addMark(1, 2, groveSchema.marks.bold.create()));
  assert.equal(commands.length, 0);
  assert.equal(editor.state.doc.child(0).child(0).marks.length, 0);
  assert.equal(mounted.unsupportedDraft?.content.content?.[0].content?.[0].marks?.[0].type, "bold");
});

test("mounts a Table command and submits native text edits from its cell", (t) => {
  const { mounted, editor, commands, selections, element } = stub();
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.apply({
    type: "document.insertTable", target: { nodeId: "p", from: 0, to: 0 },
    newId: "table-a", rows: 2, cols: 2,
  });
  assert.equal(editor.getEnvelope().schemaVersion, 2);
  assert.equal(element.querySelectorAll("table td").length, 4);
  let position = -1;
  editor.state.doc.descendants((node, pos) => {
    if (node.isTextblock && node.attrs.id === "table-a:1") position = pos + 1;
  });
  assert.ok(position > 0);
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, position)));
  assert.deepEqual(selections.at(-1), { nodeId: "table-a:1", from: 0, to: 0 });
  editor.view!.dispatch(editor.state.tr.insertText("Cell", position));
  assert.deepEqual(commands.at(-1), {
    type: "document.insertText", target: { nodeId: "table-a:1", from: 0, to: 0 }, text: "Cell",
  });
  assert.equal(element.querySelector("td")?.textContent, "Cell");
});

test("keeps a Table paste as a version 2 draft when the session requires a single intent", (t) => {
  const { mounted, editor, commands, element } = stub();
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.paste("<table><tr><td>Cell</td></tr></table>", null);
  assert.equal(commands.length, 0);
  assert.equal(editor.getEnvelope().schemaVersion, 1);
  assert.equal(mounted.unsupportedDraft?.schemaVersion, 2);
  assert.ok(mounted.unsupportedDraft?.content.content?.some((node) => node.type === "table"));
});

test("loads a newly confirmed image and submits native image deletion", async (t) => {
  let readable = false;
  const { mounted, editor, commands, update, element } = stub((id) => {
    if (!readable) throw new Error("asset reference not confirmed yet");
    return `https://grove.test/images/${id}`;
  });
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.insertImage("uploaded-a", "Illustration");
  assert.equal(commands[0]?.type, "document.insertImage");
  assert.equal(element.querySelector("img"), null);
  assert.equal(element.querySelector("figure")?.textContent, "Illustration");

  readable = true;
  const accepted = editor.getEnvelope();
  update({ confirmed: { revision: 2, snapshot: accepted }, optimistic: accepted });
  await Promise.resolve();
  assert.equal(element.querySelector("img")?.src, "https://grove.test/images/uploaded-a");

  editor.view!.dispatch(editor.state.tr.deleteSelection());
  assert.deepEqual(commands.at(-1), {
    type: "document.removeImage", target: { nodeId: commands[0].newId, from: 0, to: 0 },
  });
  assert.equal(element.querySelector("figure"), null);
  assert.equal(editor.getEnvelope().schemaVersion, IMAGE_SCHEMA_VERSION);
});

test("submits page setup and undo as intents and renders a peer's page setup", (t) => {
  const { mounted, editor, commands, element, update } = stub();
  t.after(() => { mounted.destroy(); element.remove(); });
  const local = { ...defaultPageSetup(), header: "Local header" };
  const emptyTarget = { nodeId: "", from: 0, to: 0 };
  editor.setPageSetup(local);
  assert.deepEqual(commands[0], { type: "document.setPageSetup", target: emptyTarget, pageSetup: local });
  assert.equal(element.querySelector(".grove-page-header")?.textContent, "Local header");

  editor.undo();
  assert.deepEqual(commands[1], { type: "document.setPageSetup", target: emptyTarget, pageSetup: null });
  assert.equal(element.querySelector(".grove-page-preview"), null);
  assert.equal(editor.getEnvelope().schemaVersion, PAGE_SETUP_SCHEMA_VERSION);

  const remote = apply(editor.getEnvelope(), {
    type: "document.setPageSetup", target: emptyTarget, pageSetup: { ...defaultPageSetup(), footer: "Peer footer" },
  });
  update({ confirmed: { revision: 3, snapshot: remote }, optimistic: remote });
  assert.equal(commands.length, 2);
  assert.equal(element.querySelector(".grove-page-footer")?.textContent, "Peer footer");
});

test("GROVE-203: a peer insert before the selection carries the selection onto the same text", (t) => {
  const { mounted, editor, update, element } = stub(undefined, snapshot("hello world"));
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 7, 12)));
  assert.deepEqual(editor.selectionRangeTarget(), { nodeId: "p", from: 6, to: 11 });
  const next = snapshot("Lhello world");
  update({ confirmed: { revision: 2, snapshot: next }, optimistic: next });
  assert.deepEqual(editor.selectionRangeTarget(), { nodeId: "p", from: 7, to: 12 });
  assert.equal(editor.state.doc.textBetween(8, 13), "world");
});

test("GROVE-203: an insertion at the selection edge keeps the reviewed text selected", (t) => {
  const { mounted, editor, update, element } = stub(undefined, snapshot("hello world"));
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 7, 12)));
  const next = snapshot("hello Xworld");
  update({ confirmed: { revision: 2, snapshot: next }, optimistic: next });
  assert.deepEqual(editor.selectionRangeTarget(), { nodeId: "p", from: 7, to: 12 });
  assert.equal(editor.state.doc.textBetween(8, 13), "world");
});

test("GROVE-203: a replacement of the selected range selects the replacement", (t) => {
  const { mounted, editor, update, element } = stub(undefined, snapshot("hello world"));
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 7, 12)));
  const next = snapshot("hello EARTH");
  update({ confirmed: { revision: 2, snapshot: next }, optimistic: next });
  assert.deepEqual(editor.selectionRangeTarget(), { nodeId: "p", from: 6, to: 11 });
  assert.equal(editor.state.doc.textBetween(7, 12), "EARTH");
});

test("GROVE-203: a deletion covering the selection collapses it to the cut point", (t) => {
  const { mounted, editor, update, element } = stub(undefined, snapshot("hello world"));
  t.after(() => { mounted.destroy(); element.remove(); });
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 7, 12)));
  const next = snapshot("hello ");
  update({ confirmed: { revision: 2, snapshot: next }, optimistic: next });
  assert.deepEqual(editor.selectionRangeTarget(), { nodeId: "p", from: 6, to: 6 });
});

test("GROVE-203: selection mapping counts Unicode code points, not UTF-16 units", (t) => {
  const { mounted, editor, update, element } = stub();
  t.after(() => { mounted.destroy(); element.remove(); });
  // "a🌱bc": select 🌱bc (code-point offsets 1–4, PM positions 2–6).
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 2, 6)));
  assert.deepEqual(editor.selectionRangeTarget(), { nodeId: "p", from: 1, to: 4 });
  const next = snapshot("Xa🌱bc");
  update({ confirmed: { revision: 2, snapshot: next }, optimistic: next });
  assert.deepEqual(editor.selectionRangeTarget(), { nodeId: "p", from: 2, to: 5 });
});

test("GROVE-203: a snapshot spanning multiple edits requires selection review for annotations", (t) => {
  const writes: Array<{ path: string; body: Record<string, unknown> }> = [];
  const annotations = createAnnotationClient({
    baseUrl: "https://grove.test", documentId: "doc", token: "test",
    async fetch(url, init) {
      const path = new URL(url).pathname;
      if (init?.method === "POST") {
        writes.push({ path, body: JSON.parse(String(init.body)) });
        return Response.json({ error: { code: "unavailable", message: "test response" } }, { status: 503 });
      }
      return Response.json({ threads: [], suggestions: [] });
    },
  });
  const { mounted, editor, update, element } = stub(undefined, snapshot("abcdef"), undefined, annotations);
  t.after(() => { mounted.destroy(); element.remove(); });
  const compose = element.querySelector<HTMLTextAreaElement>(".grove-comment-compose textarea")!;
  const propose = element.querySelector<HTMLTextAreaElement>(".grove-suggestion-compose textarea")!;
  const button = (text: string, selector = "") =>
    [...element.querySelectorAll<HTMLButtonElement>(selector + " button")].find((b) => b.textContent === text)!;
  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 3, 4)));
  compose.value = "about c";
  compose.dispatchEvent(new window.Event("input"));
  propose.value = "C";
  propose.dispatchEvent(new window.Event("input"));

  update({ connection: "offline" });
  const head = snapshot("XabcdefY");
  update({ connection: "connected", confirmed: { revision: 3, snapshot: head }, optimistic: head });
  assert.equal(button("Comment", ".grove-comments").disabled, true);
  assert.equal(button("Propose", ".grove-suggestions").disabled, true);
  button("Comment", ".grove-comments").click();
  button("Propose", ".grove-suggestions").click();
  assert.equal(writes.length, 0);
  assert.equal(compose.value, "about c");
  assert.equal(propose.value, "C");

  editor.view!.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, 4, 5)));
  button("Use current selection", ".grove-comments").click();
  button("Comment", ".grove-comments").click();
  button("Propose", ".grove-suggestions").click();
  assert.deepEqual(writes.map(({ body }) => body.baseRevision), [3, 3]);
  assert.deepEqual(writes[0].body.anchor, { nodeId: "p", from: 3, to: 4 });
  assert.deepEqual(writes[1].body.command, {
    type: "document.replaceText", target: { nodeId: "p", from: 3, to: 4 }, text: "C",
  });
});
