import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { JSDOM } from "jsdom";
import { mountCollaborativeWorkbookGrid, type CollaborativeWorkbookGridOptions } from "./collaborative-grid.js";
import { createWorkbookCollaborationSession, type WorkbookCollaborationState } from "./workbook-collaboration.js";
import { apply, contentHash, newEnvelope, newSheet, type Command, type Envelope } from "./workbook.js";
import type { WorkbookRangeSelection, WorkbookSyncSubmission } from "./workbook-sync.js";

function fakeSession(snapshot?: Envelope) {
  let state: WorkbookCollaborationState = {
    connection: snapshot ? "connected" : "connecting",
    confirmed: snapshot ? { revision: 1, snapshot } : null,
    optimistic: snapshot ?? null,
    pending: [], draft: null, peers: [],
  };
  const commands: Command[] = [];
  const selections: (WorkbookRangeSelection | null)[] = [];
  const listeners = new Set<(state: WorkbookCollaborationState) => void>();
  const emit = (next: WorkbookCollaborationState) => {
    state = next;
    for (const listener of listeners) listener(state);
  };
  const session: CollaborativeWorkbookGridOptions["session"] = {
    get state() { return state; },
    subscribe(listener) {
      listeners.add(listener);
      listener(state);
      return () => { listeners.delete(listener); };
    },
    submit(command) {
      const optimistic = apply(state.optimistic!, command);
      commands.push(command);
      emit({ ...state, optimistic });
      return `edit-${commands.length}`;
    },
    setSelection(selection) { selections.push(selection); },
  };
  return {
    session, commands, selections,
    receive(snapshot: Envelope) {
      emit({ ...state, connection: "connected", confirmed: { revision: (state.confirmed?.revision ?? 0) + 1, snapshot }, optimistic: snapshot });
    },
  };
}

function setCell(env: Envelope, row: number, col: number, value: string): Envelope {
  return apply(env, { type: "workbook.setCell", target: { sheetId: "s1", row, col }, value });
}

test("mount follows the first snapshot, publishes sheet selection, and detaches independently", () => {
  const socket = fakeSession();
  const mounted = mountCollaborativeWorkbookGrid({ session: socket.session });
  assert.equal(mounted.grid, undefined);
  const env = newEnvelope();
  env.content.sheets.push(newSheet("s2", "Second"));
  socket.receive(env);
  const grid = mounted.grid!;
  assert.deepEqual(socket.selections, [{ sheetId: "s1", row: 0, col: 0, toRow: 0, toCol: 0 }]);
  grid.setActive(4, 5);
  grid.setActive(2, 1, true);
  assert.deepEqual(socket.selections.at(-1), { sheetId: "s1", row: 2, col: 1, toRow: 4, toCol: 5 });
  grid.setSheet("s2");
  assert.deepEqual(socket.selections.at(-1), { sheetId: "s2", row: 0, col: 0, toRow: 0, toCol: 0 });
  grid.beginEdit("local");
  grid.commitEdit(false);
  assert.deepEqual(socket.commands, [{ type: "workbook.setCell", target: { sheetId: "s2", row: 0, col: 0 }, value: "local" }]);
  assert.equal(grid.cellAt(0, 0)?.value, "local");
  assert.equal(grid.getDraftConflict(), null);
  mounted.destroy();
  mounted.destroy();
  assert.equal(socket.selections.at(-1), null);
  assert.equal(socket.selections.filter((selection) => selection === null).length, 1);
  socket.receive(env);
  assert.equal(mounted.grid, undefined);
  assert.throws(() => grid.clearSelection(), /detached/);
});

test("updates in the viewport preserve the active edit, input node, and caret", (t) => {
  const dom = new JSDOM("<main></main>");
  t.after(() => dom.window.close());
  const element = dom.window.document.querySelector("main")!;
  const env = setCell(newEnvelope(), 54, 30, "original");
  const socket = fakeSession(env);
  const mounted = mountCollaborativeWorkbookGrid({ session: socket.session, element, minRows: 2, minCols: 2 });
  t.after(() => mounted.destroy());
  const grid = mounted.grid!;
  grid.setActive(54, 30);
  grid.beginEdit();
  const editor = element.querySelector<HTMLInputElement>(".grove-grid-editor")!;
  editor.value = "draft text";
  editor.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
  editor.setSelectionRange(1, 5);
  const adjacent = element.querySelector('[data-row="54"][data-col="29"]')!;

  socket.receive(setCell(env, 54, 29, "remote"));

  assert.equal(adjacent, element.querySelector('[data-row="54"][data-col="29"]'));
  assert.equal(adjacent.textContent, "remote");
  assert.equal(element.querySelector(".grove-grid-editor"), editor);
  assert.equal(dom.window.document.activeElement, editor);
  assert.equal(editor.value, "draft text");
  assert.deepEqual([editor.selectionStart, editor.selectionEnd], [1, 5]);
  assert.deepEqual(grid.active, { row: 54, col: 30 });
  assert.equal(grid.getDraftConflict(), null);
  editor.dispatchEvent(new dom.window.KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  assert.equal(socket.commands[0]?.value, "draft text");
  mounted.destroy();
  assert.equal(element.querySelector(".grove-grid"), null);
});

test("a remote replacement prevents the inline draft from overwriting it", (t) => {
  const dom = new JSDOM("<main></main>");
  t.after(() => dom.window.close());
  const element = dom.window.document.querySelector("main")!;
  const env = setCell(newEnvelope(), 0, 0, "original");
  const socket = fakeSession(env);
  const mounted = mountCollaborativeWorkbookGrid({ session: socket.session, element, minRows: 2, minCols: 2 });
  t.after(() => mounted.destroy());
  const grid = mounted.grid!;
  grid.beginEdit("mine");
  const editor = element.querySelector<HTMLInputElement>(".grove-grid-editor")!;
  socket.receive(setCell(env, 0, 0, "theirs"));
  assert.equal(element.querySelector(".grove-grid-editor"), editor);
  assert.match(element.querySelector('[role="status"]')?.textContent ?? "", /cell changed/);
  assert.deepEqual(grid.getDraftConflict(), { sheetId: "s1", row: 0, col: 0, text: "mine", reason: "cell_changed" });
  editor.dispatchEvent(new dom.window.KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  assert.equal(socket.commands.length, 0);
  assert.equal(grid.cellAt(0, 0)?.value, "theirs");
  editor.dispatchEvent(new dom.window.KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
  assert.equal(grid.getDraftConflict(), null);
  assert.equal(grid.formulaBarText(), "theirs");
});

test("a formula-bar draft survives unrelated changes and a removed sheet stays identifiable", (t) => {
  const dom = new JSDOM("<main></main>");
  t.after(() => dom.window.close());
  const element = dom.window.document.querySelector("main")!;
  const env = setCell(newEnvelope(), 0, 0, "original");
  env.content.sheets.push(newSheet("s2", "Second"));
  const socket = fakeSession(env);
  const mounted = mountCollaborativeWorkbookGrid({ session: socket.session, element, minRows: 2, minCols: 2 });
  t.after(() => mounted.destroy());
  const grid = mounted.grid!;
  const input = element.querySelector<HTMLInputElement>(".grove-grid-formulainput")!;
  input.focus();
  input.value = "=5+3";
  input.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
  input.setSelectionRange(1, 3);
  socket.receive(setCell(env, 1, 0, "remote"));
  assert.equal(input.value, "=5+3");
  assert.deepEqual([input.selectionStart, input.selectionEnd], [1, 3]);
  assert.equal(dom.window.document.activeElement, input);

  socket.receive(setCell(env, 0, 0, "theirs"));
  input.dispatchEvent(new dom.window.KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  assert.deepEqual(grid.getDraftConflict(), { sheetId: "s1", row: 0, col: 0, text: "=5+3", reason: "cell_changed" });
  assert.equal(socket.commands.length, 0);

  socket.receive(apply(env, { type: "workbook.removeSheet", target: { sheetId: "s1" } }));
  assert.deepEqual(grid.getDraftConflict(), { sheetId: "s1", row: 0, col: 0, text: "=5+3", reason: "sheet_removed" });
  assert.equal(grid.sheetId, "s2");
  assert.equal(input.value, "");
  assert.deepEqual(socket.selections.at(-1), { sheetId: "s2", row: 0, col: 0, toRow: 0, toCol: 0 });
  assert.equal(socket.commands.length, 0);
});

class TestWorkbookSocket extends EventTarget {
  readyState = 1;
  readonly sent: (WorkbookSyncSubmission | { type: "presence"; selection: WorkbookRangeSelection | null })[] = [];

  send(frame: string): void {
    this.sent.push(JSON.parse(frame));
  }

  close(): void {
    this.readyState = 3;
    this.dispatchEvent(new Event("close"));
  }

  receive(message: object): void {
    this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(message) }));
  }
}

function mountLiveGrid(t: TestContext) {
  const dom = new JSDOM("<main></main>");
  const element = dom.window.document.querySelector("main")!;
  const socket = new TestWorkbookSocket();
  let nextKey = 0;
  const session = createWorkbookCollaborationSession({
    workbookId: "workbook",
    baseUrl: "https://grove.test/",
    token: "test-token",
    socketFactory: () => socket,
    createKey: () => `edit-${++nextKey}`,
  });
  const mounted = mountCollaborativeWorkbookGrid({ session, element, minRows: 5, minCols: 3 });
  t.after(() => {
    mounted.destroy();
    session.destroy();
    dom.window.close();
  });
  const initial = setCell(setCell(newEnvelope(), 1, 0, "selected cell"), 2, 0, "different cell");
  socket.receive({ type: "snapshot", revision: 1, snapshot: initial });
  const publishedSelection = () => socket.sent.filter((frame) => frame.type === "presence").at(-1)?.selection;
  return { element, grid: mounted.grid!, initial, publishedSelection, session, socket };
}

for (const { name, navigate } of [
  { name: "restores selection and presence after discarding a stale insert", navigate: false },
  { name: "preserves intentional navigation after discarding a stale insert", navigate: true },
]) {
  test(name, (t) => {
    const { element, grid, initial, publishedSelection, session, socket } = mountLiveGrid(t);
    grid.setActive(1, 0);
    grid.insertRows(1);
    assert.equal(grid.formulaBarText(), "selected cell");
    assert.deepEqual(grid.active, { row: 2, col: 0 });
    assert.deepEqual(publishedSelection(), { sheetId: "s1", row: 2, col: 0, toRow: 2, toCol: 0 });
    const submit = socket.sent.find((frame) => frame.type === "submit");
    assert.equal(submit?.baseRevision, 1);
    assert.equal(submit.command.type, "workbook.insertRows");
    if (navigate) {
      grid.setActive(4, 1);
      grid.setActive(3, 2, true);
    }

    const peerHead = setCell(initial, 0, 2, "peer edit");
    socket.receive({
      type: "error", code: "conflict", message: "Structural workbook command needs a current revision",
      key: submit.key, revision: 2, snapshot: peerHead,
    });
    assert.equal(session.state.pending[0]?.status, "conflict");
    assert.equal(grid.cellAt(1, 0)?.value, "selected cell");
    assert.equal(grid.cellAt(0, 2)?.value, "peer edit");
    assert.equal(element.querySelector(".grove-grid-namebox")?.textContent, navigate ? "C4" : "A2");
    assert.equal(element.querySelector("td.active")?.getAttribute("data-row"), navigate ? "3" : "1");
    session.discard(submit.key);
    assert.deepEqual(session.state.pending, []);

    const expectedActive = navigate ? { row: 3, col: 2 } : { row: 1, col: 0 };
    const expectedRange = navigate ? { row: 3, col: 1, toRow: 4, toCol: 2 } : { row: 1, col: 0, toRow: 1, toCol: 0 };
    assert.deepEqual(grid.active, expectedActive);
    assert.deepEqual(grid.selectionRange(), expectedRange);
    assert.deepEqual(publishedSelection(), { sheetId: "s1", ...expectedRange });
  });
}

test("rolls back selection to the last accepted structural edit when multiple inserts are pending", (t) => {
  const { grid, initial, publishedSelection, session, socket } = mountLiveGrid(t);
  grid.setActive(1, 0);
  grid.insertRows(1);
  grid.insertRows(2);
  grid.insertRows(3);
  assert.deepEqual(grid.active, { row: 4, col: 0 });

  const [first, second, third] = session.state.pending;
  const accepted = apply(initial, first.command);
  socket.receive({ type: "ack", key: first.key, revision: 2, snapshot: accepted, hash: contentHash(accepted), replayed: false });
  assert.deepEqual(grid.active, { row: 4, col: 0 });
  const peerHead = setCell(accepted, 0, 2, "peer edit");
  socket.receive({
    type: "error", code: "conflict", message: "Structural workbook command needs a current revision",
    key: second.key, revision: 3, snapshot: peerHead,
  });
  session.discard(second.key);

  assert.deepEqual(session.state.pending.map(({ key, status }) => ({ key, status })), [{ key: third.key, status: "conflict" }]);
  assert.equal(grid.cellAt(2, 0)?.value, "selected cell");
  assert.deepEqual(grid.active, { row: 2, col: 0 });
  assert.deepEqual(publishedSelection(), { sheetId: "s1", row: 2, col: 0, toRow: 2, toCol: 0 });
});
