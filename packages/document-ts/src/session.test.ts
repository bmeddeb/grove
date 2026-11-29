// Session tests drive the Go command contract: intent-only submissions with
// baseRevision CAS and idempotency keys, one request in flight, coalesced
// commands, conflict refetch-and-reset, and authoritative reconciliation.
import "./domsetup.js";
import { test } from "node:test";
import assert from "node:assert/strict";
import { createDocumentSession, coalesceCommands, type GroveTransport, type SubmitResult } from "./session.js";
import { apply, type Command, type Envelope } from "./document.js";

const env = (text: string): Envelope => ({
  schema: "grove.document",
  schemaVersion: 1,
  content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text }] }] },
});

const textOf = (e: Envelope) => e.content.content![0].content!.map((n) => n.text ?? "").join("");

interface SubmitCall {
  base: number;
  key: string;
  command: Command;
}

// goLikeTransport mimics the Go service: CAS on baseRevision, applies the intent
// to its own head, and returns the new revision plus authoritative snapshot.
function goLikeTransport(initial: Envelope, revision: number) {
  let head = initial;
  let headRevision = revision;
  const calls: SubmitCall[] = [];
  const transport: GroveTransport = {
    load: async () => ({ envelope: head, revision: headRevision }),
    submit: async (_id, base, key, command) => {
      calls.push({ base, key, command });
      if (base !== headRevision) return { status: "conflict" };
      head = apply(head, command);
      headRevision += 1;
      return { status: "accepted", revision: headRevision, snapshot: head };
    },
  };
  return { transport, calls, head: () => head, revision: () => headRevision };
}

test("session submits coalesced intent commands, not snapshots", async () => {
  const server = goLikeTransport(env("Hello"), 1);
  const session = await createDocumentSession({
    documentId: "d1", transport: server.transport, user: { id: "u1" }, saveDelayMs: 0,
  });
  assert.equal(session.user.id, "u1");
  assert.equal(session.state.status, "confirmed");
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 6, to: 6 }, text: "?" });
  assert.equal(session.state.status, "pending");
  await session.flush();
  assert.equal(session.state.status, "confirmed");
  assert.equal(session.state.revision, 2);
  // The burst coalesced into a single intent against base revision 1.
  assert.equal(server.calls.length, 1);
  assert.equal(server.calls[0].base, 1);
  assert.ok(server.calls[0].key.length > 0);
  assert.equal(server.calls[0].command.type, "document.insertText");
  assert.equal(server.calls[0].command.text, "!?");
  assert.equal(textOf(server.head()), "Hello!?");
  session.destroy();
});

test("session retries a transport image read after confirmation and revokes the object URL", async (t) => {
  const server = goLikeTransport(env("Hello"), 1);
  const reads: Array<{ documentId: string; assetId: string; signal: AbortSignal }> = [];
  server.transport.readImage = async (documentId, assetId, signal) => {
    reads.push({ documentId, assetId, signal });
    if (server.revision() === 1) throw new Error("Asset not yet pinned");
    return new Blob(["image bytes"], { type: "image/png" });
  };
  const objectURLs = document.defaultView!.URL;
  const originalCreate = objectURLs.createObjectURL;
  const originalRevoke = objectURLs.revokeObjectURL;
  const revoked: string[] = [];
  const loadedURL = "blob:https://grove.test/loaded-image";
  objectURLs.createObjectURL = () => loadedURL;
  objectURLs.revokeObjectURL = (url) => { revoked.push(url); };
  const host = document.createElement("div");
  const session = await createDocumentSession({
    documentId: "d1", transport: server.transport, user: { id: "u1" }, element: host,
  });
  t.after(() => {
    session.destroy();
    if (originalCreate) objectURLs.createObjectURL = originalCreate;
    else Reflect.deleteProperty(objectURLs, "createObjectURL");
    if (originalRevoke) objectURLs.revokeObjectURL = originalRevoke;
    else Reflect.deleteProperty(objectURLs, "revokeObjectURL");
  });

  session.editor.insertImage("uploaded-a", "Diagram");
  assert.equal(host.querySelector("figure")?.textContent, "Diagram");
  await session.flush();
  assert.equal(host.querySelector("img")?.src, loadedURL);
  assert.deepEqual(reads.map(({ documentId, assetId }) => ({ documentId, assetId })), [
    { documentId: "d1", assetId: "uploaded-a" }, { documentId: "d1", assetId: "uploaded-a" },
  ]);
  assert.equal(reads[0].signal.aborted, true);

  session.editor.removeSelectedImage();
  assert.equal(host.querySelector("img"), null);
  assert.equal(reads[1].signal.aborted, true);
  assert.deepEqual(revoked, [loadedURL]);
});

test("session conflict triggers refetch-and-reset and drops pending intents", async () => {
  let loads = 0;
  const transport: GroveTransport = {
    load: async () => {
      loads += 1;
      return loads === 1 ? { envelope: env("Hello"), revision: 1 } : { envelope: env("Remote"), revision: 5 };
    },
    submit: async () => ({ status: "conflict" }),
  };
  const session = await createDocumentSession({ documentId: "d1", transport, user: { id: "u1" }, saveDelayMs: 0 });
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  await session.flush();
  assert.equal(session.state.status, "conflict");
  assert.equal(session.state.revision, 5);
  assert.equal(textOf(session.editor.getEnvelope()), "Remote");
  assert.equal(loads, 2);
  session.destroy();
});

test("overlapping saves: one in flight, newer edits go against the accepted revision", async () => {
  const calls: SubmitCall[] = [];
  let head = env("Hello");
  let headRevision = 1;
  let releaseFirst!: (r: SubmitResult) => void;
  const firstGate = new Promise<SubmitResult>((resolve) => { releaseFirst = resolve; });
  const transport: GroveTransport = {
    load: async () => ({ envelope: head, revision: headRevision }),
    submit: async (_id, base, key, command) => {
      calls.push({ base, key, command });
      if (calls.length === 1) {
        const r = await firstGate;
        if (r.status === "accepted") { head = r.snapshot!; headRevision = r.revision; }
        return r;
      }
      if (base !== headRevision) return { status: "conflict" };
      head = apply(head, command);
      headRevision += 1;
      return { status: "accepted", revision: headRevision, snapshot: head };
    },
  };
  const session = await createDocumentSession({ documentId: "d1", transport, user: { id: "u1" }, saveDelayMs: 0 });
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  const flushing = session.flush();
  await Promise.resolve();
  assert.equal(calls.length, 1, "first submission started");
  // Newer edits arrive while the first response is still deferred.
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 6, to: 6 }, text: "?" });
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 7, to: 7 }, text: "." });
  await Promise.resolve();
  assert.equal(calls.length, 1, "no second request while one is in flight");
  assert.equal(session.state.status, "pending");
  releaseFirst({ status: "accepted", revision: 2, snapshot: env("Hello!") });
  await flushing;
  assert.equal(calls.length, 2, "pending edits submitted after acceptance");
  assert.equal(calls[1].base, 2, "second submission uses the accepted revision");
  assert.notEqual(calls[0].key, calls[1].key, "distinct idempotency keys");
  assert.equal(calls[1].command.text, "?.", "newer edits coalesced, none discarded");
  assert.equal(session.state.status, "confirmed");
  assert.equal(session.state.revision, 3);
  assert.equal(textOf(session.editor.getEnvelope()), "Hello!?.");
  assert.equal(textOf(head), "Hello!?.");
  session.destroy();
});

test("accepted authoritative snapshot replaces divergent optimistic state", async () => {
  const transport: GroveTransport = {
    load: async () => ({ envelope: env("Hello"), revision: 1 }),
    // The server's authoritative result differs from the optimistic draft.
    submit: async () => ({ status: "accepted", revision: 2, snapshot: env("Hello (authoritative)") }),
  };
  const session = await createDocumentSession({ documentId: "d1", transport, user: { id: "u1" }, saveDelayMs: 0 });
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  await session.flush();
  assert.equal(textOf(session.editor.getEnvelope()), "Hello (authoritative)");
  assert.equal(session.state.status, "confirmed");
  session.destroy();
});

test("transport failure keeps edits pending for a later retry", async () => {
  let fail = true;
  const server = goLikeTransport(env("Hello"), 1);
  const transport: GroveTransport = {
    load: server.transport.load,
    submit: async (id, base, key, command) => {
      if (fail) throw new Error("network down");
      return server.transport.submit(id, base, key, command);
    },
  };
  const session = await createDocumentSession({ documentId: "d1", transport, user: { id: "u1" }, saveDelayMs: 0 });
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  await session.flush();
  assert.equal(session.state.status, "pending");
  assert.equal(textOf(session.editor.getEnvelope()), "Hello!");
  fail = false;
  await session.flush();
  assert.equal(session.state.status, "confirmed");
  assert.equal(textOf(server.head()), "Hello!");
  session.destroy();
});

test("lost acceptance retries the exact submission before sending newer edits", async () => {
  const server = goLikeTransport(env("Hello"), 1);
  const calls: SubmitCall[] = [];
  let committed: SubmitResult | undefined;
  let loads = 0;
  const transport: GroveTransport = {
    load: async (id) => {
      loads++;
      return server.transport.load(id);
    },
    submit: async (id, base, key, command) => {
      calls.push({ base, key, command });
      if (committed && key === calls[0].key) {
        assert.deepEqual(calls.at(-1), calls[0]);
        return committed;
      }
      const result = await server.transport.submit(id, base, key, command);
      if (calls.length === 1) {
        committed = result;
        throw new Error("response lost after commit");
      }
      return result;
    },
  };
  const session = await createDocumentSession({ documentId: "d1", transport, user: { id: "u1" }, saveDelayMs: 1000 });
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  await session.flush();
  assert.equal(server.revision(), 2);
  assert.equal(session.state.status, "pending");
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 6, to: 6 }, text: "?" });
  await session.flush();
  assert.equal(calls.length, 3);
  assert.deepEqual(calls[1], calls[0]);
  assert.equal(calls[2].base, 2);
  assert.notEqual(calls[2].key, calls[0].key);
  assert.equal(loads, 1);
  assert.equal(textOf(server.head()), "Hello!?");
  assert.equal(textOf(session.editor.getEnvelope()), "Hello!?");
  assert.deepEqual(session.state, { status: "confirmed", revision: 3 });
  session.destroy();
});

test("coalesceCommands merges only adjacent inserts in the same block", () => {
  const ins = (nodeId: string, from: number, text: string): Command => ({
    type: "document.insertText", target: { nodeId, from, to: from }, text,
  });
  const merged = coalesceCommands([ins("p1", 5, "!"), ins("p1", 6, "?"), ins("p2", 0, "x"), ins("p1", 0, "y")]);
  assert.equal(merged.length, 3);
  assert.equal(merged[0].text, "!?");
  assert.equal(merged[1].target.nodeId, "p2");
  assert.equal(merged[2].text, "y");
});
