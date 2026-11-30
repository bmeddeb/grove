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

function mountLiveGrid(t: TestContext, initial = setCell(setCell(newEnvelope(), 1, 0, "selected cell"), 2, 0, "different cell")) {
  const dom = new JSDOM("<main></main>");
  const element = dom.window.document.querySelector("main")!;
  const sockets: TestWorkbookSocket[] = [];
  let nextKey = 0;
  const session = createWorkbookCollaborationSession({
    workbookId: "workbook",
    baseUrl: "https://grove.test/",
    token: "test-token",
    socketFactory: () => {
      const socket = new TestWorkbookSocket();
      sockets.push(socket);
      return socket;
    },
    createKey: () => `edit-${++nextKey}`,
  });
  const mounted = mountCollaborativeWorkbookGrid({ session, element, minRows: 5, minCols: 3 });
  t.after(() => {
    mounted.destroy();
    session.destroy();
    dom.window.close();
  });
  const [socket] = sockets;
  socket.receive({ type: "snapshot", revision: 1, snapshot: initial });
  const publishedSelection = () => socket.sent.filter((frame) => frame.type === "presence").at(-1)?.selection;
  return { element, grid: mounted.grid!, initial, publishedSelection, session, socket, sockets };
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

for (const scenario of [
  {
    name: "preserves the target of a blank-cell inline draft across a peer row insert",
    initial: setCell(newEnvelope(), 1, 1, "invoice"),
    origin: { row: 1, col: 0 }, moved: { row: 2, col: 0 },
    structure: { type: "workbook.insertRows", target: { sheetId: "s1", row: 1, count: 1 } },
    value: undefined, formulaBar: false,
  },
  {
    name: "preserves the target of a formula-bar draft across a peer column insert with equal cell values",
    initial: setCell(setCell(setCell(newEnvelope(), 0, 0, "existing"), 0, 1, "existing"), 1, 1, "invoice"),
    origin: { row: 0, col: 1 }, moved: { row: 0, col: 2 },
    structure: { type: "workbook.insertCols", target: { sheetId: "s1", col: 0, count: 1 } },
    value: "existing", formulaBar: true,
  },
  {
    name: "preserves the draft target across reconnect when a peer insert leaves an empty snapshot identical",
    initial: newEnvelope(),
    origin: { row: 1, col: 0 }, moved: { row: 2, col: 0 },
    structure: { type: "workbook.insertRows", target: { sheetId: "s1", row: 1, count: 1 } },
    value: undefined, formulaBar: false, reconnect: true,
  },
]) {
  test(scenario.name, (t) => {
    const { element, grid, session, socket, sockets } = mountLiveGrid(t, scenario.initial);
    const { row, col } = scenario.origin;
    grid.setActive(row, col);
    if (!scenario.formulaBar) grid.beginEdit();
    const input = element.querySelector<HTMLInputElement>(scenario.formulaBar ? ".grove-grid-formulainput" : ".grove-grid-editor")!;
    input.focus();
    input.value = "invoice memo";
    const win = element.ownerDocument.defaultView!;
    input.dispatchEvent(new win.Event("input", { bubbles: true }));

    const shifted = apply(scenario.initial, scenario.structure);
    socket.receive({ type: "snapshot", revision: 2, snapshot: shifted });
    assert.equal(session.state.confirmed?.revision, 2);
    assert.equal(grid.cellAt(row, col)?.value, scenario.value);
    input.dispatchEvent(new win.KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    assert.equal(grid.cellAt(row, col)?.value, scenario.value, "confirming the draft must preserve the reused cell");

    const submit = socket.sent.find((frame) => frame.type === "submit");
    assert.ok(submit);
    assert.equal(submit.baseRevision, 1);
    assert.deepEqual(submit.command, {
      type: "workbook.setCell", target: { sheetId: "s1", row, col }, value: "invoice memo",
    });
    assert.equal(grid.cellAt(scenario.moved.row, scenario.moved.col)?.value, scenario.value);

    let acknowledging = socket;
    if (scenario.reconnect) {
      assert.equal(contentHash(shifted), contentHash(scenario.initial));
      session.reconnect();
      acknowledging = sockets[1];
      acknowledging.receive({ type: "snapshot", revision: 2, snapshot: shifted });
      assert.deepEqual(acknowledging.sent.filter((frame) => frame.type === "submit"), [submit]);
      assert.equal(grid.cellAt(row, col)?.value, scenario.value);
    }

    // The Go server rebases the original target before acknowledging the edit.
    const accepted = apply(shifted, { ...submit.command, target: { sheetId: "s1", ...scenario.moved } });
    acknowledging.receive({ type: "ack", key: submit.key, revision: 3, snapshot: accepted, hash: contentHash(accepted) });
    assert.equal(grid.cellAt(row, col)?.value, scenario.value);
    assert.equal(grid.cellAt(scenario.moved.row, scenario.moved.col)?.value, "invoice memo");
    assert.deepEqual(session.state.pending, []);
  });
}

test("GROVE-142: dismissing a cell menu preserves the formula draft's collaboration base", (t) => {
  // After the peer inserts a column, B1 looks unchanged even though the draft belongs
  // to the cell now at C1. The captured revision lets the server rebase the target.
  const initial = setCell(setCell(newEnvelope(), 0, 0, "same"), 0, 1, "same");
  const { element, grid, publishedSelection, session, socket } = mountLiveGrid(t, initial);
  grid.setActive(0, 1);
  const win = element.ownerDocument.defaultView!;
  const input = element.querySelector<HTMLInputElement>(".grove-grid-formulainput")!;
  input.focus();
  input.value = "=1+2";
  input.dispatchEvent(new win.Event("input", { bubbles: true }));

  const target = element.querySelector('td[data-row="0"][data-col="2"]')!;
  for (const type of ["mousedown", "contextmenu", "mouseup"]) {
    target.dispatchEvent(new win.MouseEvent(type, { bubbles: true, cancelable: true, button: 2 }));
  }
  const menuItem = element.querySelector<HTMLButtonElement>('[role="menuitem"]');
  assert.ok(menuItem);
  menuItem.dispatchEvent(new win.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
  assert.equal(element.querySelector('[role="menu"]'), null);
  assert.equal(input.value, "=1+2");
  assert.deepEqual(publishedSelection(), { sheetId: "s1", row: 0, col: 1, toRow: 0, toCol: 1 });
  assert.deepEqual(session.state.pending, []);

  const shifted = apply(initial, { type: "workbook.insertCols", target: { sheetId: "s1", col: 0, count: 1 } });
  socket.receive({ type: "snapshot", revision: 2, snapshot: shifted });
  assert.equal(element.ownerDocument.activeElement, input);
  assert.equal(input.value, "=1+2");
  input.dispatchEvent(new win.KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));

  const submit = socket.sent.find((frame) => frame.type === "submit");
  assert.ok(submit);
  assert.equal(submit.baseRevision, 1);
  assert.deepEqual(submit.command, {
    type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 1 }, value: "=1+2",
  });
  assert.equal(grid.cellAt(0, 1)?.value, "same");
});

test("preserves a queued draft for review when its predecessor acknowledgment skips an invisible insert", (t) => {
  const { element, grid, initial, session, socket } = mountLiveGrid(t, newEnvelope());
  grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: "local predecessor" });
  const submit = socket.sent.find((frame) => frame.type === "submit");
  assert.ok(submit);

  grid.setActive(1, 0);
  grid.beginEdit("invoice memo");
  const input = element.querySelector<HTMLInputElement>(".grove-grid-editor")!;
  input.dispatchEvent(new element.ownerDocument.defaultView!.KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  const draft = session.state.pending[1];
  assert.ok(draft);
  assert.equal(draft.status, "queued");

  const shifted = apply(initial, { type: "workbook.insertRows", target: { sheetId: "s1", row: 1, count: 1 } });
  assert.equal(contentHash(shifted), contentHash(initial));
  const accepted = apply(shifted, submit.command);
  socket.receive({ type: "ack", key: submit.key, revision: 3, snapshot: accepted, hash: contentHash(accepted) });

  assert.deepEqual(socket.sent.filter((frame) => frame.type === "submit"), [submit]);
  assert.deepEqual(session.state.pending.map(({ key, status }) => ({ key, status })), [{ key: draft.key, status: "conflict" }]);
  assert.equal(session.state.pending[0].command.value, "invoice memo");
  assert.equal(grid.cellAt(1, 0), null);
});

test("preserves a queued draft for review after a matching-revision predecessor is discarded", (t) => {
  const { grid, initial, session, socket } = mountLiveGrid(t, newEnvelope());
  grid.apply({ type: "workbook.clearCell", target: { sheetId: "s1", row: 1, col: 0 } });
  const predecessor = socket.sent.find((frame) => frame.type === "submit");
  assert.ok(predecessor);

  grid.setActive(2, 0);
  grid.beginEdit("invoice memo");
  grid.commitEdit(false);
  const draft = session.state.pending[1];
  assert.ok(draft);
  assert.equal(draft.status, "queued");

  const shifted = apply(initial, { type: "workbook.deleteRows", target: { sheetId: "s1", row: 1, count: 1 } });
  assert.equal(contentHash(shifted), contentHash(initial));
  socket.receive({
    type: "error", code: "conflict", message: "deleted rows or columns overlap the target range",
    key: predecessor.key, revision: 2, snapshot: shifted,
  });
  session.discard(predecessor.key);

  assert.deepEqual(socket.sent.filter((frame) => frame.type === "submit"), [predecessor]);
  assert.deepEqual(session.state.pending.map(({ key, status }) => ({ key, status })), [{ key: draft.key, status: "conflict" }]);
  assert.equal(session.state.pending[0].command.value, "invoice memo");
  assert.equal(grid.cellAt(2, 0), null);
});

test("retains an anchored draft for review when a peer deletes its row", (t) => {
  const { grid, initial, session, socket } = mountLiveGrid(t, newEnvelope());
  grid.setActive(1, 0);
  grid.beginEdit("invoice memo");
  const shifted = apply(initial, { type: "workbook.deleteRows", target: { sheetId: "s1", row: 1, count: 1 } });
  socket.receive({ type: "snapshot", revision: 2, snapshot: shifted });

  grid.commitEdit(false);
  const submit = socket.sent.find((frame) => frame.type === "submit");
  assert.ok(submit);
  assert.equal(submit.baseRevision, 1);
  socket.receive({
    type: "error", code: "conflict", message: "deleted rows or columns overlap the target range",
    key: submit.key, revision: 2, snapshot: shifted,
  });

  assert.equal(grid.cellAt(1, 0), null);
  assert.equal(session.state.pending.length, 1);
  assert.equal(session.state.pending[0].status, "conflict");
  assert.deepEqual(session.state.pending[0].command, {
    type: "workbook.setCell", target: { sheetId: "s1", row: 1, col: 0 }, value: "invoice memo",
  });
});

test("submits an open draft after its predecessor is confirmed at the next revision", (t) => {
  const { grid, initial, socket } = mountLiveGrid(t, newEnvelope());
  grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: "local predecessor" });
  const predecessor = socket.sent.find((frame) => frame.type === "submit");
  assert.ok(predecessor);

  grid.setActive(1, 0);
  grid.beginEdit("invoice memo");
  const accepted = apply(initial, predecessor.command);
  socket.receive({ type: "ack", key: predecessor.key, revision: 2, snapshot: accepted, hash: contentHash(accepted) });

  grid.commitEdit(false);
  const submits = socket.sent.filter((frame) => frame.type === "submit");
  assert.equal(submits.length, 2);
  assert.equal(submits[1].baseRevision, 2);
  assert.deepEqual(submits[1].command, {
    type: "workbook.setCell", target: { sheetId: "s1", row: 1, col: 0 }, value: "invoice memo",
  });
  assert.equal(grid.cellAt(1, 0)?.value, "invoice memo");
});

test("preserves the opening address for review if a local shift follows a peer shift during an edit", (t) => {
  const { grid, initial, socket } = mountLiveGrid(t, newEnvelope());
  grid.setActive(1, 0);
  grid.beginEdit("invoice memo");
  const shifted = apply(initial, { type: "workbook.insertRows", target: { sheetId: "s1", row: 1, count: 1 } });
  socket.receive({ type: "snapshot", revision: 2, snapshot: shifted });

  grid.insertCols(0);
  grid.commitEdit(false);
  assert.deepEqual(grid.getDraftConflict(), {
    sheetId: "s1", row: 1, col: 0, text: "invoice memo", reason: "cell_changed",
  });
  const submitted = socket.sent.filter((frame) => frame.type === "submit");
  assert.deepEqual(submitted.map(({ command }) => command.type), ["workbook.insertCols"]);
  assert.equal(grid.cellAt(1, 1), null);
});
