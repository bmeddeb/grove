import type { CollaborationPending, CollaborationSession, CollaborationState } from "./collaboration.js";
import type { Command } from "./document.js";

type Review = NonNullable<CollaborationPending["review"]>;

function replaceChangedText(nodeId: string, shared: string, resolution: string): Command {
  const before = Array.from(shared);
  const after = Array.from(resolution);
  const sharedLength = Math.min(before.length, after.length);
  let prefix = 0;
  let suffix = 0;
  while (prefix < sharedLength && before[prefix] === after[prefix]) prefix++;
  while (suffix < sharedLength - prefix && before[before.length - suffix - 1] === after[after.length - suffix - 1]) suffix++;
  return {
    type: "document.replaceText",
    target: { nodeId, from: prefix, to: before.length - suffix },
    text: after.slice(prefix, after.length - suffix).join(""),
  };
}

function statusText(state: CollaborationState, reviewing: boolean): string {
  const parts: string[] = [];
  if (state.connection === "offline") parts.push("Offline");
  if (state.connection === "connecting") parts.push("Connecting…");
  if (state.connection === "closed") parts.push("Disconnected");
  if (reviewing) parts.push("Review needed");
  else if (state.pending.length && state.connection === "connected") parts.push("Saving…");
  else if (state.confirmed && state.connection === "connected") parts.push("Saved");
  if (state.confirmed) parts.push(`Revision ${state.confirmed.revision}`);
  const pending = state.pending.length;
  if (pending) parts.push(`${pending} pending ${pending === 1 ? "edit" : "edits"}`);
  const peers = state.peers.length;
  if (state.connection === "connected") parts.push(`${peers} ${peers === 1 ? "peer" : "peers"} online`);
  return parts.join(" · ");
}

/** Mount collaboration state and review alongside the live document. */
export function mountCollaborationReview(
  element: HTMLElement,
  session: Pick<CollaborationSession, "state" | "subscribe" | "discard" | "retry">,
  focusEditor?: () => void,
): () => void {
  const doc = element.ownerDocument;
  const root = doc.createElement("div");
  root.className = "grove-collaboration";
  const status = doc.createElement("p");
  status.className = "grove-collaboration-status";
  status.setAttribute("role", "status");
  status.tabIndex = -1;

  const panel = doc.createElement("section");
  panel.className = "grove-conflict-review";
  panel.setAttribute("aria-label", "Review conflicting edit");
  panel.hidden = true;
  const heading = doc.createElement("h2");
  heading.textContent = "Review conflicting edit";
  const address = doc.createElement("p");
  address.className = "grove-conflict-address";
  const comparison = doc.createElement("div");
  comparison.className = "grove-conflict-comparison";

  function addExcerpt<T extends HTMLElement>(label: string, excerpt: T): T {
    const section = doc.createElement("section");
    const title = doc.createElement("h3");
    title.textContent = label;
    section.append(title, excerpt);
    comparison.append(section);
    return excerpt;
  }
  const original = addExcerpt("Original text", doc.createElement("pre"));
  const shared = addExcerpt("Shared text", doc.createElement("pre"));
  const draft = addExcerpt("Your draft", doc.createElement("textarea"));
  draft.readOnly = true;
  draft.rows = 3;
  draft.setAttribute("aria-label", "Your draft");

  const resolutionLabel = doc.createElement("label");
  resolutionLabel.textContent = "Resolution";
  const resolution = doc.createElement("textarea");
  resolution.rows = 4;
  resolutionLabel.append(resolution);
  const feedback = doc.createElement("p");
  feedback.className = "grove-conflict-feedback";
  feedback.setAttribute("aria-live", "polite");
  const actions = doc.createElement("div");
  actions.className = "grove-conflict-actions";

  function addAction(label: string): HTMLButtonElement {
    const button = doc.createElement("button");
    button.type = "button";
    button.textContent = label;
    actions.append(button);
    return button;
  }
  const keep = addAction("Keep shared text");
  const reviewLatest = addAction("Review latest revision");
  const apply = addAction("Apply resolution");
  apply.className = "grove-conflict-apply";
  panel.append(heading, address, comparison, resolutionLabel, feedback, actions);
  root.append(status, panel);
  element.prepend(root);

  let active: { key: string; revision: number; review: Review } | undefined;
  let reviewedRevision: number | undefined;
  let submittedKey: string | undefined;

  function updateActions(state: CollaborationState): void {
    if (!active) return;
    const canEdit = active.review.editable && active.review.sharedText !== undefined;
    const needsReview = active.revision !== reviewedRevision;
    keep.disabled = state.connection === "closed";
    reviewLatest.hidden = !canEdit || !needsReview;
    apply.hidden = !canEdit;
    apply.disabled = needsReview || state.connection !== "connected" || active.review.sharedText === resolution.value;
  }

  function render(state: CollaborationState): void {
    const next = state.pending[0];
    const revision = state.confirmed?.revision;
    const reviewing = next?.status === "conflict" && revision !== undefined;
    const message = statusText(state, reviewing);
    if (status.textContent !== message) status.textContent = message;
    if (!reviewing) {
      const returnFocus = panel.contains(doc.activeElement);
      panel.hidden = true;
      active = undefined;
      if (!state.pending.length) submittedKey = undefined;
      if (returnFocus) (focusEditor ?? (() => status.focus()))();
      return;
    }

    const review: Review = next.review ?? {
      target: next.command.target,
      draftText: JSON.stringify(next.command, null, 2),
      editable: false,
    };
    const newConflict = active?.key !== next.key;
    const newHead = !newConflict && active?.revision !== revision;
    if (newConflict) {
      reviewedRevision = submittedKey === next.key ? undefined : revision;
      resolution.value = review.draftText;
    }
    if (newConflict || newHead) {
      const { target } = review;
      address.textContent = target.nodeId
        ? `Original address · ${target.nodeId}, offsets ${target.from}–${target.to}`
        : "Original address · Document";
      original.textContent = review.originalText ?? "Original text unavailable";
      shared.textContent = review.sharedText ?? "Original target unavailable in the shared document";
      if (draft.value !== review.draftText) draft.value = review.draftText;
      feedback.textContent = !review.editable
        ? "Copy your draft before keeping the shared version if you want to reapply it manually."
        : reviewedRevision !== revision
          ? "The shared document changed. Review the latest text before applying your resolution."
          : "";
    }
    resolutionLabel.hidden = !review.editable && resolution.value === review.draftText;
    resolution.readOnly = !review.editable;
    active = { key: next.key, revision, review };
    panel.hidden = false;
    updateActions(state);
  }

  resolution.addEventListener("input", () => updateActions(session.state));
  reviewLatest.addEventListener("click", () => {
    if (!active || session.state.confirmed?.revision !== active.revision) return;
    reviewedRevision = active.revision;
    feedback.textContent = "";
    updateActions(session.state);
    resolution.focus();
  });
  keep.addEventListener("click", () => {
    if (!active || keep.disabled) return;
    try {
      session.discard(active.key);
    } catch (error) {
      feedback.textContent = error instanceof Error ? error.message : "Could not keep the shared text.";
    }
  });
  apply.addEventListener("click", () => {
    if (!active || apply.disabled || apply.hidden || active.review.sharedText === undefined) return;
    try {
      const command = replaceChangedText(active.review.target.nodeId, active.review.sharedText, resolution.value);
      submittedKey = session.retry(active.key, command, active.revision);
    } catch (error) {
      feedback.textContent = error instanceof Error ? error.message : "Could not apply the resolution.";
    }
  });

  const unsubscribe = session.subscribe(render);
  return () => {
    unsubscribe();
    root.remove();
  };
}
