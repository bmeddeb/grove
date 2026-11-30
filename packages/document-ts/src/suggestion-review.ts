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
import { AnnotationDraft, newAnnotationKey } from "./annotation-draft.js";
import { mergeSuggestion } from "./annotation-merge.js";
import type { CollaborationSession } from "./collaboration.js";
import { GroveError, type Command, type Target } from "./document.js";

export interface SuggestionReviewOptions {
  element: HTMLElement;
  client: AnnotationClient;
  session: Pick<CollaborationSession, "state" | "subscribe" | "subscribeAnnotations">;
  /** Undefined requests selection review. Null means there is no text target. */
  getSelection: () => Target | null | undefined;
  reviewSelection?: () => void;
  principalId?: string;
  focusEditor?: () => void;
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
    : { type: "document.replaceText", target: { ...selection }, text };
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
  const reviewSelection = doc.createElement("button");
  reviewSelection.type = "button";
  reviewSelection.textContent = "Use current selection";
  reviewSelection.addEventListener("click", () => opts.reviewSelection?.());
  actions.append(reviewSelection, proposeButton);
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
  const proposeDraft = new AnnotationDraft<Parameters<AnnotationClient["proposeSuggestion"]>[0]>();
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
    const retry = !proposeDraft.pending && proposeDraft.retry;
    if (retry) {
      hint.textContent = `Retry the original proposal from revision ${retry.baseRevision}.`;
    } else if (selection === undefined) {
      hint.textContent = "Review the selection in the editor before proposing a change.";
    } else if (selection === null) {
      hint.textContent = "Select text in the document to propose a change.";
    } else if (revision === undefined) {
      hint.textContent = "Waiting for the document to load.";
    } else if (pending > 0) {
      hint.textContent = `On ${selection.nodeId}[${selection.from}–${selection.to}] — waiting for ${pending} pending edit${pending === 1 ? "" : "s"} to save before proposing.`;
    } else {
      hint.textContent = selection.from === selection.to
        ? `Insert at ${selection.nodeId}[${selection.from}] on revision ${revision}.`
        : `Replace ${selection.nodeId}[${selection.from}–${selection.to}] on revision ${revision}.`;
    }
    reviewSelection.hidden = selection !== undefined || !!retry || !opts.reviewSelection;
    reviewSelection.disabled = !connected || pending > 0;
    proposeButton.disabled = !connected || proposeDraft.pending || proposeDraft.value === "" ||
      (!retry && (!selection || revision === undefined || pending > 0));
    input.disabled = !connected || (selection === null && !retry);
  }

  async function run(action: () => Promise<Suggestion>, failure: string, hooks?: { success?: () => void; failure?: (error: unknown) => void }): Promise<void> {
    say("");
    try {
      const result = await action();
      hooks?.success?.();
      upsert(result);
    } catch (error) {
      if (error instanceof AnnotationConflictError && error.suggestion) upsert(error.suggestion);
      say(error instanceof GroveError ? error.message : failure);
      hooks?.failure?.(error);
    }
  }

  input.addEventListener("input", () => { proposeDraft.change(input.value); updateCompose(); });
  proposeButton.addEventListener("click", () => {
    updateCompose();
    if (proposeButton.disabled) return;
    const selection = opts.getSelection();
    const revision = session.state.confirmed?.revision;
    const request = proposeDraft.retry ?? (selection && revision !== undefined ? {
      command: commandForSelection(selection, proposeDraft.value), baseRevision: revision, idempotencyKey: newAnnotationKey(),
    } : undefined);
    if (!request) return;
    proposeDraft.start(request);
    updateCompose();
    run(() => client.proposeSuggestion(request),
      "Could not propose the suggestion.", {
        success: () => { proposeDraft.succeed(); input.value = proposeDraft.value; updateCompose(); },
        failure: (error) => { proposeDraft.fail(error); updateCompose(); },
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
