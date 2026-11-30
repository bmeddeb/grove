import assert from "node:assert/strict";
import { test } from "node:test";
import { createCollaborationSession, type AnnotationSession, type CollaborationSocket } from "./collaboration.js";
import type { AnnotationEvent } from "./annotation-client.js";
import { findBlock, type Command, type Envelope } from "./document.js";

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

const insert = (from: number, text: string): Command =>
  ({ type: "document.insertText", target: { nodeId: "p1", from, to: from }, text });

const textOf = (env: Envelope | null): string | undefined =>
  env ? findBlock(env, "p1")?.content?.map((n) => n.text).join("") : undefined;

class TestSocket extends EventTarget implements CollaborationSocket {
  readyState = 0;
  readonly sent: unknown[] = [];
  send(data: string): void {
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
}

function setup(onAnnotation?: (e: AnnotationEvent) => void) {
  const sockets: TestSocket[] = [];
  const timers = new Set<() => void>();
  let key = 0;
  const session: AnnotationSession = createCollaborationSession({
    baseUrl: "https://example.org/grove/",
    documentId: "d1",
    token: "tok",
    socketFactory: () => {
      const socket = new TestSocket();
      sockets.push(socket);
      return socket;
    },
    schedule: (callback) => {
      timers.add(callback);
      return () => { timers.delete(callback); };
    },
    createKey: () => "k" + ++key,
    onAnnotation,
  });
  return { session, sockets };
}

test("annotation broadcasts reach subscribeAnnotations and onAnnotation without advancing the confirmed revision", () => {
  const seenOption: AnnotationEvent[] = [];
  const { session, sockets } = setup((e) => seenOption.push(e));
  const socket = sockets[0];
  const seen: AnnotationEvent[] = [];
  session.subscribeAnnotations((e) => seen.push(e));
  socket.snapshot(1, "A");
  assert.equal(session.state.confirmed?.revision, 1);

  const event = { type: "annotation", kind: "comment", action: "created", thread: { id: "t1", version: 1 } };
  socket.receive(event);
  assert.equal(seen.length, 1);
  assert.equal(seen[0].kind, "comment");
  assert.equal(seen[0].action, "created");
  assert.equal(seen[0].thread?.id, "t1");
  assert.equal(seenOption.length, 1);
  // The content revision and optimistic text are untouched.
  assert.equal(session.state.confirmed?.revision, 1);
  assert.equal(textOf(session.state.optimistic), "A");
  assert.equal(session.state.error, undefined);
  session.destroy();
});

test("an annotation frame carrying a stray revision never advances the confirmed content revision", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  socket.snapshot(3, "ABC");
  socket.receive({ type: "annotation", kind: "suggestion", action: "accepted", revision: 99, suggestion: { id: "s1", version: 2 } });
  assert.equal(session.state.confirmed?.revision, 3);
  assert.equal(textOf(session.state.confirmed?.snapshot ?? null), "ABC");
  session.destroy();
});

test("suggestion annotation payloads are delivered with their entity", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  const seen: AnnotationEvent[] = [];
  session.subscribeAnnotations((e) => seen.push(e));
  socket.snapshot(1, "A");
  socket.receive({ type: "annotation", kind: "suggestion", action: "proposed", suggestion: { id: "s1", status: "open", version: 1 } });
  assert.equal(seen.length, 1);
  assert.equal(seen[0].suggestion?.id, "s1");
  assert.equal(seen[0].suggestion?.status, "open");
  session.destroy();
});

test("unknown message types are ignored, not flagged invalid", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  socket.snapshot(1, "A");
  socket.receive({ type: "future_feature", payload: { anything: true } });
  socket.receive({ type: "another_unknown", revision: 42 });
  assert.equal(session.state.connection, "connected");
  assert.equal(session.state.error, undefined);
  assert.equal(session.state.confirmed?.revision, 1);
  session.destroy();
});

test("malformed known messages still flag invalid_message", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  socket.snapshot(1, "A");
  socket.receive({ type: "snapshot" }); // missing revision/snapshot
  assert.equal(session.state.error?.code, "invalid_message");
  session.destroy();
});

test("a malformed annotation frame (missing kind/action) flags invalid_message", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  socket.snapshot(1, "A");
  socket.receive({ type: "annotation", action: "created" });
  assert.equal(session.state.error?.code, "invalid_message");
  session.destroy();
});

test("annotation events do not disturb an in-flight submission queue", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  socket.snapshot(1, "A");
  const key = session.submit(insert(1, "B"));
  assert.deepEqual(session.state.pending.map((p) => p.status), ["in-flight"]);
  socket.receive({ type: "annotation", kind: "comment", action: "replied", message: { id: "m1", version: 1 } });
  assert.deepEqual(session.state.pending.map((p) => p.status), ["in-flight"]);
  assert.equal(session.state.confirmed?.revision, 1);
  assert.equal(textOf(session.state.optimistic), "AB");
  // The pending submission is still answered normally afterwards.
  socket.receive({ type: "ack", key, revision: 2, snapshot: doc("AB") });
  assert.equal(session.state.confirmed?.revision, 2);
  assert.deepEqual(session.state.pending, []);
  session.destroy();
});

test("unsubscribing stops annotation delivery", () => {
  const { session, sockets } = setup();
  const socket = sockets[0];
  const seen: AnnotationEvent[] = [];
  const unsubscribe = session.subscribeAnnotations((e) => seen.push(e));
  socket.snapshot(1, "A");
  socket.receive({ type: "annotation", kind: "comment", action: "created", thread: { id: "t1" } });
  unsubscribe();
  socket.receive({ type: "annotation", kind: "comment", action: "resolved", thread: { id: "t1" } });
  assert.equal(seen.length, 1);
  session.destroy();
});
test("the session offers the annotation capability alongside grove.sync.v1 (GROVE-199)", () => {
  let offered: string[] = [];
  const session = createCollaborationSession({
    baseUrl: "https://example.org/grove/",
    documentId: "d1",
    token: "tok",
    socketFactory: (_url, protocols) => {
      offered = protocols;
      return new TestSocket();
    },
    schedule: () => () => {},
  });
  // Pre-S5 servers gate annotation broadcasts on this opt-in; the negotiated
  // protocol stays grove.sync.v1 and the credential offer is unchanged.
  assert.deepEqual(offered, ["grove.sync.v1", "grove.annotations.v1", "grove.auth.tok"]);
  session.destroy();
});
