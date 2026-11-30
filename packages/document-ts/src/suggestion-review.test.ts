import "./domsetup.js";
import assert from "node:assert/strict";
import { test } from "node:test";
import { mountSuggestionReview } from "./suggestion-review.js";
import {
  AnnotationConflictError,
  type AnnotationClient, type Suggestion, type AcceptSuggestionResult, type AnnotationEvent,
} from "./annotation-client.js";
import type { CollaborationSession, CollaborationState } from "./collaboration.js";
import type { Command, Envelope, Target } from "./document.js";
import { GroveError } from "./document.js";

const snapshot: Envelope = {
  schema: "grove.document", schemaVersion: 1,
  content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p" }, content: [{ type: "text", text: "hello world" }] }] },
};
const clone = <T>(value: T): T => JSON.parse(JSON.stringify(value));

function suggestion(over: Partial<Suggestion> = {}): Suggestion {
  return {
    id: "s1", documentId: "d1", tenantId: "ten",
    command: { type: "document.replaceText", target: { nodeId: "p", from: 0, to: 5 }, text: "X" },
    baseRevision: 1, anchor: { nodeId: "p", from: 0, to: 5 }, orphaned: false, status: "open",
    authorId: "u1", createdAt: "2026-11-30T00:00:00Z", version: 1, ...over,
  };
}

function fakeClient(initial: Suggestion[] = []) {
  const store = new Map<string, Suggestion>(initial.map((s) => [s.id, clone(s)]));
  const calls: Array<{ method: string; args: any[] }> = [];
  let seq = 0;
  let head = 1;
  let listOverride: Suggestion[] | null = null;
  const fake = {
    forceAcceptConflict: false,
    client: null as unknown as AnnotationClient,
    store, calls,
    setHead(revision: number) { head = revision; },
    setListOverride(v: Suggestion[] | null) { listOverride = v; },
  };
  const record = (method: string, ...args: any[]) => { calls.push({ method, args }); };
  const current = (id: string) => {
    const s = store.get(id);
    if (!s) throw new Error("no suggestion " + id);
    return s;
  };
  const conflict = (s: Suggestion, revision?: number) =>
    new AnnotationConflictError("conflict", undefined, clone(s), revision);
  fake.client = {
    async listSuggestions() { record("listSuggestions"); return (listOverride ?? [...store.values()]).map(clone); },
    async proposeSuggestion(input) {
      record("proposeSuggestion", input);
      const id = "s" + (++seq + 10);
      const s = suggestion({
        id, command: input.command, baseRevision: input.baseRevision,
        anchor: { nodeId: input.command.target.nodeId, from: input.command.target.from, to: input.command.target.to },
        authorId: "u1", version: 1,
      });
      store.set(id, s);
      return clone(s);
    },
    async acceptSuggestion(id, baseVersion): Promise<AcceptSuggestionResult> {
      record("acceptSuggestion", id, baseVersion);
      const s = current(id);
      if (fake.forceAcceptConflict) throw conflict(s, head);
      if (baseVersion !== s.version) throw conflict(s, head);
      s.status = "accepted";
      s.version++;
      s.resultRevision = head + 1;
      return { suggestion: clone(s), revision: head + 1, hash: "h", snapshot };
    },
    async rejectSuggestion(id, baseVersion) {
      record("rejectSuggestion", id, baseVersion);
      const s = current(id);
      if (baseVersion !== s.version) throw conflict(s);
      s.status = "rejected";
      s.version++;
      return clone(s);
    },
    async withdrawSuggestion(id, baseVersion) {
      record("withdrawSuggestion", id, baseVersion);
      const s = current(id);
      if (baseVersion !== s.version) throw conflict(s);
      s.status = "withdrawn";
      s.version++;
      return clone(s);
    },
    async listComments() { return []; },
    async createThread() { throw new Error("unused"); },
    async reply() { throw new Error("unused"); },
    async editMessage() { throw new Error("unused"); },
    async deleteMessage() { throw new Error("unused"); },
    async resolveThread() { throw new Error("unused"); },
    async reopenThread() { throw new Error("unused"); },
  };
  return fake;
}

function fakeSession() {
  let state: CollaborationState = {
    connection: "connected", confirmed: { revision: 1, snapshot }, optimistic: snapshot,
    pending: [], draft: null, peers: [],
  };
  const listeners = new Set<(s: CollaborationState) => void>();
  const annotationListeners = new Set<(e: AnnotationEvent) => void>();
  return {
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
}

function mount(initial: Suggestion[] = [], principalId?: string) {
  const fake = fakeClient(initial);
  const session = fakeSession();
  let selection: Target | null = { nodeId: "p", from: 0, to: 5 };
  const element = document.body.appendChild(document.createElement("div"));
  const destroy = mountSuggestionReview({
    element, client: fake.client, session: session as unknown as CollaborationSession,
    getSelection: () => selection, principalId,
  });
  const input = element.querySelector<HTMLTextAreaElement>(".grove-suggestion-compose textarea")!;
  const proposeButton = [...element.querySelectorAll<HTMLButtonElement>(".grove-suggestion-compose button")].find((b) => b.textContent === "Propose")!;
  return { element, destroy, fake, session, input, proposeButton, setSelection: (s: Target | null) => { selection = s; } };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));
const cards = (element: HTMLElement) => [...element.querySelectorAll<HTMLElement>(".grove-suggestion-card")];
const buttonByText = (root: HTMLElement, text: string) =>
  [...root.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === text);

test("proposes a replacement from the selection with the head revision", async () => {
  const f = mount();
  await flush();
  f.input.value = "Hi";
  f.input.dispatchEvent(new window.Event("input"));
  f.proposeButton.click();
  await flush();
  const propose = f.fake.calls.find((c) => c.method === "proposeSuggestion")!;
  assert.deepEqual(propose.args[0].command, { type: "document.replaceText", target: { nodeId: "p", from: 0, to: 5 }, text: "Hi" });
  assert.equal(propose.args[0].baseRevision, 1);
  assert.ok(propose.args[0].idempotencyKey);
  assert.equal(cards(f.element).length, 1);
  assert.match(f.element.textContent!, /Replace p\[0–5\]/);
  f.destroy();
});

test("a caret selection proposes an insertion", async () => {
  const f = mount();
  await flush();
  f.setSelection({ nodeId: "p", from: 3, to: 3 });
  f.input.value = "Y";
  f.input.dispatchEvent(new window.Event("input"));
  f.proposeButton.click();
  await flush();
  const cmd = f.fake.calls.find((c) => c.method === "proposeSuggestion")!.args[0].command as Command;
  assert.equal(cmd.type, "document.insertText");
  assert.deepEqual(cmd.target, { nodeId: "p", from: 3, to: 3 });
  f.destroy();
});

test("no selection disables proposing", async () => {
  const f = mount();
  await flush();
  f.setSelection(null);
  f.input.value = "Z";
  f.input.dispatchEvent(new window.Event("input"));
  assert.equal(f.proposeButton.disabled, true);
  f.destroy();
});

test("accept records the decided suggestion and refreshes via the session", async () => {
  const f = mount([suggestion()]);
  await flush();
  buttonByText(cards(f.element)[0], "Accept")!.click();
  await flush();
  assert.deepEqual(f.fake.calls.find((c) => c.method === "acceptSuggestion")!.args, ["s1", 1]);
  // Accepted suggestions leave the open list; Show decided reveals the status.
  assert.equal(cards(f.element).length, 0);
  buttonByText(f.element, "Show decided")!.click();
  assert.match(cards(f.element)[0].textContent!, /accepted/);
  f.destroy();
});

test("an unresolvable accept conflict keeps the suggestion open with guidance", async () => {
  const f = mount([suggestion()]);
  await flush();
  f.fake.forceAcceptConflict = true;
  f.fake.setHead(9);
  buttonByText(cards(f.element)[0], "Accept")!.click();
  await flush();
  assert.equal(cards(f.element).length, 1);
  assert.match(f.element.querySelector(".grove-suggestion-feedback")!.textContent!, /no longer applies/);
  assert.match(cards(f.element)[0].textContent!, /open/);
  f.destroy();
});

test("reject decides the suggestion under CAS", async () => {
  const f = mount([suggestion()]);
  await flush();
  buttonByText(cards(f.element)[0], "Reject")!.click();
  await flush();
  assert.deepEqual(f.fake.calls.find((c) => c.method === "rejectSuggestion")!.args, ["s1", 1]);
  buttonByText(f.element, "Show decided")!.click();
  assert.match(cards(f.element)[0].textContent!, /rejected/);
  f.destroy();
});

test("a stale reject retries against the fresh conflict version", async () => {
  const f = mount([suggestion()]);
  await flush();
  f.fake.store.get("s1")!.version = 4;
  buttonByText(cards(f.element)[0], "Reject")!.click();
  await flush();
  const rejects = f.fake.calls.filter((c) => c.method === "rejectSuggestion");
  assert.deepEqual(rejects.map((c) => c.args[1]), [1, 4]);
  f.destroy();
});

test("withdraw is offered only for own suggestions", async () => {
  const f = mount([suggestion({ authorId: "u1" }), suggestion({ id: "s2", authorId: "u2", createdAt: "2026-11-30T00:00:01Z" })], "u1");
  await flush();
  const list = cards(f.element);
  assert.ok(buttonByText(list[0], "Withdraw"));
  assert.equal(buttonByText(list[1], "Withdraw"), undefined);
  buttonByText(list[0], "Withdraw")!.click();
  await flush();
  assert.deepEqual(f.fake.calls.find((c) => c.method === "withdrawSuggestion")!.args, ["s1", 1]);
  f.destroy();
});

test("live suggestion broadcasts upsert without a refetch", async () => {
  const f = mount();
  await flush();
  assert.equal(cards(f.element).length, 0);
  f.session.emit({ type: "annotation", kind: "suggestion", action: "proposed", suggestion: suggestion({ id: "live" }) });
  assert.equal(cards(f.element).length, 1);
  f.session.emit({ type: "annotation", kind: "suggestion", action: "accepted", suggestion: suggestion({ id: "live", status: "accepted", version: 2 }) });
  assert.equal(cards(f.element).length, 0);
  assert.equal(f.fake.calls.filter((c) => c.method === "listSuggestions").length, 1);
  f.destroy();
});

test("teardown removes the panel and stops live updates", async () => {
  const f = mount();
  await flush();
  f.destroy();
  assert.equal(f.element.querySelector(".grove-suggestions"), null);
  f.session.emit({ type: "annotation", kind: "suggestion", action: "proposed", suggestion: suggestion({ id: "after" }) });
  assert.equal(f.element.querySelector(".grove-suggestion-card"), null);
});

test("selectionchange refreshes the proposal hint without a session event", async () => {
  const f = mount();
  await flush();
  const hint = f.element.querySelector(".grove-suggestion-hint")!;
  assert.match(hint.textContent!, /Replace p\[0–5\]/);
  f.setSelection({ nodeId: "p", from: 4, to: 4 });
  document.dispatchEvent(new window.Event("selectionchange"));
  assert.match(hint.textContent!, /Insert at p\[4\]/);
  f.setSelection(null);
  document.dispatchEvent(new window.Event("selectionchange"));
  assert.equal(f.proposeButton.disabled, true);
  f.destroy();
  f.setSelection({ nodeId: "p", from: 1, to: 2 });
  document.dispatchEvent(new window.Event("selectionchange"));
  assert.equal(f.element.querySelector(".grove-suggestions"), null);
});

// GROVE-203: proposals are held while local edits are pending so the command
// is built from confirmed coordinates.

test("propose waits for pending edits and keeps the draft", async () => {
  const f = mount();
  await flush();
  f.session.setPending(1);
  f.input.value = "held proposal";
  f.input.dispatchEvent(new window.Event("input"));
  assert.equal(f.proposeButton.disabled, true);
  assert.match(f.element.querySelector(".grove-suggestion-hint")!.textContent!, /waiting for 1 pending edit/);
  f.proposeButton.click();
  await flush();
  assert.equal(f.fake.calls.filter((c) => c.method === "proposeSuggestion").length, 0);
  assert.equal(f.input.value, "held proposal");
  f.session.setPending(0);
  assert.equal(f.proposeButton.disabled, false);
  f.proposeButton.click();
  await flush();
  const propose = f.fake.calls.find((c) => c.method === "proposeSuggestion")!;
  assert.equal(propose.args[0].baseRevision, 1);
  assert.deepEqual(propose.args[0].command.target, { nodeId: "p", from: 0, to: 5 });
  assert.equal(f.input.value, "");
  f.destroy();
});

// GROVE-204: delayed lists and broadcasts merge by version so they never
// reopen a decided suggestion.

test("a delayed list cannot reopen an accepted suggestion", async () => {
  const f = mount([suggestion()]);
  await flush();
  const stale = clone(f.fake.store.get("s1")!);
  buttonByText(cards(f.element)[0], "Accept")!.click();
  await flush();
  assert.equal(cards(f.element).length, 0);
  f.fake.setListOverride([stale]);
  f.session.setConnection("closed");
  f.session.setConnection("connected");
  await flush();
  assert.equal(cards(f.element).length, 0);
  buttonByText(f.element, "Show decided")!.click();
  assert.match(cards(f.element)[0].textContent!, /accepted/);
  f.destroy();
});

test("a delayed broadcast cannot undo an accept receipt", async () => {
  const f = mount([suggestion()]);
  await flush();
  const stale = clone(f.fake.store.get("s1")!);
  buttonByText(cards(f.element)[0], "Accept")!.click();
  await flush();
  f.session.emit({ type: "annotation", kind: "suggestion", action: "proposed", suggestion: stale });
  assert.equal(cards(f.element).length, 0);
  buttonByText(f.element, "Show decided")!.click();
  assert.match(cards(f.element)[0].textContent!, /accepted/);
  f.destroy();
});

// GROVE-205: reconnecting refetches suggestions missed in the offline gap.

test("reconnect refetches proposals and decisions missed while offline", async () => {
  const f = mount([suggestion()]);
  await flush();
  f.input.value = "draft survives";
  f.input.dispatchEvent(new window.Event("input"));
  f.session.setConnection("closed");
  f.fake.store.set("s2", suggestion({ id: "s2", createdAt: "2026-11-30T00:00:01Z" }));
  const s1 = f.fake.store.get("s1")!;
  s1.status = "rejected";
  s1.version = 2;
  f.session.setConnection("connected");
  await flush();
  assert.equal(f.fake.calls.filter((c) => c.method === "listSuggestions").length, 2);
  const open = cards(f.element);
  assert.equal(open.length, 1);
  assert.equal(open[0].dataset.suggestionId, "s2");
  buttonByText(f.element, "Show decided")!.click();
  assert.match(cards(f.element).find((c) => c.dataset.suggestionId === "s1")!.textContent!, /rejected/);
  assert.equal(f.input.value, "draft survives");
  f.destroy();
});

// GROVE-206: a failed propose keeps the draft and reuses its idempotency key.

test("a failed propose keeps the draft and reuses its idempotency key", async () => {
  const f = mount();
  await flush();
  const original = f.fake.client.proposeSuggestion.bind(f.fake.client);
  const keys: string[] = [];
  f.fake.client.proposeSuggestion = async (input) => {
    keys.push(input.idempotencyKey!);
    if (keys.length === 1) throw new GroveError("unavailable", "transport failed");
    return original(input);
  };
  f.input.value = "keep me";
  f.input.dispatchEvent(new window.Event("input"));
  f.proposeButton.click();
  await flush();
  assert.match(f.element.textContent!, /transport failed/);
  assert.equal(f.input.value, "keep me");
  f.proposeButton.click();
  await flush();
  assert.equal(keys.length, 2);
  assert.equal(keys[0], keys[1]);
  assert.equal(f.input.value, "");
  assert.equal(cards(f.element).length, 1);
  f.destroy();
});

test("live updates keep the proposal draft", async () => {
  const f = mount();
  await flush();
  f.input.value = "compose draft";
  f.input.dispatchEvent(new window.Event("input"));
  f.session.emit({ type: "annotation", kind: "suggestion", action: "proposed", suggestion: suggestion({ id: "other" }) });
  assert.equal(f.input.value, "compose draft");
  f.destroy();
});

test("a suggestion's anchor advances even when its decision version stays the same", async () => {
  const initial = suggestion({ anchorVersion: 1 });
  const f = mount([initial]);
  await flush();
  f.session.emit({ type: "annotation", kind: "suggestion", action: "anchored",
    suggestion: { ...initial, anchorVersion: 2, orphaned: true } });
  assert.match(cards(f.element)[0].textContent!, /Original text was removed/);
  f.session.emit({ type: "annotation", kind: "suggestion", action: "accepted",
    suggestion: { ...initial, version: 2, status: "accepted" } });
  buttonByText(f.element, "Show decided")!.click();
  assert.match(cards(f.element)[0].textContent!, /accepted/);
  assert.match(cards(f.element)[0].textContent!, /Original text was removed/);
  f.destroy();
});

test("a proposal retry retains the reviewed request and cannot erase a newer draft", async () => {
  const f = mount();
  await flush();
  const original = f.fake.client.proposeSuggestion.bind(f.fake.client);
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const requests: Parameters<AnnotationClient["proposeSuggestion"]>[0][] = [];
  f.fake.client.proposeSuggestion = async (input) => {
    requests.push(input);
    if (requests.length === 1) throw new GroveError("unavailable", "response lost");
    await gate;
    return original(input);
  };
  f.input.value = "original intent";
  f.input.dispatchEvent(new window.Event("input"));
  f.proposeButton.click();
  await flush();

  f.session.setRevision(2);
  f.setSelection({ nodeId: "p", from: 2, to: 3 });
  f.proposeButton.click();
  f.input.value = "next draft";
  f.input.dispatchEvent(new window.Event("input"));
  release();
  await flush();
  assert.equal(requests.length, 2);
  assert.deepEqual(requests[1], requests[0]);
  assert.equal(requests[1].baseRevision, 1);
  assert.equal(f.input.value, "next draft");
  f.destroy();
});
