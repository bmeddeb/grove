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
import { GroveError } from "./document.js";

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
// edit/delete compare baseVersion to the MESSAGE version and bump only that
// message's version; reply appends a message without touching the thread
// version; resolve/reopen compare and bump the THREAD version. Every mutation
// returns the full thread, exactly as the wire contract requires.
function fakeClient(initial: CommentThread[] = []) {
  const store = new Map<string, CommentThread>(initial.map((t) => [t.id, clone(t)]));
  const calls: Array<{ method: string; args: any[] }> = [];
  let listOverride: CommentThread[] | null = null;
  let seq = 0;
  const record = (method: string, ...args: any[]) => { calls.push({ method, args }); };
  const current = (id: string) => {
    const t = store.get(id);
    if (!t) throw new Error("no thread " + id);
    return t;
  };
  const conflict = (t: CommentThread) => new AnnotationConflictError("stale", clone(t));
  const client: AnnotationClient = {
    async listComments() { record("listComments"); return (listOverride ?? [...store.values()]).map(clone); },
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
      t.messages!.push(message({ id: "mr" + (++seq), threadId: id, body: input.body, authorId: "u2" }));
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
  return { client, store, calls, setListOverride: (v: CommentThread[] | null) => { listOverride = v; } };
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
    setRevision(revision: number) {
      state = { ...state, confirmed: { revision, snapshot } };
      for (const l of listeners) l(state);
    },
    setPending(count: number) {
      state = {
        ...state,
        pending: Array.from({ length: count }, (_, i) => ({
          key: "k" + i, status: "queued",
          command: { type: "document.insertText", target: { nodeId: "p", from: 0, to: 0 }, text: "x" },
        })) as unknown as CollaborationState["pending"],
      };
      for (const l of listeners) l(state);
    },
  };
  return session;
}

function mount(initial: CommentThread[] = [], principalId?: string) {
  const { client, store, calls, setListOverride } = fakeClient(initial);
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
  return { element, destroy, client, store, calls, setListOverride, session, setSelection, compose, composeButton };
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

test("only genuinely edited messages show the edited marker", async () => {
  const legacyZeroTime = "0001-01-01T00:00:00Z";
  const f = mount([thread({ messages: [
    message({ editedAt: legacyZeroTime }),
    message({ id: "m2", authorId: "u2", editedAt: legacyZeroTime }),
  ] })], "u1");
  const messageLabels = () => [...f.element.querySelectorAll(".grove-comment-meta")].map((meta) => meta.textContent);
  await flush();
  assert.deepEqual(messageLabels(), ["u1", "u2"]);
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
  assert.deepEqual(messageLabels(), ["u1 · edited", "u2"]);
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

test("a stale edit is held for review instead of silently rebasing", async () => {
  const f = mount([thread()], "u1");
  await flush();
  // A concurrent edit advances the stored message version; the panel still holds 1.
  f.store.get("t1")!.messages![0].version = 5;
  buttonByText(threadCards(f.element)[0], "Edit")!.click();
  let card = threadCards(f.element)[0];
  const editInput = card.querySelector<HTMLTextAreaElement>("textarea[aria-label='Edit comment']")!;
  editInput.value = "my draft";
  editInput.dispatchEvent(new window.Event("input"));
  buttonByText(card, "Save")!.click();
  await flush();
  // Exactly one attempt, against the base the user started from — no blind retry.
  assert.deepEqual(f.calls.filter((c) => c.method === "editMessage").map((c) => c.args[2].baseVersion), [1]);
  assert.match(f.element.textContent!, /changed elsewhere/);
  card = threadCards(f.element)[0];
  assert.equal(buttonByText(card, "Save")!.disabled, true);
  assert.equal(card.querySelector<HTMLTextAreaElement>("textarea[aria-label='Edit comment']")!.value, "my draft");
  assert.match(card.textContent!, /first/);
  // Explicit review rebases onto the latest version, keeping the draft body.
  buttonByText(card, "Review latest text")!.click();
  card = threadCards(f.element)[0];
  assert.equal(buttonByText(card, "Save")!.disabled, false);
  buttonByText(card, "Save")!.click();
  await flush();
  assert.deepEqual(f.calls.filter((c) => c.method === "editMessage").map((c) => c.args[2].baseVersion), [1, 5]);
  assert.match(threadCards(f.element)[0].textContent!, /my draft/);
  f.destroy();
});

test("a newer broadcast marks an open edit stale and keeps the draft", async () => {
  const f = mount([thread()], "u1");
  await flush();
  buttonByText(threadCards(f.element)[0], "Edit")!.click();
  let card = threadCards(f.element)[0];
  const editInput = card.querySelector<HTMLTextAreaElement>("textarea[aria-label='Edit comment']")!;
  editInput.value = "my draft";
  editInput.dispatchEvent(new window.Event("input"));
  const peer = f.store.get("t1")!.messages![0];
  peer.body = "peer edit";
  peer.version = 2;
  peer.editedAt = "2026-11-30T01:00:00Z";
  f.session.emit({ type: "annotation", kind: "comment", action: "edited", thread: clone(f.store.get("t1")!) });
  card = threadCards(f.element)[0];
  assert.equal(buttonByText(card, "Save")!.disabled, true);
  assert.match(card.textContent!, /peer edit/);
  assert.equal(card.querySelector<HTMLTextAreaElement>("textarea[aria-label='Edit comment']")!.value, "my draft");
  assert.equal(f.calls.filter((c) => c.method === "editMessage").length, 0);
  buttonByText(card, "Review latest text")!.click();
  buttonByText(threadCards(f.element)[0], "Save")!.click();
  await flush();
  assert.equal(f.calls.find((c) => c.method === "editMessage")!.args[2].baseVersion, 2);
  assert.match(threadCards(f.element)[0].textContent!, /my draft/);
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

// GROVE-203: anchored creates bind to the confirmed revision, and are held
// while local edits are pending so the selection is in confirmed coordinates.

test("anchored create binds the confirmed revision as baseRevision", async () => {
  const f = mount();
  await flush();
  f.compose.value = "bound";
  f.compose.dispatchEvent(new window.Event("input"));
  f.composeButton.click();
  await flush();
  const create = f.calls.find((c) => c.method === "createThread")!;
  assert.equal(create.args[0].baseRevision, 1);
  assert.deepEqual(create.args[0].anchor, { nodeId: "p", from: 0, to: 5 });
  f.destroy();
});

test("document-level create omits baseRevision", async () => {
  const f = mount();
  await flush();
  f.setSelection(null);
  f.compose.value = "doc";
  f.compose.dispatchEvent(new window.Event("input"));
  f.composeButton.click();
  await flush();
  const create = f.calls.find((c) => c.method === "createThread")!;
  assert.equal(create.args[0].baseRevision, undefined);
  f.destroy();
});

test("anchored create waits for pending edits and keeps the draft", async () => {
  const f = mount();
  await flush();
  f.session.setPending(2);
  f.compose.value = "held";
  f.compose.dispatchEvent(new window.Event("input"));
  assert.equal(f.composeButton.disabled, true);
  assert.match(f.element.querySelector(".grove-comment-hint")!.textContent!, /waiting for 2 pending edits/);
  f.composeButton.click();
  await flush();
  assert.equal(f.calls.filter((c) => c.method === "createThread").length, 0);
  assert.equal(f.compose.value, "held");
  f.session.setPending(0);
  assert.equal(f.composeButton.disabled, false);
  f.composeButton.click();
  await flush();
  assert.equal(f.calls.find((c) => c.method === "createThread")!.args[0].baseRevision, 1);
  assert.equal(f.compose.value, "");
  f.destroy();
});

test("document-level comments are allowed while edits are pending", async () => {
  const f = mount();
  await flush();
  f.setSelection(null);
  f.session.setPending(1);
  f.compose.value = "doc while pending";
  f.compose.dispatchEvent(new window.Event("input"));
  assert.equal(f.composeButton.disabled, false);
  f.composeButton.click();
  await flush();
  const create = f.calls.find((c) => c.method === "createThread")!;
  assert.equal(create.args[0].anchor, null);
  assert.equal(create.args[0].baseRevision, undefined);
  f.destroy();
});

// GROVE-204: delayed lists, receipts and broadcasts merge by version so they
// never revive superseded message bodies, even at an unchanged thread version.

test("a delayed list cannot revive a deleted message", async () => {
  const f = mount([thread()]);
  await flush();
  const stale = clone(f.store.get("t1")!);
  f.session.emit({ type: "annotation", kind: "comment", action: "deleted", thread: thread({ messages: [message({ body: "", deleted: true, version: 2 })] }) });
  assert.match(threadCards(f.element)[0].textContent!, /Comment deleted/);
  f.setListOverride([stale]);
  f.session.setConnection("closed");
  f.session.setConnection("connected");
  await flush();
  assert.match(threadCards(f.element)[0].textContent!, /Comment deleted/);
  assert.doesNotMatch(threadCards(f.element)[0].textContent!, /first/);
  f.destroy();
});

test("a delayed list cannot undo a newer message edit at the same thread version", async () => {
  const f = mount([thread()]);
  await flush();
  const stale = clone(f.store.get("t1")!);
  f.session.emit({ type: "annotation", kind: "comment", action: "edited", thread: thread({ messages: [message({ body: "newer", version: 2, editedAt: "2026-11-30T01:00:00Z" })] }) });
  f.setListOverride([stale]);
  f.session.setConnection("closed");
  f.session.setConnection("connected");
  await flush();
  assert.match(threadCards(f.element)[0].textContent!, /newer/);
  assert.doesNotMatch(threadCards(f.element)[0].textContent!, /first/);
  f.destroy();
});

test("a delayed broadcast cannot undo a delete receipt", async () => {
  const f = mount([thread()], "u1");
  await flush();
  const stale = clone(f.store.get("t1")!);
  buttonByText(threadCards(f.element)[0], "Delete")!.click();
  await flush();
  assert.match(threadCards(f.element)[0].textContent!, /Comment deleted/);
  f.session.emit({ type: "annotation", kind: "comment", action: "created", thread: stale });
  assert.match(threadCards(f.element)[0].textContent!, /Comment deleted/);
  assert.doesNotMatch(threadCards(f.element)[0].textContent!, /first/);
  f.destroy();
});

// GROVE-205: the socket resumes at the current outbox cursor, so reconnecting
// must refetch to pick up creates, decisions and tombstones from the gap.

test("reconnect refetches comments missed while offline", async () => {
  const f = mount();
  await flush();
  f.compose.value = "draft survives";
  f.compose.dispatchEvent(new window.Event("input"));
  f.session.setConnection("closed");
  f.store.set("t2", thread({ id: "t2", messages: [message({ id: "m2", threadId: "t2", body: "offline note" })] }));
  f.session.setConnection("connected");
  await flush();
  assert.equal(threadCards(f.element).length, 1);
  assert.match(f.element.textContent!, /offline note/);
  assert.equal(f.calls.filter((c) => c.method === "listComments").length, 2);
  assert.equal(f.compose.value, "draft survives");
  f.destroy();
});

test("reconnect picks up resolves and tombstones missed while offline", async () => {
  const f = mount([thread()]);
  await flush();
  f.session.setConnection("closed");
  const t = f.store.get("t1")!;
  t.resolved = true;
  t.version = 2;
  t.messages![0].body = "";
  t.messages![0].deleted = true;
  t.messages![0].version = 2;
  f.session.setConnection("connected");
  await flush();
  buttonByText(f.element, "Show resolved")!.click();
  const card = threadCards(f.element)[0];
  assert.match(card.textContent!, /Resolved/);
  assert.match(card.textContent!, /Comment deleted/);
  f.destroy();
});

// GROVE-206: failed writes keep drafts; retrying an unchanged draft reuses its
// idempotency key; live updates never clear drafts.

test("a failed create keeps the draft and reuses its idempotency key", async () => {
  const f = mount();
  await flush();
  const original = f.client.createThread.bind(f.client);
  const keys: string[] = [];
  f.client.createThread = async (input) => {
    keys.push(input.idempotencyKey!);
    if (keys.length === 1) throw new GroveError("unavailable", "transport failed");
    return original(input);
  };
  f.compose.value = "keep me";
  f.compose.dispatchEvent(new window.Event("input"));
  f.composeButton.click();
  await flush();
  assert.match(f.element.textContent!, /transport failed/);
  assert.equal(f.compose.value, "keep me");
  f.composeButton.click();
  await flush();
  assert.equal(keys.length, 2);
  assert.equal(keys[0], keys[1]);
  assert.equal(f.compose.value, "");
  assert.match(f.element.textContent!, /keep me/);
  f.destroy();
});

test("a failed reply keeps the draft and reuses its idempotency key", async () => {
  const f = mount([thread()]);
  await flush();
  const original = f.client.reply.bind(f.client);
  const keys: string[] = [];
  f.client.reply = async (id, input) => {
    keys.push(input.idempotencyKey!);
    if (keys.length === 1) throw new GroveError("unavailable", "transport failed");
    return original(id, input);
  };
  const reply = threadCards(f.element)[0].querySelector<HTMLTextAreaElement>("textarea[aria-label=Reply]")!;
  reply.value = "kept reply";
  reply.dispatchEvent(new window.Event("input"));
  buttonByText(threadCards(f.element)[0], "Reply")!.click();
  await flush();
  assert.match(f.element.textContent!, /transport failed/);
  assert.equal(threadCards(f.element)[0].querySelector<HTMLTextAreaElement>("textarea[aria-label=Reply]")!.value, "kept reply");
  buttonByText(threadCards(f.element)[0], "Reply")!.click();
  await flush();
  assert.equal(keys.length, 2);
  assert.equal(keys[0], keys[1]);
  assert.match(threadCards(f.element)[0].textContent!, /kept reply/);
  assert.equal(threadCards(f.element)[0].querySelector<HTMLTextAreaElement>("textarea[aria-label=Reply]")!.value, "");
  f.destroy();
});

test("live updates keep compose and reply drafts", async () => {
  const f = mount([thread()]);
  await flush();
  f.compose.value = "compose draft";
  f.compose.dispatchEvent(new window.Event("input"));
  const reply = threadCards(f.element)[0].querySelector<HTMLTextAreaElement>("textarea[aria-label=Reply]")!;
  reply.value = "reply draft";
  reply.dispatchEvent(new window.Event("input"));
  f.session.emit({ type: "annotation", kind: "comment", action: "created", thread: thread({ id: "other", messages: [message({ id: "mo", threadId: "other", body: "elsewhere" })] }) });
  assert.equal(f.compose.value, "compose draft");
  const card = threadCards(f.element).find((c) => c.dataset.threadId === "t1")!;
  assert.equal(card.querySelector<HTMLTextAreaElement>("textarea[aria-label=Reply]")!.value, "reply draft");
  f.destroy();
});

test("anchor moves reconcile independently of lifecycle versions and stale lists", async () => {
  const initial = thread({ anchorVersion: 1 });
  const f = mount([initial]);
  await flush();
  f.session.emit({ type: "annotation", kind: "comment", action: "anchored",
    thread: { ...initial, anchor: { nodeId: "p", from: 1, to: 6 }, anchorVersion: 2 } });
  assert.match(threadCards(f.element)[0].textContent!, /offsets 1–6/);
  f.session.emit({ type: "annotation", kind: "comment", action: "anchored",
    thread: { ...initial, anchor: { nodeId: "p", from: 1, to: 6 }, anchorVersion: 3, orphaned: true } });
  f.setListOverride([{ ...initial, version: 2, resolved: true }]);
  f.session.setConnection("offline");
  f.session.setConnection("connected");
  await flush();
  buttonByText(f.element, "Show resolved")!.click();
  const current = threadCards(f.element)[0].textContent!;
  assert.match(current, /Resolved/);
  assert.match(current, /Original text was removed/);
  assert.match(current, /offsets 1–6/);
  f.destroy();
});

test("a redacted historical tombstone survives a newer pre-deletion receipt", async () => {
  const initial = thread({ messages: [message({ body: "before deletion", version: 2 })] });
  const f = mount([initial]);
  await flush();
  f.session.emit({ type: "annotation", kind: "comment", action: "created",
    thread: { ...initial, messages: [message({ body: "", deleted: true, version: 1 })] } });
  f.session.emit({ type: "annotation", kind: "comment", action: "edited",
    thread: { ...initial, messages: [message({ body: "before deletion", version: 2 })] } });
  assert.match(threadCards(f.element)[0].textContent!, /Comment deleted/);
  assert.doesNotMatch(threadCards(f.element)[0].textContent!, /before deletion/);
  f.destroy();
});

test("ambiguous retry sends the original anchor, revision and key after the head moves", async () => {
  const f = mount();
  await flush();
  const original = f.client.createThread.bind(f.client);
  const requests: Parameters<AnnotationClient["createThread"]>[0][] = [];
  f.client.createThread = async (input) => {
    requests.push(input);
    const created = await original(input);
    if (requests.length === 1) throw new GroveError("unavailable", "response lost");
    return created;
  };
  f.compose.value = "exact retry";
  f.compose.dispatchEvent(new window.Event("input"));
  f.composeButton.click();
  await flush();
  f.session.setRevision(2);
  f.setSelection({ nodeId: "p", from: 2, to: 5 });
  f.composeButton.click();
  await flush();
  assert.equal(requests.length, 2);
  assert.deepEqual(requests[1], requests[0]);
  assert.equal(requests[1].baseRevision, 1);
  f.destroy();
});

test("a create receipt preserves a newer draft typed during the save", async () => {
  const f = mount();
  await flush();
  const original = f.client.createThread.bind(f.client);
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  f.client.createThread = async input => {
    await gate;
    return original(input);
  };
  f.compose.value = "first comment";
  f.compose.dispatchEvent(new window.Event("input"));
  f.composeButton.click();
  f.compose.value = "next draft";
  f.compose.dispatchEvent(new window.Event("input"));
  assert.equal(f.composeButton.disabled, true);
  release();
  await flush();
  assert.match(threadCards(f.element)[0].textContent!, /first comment/);
  assert.equal(f.compose.value, "next draft");
  assert.equal(f.composeButton.disabled, false);
  f.destroy();
});

test("an edit receipt preserves newer typing and advances its reviewed version", async () => {
  const f = mount([thread()]);
  await flush();
  const original = f.client.editMessage.bind(f.client);
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  f.client.editMessage = async (...args) => { await gate; return original(...args); };
  const card = () => threadCards(f.element)[0];
  const input = () => card().querySelector<HTMLTextAreaElement>("textarea[aria-label='Edit comment']")!;
  buttonByText(card(), "Edit")!.click();
  input().value = "first edit";
  input().dispatchEvent(new window.Event("input"));
  buttonByText(card(), "Save")!.click();
  input().value = "second edit";
  input().dispatchEvent(new window.Event("input"));
  release();
  await flush();
  assert.equal(input().value, "second edit");
  assert.equal(buttonByText(card(), "Save")!.disabled, false);
  buttonByText(card(), "Save")!.click();
  await flush();
  const edits = f.calls.filter(call => call.method === "editMessage");
  assert.deepEqual(edits.map(call => call.args[2]), [
    { body: "first edit", baseVersion: 1 }, { body: "second edit", baseVersion: 2 },
  ]);
  f.destroy();
});
