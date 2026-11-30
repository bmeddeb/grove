import assert from "node:assert/strict";
import { test } from "node:test";
import {
  createAnnotationClient,
  retryOnConflict,
  AnnotationConflictError,
  type CommentThread,
  type Suggestion,
} from "./annotation-client.js";
import { GroveError, type Command, type Envelope } from "./document.js";

interface Recorded {
  url: string;
  method: string;
  auth: string | null;
  body: any;
}

// mockFetch builds a fetch stub that records requests and answers from a router.
function mockFetch(router: (req: Recorded) => { status: number; json: unknown }) {
  const requests: Recorded[] = [];
  const fetch = async (url: string, init?: RequestInit): Promise<Response> => {
    const headers = new Headers(init?.headers);
    const req: Recorded = {
      url,
      method: init?.method ?? "GET",
      auth: headers.get("Authorization"),
      body: typeof init?.body === "string" ? JSON.parse(init.body) : undefined,
    };
    requests.push(req);
    const { status, json } = router(req);
    return new Response(JSON.stringify(json), { status, headers: { "Content-Type": "application/json" } });
  };
  return { fetch, requests };
}

const thread = (over: Partial<CommentThread> = {}): CommentThread => ({
  id: "t1",
  documentId: "d1",
  tenantId: "ten1",
  anchor: { nodeId: "p1", from: 0, to: 3 },
  orphaned: false,
  resolved: false,
  createdBy: "u1",
  createdAt: "2026-11-30T00:00:00Z",
  version: 1,
  messages: [{
    id: "m1", threadId: "t1", tenantId: "ten1", authorId: "u1",
    createdAt: "2026-11-30T00:00:00Z", body: "hello", deleted: false, version: 1,
  }],
  ...over,
});

const suggestion = (over: Partial<Suggestion> = {}): Suggestion => ({
  id: "s1",
  documentId: "d1",
  tenantId: "ten1",
  command: { type: "document.insertText", target: { nodeId: "p1", from: 0, to: 0 }, text: "X" },
  baseRevision: 1,
  anchor: { nodeId: "p1", from: 0, to: 0 },
  orphaned: false,
  status: "open",
  authorId: "u1",
  createdAt: "2026-11-30T00:00:00Z",
  version: 1,
  ...over,
});

const client = (fetch: (url: string, init?: RequestInit) => Promise<Response>) =>
  createAnnotationClient({ documentId: "d1", baseUrl: "https://example.org/grove/", token: "tok", fetch });

test("createThread posts the anchor, body and key with bearer auth and returns the full thread", async () => {
  const { fetch, requests } = mockFetch(() => ({ status: 201, json: thread() }));
  const result = await client(fetch).createThread({ anchor: { nodeId: "p1", from: 0, to: 3 }, body: "hello", idempotencyKey: "key-1" });
  assert.equal(result.id, "t1");
  assert.equal(requests.length, 1);
  assert.equal(requests[0].method, "POST");
  assert.equal(requests[0].url, "https://example.org/grove/v1/documents/d1/comments");
  assert.equal(requests[0].auth, "Bearer tok");
  assert.deepEqual(requests[0].body, { anchor: { nodeId: "p1", from: 0, to: 3 }, body: "hello", idempotencyKey: "key-1" });
});

test("a document-level create sends a null anchor and omits an absent idempotency key", async () => {
  const { fetch, requests } = mockFetch(() => ({ status: 201, json: thread({ anchor: null }) }));
  await client(fetch).createThread({ body: "note" });
  assert.deepEqual(requests[0].body, { anchor: null, body: "note" });
});

test("keyed creates replay the stored outcome for the same idempotency key", async () => {
  const stored = thread({ id: "t-replay" });
  const seen: string[] = [];
  const { fetch } = mockFetch((req) => {
    seen.push(req.body.idempotencyKey);
    return { status: 201, json: stored };
  });
  const c = client(fetch);
  const first = await c.createThread({ body: "hello", idempotencyKey: "dup" });
  const second = await c.createThread({ body: "hello", idempotencyKey: "dup" });
  assert.deepEqual(seen, ["dup", "dup"]);
  assert.equal(first.id, "t-replay");
  assert.equal(second.id, "t-replay");
});

test("listComments forwards the status filter and unwraps the threads array", async () => {
  const { fetch, requests } = mockFetch(() => ({ status: 200, json: { threads: [thread()] } }));
  const result = await client(fetch).listComments("open");
  assert.equal(result.length, 1);
  assert.equal(requests[0].url, "https://example.org/grove/v1/documents/d1/comments?status=open");
});

test("reply, edit, delete, resolve and reopen target the thread routes with CAS versions", async () => {
  const { fetch, requests } = mockFetch(() => ({ status: 200, json: thread() }));
  const c = client(fetch);
  await c.reply("t1", { body: "reply", idempotencyKey: "rk" });
  await c.editMessage("t1", "m1", { body: "edited", baseVersion: 1 });
  await c.deleteMessage("t1", "m1", 2);
  await c.resolveThread("t1", 3);
  await c.reopenThread("t1", 4);
  assert.deepEqual(requests.map((r) => [r.method, new URL(r.url).pathname, r.body]), [
    ["POST", "/grove/v1/documents/d1/comments/t1/messages", { body: "reply", idempotencyKey: "rk" }],
    ["PATCH", "/grove/v1/documents/d1/comments/t1/messages/m1", { body: "edited", baseVersion: 1 }],
    ["DELETE", "/grove/v1/documents/d1/comments/t1/messages/m1", { baseVersion: 2 }],
    ["POST", "/grove/v1/documents/d1/comments/t1/resolve", { baseVersion: 3 }],
    ["POST", "/grove/v1/documents/d1/comments/t1/reopen", { baseVersion: 4 }],
  ]);
});

test("a stale CAS mutation throws AnnotationConflictError carrying the current thread", async () => {
  const current = thread({ version: 5, resolved: true });
  const { fetch } = mockFetch(() => ({ status: 409, json: { error: { code: "conflict", message: "stale" }, thread: current } }));
  await assert.rejects(
    () => client(fetch).resolveThread("t1", 1),
    (e: unknown) => {
      assert.ok(e instanceof AnnotationConflictError);
      assert.equal(e.code, "conflict");
      assert.equal(e.thread?.version, 5);
      assert.equal(e.thread?.resolved, true);
      return true;
    },
  );
});

test("proposeSuggestion posts the command and base revision", async () => {
  const { fetch, requests } = mockFetch(() => ({ status: 201, json: suggestion() }));
  const cmd: Command = { type: "document.insertText", target: { nodeId: "p1", from: 0, to: 0 }, text: "X" };
  const result = await client(fetch).proposeSuggestion({ command: cmd, baseRevision: 1, idempotencyKey: "sk" });
  assert.equal(result.id, "s1");
  assert.deepEqual(requests[0].body, { command: cmd, baseRevision: 1, idempotencyKey: "sk" });
});

test("acceptSuggestion returns the new head revision, hash and snapshot on success", async () => {
  const snapshot: Envelope = { schema: "grove.document", schemaVersion: 1, content: { type: "doc", content: [] } };
  const { fetch } = mockFetch(() => ({ status: 200, json: { suggestion: suggestion({ status: "accepted" }), revision: 7, hash: "h", snapshot } }));
  const result = await client(fetch).acceptSuggestion("s1", 1);
  assert.equal(result.revision, 7);
  assert.equal(result.hash, "h");
  assert.equal(result.suggestion.status, "accepted");
  assert.deepEqual(result.snapshot, snapshot);
});

test("an unresolvable accept conflict carries the open suggestion and current head revision", async () => {
  const { fetch } = mockFetch(() => ({ status: 409, json: { error: { code: "conflict", message: "rebase" }, suggestion: suggestion({ status: "open" }), revision: 9 } }));
  await assert.rejects(
    () => client(fetch).acceptSuggestion("s1", 1),
    (e: unknown) => {
      assert.ok(e instanceof AnnotationConflictError);
      assert.equal(e.suggestion?.status, "open");
      assert.equal(e.revision, 9);
      return true;
    },
  );
});

test("reject and withdraw target the decision routes", async () => {
  const { fetch, requests } = mockFetch(() => ({ status: 200, json: suggestion({ status: "rejected" }) }));
  const c = client(fetch);
  await c.rejectSuggestion("s1", 1);
  await c.withdrawSuggestion("s1", 1);
  assert.deepEqual(requests.map((r) => new URL(r.url).pathname), [
    "/grove/v1/documents/d1/suggestions/s1/reject",
    "/grove/v1/documents/d1/suggestions/s1/withdraw",
  ]);
});

test("listSuggestions unwraps the suggestions array", async () => {
  const { fetch } = mockFetch(() => ({ status: 200, json: { suggestions: [suggestion()] } }));
  const result = await client(fetch).listSuggestions("open");
  assert.equal(result.length, 1);
});

test("non-conflict errors surface as GroveError with the server code", async () => {
  const { fetch } = mockFetch(() => ({ status: 403, json: { error: { code: "permission_denied", message: "no" } } }));
  await assert.rejects(() => client(fetch).resolveThread("t1", 1), (e: unknown) => e instanceof GroveError && e.code === "permission_denied");
});

test("retryOnConflict retries a CAS mutation against the fresh conflict version", async () => {
  let calls = 0;
  const versions: number[] = [];
  const attempt = async (baseVersion: number): Promise<CommentThread> => {
    calls++;
    versions.push(baseVersion);
    if (baseVersion < 5) throw new AnnotationConflictError("stale", thread({ version: 5 }));
    return thread({ version: 5, resolved: true });
  };
  const result = await retryOnConflict(attempt, 1, (e) => e.thread?.version);
  assert.equal(result.resolved, true);
  assert.deepEqual(versions, [1, 5]);
  assert.equal(calls, 2);
});

test("retryOnConflict surfaces a persistent conflict after the attempt budget", async () => {
  let calls = 0;
  const attempt = async (): Promise<CommentThread> => {
    calls++;
    // A hot entity: every conflict carries a fresh, advancing version.
    throw new AnnotationConflictError("stale", thread({ version: 9 + calls }));
  };
  await assert.rejects(
    () => retryOnConflict(attempt, 1, (e) => e.thread?.version, 3),
    (e: unknown) => e instanceof AnnotationConflictError,
  );
  assert.equal(calls, 3);
});

test("retryOnConflict stops when the fresh version makes no progress", async () => {
  let calls = 0;
  const attempt = async (): Promise<CommentThread> => {
    calls++;
    // Terminal-state conflicts (e.g. already resolved) carry the same version.
    throw new AnnotationConflictError("already resolved", thread({ version: 4 }));
  };
  await assert.rejects(
    () => retryOnConflict(attempt, 4, (e) => e.thread?.version),
    (e: unknown) => e instanceof AnnotationConflictError,
  );
  assert.equal(calls, 1);
});

test("retryOnConflict stops when the conflict carries no fresh version", async () => {
  let calls = 0;
  const attempt = async (): Promise<CommentThread> => {
    calls++;
    throw new AnnotationConflictError("stale");
  };
  await assert.rejects(() => retryOnConflict(attempt, 1, (e) => e.thread?.version), (e: unknown) => e instanceof AnnotationConflictError);
  assert.equal(calls, 1);
});

test("retryOnConflict does not retry non-conflict errors", async () => {
  let calls = 0;
  const attempt = async (): Promise<CommentThread> => {
    calls++;
    throw new GroveError("permission_denied", "no");
  };
  await assert.rejects(() => retryOnConflict(attempt, 1, (e) => e.thread?.version), (e: unknown) => e instanceof GroveError && e.code === "permission_denied");
  assert.equal(calls, 1);
});
// GROVE-200: a successful HTTP status must still carry the expected entity
// shape. HTML fallback pages, invalid JSON, and wrong-shaped JSON surface as
// a typed client error instead of an empty list or a completed write.
const rawFetch = (status: number, body: string, contentType = "text/html") =>
  async (): Promise<Response> => new Response(body, { status, headers: { "Content-Type": contentType } });

test("an HTML fallback page on a list route rejects instead of resolving empty", async () => {
  const c = client(rawFetch(200, "<html><body>proxy fallback</body></html>"));
  await assert.rejects(() => c.listComments(), (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
  await assert.rejects(() => c.listSuggestions(), (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
});

test("an HTML fallback page on mutation routes rejects instead of resolving undefined", async () => {
  const c = client(rawFetch(200, "<html>ok</html>"));
  await assert.rejects(() => c.createThread({ body: "hello" }), (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
  await assert.rejects(() => c.acceptSuggestion("s1", 1), (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
});

test("invalid JSON and an empty body on success reject as invalid_response", async () => {
  await assert.rejects(() => client(rawFetch(200, "{not json", "application/json")).listComments(),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
  await assert.rejects(() => client(rawFetch(201, "", "application/json")).createThread({ body: "x" }),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
});

test("wrong-shaped JSON on list routes rejects rather than dropping entries", async () => {
  await assert.rejects(() => client(rawFetch(200, JSON.stringify({ threads: "nope" }), "application/json")).listComments(),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
  await assert.rejects(() => client(rawFetch(200, JSON.stringify({ threads: [{}] }), "application/json")).listComments(),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
  await assert.rejects(() => client(rawFetch(200, JSON.stringify({ suggestions: [{ id: "s1" }] }), "application/json")).listSuggestions(),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
});

test("wrong-shaped JSON on mutation routes rejects rather than looking complete", async () => {
  const json = (value: unknown) => rawFetch(200, JSON.stringify(value), "application/json");
  await assert.rejects(() => client(json({ id: "t1" })).createThread({ body: "x" }),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
  await assert.rejects(() => client(json({ suggestion: suggestion() })).acceptSuggestion("s1", 1),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
  await assert.rejects(() => client(json({ id: "s1" })).rejectSuggestion("s1", 1),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
});

test("valid empty lists still resolve empty", async () => {
  const json = (value: unknown) => rawFetch(200, JSON.stringify(value), "application/json");
  assert.deepEqual(await client(json({ threads: [] })).listComments(), []);
  assert.deepEqual(await client(json({ suggestions: [] })).listSuggestions(), []);
});

test("a conflict keeps its head revision even when the attached entity is malformed", async () => {
  const { fetch } = mockFetch(() => ({ status: 409, json: { error: { code: "conflict", message: "rebase" }, thread: { garbage: true }, revision: 9 } }));
  await assert.rejects(
    () => client(fetch).resolveThread("t1", 1),
    (e: unknown) => {
      assert.ok(e instanceof AnnotationConflictError);
      assert.equal(e.thread, undefined);
      assert.equal(e.revision, 9);
      return true;
    },
  );
});

// GROVE-200 (reopen): an acceptance snapshot must be a fully valid envelope, not
// just schema+doc. A missing/unsupported schemaVersion or malformed content is
// rejected before the write looks complete; a valid Go acceptance still resolves.
const acceptBody = (snapshot: unknown) => ({
  suggestion: suggestion({ status: "accepted" }), revision: 7, hash: "h", snapshot,
});
const okJson = (value: unknown) => rawFetch(200, JSON.stringify(value), "application/json");

test("an acceptance snapshot missing schemaVersion rejects as invalid_response", async () => {
  const snapshot = { schema: "grove.document", content: { type: "doc", content: [] } };
  await assert.rejects(() => client(okJson(acceptBody(snapshot))).acceptSuggestion("s1", 1),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
});

test("an acceptance snapshot with an unsupported schemaVersion rejects", async () => {
  const snapshot = { schema: "grove.document", schemaVersion: 999, content: { type: "doc", content: [] } };
  await assert.rejects(() => client(okJson(acceptBody(snapshot))).acceptSuggestion("s1", 1),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
});

test("an acceptance snapshot with malformed content rejects", async () => {
  const notDoc = { schema: "grove.document", schemaVersion: 1, content: { type: "paragraph" } };
  const badBlock = { schema: "grove.document", schemaVersion: 1, content: { type: "doc", content: [{ type: "paragraph", content: [] }] } };
  await assert.rejects(() => client(okJson(acceptBody(notDoc))).acceptSuggestion("s1", 1),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
  await assert.rejects(() => client(okJson(acceptBody(badBlock))).acceptSuggestion("s1", 1),
    (e: unknown) => e instanceof GroveError && e.code === "invalid_response");
});

test("a valid Go acceptance snapshot resolves and loads in the document API", async () => {
  const snapshot: Envelope = { schema: "grove.document", schemaVersion: 1, content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "ok" }] }] } };
  const result = await client(okJson(acceptBody(snapshot))).acceptSuggestion("s1", 1);
  assert.equal(result.revision, 7);
  assert.deepEqual(result.snapshot, snapshot);
});
