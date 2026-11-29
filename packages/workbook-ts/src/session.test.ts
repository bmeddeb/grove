// Session tests: optimistic apply, intent submission, coalescing, single in-flight
// draining, and conflict refetch-and-reset, against a mock transport.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createWorkbookSession, coalesceCommands, type GroveTransport, type SubmitResult } from "./session.js";
import { apply, newEnvelope, type Command, type Envelope } from "./workbook.js";

function mockTransport(opts: {
  head?: Envelope;
  revision?: number;
  onSubmit?: (cmd: Command, base: number) => SubmitResult;
}): GroveTransport & { submissions: Array<{ cmd: Command; base: number; key: string }> } {
  const submissions: Array<{ cmd: Command; base: number; key: string }> = [];
  let head = opts.head ?? newEnvelope();
  let revision = opts.revision ?? 1;
  return {
    submissions,
    async load() {
      return { envelope: head, revision };
    },
    async submit(_id, base, key, cmd) {
      submissions.push({ cmd, base, key });
      if (opts.onSubmit) return opts.onSubmit(cmd, base);
      revision = base + 1;
      head = apply(head, cmd);
      return { status: "accepted", revision, snapshot: head };
    },
  };
}

test("optimistic edit then confirmed submission", async () => {
  const transport = mockTransport({});
  const session = await createWorkbookSession({
    workbookId: "w1",
    transport,
    user: { id: "u1" },
    saveDelayMs: 5,
  });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 42 });
  assert.equal(session.grid.cellAt(0, 0)?.value, 42); // optimistic
  assert.equal(session.state.status, "pending");
  await session.flush();
  assert.equal(transport.submissions.length, 1);
  assert.equal(session.state.status, "confirmed");
  assert.equal(session.state.revision, 2);
  session.destroy();
});

test("coalesces consecutive edits to the same cell", async () => {
  const transport = mockTransport({});
  const session = await createWorkbookSession({ workbookId: "w1", transport, user: { id: "u1" }, saveDelayMs: 5 });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 1 });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 2 });
  await session.flush();
  assert.equal(transport.submissions.length, 1);
  assert.equal(transport.submissions[0].cmd.value, 2);
  session.destroy();
});

test("coalesceCommands keeps distinct cells separate", () => {
  const cmds: Command[] = [
    { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 1 },
    { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 2 },
    { type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 1 }, value: 3 },
  ];
  const out = coalesceCommands(cmds);
  assert.equal(out.length, 2);
  assert.equal(out[0].value, 2);
  assert.equal(out[1].value, 3);
});

test("conflict refetches head and resets the grid", async () => {
  const head = newEnvelope();
  head.content.sheets[0].cells = [{ row: 5, col: 5, value: "authoritative" }];
  const transport = mockTransport({
    head,
    revision: 5,
    onSubmit: () => ({ status: "conflict" }),
  });
  const session = await createWorkbookSession({ workbookId: "w1", transport, user: { id: "u1" }, saveDelayMs: 5 });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: "local" });
  await session.flush();
  assert.equal(session.state.status, "conflict");
  assert.equal(session.state.revision, 5);
  assert.equal(session.grid.cellAt(0, 0), null); // local edit discarded
  assert.equal(session.grid.cellAt(5, 5)?.value, "authoritative");
  session.destroy();
});

test("submits pending edits one at a time against the accepted revision", async () => {
  const transport = mockTransport({});
  const session = await createWorkbookSession({ workbookId: "w1", transport, user: { id: "u1" }, saveDelayMs: 5 });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 1 });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 1, col: 0 }, value: 2 });
  await session.flush();
  assert.equal(transport.submissions.length, 2);
  assert.equal(transport.submissions[0].base, 1);
  assert.equal(transport.submissions[1].base, 2);
  assert.equal(session.state.revision, 3);
  session.destroy();
});

// GROVE-104: an accepted authoritative snapshot that removes a sheet invalidates a
// later pending edit. The session must retain the unapplied intents (including an
// unaffected queued edit), surface a conflict, and not report confirmed.
test("accepted snapshot invalidating a later edit retains queue and conflicts", async () => {
  const head = newEnvelope();
  head.content.sheets[0].cells = [{ row: 0, col: 0, value: 1 }];
  head.content.sheets.push({ id: "s2", name: "Sheet2", cells: [{ row: 0, col: 0, value: 2 }] });
  let n = 0;
  const transport = mockTransport({
    head,
    revision: 1,
    onSubmit: (_cmd, base) => {
      n++;
      if (n === 1) {
        // Authoritative state dropped sheet s2 entirely.
        const snap = newEnvelope();
        snap.content.sheets[0].cells = [{ row: 0, col: 0, value: 1 }];
        return { status: "accepted", revision: base + 1, snapshot: snap };
      }
      return { status: "accepted", revision: base + 1 };
    },
  });
  const session = await createWorkbookSession({ workbookId: "w1", transport, user: { id: "u1" }, saveDelayMs: 5 });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: 10 });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s2", row: 0, col: 0 }, value: 20 });
  session.grid.apply({ type: "workbook.setCell", target: { sheetId: "s1", row: 1, col: 0 }, value: 30 });
  await session.flush();

  assert.equal(session.state.status, "conflict");
  assert.equal(transport.submissions.length, 1); // later edits were not silently sent
  const pending = session.pendingCommands();
  assert.equal(pending.length, 2); // invalidated s2 edit + unaffected s1 edit retained
  assert.equal(pending[0].target.sheetId, "s2");
  assert.equal(pending[1].target.sheetId, "s1");
  assert.equal(session.grid.getEnvelope().content.sheets.length, 1); // reset to authoritative
  session.destroy();
});