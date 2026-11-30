import "./domsetup.js";
import assert from "node:assert/strict";
import { test } from "node:test";
import type { CollaborationPending, CollaborationSession, CollaborationState } from "./collaboration.js";
import { mountCollaborativeEditor } from "./collaborative-editor.js";
import { apply, type Command, type Envelope } from "./document.js";

function snapshot(text: string): Envelope {
  return {
    schema: "grove.document", schemaVersion: 1,
    content: { type: "doc", content: [
      { type: "paragraph", attrs: { id: "p" }, content: [{ type: "text", text }] },
    ] },
  };
}

const openingCommand: Command = {
  type: "document.replaceText", target: { nodeId: "p", from: 2, to: 3 }, text: "my",
};

function conflict(key: string, sharedText: string, draftText = "A🌱mycd"): CollaborationPending {
  return {
    key,
    command: openingCommand,
    status: "conflict",
    error: { code: "conflict", message: "The document changed" },
    review: { target: openingCommand.target, originalText: "A🌱bcd", sharedText, draftText, editable: true },
  };
}

function fixture(t: { after(cleanup: () => void): void }) {
  const initial = snapshot("A🌱Xcd");
  let state: CollaborationState = {
    connection: "connected", confirmed: { revision: 2, snapshot: initial }, optimistic: initial,
    pending: [], draft: null, peers: [{ id: "peer", principalId: "another", selection: null }],
  };
  const listeners = new Set<(state: CollaborationState) => void>();
  const put = (patch: Partial<CollaborationState>) => {
    state = { ...state, ...patch };
    for (const listener of listeners) listener(state);
  };
  const head = (revision: number, text: string) => {
    const env = snapshot(text);
    return { confirmed: { revision, snapshot: env }, optimistic: env };
  };
  const requests: Array<{ key: string; cmd: Command; revision?: number }> = [];
  const discarded: string[] = [];
  const submitted: Command[] = [];
  const session: CollaborationSession = {
    get state() { return state; },
    subscribe(listener) {
      listeners.add(listener);
      listener(state);
      return () => listeners.delete(listener);
    },
    subscribeAnnotations() { return () => {}; },
    submit(cmd) {
      submitted.push(cmd);
      put({ optimistic: apply(state.optimistic!, cmd) });
      return "local";
    },
    retry(key, cmd, revision) {
      requests.push({ key, cmd, revision });
      put({
        pending: [{ key: "reviewed", command: cmd, status: "in-flight" }, ...state.pending.slice(1)],
        optimistic: apply(state.confirmed!.snapshot, cmd),
      });
      return "reviewed";
    },
    discard(key) {
      discarded.push(key);
      put({ pending: state.pending.slice(1), draft: null });
    },
    setSelection() {}, reconnect() {}, destroy() {},
  };
  const element = document.body.appendChild(document.createElement("div"));
  const mounted = mountCollaborativeEditor({ element, session });
  const query = <T extends HTMLElement = HTMLElement>(selector: string): T => {
    const match = element.querySelector<T>(selector);
    assert.ok(match, `Missing ${selector}`);
    return match;
  };
  const button = (name: string): HTMLButtonElement => {
    const match = Array.from(element.querySelectorAll("button")).find((item) => item.textContent === name);
    assert.ok(match, `Missing ${name} button`);
    return match;
  };
  t.after(() => { mounted.destroy(); element.remove(); });
  return { put, head, query, button, requests, discarded, submitted, mounted, session };
}

test("GROVE-45 compares the original and shared text, preserves the resolution through peer edits and waits for ack", (t) => {
  const f = fixture(t);
  const status = f.query(".grove-collaboration-status");
  const panel = f.query(".grove-conflict-review");
  assert.match(status.textContent!, /Saved.*Revision 2.*1 peer online/);
  assert.equal(panel.hidden, true);
  const suffix: CollaborationPending = { key: "later", command: openingCommand, status: "queued" };
  f.put({ pending: [conflict("first", "A🌱Xcd"), suffix], draft: snapshot("A🌱mycd") });
  assert.equal(panel.hidden, false);
  assert.match(status.textContent!, /Review needed.*2 pending edits/);
  assert.match(f.query(".grove-conflict-address").textContent!, /p, offsets 2–3/);
  assert.deepEqual(Array.from(panel.querySelectorAll("pre"), (el) => el.textContent), ["A🌱bcd", "A🌱Xcd"]);
  assert.equal(f.query<HTMLTextAreaElement>('[aria-label="Your draft"]').value, "A🌱mycd");
  assert.equal(f.mounted.editor!.getEnvelope().content.content![0].content![0].text, "A🌱Xcd");

  const resolution = f.query<HTMLTextAreaElement>(".grove-conflict-review > label textarea");
  resolution.value = "A🌱localcd";
  resolution.dispatchEvent(new window.Event("input", { bubbles: true }));
  f.put({ ...f.head(3, "A🌱Ycd"), pending: [conflict("first", "A🌱Ycd"), suffix] });
  const applyButton = f.button("Apply resolution");
  assert.equal(applyButton.disabled, true);
  assert.equal(resolution.value, "A🌱localcd");
  assert.match(f.query(".grove-conflict-feedback").textContent!, /shared document changed/);
  f.button("Review latest revision").click();
  assert.equal(document.activeElement, resolution);
  applyButton.click();
  assert.deepEqual(f.requests, [{
    key: "first", revision: 3,
    cmd: { type: "document.replaceText", target: { nodeId: "p", from: 2, to: 3 }, text: "local" },
  }]);
  assert.equal(panel.hidden, true);
  assert.match(status.textContent!, /Saving.*2 pending edits/);
  assert.equal(f.session.state.pending[1].key, "later");

  f.put({ ...f.head(4, "A🌱Zcd"), pending: [conflict("reviewed", "A🌱Zcd", "A🌱localcd"), suffix] });
  assert.equal(resolution.value, "A🌱localcd");
  assert.equal(applyButton.disabled, true);
  f.put({ connection: "offline", peers: [] });
  assert.match(status.textContent!, /Offline.*Review needed/);
  f.put({ connection: "connected" });
  assert.equal(resolution.value, "A🌱localcd");
  f.button("Review latest revision").click();
  applyButton.click();
  assert.equal(f.requests.at(-1)?.revision, 4);
  assert.match(status.textContent!, /Saving/);
  f.put({ ...f.head(5, "A🌱localcd"), pending: [], draft: null });
  assert.match(status.textContent!, /Saved.*Revision 5/);
});

test("GROVE-45 keeps an unresolvable draft copyable and discards only the reviewed edit", (t) => {
  const f = fixture(t);
  const structural: CollaborationPending = {
    key: "deleted", command: { type: "document.splitBlock", target: { nodeId: "gone", from: 1, to: 1 }, newId: "new" },
    status: "conflict", error: { code: "conflict", message: "The target disappeared" },
    review: {
      target: { nodeId: "gone", from: 1, to: 1 }, originalText: "gone", draftText: "g\none", editable: false,
    },
  };
  const suffix: CollaborationPending = { key: "later", command: openingCommand, status: "queued" };
  f.put({ pending: [structural, suffix], draft: snapshot("g\none") });
  assert.match(f.query(".grove-conflict-address").textContent!, /gone, offsets 1–1/);
  assert.match(f.query(".grove-conflict-comparison").textContent!, /target unavailable/);
  const draft = f.query<HTMLTextAreaElement>('[aria-label="Your draft"]');
  assert.equal(draft.readOnly, true);
  assert.equal(draft.value, "g\none");
  assert.equal(f.button("Apply resolution").hidden, true);

  const keep = f.button("Keep shared text");
  keep.focus();
  keep.click();
  assert.deepEqual(f.discarded, ["deleted"]);
  assert.deepEqual(f.requests, []);
  assert.equal(f.session.state.pending[0].key, "later");
  assert.equal(f.query(".grove-conflict-review").hidden, true);
  assert.equal(document.activeElement, f.mounted.editor!.view!.dom);
  f.mounted.editor!.apply(openingCommand);
  assert.deepEqual(f.submitted, [openingCommand]);
});
