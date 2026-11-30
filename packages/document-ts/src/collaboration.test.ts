import assert from "node:assert/strict";
import { test } from "node:test";
import { createCollaborationSession, type CollaborationSocket } from "./collaboration.js";
import { apply, defaultPageSetup, findBlock, GroveError, type Command, type Envelope } from "./document.js";

function doc(text: string): Envelope {
  return {
    schema: "grove.document",
    schemaVersion: 1,
    content: {
      type: "doc",
      content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text }] }],
    },
  };
}

function insert(from: number, text: string): Command {
  return { type: "document.insertText", target: { nodeId: "p1", from, to: from }, text };
}

function replace(from: number, to: number, text: string): Command {
  return { type: "document.replaceText", target: { nodeId: "p1", from, to }, text };
}

function textOf(env: Envelope | null): string | undefined {
  return env ? findBlock(env, "p1")?.content?.map((node) => node.text).join("") : undefined;
}

class TestSocket extends EventTarget implements CollaborationSocket {
  readyState = 0;
  readonly sent: Array<{ type: string; key?: string; baseRevision?: number; command?: Command }> = [];

  send(data: string): void {
    assert.equal(this.readyState, 1);
    this.sent.push(JSON.parse(data));
  }

  close(): void {
    this.readyState = 3;
    this.dispatchEvent(new Event("close"));
  }

  receive(data: object): void {
    this.readyState = 1;
    this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(data) }));
  }

  snapshot(revision: number, text: string): void {
    this.receive({ type: "snapshot", revision, snapshot: doc(text) });
  }

  ack(key: string, revision: number, text: string, replayed = false): void {
    this.receive({ type: "ack", key, revision, snapshot: doc(text), hash: "hash", replayed });
  }
}

function setup() {
  const sockets: TestSocket[] = [];
  const opens: Array<{ url: string; protocols: string[] }> = [];
  const timers = new Set<() => void>();
  let key = 0;
  const session = createCollaborationSession({
    baseUrl: "https://example.org/grove/",
    documentId: "d1",
    token: "signed.token",
    socketFactory: (url, protocols) => {
      opens.push({ url, protocols });
      const socket = new TestSocket();
      sockets.push(socket);
      return socket;
    },
    schedule: (callback) => {
      timers.add(callback);
      return () => { timers.delete(callback); };
    },
    createKey: () => "k" + ++key,
  });
  return {
    session,
    opens,
    sockets,
    tick: () => {
      const next = timers.values().next().value as (() => void) | undefined;
      assert.ok(next);
      timers.delete(next);
      next();
    },
  };
}

test("serializes submissions, emits pending status, and shows the authoritative acknowledgements", () => {
  const { session, sockets, opens } = setup();
  const first = sockets[0];
  assert.deepEqual(opens, [{
    url: "wss://example.org/grove/v1/documents/d1/sync",
    protocols: ["grove.sync.v1", "grove.annotations.v1", "grove.auth.signed.token"],
  }]);
  assert.throws(() => session.submit(insert(0, "?")), { code: "not_ready" });
  const statuses: string[] = [];
  const unsubscribe = session.subscribe((state) => statuses.push(state.connection));
  first.snapshot(1, "A");
  const one = session.submit(insert(1, "B"));
  const two = session.submit(insert(2, "C"));
  assert.equal(textOf(session.state.optimistic), "ABC");
  assert.equal(textOf(session.state.confirmed?.snapshot ?? null), "A");
  assert.deepEqual(session.state.pending.map((p) => p.status), ["in-flight", "queued"]);
  assert.deepEqual(first.sent, [{ type: "submit", key: one, baseRevision: 1, command: insert(1, "B") }]);

  first.ack(one, 2, "AB");
  assert.equal(first.sent.length, 2);
  assert.deepEqual(first.sent[1], { type: "submit", key: two, baseRevision: 2, command: insert(2, "C") });
  first.ack(two, 3, "ABC");
  assert.equal(session.state.confirmed?.revision, 3);
  assert.deepEqual(session.state.pending, []);
  assert.equal(textOf(session.state.optimistic), "ABC");
  assert.equal(statuses[0], "connecting");
  assert.equal(statuses.at(-1), "connected");
  unsubscribe();
  session.destroy();
});

test("accepts a Table snapshot and subsequent version 2 acknowledgements", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  const table = apply(doc("A"), {
    type: "document.insertTable", target: { nodeId: "p1", from: 0, to: 0 }, newId: "t1", rows: 1, cols: 2,
  });
  socket.receive({ type: "snapshot", revision: 2, snapshot: table });
  assert.equal(session.state.confirmed?.snapshot.schemaVersion, 2);
  const cell: Command = { type: "document.insertText", target: { nodeId: "t1:2", from: 0, to: 0 }, text: "Cell" };
  const key = session.submit(cell);
  assert.deepEqual(socket.sent[0], { type: "submit", key, baseRevision: 2, command: cell });
  socket.receive({ type: "ack", key, revision: 3, snapshot: apply(table, cell), hash: "hash" });
  assert.equal(session.state.confirmed?.revision, 3);
  assert.equal(findBlock(session.state.confirmed!.snapshot, "t1:2")?.content?.[0].text, "Cell");
  assert.deepEqual(session.state.pending, []);
  session.destroy();
});

test("accepts a version 3 image acknowledgement and sends a queued edit to the insertion anchor", (t) => {
  const { session, sockets } = setup();
  t.after(() => session.destroy());
  const socket = sockets[0];
  socket.snapshot(1, "A");
  const image: Command = {
    type: "document.insertImage", target: { nodeId: "p1", from: 0, to: 0 },
    newId: "image-1", assetId: "asset-1", alt: "Cafe\u0301 \ud800 🍵 \udc00",
  };
  const imageKey = session.submit(image);
  const edit = insert(1, "B");
  const editKey = session.submit(edit);
  const withImage = apply(doc("A"), image);
  assert.equal(session.state.optimistic?.schemaVersion, 3);
  assert.equal(textOf(session.state.optimistic), "AB");
  assert.equal(withImage.content.content?.[1]?.attrs?.alt, "Cafe\u0301 \uFFFD 🍵 \uFFFD");
  assert.deepEqual(socket.sent, [{ type: "submit", key: imageKey, baseRevision: 1, command: image }]);

  socket.receive({ type: "ack", key: imageKey, revision: 2, snapshot: withImage });
  assert.deepEqual(socket.sent[1], { type: "submit", key: editKey, baseRevision: 2, command: edit });
  const confirmed = apply(withImage, edit);
  socket.receive({ type: "ack", key: editKey, revision: 3, snapshot: confirmed });
  assert.deepEqual(session.state.pending, []);
  assert.equal(session.state.confirmed?.revision, 3);
  assert.equal(textOf(session.state.confirmed?.snapshot ?? null), "AB");
  assert.deepEqual(session.state.confirmed?.snapshot.content.content?.[1], withImage.content.content?.[1]);
});

test("rebases queued page setup across body edits and retains the draft across a peer's layout change", (t) => {
  const { session, sockets } = setup();
  t.after(() => session.destroy());
  const socket = sockets[0];
  socket.snapshot(1, "A");
  const layout = (header: string): Command => ({
    type: "document.setPageSetup", target: { nodeId: "", from: 0, to: 0 },
    pageSetup: { ...defaultPageSetup(), header },
  });
  const bodyKey = session.submit(insert(1, "B"));
  const initialSetup = layout("Initial header");
  const layoutKey = session.submit(initialSetup);
  socket.ack(bodyKey, 3, "AB, with a peer edit");
  assert.deepEqual(socket.sent[1], { type: "submit", key: layoutKey, baseRevision: 3, command: initialSetup });

  const configured = apply(doc("AB, with a peer edit"), initialSetup);
  socket.receive({ type: "ack", key: layoutKey, revision: 4, snapshot: configured });
  assert.equal(session.state.confirmed?.snapshot.schemaVersion, 4);
  assert.equal(session.state.optimistic?.pageSetup?.header, "Initial header");

  const bodyEdit = insert(0, "!");
  const blockingKey = session.submit(bodyEdit);
  const draftKey = session.submit(layout("Local header"));
  const changed = apply(apply(configured, bodyEdit), layout("Remote header"));
  socket.receive({ type: "ack", key: blockingKey, revision: 6, snapshot: changed });
  assert.equal(socket.sent.length, 3);
  assert.deepEqual(session.state.pending.map(({ key, status }) => ({ key, status })), [{ key: draftKey, status: "conflict" }]);
  assert.equal(session.state.optimistic?.pageSetup?.header, "Remote header");
  assert.equal(session.state.draft?.pageSetup?.header, "Local header");
});

test("reconnects, replays the frozen request, and never rolls back a newer snapshot", () => {
  const { session, sockets, tick } = setup();
  sockets[0].snapshot(1, "Hello");
  const one = session.submit(insert(5, "!"));
  const wireRequest = sockets[0].sent[0];
  sockets[0].close();
  assert.equal(session.state.connection, "offline");
  const two = session.submit(insert(6, "?"));
  assert.equal(textOf(session.state.optimistic), "Hello!?");
  assert.deepEqual(session.state.pending.map((p) => p.status), ["queued", "queued"]);

  tick();
  const resumed = sockets[1];
  resumed.snapshot(3, "XHello!");
  assert.deepEqual(resumed.sent[0], wireRequest);
  resumed.ack(one, 2, "Hello!", true);
  assert.equal(session.state.confirmed?.revision, 3);
  assert.equal(textOf(session.state.optimistic), "XHello!?");
  assert.deepEqual(resumed.sent[1], { type: "submit", key: two, baseRevision: 3, command: insert(7, "?") });

  resumed.ack(two, 4, "XHello!?");
  sockets[0].snapshot(99, "old connection");
  resumed.snapshot(3, "stale");
  assert.equal(session.state.confirmed?.revision, 4);
  assert.equal(textOf(session.state.optimistic), "XHello!?");
  assert.deepEqual(session.state.pending, []);
  session.destroy();
});

test("submits the first offline edit against the revision where it was authored", () => {
  const { session, sockets, tick } = setup();
  sockets[0].snapshot(1, "🌱");
  sockets[0].close();
  const key = session.submit(insert(1, "!"));
  tick();
  sockets[1].snapshot(2, "A🌱");
  assert.deepEqual(sockets[1].sent[0], { type: "submit", key, baseRevision: 1, command: insert(1, "!") });
  sockets[1].ack(key, 3, "A🌱!");
  assert.equal(textOf(session.state.optimistic), "A🌱!");
  session.destroy();
});

test("keeps rejected intent and its draft until the host supplies a fresh command", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  socket.snapshot(1, "one");
  const key = session.submit(replace(0, 3, "two"));
  socket.receive({ type: "error", key, code: "conflict", message: "overlap", revision: 2, snapshot: doc("ONE") });

  assert.equal(textOf(session.state.optimistic), "ONE");
  assert.equal(textOf(session.state.draft), "two");
  assert.equal(session.state.pending[0].status, "conflict");
  assert.deepEqual(session.state.pending[0].command, replace(0, 3, "two"));
  assert.throws(() => session.submit(insert(0, "?")), (error) => error instanceof GroveError && error.code === "conflict");
  const retryKey = session.retry(key, replace(0, 3, "TWO"));
  assert.notEqual(retryKey, key);
  assert.deepEqual(socket.sent[1], { type: "submit", key: retryKey, baseRevision: 2, command: replace(0, 3, "TWO") });
  socket.ack(retryKey, 3, "TWO");
  assert.equal(session.state.draft, null);
  assert.equal(textOf(session.state.optimistic), "TWO");
  session.destroy();
});

test("does not silently retarget queued edits on ambiguous repeated characters", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  socket.snapshot(1, "aaa");
  const first = session.submit(insert(0, "X"));
  const second = session.submit(replace(2, 3, "B"));
  socket.ack(first, 3, "Xaaaa");

  assert.equal(socket.sent.length, 1);
  assert.equal(session.state.pending[0].status, "conflict");
  assert.equal(textOf(session.state.optimistic), "Xaaaa");
  assert.equal(textOf(session.state.draft), "XaBa");
  session.discard(second);
  assert.deepEqual(session.state.pending, []);
  assert.equal(session.state.draft, null);
  session.destroy();
});

test("review preserves the authored block across retargeting, reconnect and a stale resolution", (t) => {
  const { session, sockets, tick } = setup();
  t.after(() => session.destroy());
  const socket = sockets[0];
  socket.snapshot(1, "one abc");
  const first = session.submit(insert(0, "!"));
  const edit = session.submit(replace(5, 8, "mine"));
  socket.ack(first, 3, "Z!one abc");
  assert.deepEqual(socket.sent.at(-1)?.command, replace(6, 9, "mine"));
  socket.receive({ type: "error", key: edit, code: "conflict", message: "overlap", revision: 4, snapshot: doc("Z!one shared") });
  assert.deepEqual(session.state.pending[0].review, {
    target: { nodeId: "p1", from: 5, to: 8 }, originalText: "!one abc", sharedText: "Z!one shared",
    draftText: "!one mine", editable: true,
  });
  assert.throws(() => session.retry(edit, replace(6, 12, "reviewed"), 3), { code: "conflict" });
  const resolution = session.retry(edit, replace(6, 12, "reviewed"), 4);
  const request = socket.sent.at(-1);
  assert.deepEqual(request, { type: "resolve", key: resolution, baseRevision: 4, command: replace(6, 12, "reviewed") });
  assert.equal(session.state.confirmed?.revision, 4);

  socket.close();
  tick();
  const resumed = sockets[1];
  resumed.snapshot(5, "Z!one peer");
  assert.deepEqual(resumed.sent.at(-1), request);
  resumed.receive({ type: "error", key: resolution, code: "conflict", message: "changed", revision: 5, snapshot: doc("Z!one peer") });
  assert.deepEqual(session.state.pending[0].review, {
    target: { nodeId: "p1", from: 5, to: 8 }, originalText: "!one abc", sharedText: "Z!one peer",
    draftText: "Z!one reviewed", editable: true,
  });
  const retry = session.retry(resolution, replace(6, 10, "both"), 5);
  resumed.ack(retry, 6, "Z!one both");
  assert.deepEqual(session.state.pending, []);
  assert.equal(textOf(session.state.confirmed?.snapshot ?? null), "Z!one both");
});

test("review keeps a copyable text draft when the shared block has been deleted", (t) => {
  const { session, sockets } = setup();
  t.after(() => session.destroy());
  const socket = sockets[0];
  socket.snapshot(1, "original");
  const key = session.submit(replace(0, 8, "draft"));
  const removed = doc("other block");
  removed.content.content![0].attrs!.id = "p2";
  socket.receive({ type: "error", key, code: "conflict", message: "removed", revision: 2, snapshot: removed });
  assert.deepEqual(session.state.pending[0].review, {
    target: { nodeId: "p1", from: 0, to: 8 }, originalText: "original", sharedText: undefined,
    draftText: "draft", editable: false,
  });
  session.discard(key);
  assert.equal(session.state.draft, null);
  assert.deepEqual(session.state.confirmed?.snapshot, removed);
});

test("GROVE-149: undo and redo submit inverse intents from their authoritative acknowledgements", (t) => {
  const { session, sockets, tick } = setup();
  t.after(() => session.destroy());
  const socket = sockets[0];
  socket.snapshot(1, "AB");
  const key = session.submit(insert(1, "X"));
  assert.equal(session.undo?.(), true);
  assert.equal(socket.sent.length, 1);

  // The server accepted the edit after a peer prepended P, shifting the target.
  socket.receive({ type: "ack", key, revision: 3, snapshot: doc("PAXB"), textEdit: {
    target: { nodeId: "p1", from: 2, to: 2 }, before: findBlock(doc("PAB"), "p1"),
  } });
  socket.snapshot(4, "QPAXB");
  assert.equal(session.undo?.(), true);
  const undo = socket.sent.at(-1)!;
  assert.deepEqual(undo, { type: "submit", key: "k2", baseRevision: 3, command: replace(2, 3, "") });
  assert.equal(textOf(session.state.optimistic), "QPAXB");

  socket.close();
  tick();
  const resumed = sockets[1];
  resumed.snapshot(5, "QPAB");
  assert.deepEqual(resumed.sent.at(-1), undo);
  resumed.receive({ type: "ack", key: undo.key, revision: 5, replayed: true, snapshot: doc("QPAB"), textEdit: {
    target: { nodeId: "p1", from: 3, to: 4 }, before: findBlock(doc("QPAXB"), "p1"),
  } });
  resumed.snapshot(6, "QPAB!");
  assert.equal(session.redo?.(), true);
  const redo = resumed.sent.at(-1)!;
  assert.equal(redo.key, "k3");
  assert.equal(redo.baseRevision, 5);
  assert.deepEqual(redo.command?.target, { nodeId: "p1", from: 3, to: 3 });
  assert.equal(redo.command?.text, "X");
  resumed.receive({ type: "ack", key: redo.key, revision: 7, snapshot: doc("QPAXB!"), textEdit: {
    target: { nodeId: "p1", from: 3, to: 3 }, before: findBlock(doc("QPAB!"), "p1"),
  } });
  assert.equal(textOf(session.state.optimistic), "QPAXB!");
  assert.deepEqual(session.state.pending, []);
  assert.equal(session.redo?.(), false);
});

test("GROVE-149: rejected undo preserves the local inverse for review without changing shared text", (t) => {
  const { session, sockets } = setup();
  t.after(() => session.destroy());
  const socket = sockets[0];
  socket.snapshot(1, "AB");
  const key = session.submit(insert(1, "X"));
  socket.receive({ type: "ack", key, revision: 2, snapshot: doc("AXB"), textEdit: {
    target: { nodeId: "p1", from: 1, to: 1 }, before: findBlock(doc("AB"), "p1"),
  } });
  socket.snapshot(3, "AYB");
  assert.equal(session.undo?.(), true);
  const attempt = socket.sent.at(-1)!;
  socket.receive({ type: "error", key: attempt.key, code: "conflict", message: "overlap", revision: 3, snapshot: doc("AYB") });
  assert.equal(textOf(session.state.optimistic), "AYB");
  assert.equal(textOf(session.state.draft), "AB");
  assert.deepEqual(session.state.pending[0].review, {
    target: { nodeId: "p1", from: 1, to: 2 }, originalText: "AXB", sharedText: "AYB", draftText: "AB", editable: true,
  });

  const resolution = session.retry(attempt.key!, replace(1, 2, "!"), 3);
  socket.receive({ type: "ack", key: resolution, revision: 4, snapshot: doc("A!B"), textEdit: {
    target: { nodeId: "p1", from: 1, to: 2 }, before: findBlock(doc("AYB"), "p1"),
  } });
  assert.equal(session.state.draft, null);
  assert.equal(session.redo?.(), true);
  assert.deepEqual(socket.sent.at(-1)?.command, replace(1, 2, "Y"));
});

test("GROVE-149: a mixed-mark inverse goes directly to copyable review", (t) => {
  const { session, sockets } = setup();
  t.after(() => session.destroy());
  const socket = sockets[0];
  const original = doc("ab");
  findBlock(original, "p1")!.content = [
    { type: "text", text: "a", marks: [{ type: "bold" }] },
    { type: "text", text: "b", marks: [{ type: "italic" }] },
  ];
  socket.receive({ type: "snapshot", revision: 1, snapshot: original });
  const command = replace(1, 2, "X");
  const key = session.submit(command);
  const edited = apply(original, command);
  socket.receive({ type: "ack", key, revision: 2, snapshot: edited, textEdit: {
    target: command.target, before: findBlock(original, "p1"),
  } });
  assert.equal(session.undo?.(), true);
  assert.equal(socket.sent.length, 1);
  const pending = session.state.pending[0];
  assert.equal(pending.status, "conflict");
  assert.equal(pending.review?.editable, false);
  assert.equal(pending.review?.draftText, "ab");
  assert.deepEqual(session.state.draft, original);
  assert.equal(textOf(session.state.optimistic), "aX");
  session.discard(pending.key);
  assert.equal(textOf(session.state.optimistic), "aX");
  assert.equal(session.redo?.(), false);
});

test("GROVE-149: native history keeps priority after an acknowledged non-text operation", (t) => {
  const { session, sockets } = setup();
  t.after(() => session.destroy());
  const socket = sockets[0];
  socket.snapshot(1, "A");
  const key = session.submit(insert(1, "B"));
  socket.receive({ type: "ack", key, revision: 2, snapshot: doc("AB"), textEdit: {
    target: { nodeId: "p1", from: 1, to: 1 }, before: findBlock(doc("A"), "p1"),
  } });
  const layout: Command = {
    type: "document.setPageSetup", target: { nodeId: "", from: 0, to: 0 }, pageSetup: defaultPageSetup(),
  };
  const layoutKey = session.submit(layout);
  socket.receive({ type: "ack", key: layoutKey, revision: 3, snapshot: apply(doc("AB"), layout) });
  assert.equal(session.undo?.(), false);
  assert.equal(socket.sent.length, 2);
});

test("keeps queued insertions for review when their inherited mark changes", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  socket.snapshot(1, "abc");
  const first = session.submit(insert(3, "d"));
  session.submit(insert(1, "X"));

  const snapshot = doc("unused");
  findBlock(snapshot, "p1")!.content = [
    { type: "text", text: "a", marks: [{ type: "bold" }] },
    { type: "text", text: "bcd" },
  ];
  socket.receive({ type: "ack", key: first, revision: 3, snapshot });

  assert.equal(socket.sent.length, 1);
  assert.equal(session.state.pending[0].status, "conflict");
  assert.equal(textOf(session.state.optimistic), "abcd");
  assert.equal(textOf(session.state.draft), "aXbcd");
  session.destroy();
});

test("shares presence, retries a missing acknowledgement, and stops after destroy", () => {
  const { session, sockets, tick } = setup();
  const selection = { nodeId: "p1", from: 0, to: 1 };
  session.setSelection(selection);
  sockets[0].snapshot(1, "A");
  assert.deepEqual(sockets[0].sent[0], { type: "presence", selection });
  const peers = [{ id: "remote", principalId: "person", selection: null }];
  sockets[0].receive({ type: "presence", peers });
  assert.deepEqual(session.state.peers, peers);

  session.submit(insert(1, "B"));
  tick(); // acknowledgement timeout
  assert.equal(session.state.connection, "offline");
  assert.deepEqual(session.state.peers, []);
  tick(); // reconnect
  sockets[1].snapshot(1, "A");
  assert.deepEqual(sockets[1].sent, sockets[0].sent);
  session.destroy();
  assert.equal(session.state.connection, "closed");
  assert.equal(sockets[1].readyState, 3);
  assert.throws(() => session.reconnect(), { code: "closed" });
});
