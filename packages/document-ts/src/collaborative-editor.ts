import type { ResolvedPos } from "prosemirror-model";
import { NodeSelection, TextSelection, type Selection, type Transaction } from "prosemirror-state";
import type { CollaborationSession, CollaborationState } from "./collaboration.js";
import { mountCollaborationReview } from "./collaboration-review.js";
import { mountCommentPanel } from "./comment-panel.js";
import { mountSuggestionReview } from "./suggestion-review.js";
import type { AnnotationClient } from "./annotation-client.js";
import { fromPM } from "./convert.js";
import { apply, canonicalJSON, normalize, type Command, type Envelope, type GNode, type Target } from "./document.js";
import { createGroveEditor, type GroveEditor, type ImageAssetResolver } from "./editor.js";
import { mountDocumentRevisionHistory, type DocumentRevisionHistoryClient } from "./revision-history.js";

export interface CollaborativeEditorOptions {
  session: CollaborationSession;
  element: HTMLElement;
  resolveImage?: ImageAssetResolver;
  onUnsupportedEdit?: (draft: Envelope) => void;
  revisionHistory?: DocumentRevisionHistoryClient;
  /** Annotation REST client; when provided, mounts the comment panel and
   * suggestion review (GROVE-41 S6). Live updates flow through the session's
   * annotation subscription. */
  annotations?: AnnotationClient;
  /** Current user id, used by the annotation panels to gate own-message actions.
   * The server enforces authorization regardless. */
  principalId?: string;
}

export interface CollaborativeEditor {
  readonly editor: GroveEditor | undefined;
  /** Last native edit that could not be represented as a Grove command. */
  readonly unsupportedDraft: Envelope | null;
  destroy(): void;
}

function point(pos: ResolvedPos): { nodeId: string; offset: number } | null {
  if (!pos.parent.isTextblock || typeof pos.parent.attrs.id !== "string" || !pos.parent.attrs.id) return null;
  return {
    nodeId: pos.parent.attrs.id,
    offset: Array.from(pos.parent.textContent.slice(0, pos.parentOffset)).length,
  };
}

function selectedRange(selection: Selection): Target | null {
  const from = point(selection.$from);
  const to = point(selection.$to);
  if (!from || !to || from.nodeId !== to.nodeId) return null;
  return { nodeId: from.nodeId, from: from.offset, to: to.offset };
}

function blockText(env: Envelope, nodeId: string): string | null {
  let found: string | null = null;
  const walk = (nodes: GNode[] | undefined): void => {
    for (const node of nodes ?? []) {
      if (found !== null) return;
      if (node.attrs?.id === nodeId) {
        found = (node.content ?? []).filter((child) => child.type === "text").map((child) => child.text ?? "").join("");
        return;
      }
      walk(node.content);
    }
  };
  walk(env.content.content);
  return found;
}

// Preserve a useful caret or selection when replacing the displayed snapshot.
// A snapshot can combine multiple edits, so this heuristic is only for display.
export function mapSelectionTarget(oldEnv: Envelope, newEnv: Envelope, target: Target): Target | null {
  const oldText = blockText(oldEnv, target.nodeId);
  const newText = blockText(newEnv, target.nodeId);
  if (oldText === null || newText === null) return null;
  if (oldText === newText) return target;
  const o = Array.from(oldText);
  const n = Array.from(newText);
  let prefix = 0;
  while (prefix < o.length && prefix < n.length && o[prefix] === n[prefix]) prefix++;
  let suffix = 0;
  while (suffix < o.length - prefix && suffix < n.length - prefix && o[o.length - 1 - suffix] === n[n.length - 1 - suffix]) suffix++;
  const oldEnd = o.length - suffix;
  const newEnd = n.length - suffix;
  const delta = n.length - o.length;
  const map = (offset: number): number =>
    offset >= oldEnd ? offset + delta : offset <= prefix ? offset : Math.min(Math.max(offset, prefix), newEnd);
  return { nodeId: target.nodeId, from: map(target.from), to: map(target.to) };
}

function newBlockID(): string {
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, "0")).join("");
}

// ProseMirror step maps use UTF-16 offsets. Translate the original changed range
// instead of guessing from matching text, which can be ambiguous in repeated runs.
export function commandFor(tr: Transaction): Command | null {
  if (tr.before.content.eq(tr.doc.content)
    && canonicalJSON(tr.before.attrs.metadata) === canonicalJSON(tr.doc.attrs.metadata)
    && canonicalJSON(tr.before.attrs.pageSetup) !== canonicalJSON(tr.doc.attrs.pageSetup)) {
    return {
      type: "document.setPageSetup", target: { nodeId: "", from: 0, to: 0 }, pageSetup: tr.doc.attrs.pageSetup,
    };
  }
  if (tr.mapping.maps.length !== 1) return null;
  const ranges: Array<[number, number, number, number]> = [];
  tr.mapping.maps[0].forEach((...range) => ranges.push(range));
  if (ranges.length !== 1) return null;
  const [oldStart, oldEnd, newStart, newEnd] = ranges[0];
  const $from = tr.before.resolve(oldStart);
  const $to = tr.before.resolve(oldEnd);
  if (newStart === newEnd && $from.depth === 0 && $to.depth === 0) {
    const removed = $from.nodeAfter;
    if (removed?.type.name === "image" && oldEnd - oldStart === removed.nodeSize)
      return { type: "document.removeImage", target: { nodeId: removed.attrs.id, from: 0, to: 0 } };
  }
  const $newFrom = tr.doc.resolve(newStart);
  const $newTo = tr.doc.resolve(newEnd);
  const from = point($from);
  const to = point($to);
  const nextFrom = point($newFrom);
  const nextTo = point($newTo);
  if (!from || !to || !nextFrom || !nextTo) return null;

  if ($from.sameParent($to) && $newFrom.sameParent($newTo) && from.nodeId === nextFrom.nodeId) {
    return {
      type: oldStart === oldEnd ? "document.insertText" : "document.replaceText",
      target: { nodeId: from.nodeId, from: from.offset, to: to.offset },
      text: tr.doc.textBetween(newStart, newEnd),
    };
  }

  if (oldStart === oldEnd && !$newFrom.sameParent($newTo)
      && from.nodeId === nextFrom.nodeId && nextTo.nodeId === from.nodeId && nextTo.offset === 0) {
    const newId = newBlockID();
    // ProseMirror copies the old paragraph ID by default when splitting.
    tr.setNodeMarkup($newTo.before(), undefined, { ...$newTo.parent.attrs, id: newId });
    return { type: "document.splitBlock", target: { nodeId: from.nodeId, from: from.offset, to: from.offset }, newId };
  }

  if (newStart === newEnd && !$from.sameParent($to)
      && $from.parentOffset === $from.parent.content.size && to.offset === 0) {
    return { type: "document.mergeWithPrevious", target: { nodeId: to.nodeId, from: 0, to: 0 } };
  }

  return null;
}

function restoreSelection(editor: GroveEditor, selection: Target | null): void {
  if (!selection || !editor.view) return;
  let position: number | null = null;
  let size = 0;
  editor.state.doc.descendants((node, pos) => {
    if (node.isTextblock && node.attrs.id === selection.nodeId && position === null) {
      const text = Array.from(node.textContent);
      position = pos + 1 + text.slice(0, selection.from).join("").length;
      size = text.slice(selection.from, selection.to).join("").length;
    }
  });
  if (position !== null) {
    editor.view.dispatch(editor.state.tr.setSelection(TextSelection.create(editor.state.doc, position, position + size)));
  }
}

function restoreImageSelection(editor: GroveEditor, nodeId: string): void {
  editor.state.doc.forEach((node, pos) => {
    if (node.type.name === "image" && node.attrs.id === nodeId)
      editor.view?.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, pos)));
  });
}

function imageAssetIds(snapshot: Envelope): Set<string> {
  return new Set(snapshot.content.content?.filter((node) => node.type === "image").map((node) => node.attrs!.assetId));
}

// Mount the ProseMirror surface once the session has a snapshot. Session state
// owns persistence and recovery; native transactions are sent as Grove intents.
export function mountCollaborativeEditor(opts: CollaborativeEditorOptions): CollaborativeEditor {
  let editor: GroveEditor | undefined;
  let submitting = false;
  let applied: Envelope | null = null;
  let confirmed: Envelope | null = null;
  let unsupportedDraft: Envelope | null = null;
  let selectionNeedsReview = false;

  function annotationSelection(): Target | null | undefined {
    return selectionNeedsReview ? undefined : (editor?.selectionRangeTarget() ?? null);
  }

  function reviewAnnotationSelection(): void {
    selectionNeedsReview = false;
    const doc = opts.element.ownerDocument;
    doc.dispatchEvent(new (doc.defaultView?.Event ?? Event)("selectionchange"));
  }

  function submit(command: Command): Envelope {
    submitting = true;
    try {
      opts.session.submit(command);
      applied = opts.session.state.optimistic;
      if (!applied) throw new Error("Collaborative document is unavailable");
      return applied;
    } finally {
      submitting = false;
    }
  }

  function submitTransaction(tr: Transaction): Envelope | false {
    const base = editor!.getEnvelope();
    if (!tr.docChanged) return base;
    try {
      const cmd = commandFor(tr);
      const draft = fromPM(tr.doc);
      normalize(draft);
      if (cmd) {
        const result = apply(base, cmd);
        if (canonicalJSON(result.content) === canonicalJSON(draft.content)
          && canonicalJSON(result.pageSetup) === canonicalJSON(draft.pageSetup)) return submit(cmd);
      }
    } catch {
      // Keep the draft when the transaction cannot be converted or the session
      // is resolving a conflicting command.
    }
    const draft = fromPM(tr.doc);
    normalize(draft);
    unsupportedDraft = draft;
    opts.onUnsupportedEdit?.(draft);
    return false;
  }

  function render({ optimistic, confirmed: head }: CollaborationState): void {
    if (submitting || !optimistic) return;
    const nextConfirmed = head?.snapshot ?? null;
    const previousConfirmed = confirmed;
    confirmed = nextConfirmed;
    if (!editor) {
      editor = createGroveEditor({
        doc: optimistic,
        element: opts.element,
        submitCommand: submit,
        submitTransaction,
        handleHistory: (direction) => opts.session[direction]?.() ?? false,
        resolveImage: opts.resolveImage,
        onSelection: (selection) => {
          if (opts.session.state.connection !== "closed") opts.session.setSelection(selectedRange(selection));
        },
      });
    } else if (optimistic !== applied && canonicalJSON(editor.getEnvelope()) !== canonicalJSON(optimistic)) {
      const selection = editor.state.selection;
      const selectedImage = selection instanceof NodeSelection && selection.node.type.name === "image"
        ? selection.node.attrs.id : null;
      const previousEnv = editor.getEnvelope();
      const target = selectedRange(selection);
      const annotationTarget = editor.selectionRangeTarget();
      editor.reset(optimistic);
      if (selectedImage) restoreImageSelection(editor, selectedImage);
      else restoreSelection(editor, target && mapSelectionTarget(previousEnv, optimistic, target));
      if (opts.annotations && annotationTarget) {
        const currentTarget = editor.selectionRangeTarget();
        const blockChanged = blockText(previousEnv, annotationTarget.nodeId) !== blockText(optimistic, annotationTarget.nodeId);
        if (blockChanged || currentTarget?.nodeId !== annotationTarget.nodeId ||
            currentTarget.from !== annotationTarget.from || currentTarget.to !== annotationTarget.to) {
          selectionNeedsReview = true;
        }
      }
    }
    applied = optimistic;
    if (opts.resolveImage && previousConfirmed && nextConfirmed && previousConfirmed !== nextConfirmed) {
      const alreadyConfirmed = imageAssetIds(previousConfirmed);
      for (const id of imageAssetIds(nextConfirmed)) {
        if (!alreadyConfirmed.has(id)) editor.retryImageLoad(id);
      }
    }
  }

  const unsub = opts.session.subscribe(render);
  const destroyReview = mountCollaborationReview(opts.element, opts.session, () => editor?.view?.focus());
  const destroyComments = opts.annotations && mountCommentPanel({
    element: opts.element,
    client: opts.annotations,
    session: opts.session,
    getSelection: annotationSelection,
    reviewSelection: reviewAnnotationSelection,
    principalId: opts.principalId,
    focusEditor: () => editor?.view?.focus(),
  });
  const destroySuggestions = opts.annotations && mountSuggestionReview({
    element: opts.element,
    client: opts.annotations,
    session: opts.session,
    getSelection: annotationSelection,
    reviewSelection: reviewAnnotationSelection,
    principalId: opts.principalId,
    focusEditor: () => editor?.view?.focus(),
  });
  const history = opts.revisionHistory && mountDocumentRevisionHistory({
    element: opts.element, client: opts.revisionHistory, session: opts.session, resolveImage: opts.resolveImage,
  });
  return {
    get editor() { return editor; },
    get unsupportedDraft() { return unsupportedDraft; },
    destroy() {
      history?.destroy();
      destroySuggestions?.();
      destroyComments?.();
      destroyReview();
      unsub();
      if (opts.session.state.connection !== "closed") opts.session.setSelection(null);
      editor?.destroy();
    },
  };
}
