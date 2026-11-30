import "./domsetup.js";
import assert from "node:assert/strict";
import { test } from "node:test";
import type { CollaborationSession, CollaborationState } from "./collaboration.js";
import { mountCollaborativeEditor } from "./collaborative-editor.js";
import { type Envelope } from "./document.js";
import {
  createDocumentRevisionHistoryClient, mountDocumentRevisionHistory, type DocumentRevision,
  type DocumentRevisionHistoryClient,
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
