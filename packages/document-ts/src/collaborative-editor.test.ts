import "./domsetup.js";
import assert from "node:assert/strict";
import { test } from "node:test";
import { TextSelection } from "prosemirror-state";
import { mountCollaborativeEditor } from "./collaborative-editor.js";
import type { CollaborationSession, CollaborationState } from "./collaboration.js";
import { groveSchema } from "./schema.js";
import { apply, defaultPageSetup, IMAGE_SCHEMA_VERSION, PAGE_SETUP_SCHEMA_VERSION, type Command, type Envelope, type Target } from "./document.js";
import type { ImageAssetResolver } from "./editor.js";

function snapshot(text: string): Envelope {
  return {
    schema: "grove.document", schemaVersion: 1, metadata: { locale: "en-US" },
    content: { type: "doc", content: [
      { type: "paragraph", attrs: { id: "p" }, content: [{ type: "text", text }] },
    ] },
  };
}

function stub(resolveImage?: ImageAssetResolver) {
  const env = snapshot("a🌱bc");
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
  const mounted = mountCollaborativeEditor({ session, element, resolveImage });
  return { session, mounted, editor: mounted.editor!, commands, selections, update, element };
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
