import { test } from "node:test";
import assert from "node:assert/strict";
import { createDocumentSession, type GroveTransport } from "./session.js";
import type { Envelope } from "./document.js";

const env = (text: string): Envelope => ({
  schema: "grove.document",
  schemaVersion: 1,
  content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text }] }] },
});

test("session loads, coalesces saves, confirms revision, exposes user", async () => {
  const calls: Array<{ base: number; text: string }> = [];
  const transport: GroveTransport = {
    load: async () => ({ envelope: env("Hello"), revision: 1 }),
    save: async (_id, base, e) => {
      calls.push({ base, text: e.content.content![0].content![0].text! });
      return { status: "accepted", revision: 2 };
    },
  };
  const session = await createDocumentSession({ documentId: "d1", transport, user: { id: "u1" }, saveDelayMs: 0 });
  assert.equal(session.user.id, "u1");
  assert.equal(session.state.status, "confirmed");
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  assert.equal(session.state.status, "pending");
  await session.flush();
  assert.equal(session.state.status, "confirmed");
  assert.equal(session.state.revision, 2);
  assert.equal(calls[0].base, 1);
  assert.equal(calls[0].text, "Hello!");
  session.destroy();
});

test("session conflict triggers refetch-and-reset", async () => {
  const transport: GroveTransport = {
    load: async () => ({ envelope: env("Hello"), revision: 1 }),
    save: async () => ({ status: "conflict", head: { envelope: env("Remote"), revision: 5 } }),
  };
  const session = await createDocumentSession({ documentId: "d1", transport, user: { id: "u1" }, saveDelayMs: 0 });
  session.editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  await session.flush();
  assert.equal(session.state.status, "conflict");
  assert.equal(session.state.revision, 5);
  assert.equal(session.editor.getEnvelope().content.content![0].content![0].text, "Remote");
  session.destroy();
});