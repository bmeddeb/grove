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

export interface DocumentRevisionHistoryClient {
  list(before?: number, signal?: AbortSignal): Promise<DocumentRevisionPage>;
  get(revision: number, signal?: AbortSignal): Promise<DocumentRevision>;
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

export function createDocumentRevisionHistoryClient(opts: DocumentRevisionHistoryClientOptions): DocumentRevisionHistoryClient {
  const url = new URL(opts.baseUrl);
  if (url.protocol !== "http:" && url.protocol !== "https:") throw new TypeError("Revision history requires an HTTP base URL");
  url.pathname = `${url.pathname.replace(/\/$/, "")}/v1/documents/${encodeURIComponent(opts.documentId)}/versions`;
  url.search = "";
  url.hash = "";
  const request = opts.fetch ?? globalThis.fetch.bind(globalThis);

  async function getJSON(endpoint: URL, signal?: AbortSignal): Promise<unknown> {
    const token = typeof opts.token === "function" ? opts.token() : opts.token;
    const response = await request(endpoint, { headers: { Authorization: `Bearer ${token}` }, signal });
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
      const data = await getJSON(detailURL, signal);
      if (!isRecord(data) || data.revision !== revision || !isRecord(data.snapshot))
        throw new Error("Invalid saved revision");
      const snapshot = data.snapshot as unknown as Envelope;
      validate(snapshot);
      return { revision, snapshot };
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

/** Mount a read-only version browser without changing the live editor or its selection. */
export function mountDocumentRevisionHistory({
  element, client, session, resolveImage,
}: DocumentRevisionHistoryOptions): MountedDocumentRevisionHistory {
  const doc = element.ownerDocument;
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
  previewColumn.append(previewStatus, preview, compareLabel, comparison);
  body.append(menu, previewColumn);
  panel.append(heading, close, body);
  root.append(open, panel);
  element.prepend(root);

  let pageRequest: AbortController | undefined;
  let previewRequest: AbortController | undefined;
  let compareRequest: AbortController | undefined;
  let disposePreview: (() => void) | undefined;
  let nextBefore: number | undefined;
  let selected: DocumentRevision | undefined;
  let selectedButton: HTMLButtonElement | undefined;

  function reset(): void {
    pageRequest?.abort();
    pageRequest = undefined;
    previewRequest?.abort();
    compareRequest?.abort();
    disposePreview?.();
    disposePreview = undefined;
    nextBefore = undefined;
    selected = undefined;
    selectedButton = undefined;
    list.replaceChildren();
    more.hidden = retry.hidden = true;
    more.removeAttribute("aria-disabled");
    retry.removeAttribute("aria-disabled");
    comparison.replaceChildren();
    previewStatus.textContent = "Select a revision to see its contents.";
    compareLabel.hidden = true;
    compare.value = "none";
  }

  async function loadPage(): Promise<void> {
    if (pageRequest) return;
    const request = new AbortController();
    pageRequest = request;
    more.setAttribute("aria-disabled", "true");
    retry.setAttribute("aria-disabled", "true");
    listStatus.textContent = "Loading revisions…";
    try {
      const page = await client.list(nextBefore, request.signal);
      if (request.signal.aborted) return;
      let firstAdded: HTMLButtonElement | undefined;
      for (const entry of page.versions) {
        const item = doc.createElement("li");
        const control = button(doc, `Revision ${entry.revision}`);
        control.setAttribute("aria-pressed", "false");
        control.addEventListener("click", () => { void selectRevision(entry.revision, control); });
        const metadata = doc.createElement("div");
        metadata.className = "grove-revision-metadata";
        metadata.append(entry.authorName || entry.authorId || entry.source || "Unknown author");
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
      const head = session?.state.confirmed;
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
  retry.addEventListener("click", () => { void loadPage(); });
  compare.addEventListener("change", () => { void updateComparison(); });
  let headRevision: number | undefined;
  const unsubscribe = session?.subscribe(({ confirmed }) => {
    if (headRevision === confirmed?.revision) return;
    headRevision = confirmed?.revision;
    compare.options[2].disabled = !confirmed;
    if (compare.value === "current") void updateComparison();
  });

  return {
    destroy() {
      reset();
      unsubscribe?.();
      root.remove();
    },
  };
}
