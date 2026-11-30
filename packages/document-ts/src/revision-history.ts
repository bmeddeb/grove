import { DOMSerializer } from "prosemirror-model";
import type { CollaborationSession } from "./collaboration.js";
import { toPM } from "./convert.js";
import { canonicalJSON, validate, type Envelope, type GNode } from "./document.js";
import { imageNodeView, type ImageAssetResolver } from "./image.js";
import { groveSchema } from "./schema.js";

export interface DocumentRevisionSummary {
  revision: number;
  authorId?: string;
  authorName?: string;
  createdAt?: string;
  source?: string;
}

export interface DocumentRevision {
  revision: number;
  snapshot: Envelope;
}

export interface DocumentRevisionPage {
  versions: DocumentRevisionSummary[];
  nextBefore?: number;
}

export interface DocumentRevisionRestoreRequest {
  baseRevision: number;
  idempotencyKey: string;
}

export interface DocumentRevisionRestoreResult extends DocumentRevision {
  hash: string;
  replayed: boolean;
}

export class DocumentRevisionRestoreError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly head?: DocumentRevision,
  ) {
    super(message);
  }
}

export interface DocumentRevisionHistoryClient {
  list(before?: number, signal?: AbortSignal): Promise<DocumentRevisionPage>;
  get(revision: number, signal?: AbortSignal): Promise<DocumentRevision>;
  restore?(revision: number, restore: DocumentRevisionRestoreRequest, signal?: AbortSignal): Promise<DocumentRevisionRestoreResult>;
}

export interface DocumentRevisionHistoryClientOptions {
  baseUrl: string;
  documentId: string;
  token: string | (() => string);
  fetch?: typeof fetch;
}

function isRevision(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function decodeRevision(value: unknown): DocumentRevision {
  if (!isRecord(value) || !isRevision(value.revision) || !isRecord(value.snapshot))
    throw new Error("Invalid saved revision");
  const snapshot = value.snapshot as unknown as Envelope;
  validate(snapshot);
  return { revision: value.revision, snapshot };
}

export function createDocumentRevisionHistoryClient(opts: DocumentRevisionHistoryClientOptions): DocumentRevisionHistoryClient {
  const url = new URL(opts.baseUrl);
  if (url.protocol !== "http:" && url.protocol !== "https:") throw new TypeError("Revision history requires an HTTP base URL");
  url.pathname = `${url.pathname.replace(/\/$/, "")}/v1/documents/${encodeURIComponent(opts.documentId)}/versions`;
  url.search = "";
  url.hash = "";
  const request = opts.fetch ?? globalThis.fetch.bind(globalThis);

  function send(endpoint: URL, init: RequestInit): Promise<Response> {
    const token = typeof opts.token === "function" ? opts.token() : opts.token;
    const headers = new Headers(init.headers);
    headers.set("Authorization", `Bearer ${token}`);
    return request(endpoint, { ...init, headers });
  }

  async function getJSON(endpoint: URL, signal?: AbortSignal): Promise<unknown> {
    const response = await send(endpoint, { signal });
    if (!response.ok) throw new Error(`Revision history request failed (${response.status})`);
    return response.json();
  }

  return {
    async list(before, signal) {
      if (before !== undefined && !isRevision(before)) throw new TypeError("Expected an exclusive revision cursor");
      const pageURL = new URL(url);
      pageURL.searchParams.set("view", "summary");
      if (before !== undefined) pageURL.searchParams.set("before", String(before));
      const data = await getJSON(pageURL, signal);
      if (!isRecord(data) || !Array.isArray(data.versions)) throw new Error("Invalid revision history page");
      const versions: DocumentRevisionSummary[] = [];
      let upper = before ?? Infinity;
      for (const version of data.versions) {
        if (!isRecord(version) || !isRevision(version.revision) || version.revision >= upper)
          throw new Error("Invalid revision history order");
        const summary: DocumentRevisionSummary = { revision: version.revision };
        for (const field of ["authorId", "authorName", "createdAt", "source"] as const) {
          const value = version[field];
          if (typeof value === "string") summary[field] = value;
        }
        versions.push(summary);
        upper = version.revision;
      }
      if (data.nextBefore == null) return { versions };
      if (!versions.length || data.nextBefore !== upper) throw new Error("Invalid revision history cursor");
      return { versions, nextBefore: upper };
    },
    async get(revision, signal) {
      if (!isRevision(revision)) throw new TypeError("Expected a positive revision");
      const detailURL = new URL(url);
      detailURL.pathname += `/${revision}`;
      const saved = decodeRevision(await getJSON(detailURL, signal));
      if (saved.revision !== revision) throw new Error("Invalid saved revision");
      return saved;
    },
    async restore(revision, { baseRevision, idempotencyKey }, signal) {
      if (!isRevision(revision) || !isRevision(baseRevision) || !idempotencyKey.trim())
        throw new TypeError("Restore requires a source revision, base revision, and idempotency key");
      const restoreURL = new URL(url);
      restoreURL.pathname += `/${revision}/restore`;
      const response = await send(restoreURL, {
        method: "POST", headers: { "Content-Type": "application/json" }, signal,
        body: JSON.stringify({ baseRevision, idempotencyKey }),
      });
      const data: unknown = await response.json().catch(() => undefined);
      if (!response.ok) {
        const detail = isRecord(data) && isRecord(data.error) ? data.error : {};
        const code = typeof detail.code === "string" ? detail.code : "";
        const message = typeof detail.message === "string" ? detail.message : `Restore request failed (${response.status})`;
        let head: DocumentRevision | undefined;
        if (response.status === 409 && code === "conflict") {
          try { head = decodeRevision(data); } catch { /* Wait for the authenticated sync snapshot. */ }
        }
        throw new DocumentRevisionRestoreError(response.status, code, message, head);
      }
      const result = decodeRevision(data);
      if (!isRecord(data) || typeof data.hash !== "string" || typeof data.replayed !== "boolean" || result.revision <= baseRevision)
        throw new Error("Invalid restore confirmation");
      return { ...result, hash: data.hash, replayed: data.replayed };
    },
  };
}

export interface DocumentRevisionHistoryOptions {
  element: HTMLElement;
  client: DocumentRevisionHistoryClient;
  session?: Pick<CollaborationSession, "state" | "subscribe">;
  resolveImage?: ImageAssetResolver;
}

function button(doc: Document, label: string): HTMLButtonElement {
  const control = doc.createElement("button");
  control.type = "button";
  control.textContent = label;
  return control;
}

function renderSnapshot(container: HTMLElement, snapshot: Envelope, resolveImage?: ImageAssetResolver): () => void {
  const doc = container.ownerDocument;
  const model = toPM(snapshot);
  const fragment = DOMSerializer.fromSchema(groveSchema).serializeFragment(model.content, { document: doc });
  const destroy: Array<() => void> = [];
  if (resolveImage) {
    const figures = new Map(Array.from(fragment.querySelectorAll<HTMLElement>("figure[data-id]"),
      (figure) => [figure.dataset.id, figure]));
    const retryLoads = new Set<(assetId: string) => void>();
    model.forEach((node) => {
      const figure = node.type.name === "image" ? figures.get(node.attrs.id) : undefined;
      if (!figure) return;
      const view = imageNodeView(node, doc, resolveImage, retryLoads);
      figure.replaceWith(view.dom);
      if (view.destroy) destroy.push(() => view.destroy!());
    });
  }
  const header = doc.createElement("header");
  header.className = "grove-page-header";
  header.textContent = snapshot.pageSetup?.header ?? "";
  const footer = doc.createElement("footer");
  footer.className = "grove-page-footer";
  footer.textContent = snapshot.pageSetup?.footer ?? "";
  container.replaceChildren(header, fragment, footer);
  return () => {
    for (const dispose of destroy) dispose();
    container.replaceChildren();
  };
}

function blocks(snapshot: Envelope): Map<string, GNode> {
  const result = new Map<string, GNode>();
  function visit(node: GNode): void {
    const id = node.attrs?.id;
    if (["paragraph", "heading", "table", "image"].includes(node.type) && typeof id === "string" && id)
      result.set(id, node);
    else for (const child of node.content ?? []) visit(child);
  }
  visit(snapshot.content);
  return result;
}

function blockText(node: GNode): string {
  if (node.type === "text") return node.text ?? "";
  if (node.type === "image") return node.attrs?.alt || "Image";
  const separator = ["paragraph", "heading"].includes(node.type) ? "" : "\n";
  return (node.content ?? []).map(blockText).join(separator);
}

function appendTextChange(container: HTMLElement, before: string, after: string): void {
  const original = Array.from(before), updated = Array.from(after);
  const sharedLength = Math.min(original.length, updated.length);
  let start = 0, end = 0;
  while (start < sharedLength && original[start] === updated[start]) start++;
  while (end < sharedLength - start && original[original.length - end - 1] === updated[updated.length - end - 1]) end++;
  container.append(original.slice(0, start).join(""));
  const doc = container.ownerDocument;
  const removed = original.slice(start, original.length - end).join("");
  const inserted = updated.slice(start, updated.length - end).join("");
  if (removed) {
    const del = doc.createElement("del");
    del.textContent = removed;
    container.append(del);
  }
  if (inserted) {
    const ins = doc.createElement("ins");
    ins.textContent = inserted;
    container.append(ins);
  }
  container.append(end ? original.slice(-end).join("") : "");
}

function renderComparison(container: HTMLElement, before: DocumentRevision, after: DocumentRevision): void {
  const doc = container.ownerDocument;
  const heading = doc.createElement("h3");
  heading.textContent = `Changes from revision ${before.revision} to ${after.revision}`;
  const original = blocks(before.snapshot), updated = blocks(after.snapshot);
  const changes = doc.createElement("ul");
  const names: Record<string, string> = { image: "image", table: "table", heading: "heading", paragraph: "paragraph" };
  for (const id of new Set([...original.keys(), ...updated.keys()])) {
    const prior = original.get(id), next = updated.get(id);
    if (canonicalJSON(prior) === canonicalJSON(next)) continue;
    const item = doc.createElement("li");
    const label = doc.createElement("strong");
    const name = names[(next ?? prior)!.type] ?? "block";
    label.textContent = `${!prior ? "Added" : !next ? "Removed" : "Changed"} ${name}`;
    item.append(label);
    const text = doc.createElement("p");
    const oldText = prior ? blockText(prior) : "";
    const newText = next ? blockText(next) : "";
    if (prior && next && oldText === newText && oldText) text.append(oldText);
    else appendTextChange(text, oldText, newText);
    if (text.textContent) item.append(text);
    changes.append(item);
  }
  const sharedBefore = [...original.keys()].filter((id) => updated.has(id));
  const sharedAfter = [...updated.keys()].filter((id) => original.has(id));
  const notes = [
    sharedBefore.some((id, index) => id !== sharedAfter[index]) && "Block order changed",
    canonicalJSON(before.snapshot.pageSetup) !== canonicalJSON(after.snapshot.pageSetup) && "Page setup changed",
    canonicalJSON(before.snapshot.metadata) !== canonicalJSON(after.snapshot.metadata) && "Document metadata changed",
    !changes.childElementCount && canonicalJSON(before.snapshot.content) !== canonicalJSON(after.snapshot.content) && "Document structure changed",
  ];
  for (const note of notes) {
    if (!note) continue;
    const item = doc.createElement("li");
    item.textContent = note;
    changes.append(item);
  }
  if (!changes.childElementCount) {
    const empty = doc.createElement("p");
    empty.textContent = "No changes between these revisions.";
    container.replaceChildren(heading, empty);
  } else container.replaceChildren(heading, changes);
}

export interface MountedDocumentRevisionHistory {
  destroy(): void;
}

interface RestorePlan {
  revision: number;
  baseRevision: number;
}

interface RestoreAttempt extends RestorePlan {
  idempotencyKey: string;
}

/** Mount a version browser with an optional confirmed restore action. */
export function mountDocumentRevisionHistory({
  element, client, session, resolveImage,
}: DocumentRevisionHistoryOptions): MountedDocumentRevisionHistory {
  const doc = element.ownerDocument;
  const restore = session && client.restore?.bind(client);
  const root = doc.createElement("div");
  root.className = "grove-revision-history";
  const open = button(doc, "Version history");
  open.setAttribute("aria-expanded", "false");
  const panel = doc.createElement("section");
  panel.setAttribute("aria-label", "Document version history");
  panel.hidden = true;
  const heading = doc.createElement("h2");
  heading.textContent = "Version history";
  const close = button(doc, "Close history");
  const body = doc.createElement("div");
  body.className = "grove-revision-columns";
  const menu = doc.createElement("div");
  const listStatus = doc.createElement("p");
  listStatus.setAttribute("role", "status");
  const list = doc.createElement("ul");
  list.setAttribute("aria-label", "Saved revisions");
  const more = button(doc, "Load older revisions");
  const retry = button(doc, "Retry loading revisions");
  menu.append(listStatus, list, more, retry);
  const previewColumn = doc.createElement("div");
  const previewStatus = doc.createElement("p");
  previewStatus.setAttribute("role", "status");
  const preview = doc.createElement("div");
  preview.className = "grove-editor grove-revision-preview";
  preview.setAttribute("contenteditable", "false");
  const compareLabel = doc.createElement("label");
  compareLabel.append("Compare with ");
  const compare = doc.createElement("select");
  for (const [value, text] of [["none", "No comparison"], ["previous", "Previous revision"], ["current", "Current revision"]]) {
    const option = doc.createElement("option");
    option.value = value;
    option.textContent = text;
    compare.append(option);
  }
  compareLabel.append(compare);
  const comparison = doc.createElement("div");
  comparison.className = "grove-revision-comparison";
  comparison.setAttribute("aria-live", "polite");
  const restoreArea = doc.createElement("div");
  restoreArea.className = "grove-revision-restore";
  restoreArea.hidden = true;
  const startRestore = button(doc, "Restore this version");
  const restoreReview = doc.createElement("fieldset");
  restoreReview.hidden = true;
  const restoreLegend = doc.createElement("legend");
  restoreLegend.textContent = "Review restore";
  const restoreDetails = doc.createElement("p");
  const confirmRestore = button(doc, "Confirm restore");
  const cancelRestore = button(doc, "Cancel restore");
  restoreReview.append(restoreLegend, restoreDetails, confirmRestore, cancelRestore);
  const retryRestore = button(doc, "Retry restore");
  const restoreStatus = doc.createElement("p");
  restoreStatus.setAttribute("role", "status");
  restoreStatus.tabIndex = -1;
  const restoreAvailability = doc.createElement("p");
  restoreArea.append(startRestore, restoreReview, retryRestore, restoreStatus, restoreAvailability);
  previewColumn.append(previewStatus, preview, compareLabel, comparison, restoreArea);
  body.append(menu, previewColumn);
  panel.append(heading, close, body);
  root.append(open, panel);
  element.prepend(root);

  let pageRequest: AbortController | undefined;
  let previewRequest: AbortController | undefined;
  let compareRequest: AbortController | undefined;
  let disposePreview: (() => void) | undefined;
  let nextBefore: number | undefined;
  let retryRefresh = false;
  let selected: DocumentRevision | undefined;
  let selectedButton: HTMLButtonElement | undefined;
  let reviewedRestore: RestorePlan | undefined;
  let attemptedRestore: RestoreAttempt | undefined;
  let restoreRequest: AbortController | undefined;
  let restoreReceipt: { revision: number; source: number } | undefined;
  let newerHead: DocumentRevision | undefined;
  let minimumRestoreHead = 0;

  function reset(): void {
    pageRequest?.abort();
    pageRequest = undefined;
    previewRequest?.abort();
    compareRequest?.abort();
    disposePreview?.();
    disposePreview = undefined;
    nextBefore = undefined;
    retryRefresh = false;
    selected = undefined;
    selectedButton = undefined;
    reviewedRestore = undefined;
    list.replaceChildren();
    more.hidden = retry.hidden = true;
    more.removeAttribute("aria-disabled");
    retry.removeAttribute("aria-disabled");
    comparison.replaceChildren();
    previewStatus.textContent = "Select a revision to see its contents.";
    compareLabel.hidden = true;
    compare.value = "none";
    updateRestoreControls();
  }

  async function loadPage(refresh = false): Promise<void> {
    if (refresh) {
      pageRequest?.abort();
      pageRequest = undefined;
    }
    if (pageRequest) return;
    const request = new AbortController();
    pageRequest = request;
    more.setAttribute("aria-disabled", "true");
    retry.setAttribute("aria-disabled", "true");
    listStatus.textContent = "Loading revisions…";
    try {
      const page = await client.list(refresh ? undefined : nextBefore, request.signal);
      if (request.signal.aborted) return;
      if (refresh) {
        list.replaceChildren();
        selectedButton = undefined;
      }
      let firstAdded: HTMLButtonElement | undefined;
      for (const entry of page.versions) {
        const item = doc.createElement("li");
        const control = button(doc, `Revision ${entry.revision}`);
        const isSelected = selected?.revision === entry.revision;
        control.setAttribute("aria-pressed", String(isSelected));
        if (isSelected) selectedButton = control;
        control.addEventListener("click", () => { void selectRevision(entry.revision, control); });
        const metadata = doc.createElement("div");
        metadata.className = "grove-revision-metadata";
        const restored = entry.source === "restore";
        metadata.append(entry.authorName || entry.authorId || (restored ? "Unknown author" : entry.source || "Unknown author"));
        if (restored) metadata.append(" · Restored version");
        if (entry.createdAt) {
          const stamp = new Date(entry.createdAt);
          if (Number.isFinite(stamp.getTime())) {
            const time = doc.createElement("time");
            time.dateTime = entry.createdAt;
            time.textContent = stamp.toLocaleString();
            metadata.append(" · ", time);
          }
        }
        item.append(control, metadata);
        list.append(item);
        firstAdded ??= control;
      }
      const actionFocused = doc.activeElement === more || doc.activeElement === retry;
      listStatus.textContent = list.childElementCount ? "" : "No saved revisions.";
      more.hidden = page.nextBefore === undefined;
      retry.hidden = true;
      nextBefore = page.nextBefore;
      if (actionFocused) (firstAdded ?? close).focus();
    } catch {
      if (request.signal.aborted) return;
      const actionFocused = doc.activeElement === more;
      retryRefresh = refresh;
      more.hidden = true;
      listStatus.textContent = "Could not load revisions.";
      retry.hidden = false;
      if (actionFocused) retry.focus();
    } finally {
      if (pageRequest === request) {
        pageRequest = undefined;
        more.removeAttribute("aria-disabled");
        retry.removeAttribute("aria-disabled");
      }
    }
  }

  async function selectRevision(revision: number, control: HTMLButtonElement): Promise<void> {
    previewRequest?.abort();
    compareRequest?.abort();
    const request = new AbortController();
    previewRequest = request;
    selected = undefined;
    reviewedRestore = undefined;
    updateRestoreControls();
    disposePreview?.();
    disposePreview = undefined;
    compare.value = "none";
    compareLabel.hidden = true;
    comparison.replaceChildren();
    selectedButton?.setAttribute("aria-pressed", "false");
    selectedButton = control;
    control.setAttribute("aria-pressed", "true");
    previewStatus.textContent = `Loading revision ${revision}…`;
    try {
      const saved = await client.get(revision, request.signal);
      if (request.signal.aborted) return;
      disposePreview = renderSnapshot(preview, saved.snapshot, resolveImage);
      selected = saved;
      previewStatus.textContent = `Revision ${saved.revision} preview`;
      compare.options[1].disabled = revision <= 1;
      compare.options[2].disabled = !session?.state.confirmed;
      compareLabel.hidden = false;
      updateRestoreControls();
    } catch {
      if (request.signal.aborted) return;
      previewStatus.textContent = `Could not load revision ${revision}. Select it to retry.`;
    }
  }

  async function updateComparison(): Promise<void> {
    compareRequest?.abort();
    comparison.replaceChildren();
    if (!selected || compare.value === "none") return;
    const chosen = selected;
    if (compare.value === "current") {
      const confirmed = session?.state.confirmed;
      const head = newerHead && newerHead.revision > (confirmed?.revision ?? 0) ? newerHead : confirmed;
      if (head) renderComparison(comparison, chosen, head);
      return;
    }
    const request = new AbortController();
    compareRequest = request;
    comparison.textContent = "Loading previous revision…";
    try {
      const prior = await client.get(chosen.revision - 1, request.signal);
      if (!request.signal.aborted) renderComparison(comparison, prior, chosen);
    } catch {
      if (!request.signal.aborted) comparison.textContent = "Could not load the previous revision.";
    }
  }

  function updateRestoreControls(): void {
    if (!restore || !session) return;
    const { confirmed, connection, pending, draft } = session.state;
    const historical = selected && confirmed && selected.revision < confirmed.revision;
    const hasDraft = pending.length > 0 || draft !== null;
    const catchingUp = !confirmed || confirmed.revision < minimumRestoreHead;
    const unavailable = connection !== "connected" || hasDraft || catchingUp;
    startRestore.hidden = !historical || !!reviewedRestore || !!attemptedRestore;
    startRestore.disabled = unavailable;
    restoreReview.hidden = !reviewedRestore;
    confirmRestore.disabled = unavailable;
    retryRestore.hidden = !attemptedRestore || !!restoreRequest;
    restoreAvailability.textContent = !historical || attemptedRestore ? ""
      : hasDraft ? "Save or resolve your pending edits before restoring a version."
      : connection !== "connected" ? "Connect to the shared document to restore a version."
      : catchingUp ? "Waiting for the latest shared revision."
      : "";
    if (restoreReceipt) {
      const { source, revision } = restoreReceipt;
      restoreStatus.textContent = catchingUp
        ? `Restored version ${source} as revision ${revision}. Waiting for the live document to catch up…`
        : `Restored version ${source} as revision ${revision}.`;
    }
    restoreArea.hidden = !historical && !attemptedRestore && !restoreStatus.textContent;
  }

  function showCurrentComparison(): void {
    compare.value = "current";
    void updateComparison();
  }

  function invalidateRestoreReview(): void {
    const returnFocus = restoreReview.contains(doc.activeElement);
    reviewedRestore = undefined;
    restoreStatus.textContent = "The shared document changed. Review the latest comparison before restoring again.";
    showCurrentComparison();
    updateRestoreControls();
    if (returnFocus) restoreStatus.focus();
  }

  async function submitRestore(attempt: RestoreAttempt): Promise<void> {
    if (!restore || restoreRequest) return;
    const request = new AbortController();
    restoreRequest = request;
    reviewedRestore = undefined;
    attemptedRestore = attempt;
    restoreReceipt = undefined;
    restoreStatus.textContent = `Restoring version ${attempt.revision}…`;
    updateRestoreControls();
    if (!panel.hidden) restoreStatus.focus();
    try {
      const result = await restore(attempt.revision, {
        baseRevision: attempt.baseRevision,
        idempotencyKey: attempt.idempotencyKey,
      }, request.signal);
      if (request.signal.aborted) return;
      attemptedRestore = undefined;
      restoreReceipt = { source: attempt.revision, revision: result.revision };
      minimumRestoreHead = result.revision;
      if (!panel.hidden) void loadPage(true);
    } catch (error) {
      if (request.signal.aborted) return;
      if (error instanceof DocumentRevisionRestoreError && error.status === 409 && error.code === "conflict") {
        attemptedRestore = undefined;
        newerHead = error.head;
        minimumRestoreHead = newerHead?.revision ?? attempt.baseRevision + 1;
        invalidateRestoreReview();
      } else if (error instanceof DocumentRevisionRestoreError && error.status < 500 && ![408, 429].includes(error.status)) {
        attemptedRestore = undefined;
        restoreStatus.textContent = error.message;
      } else {
        restoreStatus.textContent = "Could not confirm the restore. Retry to check the same request.";
      }
    } finally {
      restoreRequest = undefined;
      if (!request.signal.aborted) updateRestoreControls();
    }
  }

  function closePanel(): void {
    panel.hidden = true;
    open.setAttribute("aria-expanded", "false");
    reset();
    open.focus();
  }

  open.addEventListener("click", () => {
    if (!panel.hidden) return closePanel();
    reset();
    panel.hidden = false;
    open.setAttribute("aria-expanded", "true");
    close.focus();
    void loadPage();
  });
  close.addEventListener("click", closePanel);
  panel.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      closePanel();
    }
  });
  more.addEventListener("click", () => { void loadPage(); });
  retry.addEventListener("click", () => { void loadPage(retryRefresh); });
  compare.addEventListener("change", () => { void updateComparison(); });
  startRestore.addEventListener("click", () => {
    const head = session?.state.confirmed;
    if (!selected || !head || startRestore.disabled) return;
    restoreReceipt = undefined;
    restoreStatus.textContent = "";
    reviewedRestore = { revision: selected.revision, baseRevision: head.revision };
    restoreDetails.textContent = `Restore version ${selected.revision} as a new revision based on shared revision ${head.revision}?`;
    showCurrentComparison();
    updateRestoreControls();
    confirmRestore.focus();
  });
  cancelRestore.addEventListener("click", () => {
    reviewedRestore = undefined;
    updateRestoreControls();
    startRestore.focus();
  });
  confirmRestore.addEventListener("click", () => {
    if (!reviewedRestore || confirmRestore.disabled) return;
    if (reviewedRestore.baseRevision !== session?.state.confirmed?.revision) return invalidateRestoreReview();
    const idempotencyKey = Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),
      (byte) => byte.toString(16).padStart(2, "0")).join("");
    void submitRestore({ ...reviewedRestore, idempotencyKey });
  });
  retryRestore.addEventListener("click", () => {
    if (attemptedRestore) void submitRestore(attemptedRestore);
  });
  let headRevision: number | undefined;
  const unsubscribe = session?.subscribe(({ confirmed }) => {
    if (newerHead && confirmed && confirmed.revision >= newerHead.revision) newerHead = undefined;
    if (reviewedRestore && reviewedRestore.baseRevision !== confirmed?.revision) invalidateRestoreReview();
    updateRestoreControls();
    if (headRevision === confirmed?.revision) return;
    headRevision = confirmed?.revision;
    compare.options[2].disabled = !confirmed;
    if (compare.value === "current") void updateComparison();
  });

  return {
    destroy() {
      restoreRequest?.abort();
      reset();
      unsubscribe?.();
      root.remove();
    },
  };
}
