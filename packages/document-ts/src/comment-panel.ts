// Comment panel for the collaborative editor (GROVE-41 S6). Mounts alongside the
// live document and drives the annotation REST client: create a thread from the
// current selection (or a document-level note), reply, edit/delete own messages,
// resolve/reopen, and show orphaned threads whose anchored text was removed.
// Live annotation broadcasts upsert the full thread the server sends, so the
// panel stays current without advancing the content revision.
//
// Reconciliation rules (GROVE-203/204/205/206/207):
// - Anchored creates bind to the confirmed revision the selection belongs to;
//   while local edits are pending the selection is not yet in confirmed
//   coordinates, so the draft is held until the queue drains.
// - Lists, receipts and broadcasts merge by version (message versions order
//   edits and tombstones) so a delayed response never revives superseded state.
// - Reconnecting refetches both collections because the socket resumes at the
//   current outbox cursor and skips the offline gap.
// - Drafts survive failed writes and live updates; only a successful submit
//   clears its draft, and retrying an unchanged draft reuses its idempotency key.
// - An edit keeps the base version the user started from; a newer broadcast or
//   CAS conflict marks the draft stale for explicit review instead of silently
//   rebasing the stale body onto the newer message.
import {
  AnnotationConflictError, retryOnConflict,
  type AnnotationClient, type CommentMessage, type CommentThread,
} from "./annotation-client.js";
import { AnnotationDraft, newAnnotationKey } from "./annotation-draft.js";
import { mergeThread } from "./annotation-merge.js";
import type { CollaborationSession } from "./collaboration.js";
import { GroveError, type Target } from "./document.js";

export interface CommentPanelOptions {
  element: HTMLElement;
  client: AnnotationClient;
  session: Pick<CollaborationSession, "state" | "subscribe" | "subscribeAnnotations">;
  /** Undefined requests selection review. Null is a document-level comment. */
  getSelection: () => Target | null | undefined;
  reviewSelection?: () => void;
  /** Current user id, used to gate edit/delete of own messages. The server
   * enforces authorization regardless; when omitted the actions stay visible. */
  principalId?: string;
  focusEditor?: () => void;
}

function messageVersionOf(thread: CommentThread | undefined, messageId: string): number | undefined {
  return thread?.messages?.find((m) => m.id === messageId)?.version;
}

function anchorLabel(thread: CommentThread): string {
  if (!thread.anchor) return "Document comment";
  const { nodeId, from, to } = thread.anchor;
  return from === to ? `At ${nodeId}, offset ${from}` : `${nodeId}, offsets ${from}–${to}`;
}

interface RunHooks {
  success?: (thread: CommentThread) => void;
  failure?: (error: unknown) => void;
}

interface CommentEdit {
  threadId: string;
  messageId: string;
  value: string;
  baseVersion: number;
  stale: boolean;
  generation: number;
  saving: boolean;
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
  const reviewSelection = doc.createElement("button");
  reviewSelection.type = "button";
  reviewSelection.textContent = "Use current selection";
  reviewSelection.addEventListener("click", () => opts.reviewSelection?.());
  composeActions.append(reviewSelection, composeButton);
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
  type ReplyInput = Parameters<AnnotationClient["reply"]>[1];
  const replyDrafts = new Map<string, AnnotationDraft<ReplyInput>>();
  const createDraft = new AnnotationDraft<Parameters<AnnotationClient["createThread"]>[0]>();
  let editing: CommentEdit | null = null;
  let includeResolved = false;
  let loaded = false;
  let lastConnection = session.state.connection;

  function say(message: string): void {
    feedback.textContent = message;
  }

  function mergeIncoming(incoming: CommentThread): void {
    const merged = mergeThread(threads.get(incoming.id), incoming);
    threads.set(incoming.id, merged);
    // A newer message version under an open edit means the draft's base is
    // stale; the user must review the latest text before saving (GROVE-207).
    if (editing && editing.threadId === merged.id) {
      const current = messageVersionOf(merged, editing.messageId);
      if (current !== undefined && current !== editing.baseVersion) editing.stale = true;
    }
  }

  function upsert(incoming: CommentThread): void {
    mergeIncoming(incoming);
    renderList();
  }

  function refresh(): void {
    client.listComments("all").then((all) => {
      for (const thread of all) mergeIncoming(thread);
      loaded = true;
      renderList();
    }).catch((error) => {
      loaded = true;
      say(error instanceof GroveError ? error.message : "Could not load comments.");
      renderList();
    });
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
    // Older servers and stored responses can contain Go's zero timestamp.
    const isEdited = message.editedAt && message.editedAt !== "0001-01-01T00:00:00Z";
    meta.textContent = message.authorId + (isEdited ? " · edited" : "");
    item.append(meta);

    if (editing && editing.threadId === thread.id && editing.messageId === message.id) {
      const draft = editing;
      // Surface the latest body while editing so a stale draft can be reviewed
      // against what other sessions wrote (GROVE-207).
      const latest = doc.createElement("p");
      latest.className = "grove-comment-body";
      if (message.deleted) {
        latest.textContent = "Comment deleted";
        latest.classList.add("grove-comment-deleted");
      } else {
        latest.textContent = message.body;
      }
      item.append(latest);
      const editInput = doc.createElement("textarea");
      editInput.rows = 2;
      editInput.value = draft.value;
      editInput.setAttribute("aria-label", "Edit comment");
      editInput.addEventListener("input", () => {
        if (editing !== draft || draft.value === editInput.value) return;
        draft.value = editInput.value;
        draft.generation++;
      });
      const actions = doc.createElement("div");
      actions.className = "grove-comment-actions";
      const save = doc.createElement("button");
      save.type = "button";
      save.textContent = "Save";
      save.disabled = draft.stale || draft.saving || message.deleted;
      save.addEventListener("click", () => {
        if (editing !== draft || save.disabled) return;
        const { value: body, generation, baseVersion } = draft;
        if (body.trim() === "") { say("The comment body cannot be empty."); return; }
        draft.saving = true;
        save.disabled = true;
        run(() => client.editMessage(thread.id, message.id, { body, baseVersion }),
          "Could not edit the comment.", {
            success: (updated) => {
              if (editing !== draft) return;
              draft.saving = false;
              if (draft.generation === generation) {
                editing = null;
              } else {
                draft.baseVersion = messageVersionOf(updated, message.id) ?? baseVersion;
                draft.stale = false;
              }
            },
            failure: (error) => {
              if (editing !== draft) return;
              draft.saving = false;
              if (error instanceof AnnotationConflictError) {
                draft.stale = true;
                say("This message changed elsewhere. Review the latest text, then save again.");
              }
              renderList();
            },
          });
      });
      actions.append(save);
      if (draft.stale && !draft.saving && !message.deleted) {
        const review = doc.createElement("button");
        review.type = "button";
        review.textContent = "Review latest text";
        review.addEventListener("click", () => {
          if (editing !== draft) return;
          draft.baseVersion = message.version;
          draft.stale = false;
          renderList();
        });
        actions.append(review);
      }
      const cancel = doc.createElement("button");
      cancel.type = "button";
      cancel.textContent = "Cancel";
      cancel.addEventListener("click", () => { editing = null; renderList(); });
      actions.append(cancel);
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
        editing = { threadId: thread.id, messageId: message.id, value: message.body, baseVersion: message.version,
          stale: false, saving: false, generation: 0 };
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
      const draft = replyDrafts.get(thread.id) ?? new AnnotationDraft<ReplyInput>();
      const replyLabel = doc.createElement("label");
      replyLabel.textContent = "Reply";
      const replyInput = doc.createElement("textarea");
      replyInput.rows = 2;
      replyInput.setAttribute("aria-label", "Reply");
      replyInput.value = draft.value;
      replyLabel.append(replyInput);
      const actions = doc.createElement("div");
      actions.className = "grove-comment-actions";
      const replyButton = doc.createElement("button");
      replyButton.type = "button";
      replyButton.textContent = "Reply";
      replyButton.disabled = draft.value === "" || draft.pending;
      replyInput.addEventListener("input", () => {
        draft.change(replyInput.value);
        replyDrafts.set(thread.id, draft);
        replyButton.disabled = draft.value === "" || draft.pending;
      });
      replyButton.addEventListener("click", () => {
        if (draft.value === "" || draft.pending) return;
        const request = draft.retry ?? { body: draft.value, idempotencyKey: newAnnotationKey() };
        draft.start(request);
        replyDrafts.set(thread.id, draft);
        replyButton.disabled = true;
        run(() => client.reply(thread.id, request), "Could not post the reply.", {
          success: () => {
            draft.succeed();
            if (draft.value === "") replyDrafts.delete(thread.id);
          },
          failure: (error) => { draft.fail(error); renderList(); },
        });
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
    const pending = session.state.pending.length;
    const revision = session.state.confirmed?.revision;
    const retry = !createDraft.pending && createDraft.retry;
    if (retry) {
      composeHint.textContent = retry.anchor
        ? `Retry on the original selection from revision ${retry.baseRevision}.`
        : "Retry the document comment.";
    } else if (selection === undefined) {
      composeHint.textContent = "Review the selection in the editor before adding an anchored comment.";
    } else if (selection === null) {
      composeHint.textContent = "No selection — adds a document-level comment.";
    } else {
      const location = `On ${selection.nodeId}, offsets ${selection.from}–${selection.to}`;
      composeHint.textContent = pending > 0
        ? `${location} — waiting for ${pending} pending edit${pending === 1 ? "" : "s"} to save before anchoring.`
        : location;
    }
    reviewSelection.hidden = selection !== undefined || !!retry || !opts.reviewSelection;
    reviewSelection.disabled = !connected || pending > 0;
    composeButton.disabled = !connected || createDraft.pending || createDraft.value.trim() === "" ||
      (!retry && (selection === undefined || (selection !== null && (pending > 0 || revision === undefined))));
    composeInput.disabled = !connected;
  }

  // run executes a mutation, merges the returned thread, and reports failures.
  // A conflict that carries a fresher thread refreshes the panel even when the
  // retry budget is exhausted, so the user sees the current state. Drafts are
  // cleared only through the success hook (GROVE-206).
  async function run(action: () => Promise<CommentThread>, failure: string, hooks?: RunHooks): Promise<void> {
    say("");
    try {
      const result = await action();
      // Clear draft/edit state before merging the receipt: the receipt bumps
      // the message version, which would otherwise mark the just-saved edit
      // stale (GROVE-207).
      hooks?.success?.(result);
      upsert(result);
    } catch (error) {
      if (error instanceof AnnotationConflictError && error.thread) upsert(error.thread);
      say(error instanceof GroveError ? error.message : failure);
      hooks?.failure?.(error);
    }
  }

  composeInput.addEventListener("input", () => { createDraft.change(composeInput.value); updateCompose(); });
  composeButton.addEventListener("click", () => {
    updateCompose();
    const body = createDraft.value.trim();
    if (body === "" || composeButton.disabled) return;
    const anchor = opts.getSelection();
    const revision = session.state.confirmed?.revision;
    const retry = createDraft.retry;
    if (!retry && anchor === undefined) return;
    const request = retry ?? {
      anchor: anchor ? { ...anchor } : null, body, idempotencyKey: newAnnotationKey(),
      ...(anchor ? { baseRevision: revision } : {}),
    };
    createDraft.start(request);
    updateCompose();
    run(() => client.createThread(request), "Could not create the comment.", {
      success: () => { createDraft.succeed(); composeInput.value = createDraft.value; updateCompose(); },
      failure: (error) => {
        createDraft.fail(error);
        updateCompose();
        if (error instanceof AnnotationConflictError && request.anchor) {
          say("The document changed since you selected text. Review your selection and comment again.");
        }
      },
    });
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
  const unsubState = session.subscribe((state) => {
    // GROVE-205: the socket resumes at the current outbox cursor, so events
    // from the offline gap never arrive; refetch on reconnect.
    const reconnected = state.connection === "connected" && lastConnection !== "connected";
    lastConnection = state.connection;
    updateCompose();
    if (reconnected) refresh();
  });
  // Editor selection changes emit no session event; keep the anchor hint in
  // step with what create-from-selection will actually use.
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
