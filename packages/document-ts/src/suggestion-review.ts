// Suggestion review for the collaborative editor (GROVE-41 S6). A suggestion is
// a held intent — one Grove document command plus its authoring revision — never
// applied silently stale. This panel proposes a replacement/insertion from the
// current selection, lists open suggestions, and accepts/rejects/withdraws them.
// Acceptance advances the content revision server-side; the editor refreshes
// through the session's normal snapshot path, so the panel only tracks suggestion
// state. An accept whose command no longer rebases stays open and surfaces as
// feedback for the reviewer to reject and re-propose.
//
// Reconciliation rules (GROVE-203/204/205/206): proposals are held while local
// edits are pending so the command is built from confirmed coordinates; lists,
// receipts and broadcasts merge by version so delayed responses never revive
// decided state; reconnecting refetches because the socket skips the offline
// gap; a failed propose keeps the draft and reuses its idempotency key on retry.
import {
  AnnotationConflictError, retryOnConflict,
  type AnnotationClient, type Suggestion,
} from "./annotation-client.js";
import { mergeSuggestion } from "./annotation-merge.js";
import type { CollaborationSession } from "./collaboration.js";
import { GroveError, type Command, type Target } from "./document.js";

export interface SuggestionReviewOptions {
  element: HTMLElement;
  client: AnnotationClient;
  session: Pick<CollaborationSession, "state" | "subscribe" | "subscribeAnnotations">;
  getSelection: () => Target | null;
  principalId?: string;
  focusEditor?: () => void;
}

function newKey(): string {
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, "0")).join("");
}

function describeCommand(command: Command): string {
  const { target } = command;
  const where = target.nodeId
    ? (target.from === target.to ? `${target.nodeId}[${target.from}]` : `${target.nodeId}[${target.from}–${target.to}]`)
    : "document";
  switch (command.type) {
    case "document.insertText": return `Insert at ${where}: ${JSON.stringify(command.text ?? "")}`;
    case "document.replaceText": return `Replace ${where} with ${JSON.stringify(command.text ?? "")}`;
    case "document.formatRange": return `Format ${where}: ${command.action ?? ""} ${command.mark ?? ""}`.trim();
    default: return `${command.type} on ${where}`;
  }
}

function commandForSelection(selection: Target, text: string): Command {
  return selection.from === selection.to
    ? { type: "document.insertText", target: { nodeId: selection.nodeId, from: selection.from, to: selection.to }, text }
    : { type: "document.replaceText", target: selection, text };
}

/** Mount the suggestion review panel. Returns a teardown. */
export function mountSuggestionReview(opts: SuggestionReviewOptions): () => void {
  const { client, session } = opts;
  const doc = opts.element.ownerDocument;
  const root = doc.createElement("div");
  root.className = "grove-suggestions";

  const heading = doc.createElement("h2");
  heading.textContent = "Suggestions";

  const compose = doc.createElement("section");
  compose.className = "grove-suggestion-compose";
  const label = doc.createElement("label");
  label.textContent = "Proposed text";
  const input = doc.createElement("textarea");
  input.rows = 2;
  input.setAttribute("aria-label", "Proposed text");
  label.append(input);
  const hint = doc.createElement("p");
  hint.className = "grove-suggestion-hint";
  const actions = doc.createElement("div");
  actions.className = "grove-suggestion-actions";
  const proposeButton = doc.createElement("button");
  proposeButton.type = "button";
  proposeButton.textContent = "Propose";
  actions.append(proposeButton);
  compose.append(label, hint, actions);

  const controls = doc.createElement("div");
  controls.className = "grove-suggestion-controls";
  const showDecided = doc.createElement("button");
  showDecided.type = "button";
  showDecided.textContent = "Show decided";
  showDecided.setAttribute("aria-pressed", "false");
  controls.append(showDecided);

  const feedback = doc.createElement("p");
  feedback.className = "grove-suggestion-feedback";
  feedback.setAttribute("aria-live", "polite");

  const list = doc.createElement("div");
  list.className = "grove-suggestion-list";
  list.setAttribute("role", "list");

  root.append(heading, compose, controls, feedback, list);
  opts.element.prepend(root);

  const suggestions = new Map<string, Suggestion>();
  let proposeDraft: { sig: string; key: string } | null = null;
  let includeDecided = false;
  let loaded = false;
  let lastConnection = session.state.connection;

  const say = (message: string) => { feedback.textContent = message; };
  const isOwn = (authorId: string) => opts.principalId === undefined || authorId === opts.principalId;

  function upsert(incoming: Suggestion): void {
    suggestions.set(incoming.id, mergeSuggestion(suggestions.get(incoming.id), incoming));
    renderList();
  }

  function refresh(): void {
    client.listSuggestions("all").then((all) => {
      for (const suggestion of all) suggestions.set(suggestion.id, mergeSuggestion(suggestions.get(suggestion.id), suggestion));
      loaded = true;
      renderList();
    }).catch((error) => {
      loaded = true;
      say(error instanceof GroveError ? error.message : "Could not load suggestions.");
      renderList();
    });
  }

  function sorted(): Suggestion[] {
    return [...suggestions.values()]
      .filter((s) => includeDecided || s.status === "open")
      .sort((a, b) => a.createdAt < b.createdAt ? -1 : a.createdAt > b.createdAt ? 1 : a.id < b.id ? -1 : 1);
  }

  function renderCard(suggestion: Suggestion): HTMLElement {
    const card = doc.createElement("article");
    card.className = "grove-suggestion-card";
    card.setAttribute("role", "listitem");
    card.dataset.suggestionId = suggestion.id;

    const header = doc.createElement("div");
    header.className = "grove-suggestion-header";
    const status = doc.createElement("span");
    status.className = "grove-suggestion-status";
    status.textContent = suggestion.status;
    const meta = doc.createElement("span");
    meta.className = "grove-suggestion-meta";
    meta.textContent = `${suggestion.authorId} · base revision ${suggestion.baseRevision}`;
    header.append(status, meta);
    if (suggestion.orphaned) {
      const orphan = doc.createElement("span");
      orphan.className = "grove-comment-orphan";
      orphan.textContent = "Original text was removed";
      header.append(orphan);
    }
    card.append(header);

    const summary = doc.createElement("p");
    summary.className = "grove-suggestion-summary";
    summary.textContent = describeCommand(suggestion.command);
    const command = doc.createElement("pre");
    command.className = "grove-suggestion-command";
    command.textContent = JSON.stringify(suggestion.command, null, 2);
    card.append(summary, command);

    if (suggestion.status === "open") {
      const row = doc.createElement("div");
      row.className = "grove-suggestion-actions";
      const accept = doc.createElement("button");
      accept.type = "button";
      accept.textContent = "Accept";
      accept.addEventListener("click", () => {
        say("");
        client.acceptSuggestion(suggestion.id, suggestion.version).then((result) => {
          // The editor refreshes through the session's snapshot path; here we
          // only record the decided suggestion.
          upsert(result.suggestion);
        }).catch((error) => {
          if (error instanceof AnnotationConflictError) {
            if (error.suggestion) upsert(error.suggestion);
            say(error.suggestion?.status === "open"
              ? "The document changed and this suggestion no longer applies. Reject it and propose again."
              : error.message);
          } else {
            say(error instanceof GroveError ? error.message : "Could not accept the suggestion.");
          }
        });
      });
      const reject = doc.createElement("button");
      reject.type = "button";
      reject.textContent = "Reject";
      reject.addEventListener("click", () => {
        run(() => retryOnConflict(
          (baseVersion) => client.rejectSuggestion(suggestion.id, baseVersion),
          suggestion.version, (e) => e.suggestion?.version,
        ), "Could not reject the suggestion.");
      });
      row.append(accept, reject);
      if (isOwn(suggestion.authorId)) {
        const withdraw = doc.createElement("button");
        withdraw.type = "button";
        withdraw.textContent = "Withdraw";
        withdraw.addEventListener("click", () => {
          run(() => retryOnConflict(
            (baseVersion) => client.withdrawSuggestion(suggestion.id, baseVersion),
            suggestion.version, (e) => e.suggestion?.version,
          ), "Could not withdraw the suggestion.");
        });
        row.append(withdraw);
      }
      card.append(row);
    }
    return card;
  }

  function renderList(): void {
    list.replaceChildren();
    const visible = sorted();
    if (loaded && visible.length === 0) {
      const empty = doc.createElement("p");
      empty.className = "grove-suggestion-empty";
      empty.textContent = includeDecided ? "No suggestions yet." : "No open suggestions.";
      list.append(empty);
      return;
    }
    for (const suggestion of visible) list.append(renderCard(suggestion));
  }

  function updateCompose(): void {
    const selection = opts.getSelection();
    const revision = session.state.confirmed?.revision;
    const connected = session.state.connection === "connected";
    const pending = session.state.pending.length;
    hint.textContent = !selection
      ? "Select text in the document to propose a change."
      : revision === undefined
        ? "Waiting for the document to load."
        : pending > 0
          ? `On ${selection.nodeId}[${selection.from}–${selection.to}] — waiting for ${pending} pending edit${pending === 1 ? "" : "s"} to save before proposing.`
          : selection.from === selection.to
            ? `Insert at ${selection.nodeId}[${selection.from}] on revision ${revision}.`
            : `Replace ${selection.nodeId}[${selection.from}–${selection.to}] on revision ${revision}.`;
    // GROVE-203: the command must use confirmed coordinates; pending local
    // edits make the optimistic selection unsafe to submit.
    proposeButton.disabled = !connected || !selection || revision === undefined || input.value === "" || pending > 0;
    input.disabled = !connected || !selection;
  }

  async function run(action: () => Promise<Suggestion>, failure: string, hooks?: { success?: () => void }): Promise<void> {
    say("");
    try {
      const result = await action();
      hooks?.success?.();
      upsert(result);
    } catch (error) {
      if (error instanceof AnnotationConflictError && error.suggestion) upsert(error.suggestion);
      say(error instanceof GroveError ? error.message : failure);
    }
  }

  input.addEventListener("input", updateCompose);
  proposeButton.addEventListener("click", () => {
    const selection = opts.getSelection();
    const revision = session.state.confirmed?.revision;
    const text = input.value;
    if (!selection || revision === undefined || text === "" || proposeButton.disabled) return;
    const command = commandForSelection(selection, text);
    // GROVE-206: keep the draft until the write succeeds; retrying the same
    // proposal reuses its idempotency key so an ambiguous failure can't double-apply.
    const sig = JSON.stringify([command, revision]);
    const key = proposeDraft && proposeDraft.sig === sig ? proposeDraft.key : newKey();
    proposeDraft = { sig, key };
    run(() => client.proposeSuggestion({ command, baseRevision: revision, idempotencyKey: key }),
      "Could not propose the suggestion.", {
        success: () => { proposeDraft = null; input.value = ""; updateCompose(); },
      });
  });
  showDecided.addEventListener("click", () => {
    includeDecided = !includeDecided;
    showDecided.setAttribute("aria-pressed", String(includeDecided));
    showDecided.textContent = includeDecided ? "Hide decided" : "Show decided";
    renderList();
  });

  const unsubAnnotations = session.subscribeAnnotations?.((event) => {
    if (event.kind === "suggestion" && event.suggestion) upsert(event.suggestion);
  }) ?? (() => {});
  const unsubState = session.subscribe((state) => {
    // GROVE-205: the socket resumes at the current outbox cursor, so events
    // from the offline gap never arrive; refetch on reconnect.
    const reconnected = state.connection === "connected" && lastConnection !== "connected";
    lastConnection = state.connection;
    updateCompose();
    if (reconnected) refresh();
  });
  // Editor selection changes emit no session event; keep the proposal hint in
  // step with the command propose will actually build.
  const onSelectionChange = () => updateCompose();
  doc.addEventListener("selectionchange", onSelectionChange);

  refresh();
  updateCompose();
  renderList();

  return () => {
    unsubAnnotations();
    unsubState();
    doc.removeEventListener("selectionchange", onSelectionChange);
    root.remove();
  };
}