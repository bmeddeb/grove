// Comment panel for the collaborative editor (GROVE-41 S6). Mounts alongside the
// live document and drives the annotation REST client: create a thread from the
// current selection (or a document-level note), reply, edit/delete own messages,
// resolve/reopen, and show orphaned threads whose anchored text was removed.
// Live annotation broadcasts upsert the full thread the server sends, so the
// panel stays current without advancing the content revision. CAS mutations
// retry against the fresh conflict version; persistent conflicts surface as
// feedback rather than looping.
import {
  AnnotationConflictError, retryOnConflict,
  type AnnotationClient, type CommentMessage, type CommentThread,
} from "./annotation-client.js";
import type { CollaborationSession } from "./collaboration.js";
import { GroveError, type Target } from "./document.js";

export interface CommentPanelOptions {
  element: HTMLElement;
  client: AnnotationClient;
  session: Pick<CollaborationSession, "state" | "subscribe" | "subscribeAnnotations">;
  /** Current selection as a Grove range, or null for a document-level comment. */
  getSelection: () => Target | null;
  /** Current user id, used to gate edit/delete of own messages. The server
   * enforces authorization regardless; when omitted the actions stay visible. */
  principalId?: string;
  focusEditor?: () => void;
}

function newKey(): string {
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, "0")).join("");
}

function messageVersionOf(thread: CommentThread | undefined, messageId: string): number | undefined {
  return thread?.messages?.find((m) => m.id === messageId)?.version;
}

function anchorLabel(thread: CommentThread): string {
  if (!thread.anchor) return "Document comment";
  const { nodeId, from, to } = thread.anchor;
  return from === to ? `At ${nodeId}, offset ${from}` : `${nodeId}, offsets ${from}–${to}`;
}

/** Mount the comment panel. Returns a teardown that unsubscribes and removes it. */
export function mountCommentPanel(opts: CommentPanelOptions): () => void {
  const { client, session } = opts;
  const doc = opts.element.ownerDocument;
  const root = doc.createElement("div");
  root.className = "grove-comments";

  const heading = doc.createElement("h2");
  heading.textContent = "Comments";

  const compose = doc.createElement("section");
  compose.className = "grove-comment-compose";
  const composeLabel = doc.createElement("label");
  composeLabel.textContent = "New comment";
  const composeInput = doc.createElement("textarea");
  composeInput.rows = 2;
  composeInput.setAttribute("aria-label", "New comment");
  composeLabel.append(composeInput);
  const composeHint = doc.createElement("p");
  composeHint.className = "grove-comment-hint";
  const composeActions = doc.createElement("div");
  composeActions.className = "grove-comment-actions";
  const composeButton = doc.createElement("button");
  composeButton.type = "button";
  composeButton.textContent = "Comment";
  composeActions.append(composeButton);
  compose.append(composeLabel, composeHint, composeActions);

  const controls = doc.createElement("div");
  controls.className = "grove-comment-controls";
  const showResolved = doc.createElement("button");
  showResolved.type = "button";
  showResolved.textContent = "Show resolved";
  showResolved.setAttribute("aria-pressed", "false");
  controls.append(showResolved);

  const feedback = doc.createElement("p");
  feedback.className = "grove-comment-feedback";
  feedback.setAttribute("aria-live", "polite");

  const list = doc.createElement("div");
  list.className = "grove-comment-list";
  list.setAttribute("role", "list");

  root.append(heading, compose, controls, feedback, list);
  opts.element.prepend(root);

  const threads = new Map<string, CommentThread>();
  const replyDrafts = new Map<string, string>();
  let editing: { threadId: string; messageId: string; value: string } | null = null;
  let includeResolved = false;
  let loaded = false;

  function say(message: string): void {
    feedback.textContent = message;
  }

  function upsert(thread: CommentThread): void {
    threads.set(thread.id, thread);
    renderList();
  }

  function sortedThreads(): CommentThread[] {
    return [...threads.values()]
      .filter((t) => includeResolved || !t.resolved)
      .sort((a, b) => a.createdAt < b.createdAt ? -1 : a.createdAt > b.createdAt ? 1 : a.id < b.id ? -1 : 1);
  }

  function isOwn(authorId: string): boolean {
    return opts.principalId === undefined || authorId === opts.principalId;
  }

  function renderMessage(thread: CommentThread, message: CommentMessage): HTMLElement {
    const item = doc.createElement("li");
    item.className = "grove-comment-message";
    item.setAttribute("role", "listitem");
    item.dataset.messageId = message.id;

    const meta = doc.createElement("p");
    meta.className = "grove-comment-meta";
    meta.textContent = message.authorId + (message.editedAt ? " · edited" : "");
    item.append(meta);

    if (editing && editing.threadId === thread.id && editing.messageId === message.id) {
      const editInput = doc.createElement("textarea");
      editInput.rows = 2;
      editInput.value = editing.value;
      editInput.setAttribute("aria-label", "Edit comment");
      editInput.addEventListener("input", () => { if (editing) editing.value = editInput.value; });
      const actions = doc.createElement("div");
      actions.className = "grove-comment-actions";
      const save = doc.createElement("button");
      save.type = "button";
      save.textContent = "Save";
      save.addEventListener("click", () => {
        const body = editing?.value ?? "";
        const target = editing;
        editing = null;
        if (!target || body === "") { renderList(); return; }
        run(() => retryOnConflict(
          (baseVersion) => client.editMessage(thread.id, message.id, { body, baseVersion }),
          message.version, (e) => messageVersionOf(e.thread, message.id),
        ), "Could not edit the comment.");
      });
      const cancel = doc.createElement("button");
      cancel.type = "button";
      cancel.textContent = "Cancel";
      cancel.addEventListener("click", () => { editing = null; renderList(); });
      actions.append(save, cancel);
      item.append(editInput, actions);
      return item;
    }

    const body = doc.createElement("p");
    body.className = "grove-comment-body";
    if (message.deleted) {
      body.textContent = "Comment deleted";
      body.classList.add("grove-comment-deleted");
    } else {
      body.textContent = message.body;
    }
    item.append(body);

    if (!message.deleted && isOwn(message.authorId)) {
      const actions = doc.createElement("div");
      actions.className = "grove-comment-actions";
      const edit = doc.createElement("button");
      edit.type = "button";
      edit.textContent = "Edit";
      edit.addEventListener("click", () => {
        editing = { threadId: thread.id, messageId: message.id, value: message.body };
        renderList();
      });
      const del = doc.createElement("button");
      del.type = "button";
      del.textContent = "Delete";
      del.addEventListener("click", () => {
        run(() => retryOnConflict(
          (baseVersion) => client.deleteMessage(thread.id, message.id, baseVersion),
          message.version, (e) => messageVersionOf(e.thread, message.id),
        ), "Could not delete the comment.");
      });
      actions.append(edit, del);
      item.append(actions);
    }
    return item;
  }

  function renderThread(thread: CommentThread): HTMLElement {
    const card = doc.createElement("article");
    card.className = "grove-comment-thread";
    card.setAttribute("role", "listitem");
    card.dataset.threadId = thread.id;
    if (thread.resolved) card.classList.add("grove-comment-resolved");

    const header = doc.createElement("div");
    header.className = "grove-comment-thread-header";
    const address = doc.createElement("span");
    address.className = "grove-comment-address";
    address.textContent = anchorLabel(thread);
    header.append(address);
    if (thread.orphaned) {
      const orphan = doc.createElement("span");
      orphan.className = "grove-comment-orphan";
      orphan.textContent = "Original text was removed";
      header.append(orphan);
    }
    if (thread.resolved) {
      const badge = doc.createElement("span");
      badge.className = "grove-comment-resolved-badge";
      badge.textContent = "Resolved";
      header.append(badge);
    }
    const toggle = doc.createElement("button");
    toggle.type = "button";
    toggle.className = "grove-comment-resolve";
    toggle.textContent = thread.resolved ? "Reopen" : "Resolve";
    toggle.addEventListener("click", () => {
      const action = thread.resolved
        ? (baseVersion: number) => client.reopenThread(thread.id, baseVersion)
        : (baseVersion: number) => client.resolveThread(thread.id, baseVersion);
      run(() => retryOnConflict(action, thread.version, (e) => e.thread?.version),
        thread.resolved ? "Could not reopen the thread." : "Could not resolve the thread.");
    });
    header.append(toggle);
    card.append(header);

    const messages = doc.createElement("ul");
    messages.className = "grove-comment-messages";
    for (const message of thread.messages ?? []) messages.append(renderMessage(thread, message));
    card.append(messages);

    if (!thread.resolved) {
      const replyLabel = doc.createElement("label");
      replyLabel.textContent = "Reply";
      const replyInput = doc.createElement("textarea");
      replyInput.rows = 2;
      replyInput.setAttribute("aria-label", "Reply");
      replyInput.value = replyDrafts.get(thread.id) ?? "";
      replyInput.addEventListener("input", () => replyDrafts.set(thread.id, replyInput.value));
      replyLabel.append(replyInput);
      const actions = doc.createElement("div");
      actions.className = "grove-comment-actions";
      const replyButton = doc.createElement("button");
      replyButton.type = "button";
      replyButton.textContent = "Reply";
      replyButton.disabled = replyInput.value === "";
      replyInput.addEventListener("input", () => { replyButton.disabled = replyInput.value === ""; });
      replyButton.addEventListener("click", () => {
        const body = replyInput.value;
        if (body === "") return;
        replyDrafts.delete(thread.id);
        run(() => client.reply(thread.id, { body, idempotencyKey: newKey() }), "Could not post the reply.");
      });
      actions.append(replyButton);
      card.append(replyLabel, actions);
    }
    return card;
  }

  function renderList(): void {
    list.replaceChildren();
    const visible = sortedThreads();
    if (loaded && visible.length === 0) {
      const empty = doc.createElement("p");
      empty.className = "grove-comment-empty";
      empty.textContent = includeResolved ? "No comments yet." : "No open comments.";
      list.append(empty);
      return;
    }
    for (const thread of visible) list.append(renderThread(thread));
  }

  function updateCompose(): void {
    const selection = opts.getSelection();
    const connected = session.state.connection === "connected";
    composeHint.textContent = selection
      ? `On ${selection.nodeId}, offsets ${selection.from}–${selection.to}`
      : "No selection — adds a document-level comment.";
    composeButton.disabled = !connected || composeInput.value.trim() === "";
    composeInput.disabled = !connected;
  }

  // run executes a mutation, upserts the returned thread, and reports failures.
  // A conflict that carries a fresher thread refreshes the panel even when the
  // retry budget is exhausted, so the user sees the current state.
  async function run(action: () => Promise<CommentThread>, failure: string): Promise<void> {
    say("");
    try {
      upsert(await action());
    } catch (error) {
      if (error instanceof AnnotationConflictError && error.thread) upsert(error.thread);
      say(error instanceof GroveError ? error.message : failure);
    }
  }

  composeInput.addEventListener("input", updateCompose);
  composeButton.addEventListener("click", () => {
    const body = composeInput.value.trim();
    if (body === "" || composeButton.disabled) return;
    const anchor = opts.getSelection();
    composeInput.value = "";
    updateCompose();
    run(() => client.createThread({ anchor, body, idempotencyKey: newKey() }), "Could not create the comment.");
  });
  showResolved.addEventListener("click", () => {
    includeResolved = !includeResolved;
    showResolved.setAttribute("aria-pressed", String(includeResolved));
    showResolved.textContent = includeResolved ? "Hide resolved" : "Show resolved";
    renderList();
  });

  const unsubAnnotations = session.subscribeAnnotations?.((event) => {
    if (event.kind === "comment" && event.thread) upsert(event.thread);
  }) ?? (() => {});
  const unsubState = session.subscribe(() => updateCompose());
  // Editor selection changes emit no session event; keep the anchor hint in
  // step with what create-from-selection will actually use.
  const onSelectionChange = () => updateCompose();
  doc.addEventListener("selectionchange", onSelectionChange);

  client.listComments("all").then((all) => {
    for (const thread of all) threads.set(thread.id, thread);
    loaded = true;
    renderList();
  }).catch((error) => {
    loaded = true;
    say(error instanceof GroveError ? error.message : "Could not load comments.");
    renderList();
  });

  updateCompose();
  renderList();

  return () => {
    unsubAnnotations();
    unsubState();
    doc.removeEventListener("selectionchange", onSelectionChange);
    root.remove();
  };
}