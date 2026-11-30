import "./domsetup.js";
import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import type { CollaborationSession, CollaborationState } from "./collaboration.js";
import { mountCollaborativeEditor } from "./collaborative-editor.js";
import { type Envelope } from "./document.js";
import {
  createDocumentRevisionHistoryClient, DocumentRevisionRestoreError, mountDocumentRevisionHistory, type DocumentRevision,
  type DocumentRevisionHistoryClient, type DocumentRevisionRestoreRequest,
} from "./revision-history.js";
import { groveSchema } from "./schema.js";

function snapshot(text: string, extraId?: string): Envelope {
  return {
    schema: "grove.document", schemaVersion: 1,
    content: { type: "doc", content: [
      { type: "paragraph", attrs: { id: "p" }, content: [{ type: "text", text }] },
      ...(extraId ? [{ type: "paragraph", attrs: { id: extraId }, content: [{ type: "text", text: extraId }] }] : []),
    ] },
  };
}

function button(root: HTMLElement, text: string): HTMLButtonElement {
  const result = Array.from(root.querySelectorAll("button")).find((item) => item.textContent === text);
  assert.ok(result, `Missing ${text} button`);
  return result;
}

function settled(): Promise<void> {
  return new Promise((resolve) => setImmediate(resolve));
}

test("GROVE-146 revision client uses authenticated metadata pages and fetches snapshots by revision", async () => {
  let token = "first";
  const calls: Array<{ url: URL; auth?: string | null }> = [];
  const client = createDocumentRevisionHistoryClient({
    baseUrl: "https://grove.test/proxy/?unused=1#fragment", documentId: "a/b", token: () => token,
    async fetch(input, options) {
      const url = new URL(String(input));
      calls.push({ url, auth: new Headers(options?.headers).get("Authorization") });
      if (url.searchParams.has("before")) return Response.json({ versions: [{ revision: 1, source: "import" }] });
      if (url.searchParams.has("view")) return Response.json({ versions: [{ revision: 2, authorName: "Anne" }], nextBefore: 2 });
      return Response.json({ revision: 2, snapshot: snapshot("version two") });
    },
  });
  assert.deepEqual(await client.list(), { versions: [{ revision: 2, authorName: "Anne" }], nextBefore: 2 });
  assert.deepEqual(await client.list(2), { versions: [{ revision: 1, source: "import" }] });
  token = "second";
  assert.deepEqual(await client.get(2), { revision: 2, snapshot: snapshot("version two") });
  assert.deepEqual(calls.map(({ url, auth }) => [url.toString(), auth]), [
    ["https://grove.test/proxy/v1/documents/a%2Fb/versions?view=summary", "Bearer first"],
    ["https://grove.test/proxy/v1/documents/a%2Fb/versions?view=summary&before=2", "Bearer first"],
    ["https://grove.test/proxy/v1/documents/a%2Fb/versions/2", "Bearer second"],
  ]);
});

test("GROVE-146 history compares saved revisions and follows confirmed peers without touching the live draft", async (t) => {
  const prior = snapshot("hello 🌿 morning", "old paragraph");
  const chosen = snapshot("hello 🌿 evening", "new paragraph");
  const current = snapshot("hello 🌿 tomorrow", "new paragraph");
  let state: CollaborationState = {
    connection: "connected", confirmed: { revision: 3, snapshot: current },
    optimistic: current, pending: [], peers: [], draft: null,
  };
  const listeners = new Set<(state: CollaborationState) => void>();
  const publish = (patch: Partial<CollaborationState>) => {
    state = { ...state, ...patch };
    for (const listener of listeners) listener(state);
  };
  const unexpected = () => { throw new Error("History must not submit an edit"); };
  const session: CollaborationSession = {
    get state() { return state; },
    subscribe(listener) {
      listeners.add(listener);
      listener(state);
      return () => listeners.delete(listener);
    },
    subscribeAnnotations() { return () => {}; },
    submit: unexpected, retry: unexpected, discard: unexpected,
    setSelection() {}, reconnect() {}, destroy() {},
  };
  const element = document.body.appendChild(document.createElement("div"));
  const requested: number[] = [];
  const mounted = mountCollaborativeEditor({
    session, element,
    revisionHistory: {
      async list(before) {
        if (before === 2) return { versions: [{ revision: 1 }] };
        return { versions: [
          { revision: 3, authorName: "Editor B", createdAt: "2026-11-29T10:20:00Z" },
          { revision: 2, authorName: "Editor A" },
        ], nextBefore: 2 };
      },
      async get(revision) {
        requested.push(revision);
        return { revision, snapshot: revision === 1 ? prior : chosen };
      },
    },
  });
  t.after(() => { mounted.destroy(); element.remove(); });
  const live = mounted.editor!;
  live.view!.dispatch(live.state.tr.addMark(1, 2, groveSchema.marks.bold.create()));
  const draft = mounted.unsupportedDraft;
  assert.ok(draft);
  button(element, "Version history").click();
  assert.equal(element.querySelector("[role=status]")?.textContent, "Loading revisions…");
  await settled();
  assert.deepEqual(Array.from(element.querySelectorAll("[aria-label='Saved revisions'] button"), (el) => el.textContent),
    ["Revision 3", "Revision 2"]);
  assert.equal(element.querySelector("time")?.dateTime, "2026-11-29T10:20:00Z");
  assert.match(element.querySelector(".grove-revision-metadata")?.textContent ?? "", /Editor B/);
  assert.deepEqual(requested, []);
  button(element, "Load older revisions").click();
  await settled();
  assert.ok(button(element, "Revision 1"));
  assert.match(element.querySelector("[aria-label='Saved revisions']")?.textContent ?? "", /Unknown author/);
  button(element, "Revision 2").click();
  await settled();
  const preview = element.querySelector(".grove-revision-preview")!;
  assert.equal(preview.getAttribute("contenteditable"), "false");
  assert.equal(preview.querySelector("[data-id=p]")?.textContent, "hello 🌿 evening");

  const comparison = element.querySelector(".grove-revision-comparison")!;
  const selector = element.querySelector<HTMLSelectElement>(".grove-revision-history select")!;
  const compare = async (value: string) => {
    selector.value = value;
    selector.dispatchEvent(new window.Event("change", { bubbles: true }));
    await settled();
  };
  await compare("previous");
  assert.match(comparison.textContent ?? "", /Added paragraph/);
  assert.match(comparison.textContent ?? "", /Removed paragraph/);
  assert.ok(Array.from(comparison.querySelectorAll("ins"), (el) => el.textContent).includes("eve"));
  assert.ok(Array.from(comparison.querySelectorAll("del"), (el) => el.textContent).includes("mor"));
  await compare("current");
  assert.match(comparison.textContent ?? "", /Changes from revision 2 to 3/);
  assert.equal(comparison.querySelector("ins")?.textContent, "tomorrow");
  const peerEdit = snapshot("hello 🌿 next week", "new paragraph");
  publish({ confirmed: { revision: 4, snapshot: peerEdit }, optimistic: peerEdit });
  assert.match(comparison.textContent ?? "", /Changes from revision 2 to 4/);
  assert.deepEqual(requested, [2, 1]);
  assert.equal(live.state.doc.firstChild?.textContent, "hello 🌿 next week");
  assert.equal(mounted.unsupportedDraft, draft);
  button(element, "Close history").click();
  assert.equal(document.activeElement, button(element, "Version history"));
});

test("GROVE-146 history exposes empty and retry states and ignores obsolete snapshot responses", async (t) => {
  const element = document.body.appendChild(document.createElement("div"));
  const stale: { resolve?: (revision: DocumentRevision) => void; signal?: AbortSignal } = {};
  let listCalls = 0;
  const client: DocumentRevisionHistoryClient = {
    async list() {
      listCalls++;
      if (listCalls === 1) throw new Error("temporarily offline");
      if (listCalls === 2) return { versions: [] };
      return { versions: [{ revision: 2 }, { revision: 1 }] };
    },
    get(revision, signal) {
      if (revision === 2) {
        stale.signal = signal;
        return new Promise((resolve) => { stale.resolve = resolve; });
      }
      return Promise.resolve({ revision, snapshot: snapshot("new selection") });
    },
  };
  const history = mountDocumentRevisionHistory({ element, client });
  t.after(() => { history.destroy(); element.remove(); });
  button(element, "Version history").click();
  await settled();
  assert.equal(element.querySelector("[role=status]")?.textContent, "Could not load revisions.");
  button(element, "Retry loading revisions").click();
  await settled();
  assert.equal(element.querySelector("[role=status]")?.textContent, "No saved revisions.");
  button(element, "Close history").click();
  button(element, "Version history").click();
  await settled();
  button(element, "Revision 2").click();
  button(element, "Revision 1").click();
  assert.equal(stale.signal?.aborted, true);
  await settled();
  stale.resolve!({ revision: 2, snapshot: snapshot("stale response") });
  await settled();
  assert.equal(element.querySelector(".grove-revision-preview p")?.textContent, "new selection");
});

test("GROVE-147 restore client sends the reviewed head, distinguishes stale heads, and parses replay results", async () => {
  const requests: Array<{ url: string; method?: string; auth: string | null; body: unknown }> = [];
  const client = createDocumentRevisionHistoryClient({
    baseUrl: "https://grove.test/proxy", documentId: "a/b", token: "token",
    async fetch(input, init) {
      requests.push({ url: String(input), method: init?.method, auth: new Headers(init?.headers).get("Authorization"), body: JSON.parse(String(init?.body)) });
      if (requests.length === 1) return Response.json({
        error: { code: "conflict", message: "Document changed" }, revision: 4, snapshot: snapshot("newer"),
      }, { status: 409 });
      return Response.json({ revision: 5, snapshot: snapshot("historical"), hash: "result-hash", replayed: true });
    },
  });
  await assert.rejects(client.restore!(1, { baseRevision: 3, idempotencyKey: "first" }), (error) => {
    assert.ok(error instanceof DocumentRevisionRestoreError);
    assert.equal(error.code, "conflict");
    assert.deepEqual(error.head, { revision: 4, snapshot: snapshot("newer") });
    return true;
  });
  assert.deepEqual(await client.restore!(1, { baseRevision: 4, idempotencyKey: "second" }), {
    revision: 5, snapshot: snapshot("historical"), hash: "result-hash", replayed: true,
  });
  assert.deepEqual(requests, [
    { url: "https://grove.test/proxy/v1/documents/a%2Fb/versions/1/restore", method: "POST", auth: "Bearer token", body: { baseRevision: 3, idempotencyKey: "first" } },
    { url: "https://grove.test/proxy/v1/documents/a%2Fb/versions/1/restore", method: "POST", auth: "Bearer token", body: { baseRevision: 4, idempotencyKey: "second" } },
  ]);
});

function restoreFixture(t: TestContext, restore: NonNullable<DocumentRevisionHistoryClient["restore"]>) {
  const original = snapshot("historical");
  const current = snapshot("shared");
  let state: CollaborationState = {
    connection: "connected", confirmed: { revision: 2, snapshot: current }, optimistic: current, pending: [], peers: [], draft: null,
  };
  let notify: ((state: CollaborationState) => void) | undefined;
  let restored = false;
  const element = document.body.appendChild(document.createElement("div"));
  const history = mountDocumentRevisionHistory({
    element,
    client: {
      async list() { return { versions: [...(restored ? [{ revision: 5, source: "restore" }] : []), { revision: 2 }, { revision: 1 }] }; },
      async get(revision) { return { revision, snapshot: revision === 1 ? original : current }; },
      async restore(revision, request, signal) {
        const response = await restore(revision, request, signal);
        restored = true;
        return response;
      },
    },
    session: {
      get state() { return state; },
      subscribe(listener) {
        notify = listener;
        listener(state);
        return () => { notify = undefined; };
      },
    },
  });
  t.after(() => { history.destroy(); element.remove(); });
  const publish = (patch: Partial<CollaborationState>) => {
    state = { ...state, ...patch };
    notify?.(state);
  };
  const select = async () => {
    button(element, "Version history").click();
    await settled();
    button(element, "Revision 1").click();
    await settled();
  };
  return { element, publish, select, original, current, get state() { return state; } };
}

test("GROVE-147 restore confirmation follows the reviewed head and waits for the shared revision", async (t) => {
  const requests: Array<{ revision: number; request: DocumentRevisionRestoreRequest }> = [];
  const fixture = restoreFixture(t, async (revision, request) => {
    requests.push({ revision, request });
    return { revision: 5, snapshot: original, hash: "restored", replayed: false };
  });
  const { element, publish, select, original } = fixture;
  await select();
  const start = button(element, "Restore this version"), confirm = button(element, "Confirm restore");
  const status = element.querySelector(".grove-revision-restore [role=status]");
  publish({ draft: snapshot("unsaved") });
  assert.equal(start.disabled, true);
  publish({ draft: null });
  start.click();
  assert.equal(document.activeElement, confirm);
  assert.match(confirm.closest("fieldset")?.textContent ?? "", /shared revision 2/);
  const newer = snapshot("new peer edit");
  publish({ confirmed: { revision: 3, snapshot: newer }, optimistic: newer });
  assert.equal(confirm.closest("fieldset")?.hidden, true);
  assert.match(status?.textContent ?? "", /shared document changed/);
  assert.equal(requests.length, 0);
  start.click();
  assert.match(confirm.closest("fieldset")?.textContent ?? "", /shared revision 3/);
  confirm.click();
  await settled();
  assert.deepEqual(requests.map(({ revision, request }) => [revision, request.baseRevision]), [[1, 3]]);
  assert.ok(requests[0].request.idempotencyKey);
  assert.match(status?.textContent ?? "", /Waiting for the live document/);
  assert.equal(start.disabled, true);
  assert.ok(button(element, "Revision 5"));
  assert.equal(fixture.state.confirmed?.snapshot, newer);
  publish({ confirmed: { revision: 5, snapshot: original }, optimistic: original });
  assert.equal(status?.textContent, "Restored version 1 as revision 5.");
});

test("GROVE-147 retries the identical restore after a lost response and requires review after a stale rejection", async (t) => {
  const attempts: Array<{ revision: number; request: DocumentRevisionRestoreRequest }> = [];
  const newer = snapshot("new shared text");
  const { element, publish, select, original } = restoreFixture(t, async (revision, request) => {
    attempts.push({ revision, request });
    if (attempts.length === 1) throw new TypeError("Connection closed after the request was sent");
    if (attempts.length === 2) throw new DocumentRevisionRestoreError(409, "conflict", "Document changed", { revision: 4, snapshot: newer });
    return { revision: 5, snapshot: original, hash: "restored", replayed: false };
  });
  await select();
  button(element, "Restore this version").click();
  button(element, "Confirm restore").click();
  await settled();
  const retry = button(element, "Retry restore");
  assert.equal(retry.hidden, false);
  button(element, "Close history").click();
  await select();
  retry.click();
  await settled();
  assert.deepEqual(attempts[0], attempts[1]);
  const start = button(element, "Restore this version");
  assert.equal(start.disabled, true);
  assert.match(element.querySelector(".grove-revision-comparison")?.textContent ?? "", /Changes from revision 1 to 4/);
  publish({ confirmed: { revision: 4, snapshot: newer }, optimistic: newer });
  assert.equal(start.disabled, false);
  start.click();
  button(element, "Confirm restore").click();
  await settled();
  assert.equal(attempts.length, 3);
  assert.equal(attempts[2].request.baseRevision, 4);
  assert.notEqual(attempts[2].request.idempotencyKey, attempts[1].request.idempotencyKey);
});
