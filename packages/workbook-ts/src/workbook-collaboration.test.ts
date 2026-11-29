import assert from "node:assert/strict";
import { test } from "node:test";
import { createWorkbookCollaborationSession } from "./workbook-collaboration.js";
import { apply, contentHash, newEnvelope, type Command, type Envelope } from "./workbook.js";

class TestSocket extends EventTarget {
  readyState = 1;
  readonly sent: string[] = [];

  send(frame: string): void {
    assert.equal(this.readyState, 1);
    this.sent.push(frame);
  }

  close(): void {
    this.readyState = 3;
    this.dispatchEvent(new Event("close"));
  }

  receive(message: object): void {
    this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(message) }));
  }

  snapshot(revision: number, snapshot: Envelope): void {
    this.receive({ type: "snapshot", revision, snapshot });
  }

  ack(key: string, revision: number, snapshot: Envelope, replayed = false): void {
    this.receive({ type: "ack", key, revision, snapshot, hash: contentHash(snapshot), replayed });
  }
}

const setCell = (col: number, value: number): Command => ({
  type: "workbook.setCell", target: { sheetId: "s1", row: 0, col }, value,
});

function setup() {
  const sockets: TestSocket[] = [];
  const connections: { url: string; protocols: string[] }[] = [];
  const timers = new Map<() => void, number>();
  let nextKey = 0;
  let token = "first-token";
  const session = createWorkbookCollaborationSession({
    baseUrl: "https://grove.test/service/",
    workbookId: "book",
    token: () => token,
    createKey: () => "edit-" + ++nextKey,
    ackTimeoutMs: 1_000,
    reconnectDelayMs: 20,
    schedule(callback, delay) {
      timers.set(callback, delay);
      return () => { timers.delete(callback); };
    },
    socketFactory(url, protocols) {
      connections.push({ url, protocols });
      const socket = new TestSocket();
      sockets.push(socket);
      return socket;
    },
  });
  return {
    session, sockets, connections, timers,
    refreshToken() { token = "second-token"; },
    runTimer(delay: number) {
      const entry = [...timers].find(([, ms]) => ms === delay);
      assert.ok(entry, "expected timer for " + delay);
      timers.delete(entry[0]);
      entry[0]();
    },
  };
}

test("replays exact wire identity, keeps the newest head, and sends dependent intent from its known revision", () => {
  const { session, sockets, connections, refreshToken, runTimer, timers } = setup();
  const [first] = sockets;
  const initial = newEnvelope();
  assert.deepEqual(connections[0], {
    url: "wss://grove.test/service/v1/workbooks/book/sync",
    protocols: ["grove.sync.v1", "grove.auth.first-token"],
  });
  assert.throws(() => session.submit(setCell(0, 7)), { code: "not_ready" });
  first.snapshot(1, initial);

  const edit = setCell(0, 7);
  const key = session.submit(edit);
  const original = first.sent[0];
  edit.value = 99;
  session.state.pending[0].command.target!.col = 9;
  first.close();
  assert.equal(session.state.connection, "offline");
  const nextKey = session.submit(setCell(1, 8));
  const afterFirst = apply(initial, setCell(0, 7));
  assert.deepEqual(session.state.optimistic, apply(afterFirst, setCell(1, 8)));
  assert.deepEqual(session.state.pending.map((item) => item.status), ["queued", "queued"]);

  refreshToken();
  runTimer(20);
  const second = sockets[1];
  assert.deepEqual(connections[1].protocols, ["grove.sync.v1", "grove.auth.second-token"]);
  const newer = apply(afterFirst, setCell(2, 9));
  second.snapshot(3, newer);
  assert.deepEqual(second.sent, [original]);
  assert.deepEqual(JSON.parse(original), { type: "submit", key, baseRevision: 1, command: setCell(0, 7) });
  second.ack(key, 2, afterFirst, true);
  assert.deepEqual(session.state.confirmed, { revision: 3, snapshot: newer });
  assert.deepEqual(JSON.parse(second.sent[1]), {
    type: "submit", key: nextKey, baseRevision: 2, command: setCell(1, 8),
  });
  const converged = apply(newer, setCell(1, 8));
  second.ack(nextKey, 4, converged);
  second.snapshot(3, newer);
  assert.deepEqual(session.state.confirmed, { revision: 4, snapshot: converged });
  assert.deepEqual(session.state.optimistic, converged);
  assert.deepEqual(session.state.pending, []);
  session.destroy();
  assert.equal(timers.size, 0);
});

test("holds a rejected draft, retries with a new identity, and discards a later conflict on request", () => {
  const { session, sockets } = setup();
  const [socket] = sockets;
  const initial = newEnvelope();
  socket.snapshot(1, initial);
  const firstKey = session.submit(setCell(0, 1));
  const secondKey = session.submit(setCell(1, 2));
  const draft = session.state.optimistic;
  const remote = apply(initial, setCell(0, 5));
  socket.receive({ type: "error", code: "conflict", message: "Cell changed", key: firstKey, revision: 2, snapshot: remote });
  assert.deepEqual(session.state.optimistic, remote);
  assert.deepEqual(session.state.draft, draft);
  assert.deepEqual(session.state.pending.map((item) => item.status), ["conflict", "queued"]);
  assert.throws(() => session.submit(setCell(2, 3)), { code: "conflict" });
  assert.throws(() => session.discard(secondKey), { code: "invalid_command" });

  const retry = setCell(0, 9);
  const retryKey = session.retry(firstKey, retry);
  assert.notEqual(retryKey, firstKey);
  assert.deepEqual(JSON.parse(socket.sent[1]), { type: "submit", key: retryKey, baseRevision: 2, command: retry });
  const afterRetry = apply(remote, retry);
  socket.ack(retryKey, 3, afterRetry);
  assert.equal(socket.sent.length, 2);
  assert.deepEqual(session.state.pending.map(({ key, status }) => ({ key, status })), [
    { key: secondKey, status: "conflict" },
  ]);
  assert.deepEqual(session.state.draft, draft);
  session.discard(secondKey);
  assert.deepEqual(session.state.optimistic, afterRetry);
  assert.equal(session.state.draft, null);
  assert.equal(session.state.error, undefined);
  session.destroy();
});

test("restores range presence and resends the pending frame after an acknowledgement timeout", () => {
  const { session, sockets, runTimer, timers } = setup();
  const [first] = sockets;
  const initial = newEnvelope();
  const selection = { sheetId: "s1", row: 0, col: 0, toRow: 1, toCol: 2 };
  session.setSelection(selection);
  first.snapshot(1, initial);
  const presence = JSON.stringify({ type: "presence", selection });
  assert.deepEqual(first.sent, [presence]);
  session.setSelection({ ...selection });
  assert.equal(first.sent.length, 1);
  const peers = [{ id: "remote", principalId: "user", selection }];
  first.receive({ type: "presence", peers });
  assert.deepEqual(session.state.peers, peers);

  const key = session.submit(setCell(0, 1));
  runTimer(1_000);
  assert.equal(first.readyState, 3);
  assert.equal(session.state.connection, "offline");
  assert.deepEqual(session.state.peers, []);
  runTimer(20);
  const second = sockets[1];
  second.snapshot(1, initial);
  assert.deepEqual(second.sent, [presence, first.sent[1]]);
  second.ack(key, 2, apply(initial, setCell(0, 1)));
  assert.equal(timers.size, 0);
  session.destroy();
  assert.equal(session.state.connection, "closed");
});
