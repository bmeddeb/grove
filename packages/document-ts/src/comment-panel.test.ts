import "./domsetup.js";
import assert from "node:assert/strict";
import { test } from "node:test";
import { mountCommentPanel } from "./comment-panel.js";
import {
  AnnotationConflictError,
  type AnnotationClient, type CommentThread, type CommentMessage,
} from "./annotation-client.js";
import type { AnnotationEvent } from "./annotation-client.js";
import type { CollaborationSession, CollaborationState } from "./collaboration.js";
import type { Envelope, Target } from "./document.js";

const snapshot: Envelope = {
  schema: "grove.document", schemaVersion: 1,
  content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p" }, content: [{ type: "text", text: "hello world" }] }] },
};

const clone = <T>(value: T): T => JSON.parse(JSON.stringify(value));

function message(over: Partial<CommentMessage> = {}): CommentMessage {
  return {
    id: "m1", threadId: "t1", tenantId: "ten", authorId: "u1",
    createdAt: "2026-11-30T00:00:00Z", body: "first", deleted: false, version: 1, ...over,
  };
}

function thread(over: Partial<CommentThread> = {}): CommentThread {
  return {
    id: "t1", documentId: "d1", tenantId: "ten", anchor: { nodeId: "p", from: 0, to: 5 },
    orphaned: false, resolved: false, createdBy: "u1", createdAt: "2026-11-30T00:00:00Z",
    version: 1, messages: [message()], ...over,
  };
}

// fakeClient is an in-memory annotation service mirroring the Go CAS rules:
// edit/delete compare baseVersion to the MESSAGE version; resolve/reopen compare
// it to the THREAD version. Every mutation bumps the thread version and returns
// the full thread, exactly as the wire contract requires.
function fakeClient(initial: CommentThread[] = []) {
  const store = new Map<string, CommentThread>(initial.map((t) => [t.id, clone(t)]));
  const calls: Array<{ method: string; args: any[] }> = [];
  let seq = 0;
  const record = (method: string, ...args: any[]) => { calls.push({ method, args }); };
  const current = (id: string) => {
    const t = store.get(id);
    if (!t) throw new Error("no thread " + id);
    return t;
  };
  const conflict = (t: CommentThread) => new AnnotationConflictError("stale", clone(t));
  const client: AnnotationClient = {
    async listComments() { record("listComments"); return [...store.values()].map(clone); },
    async createThread(input) {
      record("createThread", input);
      const id = "t" + (++seq + 10);
      const t = thread({
        id, anchor: input.anchor ?? null, createdBy: "u1", version: 1,
        messages: [message({ id: "m" + id, threadId: id, body: input.body })],
      });
      store.set(id, t);
      return clone(t);
    },
    async reply(id, input) {
      record("reply", id, input);
      const t = current(id);
      t.messages!.push(message({ id: "m" + (++seq), threadId: id, body: input.body, authorId: "u2" }));
      t.version++;
      return clone(t);
    },
    async editMessage(id, mid, input) {
      record("editMessage", id, mid, input);
      const t = current(id);
      const m = t.messages!.find((x) => x.id === mid)!;
      if (input.baseVersion !== m.version) throw conflict(t);
      m.body = input.body;
      m.editedAt = "2026-11-30T01:00:00Z";
      m.version++;
      t.version++;
      return clone(t);
    },
    async deleteMessage(id, mid, baseVersion) {
      record("deleteMessage", id, mid, baseVersion);
      const t = current(id);
      const m = t.messages!.find((x) => x.id === mid)!;
      if (baseVersion !== m.version) throw conflict(t);
      m.body = "";
      m.deleted = true;
      m.version++;
      t.version++;
      return clone(t);
    },
    async resolveThread(id, baseVersion) {
      record("resolveThread", id, baseVersion);
      const t = current(id);
      if (baseVersion !== t.version) throw conflict(t);
      t.resolved = true;
      t.version++;
      return clone(t);
    },
    async reopenThread(id, baseVersion) {
      record("reopenThread", id, baseVersion);
      const t = current(id);
      if (baseVersion !== t.version) throw conflict(t);
      t.resolved = false;
      t.version++;
      return clone(t);
    },
    async listSuggestions() { return []; },
    async proposeSuggestion() { throw new Error("unused"); },
    async acceptSuggestion() { throw new Error("unused"); },
    async rejectSuggestion() { throw new Error("unused"); },
    async withdrawSuggestion() { throw new Error("unused"); },
  };
  return { client, store, calls };
}

function fakeSession() {
  let state: CollaborationState = {
    connection: "connected", confirmed: { revision: 1, snapshot }, optimistic: snapshot,
    pending: [], draft: null, peers: [],
  };
  const listeners = new Set<(s: CollaborationState) => void>();
  const annotationListeners = new Set<(e: AnnotationEvent) => void>();
  const session = {
    get state() { return state; },
    subscribe(l: (s: CollaborationState) => void) { listeners.add(l); l(state); return () => listeners.delete(l); },
    subscribeAnnotations(l: (e: AnnotationEvent) => void) { annotationListeners.add(l); return () => annotationListeners.delete(l); },
    emit(e: AnnotationEvent) { for (const l of [...annotationListeners]) l(e); },
    setConnection(connection: CollaborationState["connection"]) {
      state = { ...state, connection };
      for (const l of listeners) l(state);
    },
  };
  return session;
}

function mount(initial: CommentThread[] = [], principalId?: string) {
  const { client, store, calls } = fakeClient(initial);
  const session = fakeSession();
  let selection: Target | null = { nodeId: "p", from: 0, to: 5 };
  const element = document.body.appendChild(document.createElement("div"));
  const destroy = mountCommentPanel({
    element, client, session: session as unknown as CollaborationSession,
    getSelection: () => selection, principalId,
  });
  const setSelection = (s: Target | null) => { selection = s; };
  const compose = element.querySelector<HTMLTextAreaElement>(".grove-comment-compose textarea")!;
  const composeButton = [...element.querySelectorAll<HTMLButtonElement>(".grove-comment-compose button")].find((b) => b.textContent === "Comment")!;
  return { element, destroy, client, store, calls, session, setSelection, compose, composeButton };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));
const threadCards = (element: HTMLElement) => [...element.querySelectorAll<HTMLElement>(".grove-comment-thread")];
const buttonByText = (root: HTMLElement, text: string) =>
  [...root.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === text);

test("creates a thread from the selection with the anchor and body", async () => {
  const f = mount();
  await flush();
  f.compose.value = "a note";
  f.compose.dispatchEvent(new window.Event("input"));
  f.composeButton.click();
  await flush();
  const create = f.calls.find((c) => c.method === "createThread")!;
  assert.deepEqual(create.args[0].anchor, { nodeId: "p", from: 0, to: 5 });
  assert.equal(create.args[0].body, "a note");
  assert.ok(create.args[0].idempotencyKey);
  assert.equal(threadCards(f.element).length, 1);
  assert.match(f.element.textContent!, /a note/);
  assert.equal(f.compose.value, "");
  f.destroy();
});

test("no selection creates a document-level comment with a null anchor", async () => {
  const f = mount();
  await flush();
  f.setSelection(null);
  f.compose.value = "doc note";
  f.compose.dispatchEvent(new window.Event("input"));
  f.composeButton.click();
  await flush();
  const create = f.calls.find((c) => c.method === "createThread")!;
  assert.equal(create.args[0].anchor, null);
  assert.match(f.element.textContent!, /Document comment/);
  f.destroy();
});

test("reply appends a message to the thread", async () => {
  const f = mount([thread()]);
  await flush();
  const card = threadCards(f.element)[0];
  const reply = card.querySelector<HTMLTextAreaElement>("textarea[aria-label=Reply]")!;
  reply.value = "a reply";
  reply.dispatchEvent(new window.Event("input"));
  buttonByText(card, "Reply")!.click();
  await flush();
  assert.deepEqual(f.calls.find((c) => c.method === "reply")!.args[1].body, "a reply");
  assert.match(threadCards(f.element)[0].textContent!, /a reply/);
  f.destroy();
});

test("edit and delete are offered only for own messages", async () => {
  const f = mount([thread({ messages: [message({ authorId: "u1" }), message({ id: "m2", authorId: "u2", body: "other" })] })], "u1");
  await flush();
  const items = [...f.element.querySelectorAll<HTMLElement>(".grove-comment-message")];
  assert.ok(buttonByText(items[0], "Edit"));
  assert.ok(buttonByText(items[0], "Delete"));
  assert.equal(buttonByText(items[1], "Edit"), undefined);
  assert.equal(buttonByText(items[1], "Delete"), undefined);
  f.destroy();
});

test("editing own message saves the new body under message CAS", async () => {
  const f = mount([thread()], "u1");
  await flush();
  buttonByText(threadCards(f.element)[0], "Edit")!.click();
  const card = threadCards(f.element)[0];
  const editInput = card.querySelector<HTMLTextAreaElement>("textarea[aria-label='Edit comment']")!;
  editInput.value = "edited body";
  editInput.dispatchEvent(new window.Event("input"));
  buttonByText(card, "Save")!.click();
  await flush();
  const edit = f.calls.find((c) => c.method === "editMessage")!;
  assert.equal(edit.args[2].body, "edited body");
  assert.equal(edit.args[2].baseVersion, 1);
  assert.match(threadCards(f.element)[0].textContent!, /edited body/);
  f.destroy();
});

test("deleting own message shows a tombstone", async () => {
  const f = mount([thread()], "u1");
  await flush();
  buttonByText(threadCards(f.element)[0], "Delete")!.click();
  await flush();
  assert.match(threadCards(f.element)[0].textContent!, /Comment deleted/);
  f.destroy();
});

test("resolve then reopen toggles the thread state under thread CAS", async () => {
  const f = mount([thread()]);
  await flush();
  buttonByText(f.element, "Show resolved")!.click();
  buttonByText(threadCards(f.element)[0], "Resolve")!.click();
  await flush();
  assert.equal(f.calls.find((c) => c.method === "resolveThread")!.args[1], 1);
  let card = threadCards(f.element)[0];
  assert.match(card.textContent!, /Resolved/);
  assert.ok(buttonByText(card, "Reopen"));
  buttonByText(card, "Reopen")!.click();
  await flush();
  assert.equal(f.calls.find((c) => c.method === "reopenThread")!.args[1], 2);
  card = threadCards(f.element)[0];
  assert.ok(buttonByText(card, "Resolve"));
  f.destroy();
});

test("a stale edit retries against the fresh conflict message version", async () => {
  const f = mount([thread()], "u1");
  await flush();
  // A concurrent edit advances the stored message version; the panel still holds 1.
  f.store.get("t1")!.messages![0].version = 5;
  f.store.get("t1")!.version = 6;
  buttonByText(threadCards(f.element)[0], "Edit")!.click();
  const card = threadCards(f.element)[0];
  const editInput = card.querySelector<HTMLTextAreaElement>("textarea[aria-label='Edit comment']")!;
  editInput.value = "retried";
  editInput.dispatchEvent(new window.Event("input"));
  buttonByText(card, "Save")!.click();
  await flush();
  const edits = f.calls.filter((c) => c.method === "editMessage");
  assert.deepEqual(edits.map((c) => c.args[2].baseVersion), [1, 5]);
  assert.match(threadCards(f.element)[0].textContent!, /retried/);
  f.destroy();
});

test("orphaned threads display the removed-text notice", async () => {
  const f = mount([thread({ orphaned: true, anchor: { nodeId: "p", from: 0, to: 5 } })]);
  await flush();
  assert.match(threadCards(f.element)[0].textContent!, /Original text was removed/);
  f.destroy();
});

test("live annotation broadcasts upsert threads without a refetch", async () => {
  const f = mount();
  await flush();
  assert.equal(threadCards(f.element).length, 0);
  f.session.emit({ type: "annotation", kind: "comment", action: "created", thread: thread({ id: "live", messages: [message({ id: "ml", threadId: "live", body: "broadcast" })] }) });
  assert.equal(threadCards(f.element).length, 1);
  assert.match(f.element.textContent!, /broadcast/);
  buttonByText(f.element, "Show resolved")!.click();
  f.session.emit({ type: "annotation", kind: "comment", action: "resolved", thread: thread({ id: "live", resolved: true, version: 2, messages: [message({ id: "ml", threadId: "live", body: "broadcast" })] }) });
  assert.match(threadCards(f.element)[0].textContent!, /Resolved/);
  assert.equal(f.calls.filter((c) => c.method === "listComments").length, 1);
  f.destroy();
});

test("resolved threads are hidden until Show resolved is toggled", async () => {
  const f = mount([thread({ id: "open" }), thread({ id: "done", resolved: true, createdAt: "2026-11-30T00:00:01Z" })]);
  await flush();
  assert.equal(threadCards(f.element).length, 1);
  const toggle = buttonByText(f.element, "Show resolved")!;
  toggle.click();
  assert.equal(threadCards(f.element).length, 2);
  assert.equal(toggle.getAttribute("aria-pressed"), "true");
  f.destroy();
});

test("a closed connection disables composing", async () => {
  const f = mount();
  await flush();
  f.compose.value = "x";
  f.compose.dispatchEvent(new window.Event("input"));
  assert.equal(f.composeButton.disabled, false);
  f.session.setConnection("closed");
  assert.equal(f.composeButton.disabled, true);
  assert.equal(f.compose.disabled, true);
  f.destroy();
});

test("teardown removes the panel and stops live updates", async () => {
  const f = mount();
  await flush();
  f.destroy();
  assert.equal(f.element.querySelector(".grove-comments"), null);
  f.session.emit({ type: "annotation", kind: "comment", action: "created", thread: thread({ id: "after" }) });
  assert.equal(f.element.querySelector(".grove-comment-thread"), null);
});

test("selectionchange refreshes the anchor hint without a session event", async () => {
  const f = mount();
  await flush();
  const hint = f.element.querySelector(".grove-comment-hint")!;
  assert.match(hint.textContent!, /offsets 0–5/);
  f.setSelection({ nodeId: "p", from: 2, to: 7 });
  document.dispatchEvent(new window.Event("selectionchange"));
  assert.match(hint.textContent!, /offsets 2–7/);
  f.setSelection(null);
  document.dispatchEvent(new window.Event("selectionchange"));
  assert.match(hint.textContent!, /document-level/);
  f.destroy();
  f.setSelection({ nodeId: "p", from: 1, to: 2 });
  document.dispatchEvent(new window.Event("selectionchange"));
  assert.equal(f.element.querySelector(".grove-comments"), null);
});