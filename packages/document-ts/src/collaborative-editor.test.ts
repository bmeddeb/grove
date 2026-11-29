import "./domsetup.js";
import assert from "node:assert/strict";
import { test } from "node:test";
import { TextSelection } from "prosemirror-state";
import { mountCollaborativeEditor } from "./collaborative-editor.js";
import type { CollaborationSession, CollaborationState } from "./collaboration.js";
import { groveSchema } from "./schema.js";
import { apply, type Command, type Envelope, type Target } from "./document.js";

function snapshot(text: string): Envelope {
  return {
    schema: "grove.document", schemaVersion: 1, metadata: { locale: "en-US" },
    content: { type: "doc", content: [
      { type: "paragraph", attrs: { id: "p" }, content: [{ type: "text", text }] },
    ] },
  };
}

function stub() {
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
  const mounted = mountCollaborativeEditor({ session, element });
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
