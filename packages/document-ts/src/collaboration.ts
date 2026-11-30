import { apply, canonicalJSON, GroveError, SCHEMA_NAME, validSchemaVersion, type Command, type Envelope, type GNode, type Target } from "./document.js";
import { inverseTextEdit, uniqueTextBlock, type AcceptedTextEdit } from "./collaboration-history.js";
import type { AnnotationEvent, CommentThread, CommentMessage, Suggestion } from "./annotation-client.js";

export interface CollaborationRevision {
  revision: number;
  snapshot: Envelope;
}

export interface CollaborationPeer {
  id: string;
  principalId: string;
  selection: Target | null;
}

export interface CollaborationProblem {
  code: string;
  message: string;
}

export interface CollaborationReview {
  target: Target;
  originalText?: string;
  sharedText?: string;
  draftText: string;
  editable: boolean;
}

export interface CollaborationPending {
  key: string;
  command: Command;
  status: "queued" | "in-flight" | "conflict";
  error?: CollaborationProblem;
  review?: CollaborationReview;
}

export interface CollaborationState {
  connection: "connecting" | "connected" | "offline" | "closed";
  confirmed: CollaborationRevision | null;
  optimistic: Envelope | null;
  pending: readonly CollaborationPending[];
  peers: readonly CollaborationPeer[];
  /** Local content kept for recovery when a queued command needs review. */
  draft: Envelope | null;
  error?: CollaborationProblem;
}

export interface CollaborationSocket {
  readonly readyState: number;
  send(data: string): void;
  close(): void;
  addEventListener(type: string, listener: (event: Event) => void): void;
}

export interface CollaborationOptions {
  documentId: string;
  baseUrl: string;
  token: string | (() => string);
  socketFactory?: (url: string, protocols: string[]) => CollaborationSocket;
  reconnectDelayMs?: number;
  ackTimeoutMs?: number;
  schedule?: (callback: () => void, delayMs: number) => () => void;
  createKey?: () => string;
  /** Called for each annotation broadcast; never advances the content revision. */
  onAnnotation?: (event: AnnotationEvent) => void;
}

export interface CollaborationSession {
  /** Snapshots in state are immutable inputs to the host's rendering. */
  readonly state: CollaborationState;
  subscribe(listener: (state: CollaborationState) => void): () => void;
  /** Subscribe to annotation broadcasts (comments/suggestions). These events
   * never advance the confirmed content revision. Optional capability: hosts
   * that implement CollaborationSession without annotation support stay
   * assignable (GROVE-201); the built-in session always provides it. */
  subscribeAnnotations?(listener: (event: AnnotationEvent) => void): () => void;
  submit(command: Command): string;
  undo?(): boolean;
  redo?(): boolean;
  setSelection(selection: Target | null): void;
  /** Replace the first conflicting command with intent expressed on the current head. */
  retry(key: string, command: Command, reviewedRevision?: number): string;
  discard(key: string): void;
  reconnect(): void;
  destroy(): void;
}

/** The built-in session always exposes the typed annotation subscription. */
export interface AnnotationSession extends CollaborationSession {
  subscribeAnnotations(listener: (event: AnnotationEvent) => void): () => void;
}

interface Submission {
  type: "submit" | "resolve";
  key: string;
  baseRevision: number;
  command: Command;
}

interface Pending {
  key: string;
  command: Command;
  basis: EditBasis;
  review: ReviewOrigin;
  request?: Submission;
  error?: CollaborationProblem;
  history?: HistoryDirection;
}

interface ReviewOrigin {
  command: Command;
  originalBlock?: GNode;
  draftBlock?: GNode;
  readOnly?: boolean;
}

type HistoryDirection = "undo" | "redo";
type HistoryEntry = NonNullable<ReturnType<typeof inverseTextEdit>> & { revision: number };

type EditBasis = { block?: GNode } | { content: string } | { pageSetup: string };

type Incoming =
  | ({ type: "snapshot" } & CollaborationRevision)
  | ({ type: "ack"; key: string; textEdit?: AcceptedTextEdit } & CollaborationRevision)
  | ({ type: "error"; key?: string; head?: CollaborationRevision } & CollaborationProblem)
  | { type: "presence"; peers: CollaborationPeer[] }
  | AnnotationEvent;

const protocol = "grove.sync.v1";
// Opt-in capability for annotation broadcasts (GROVE-199). Pre-S5 clients do
// not offer it, so the server never sends them annotation frames they would
// flag as invalid_message. The negotiated protocol stays grove.sync.v1.
const annotationsProtocol = "grove.annotations.v1";
const knownMessageTypes = new Set(["snapshot", "ack", "error", "presence", "annotation"]);
const socketOpen = 1;
const historyLimit = 128;
const retryable = new Set(["internal", "unavailable", "busy", "rate_limited"]);
const terminal = new Set(["unauthenticated", "permission_denied", "not_found"]);
const textCommands = new Set([
  "document.insertText", "document.replaceText", "document.formatRange", "document.setLink", "document.removeLink",
]);

function defaultSchedule(callback: () => void, delayMs: number): () => void {
  const timer = setTimeout(callback, delayMs);
  return () => clearTimeout(timer);
}

function defaultKey(): string {
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, "0")).join("");
}

function socketURL(baseUrl: string, documentId: string): string {
  const url = new URL(baseUrl);
  if (url.protocol === "https:") url.protocol = "wss:";
  if (url.protocol === "http:") url.protocol = "ws:";
  if (url.protocol !== "ws:" && url.protocol !== "wss:") {
    throw new TypeError("Collaboration requires an HTTP or WebSocket base URL");
  }
  url.pathname = url.pathname.replace(/\/$/, "") + "/v1/documents/" + encodeURIComponent(documentId) + "/sync";
  url.search = "";
  url.hash = "";
  return url.toString();
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function isTarget(value: unknown): value is Target {
  return isRecord(value) && typeof value.nodeId === "string" && value.nodeId !== ""
    && typeof value.from === "number" && Number.isSafeInteger(value.from) && value.from >= 0
    && typeof value.to === "number" && Number.isSafeInteger(value.to) && value.to >= value.from;
}

function isPeer(value: unknown): value is CollaborationPeer {
  return isRecord(value) && typeof value.id === "string" && typeof value.principalId === "string"
    && (value.selection === null || isTarget(value.selection));
}

function readRevision(value: Record<string, unknown>): CollaborationRevision | undefined {
  const { revision, snapshot } = value;
  if (typeof revision !== "number" || !Number.isSafeInteger(revision) || revision < 1
    || !isRecord(snapshot) || snapshot.schema !== SCHEMA_NAME
    || !validSchemaVersion(snapshot.schemaVersion)
    || !isRecord(snapshot.content) || snapshot.content.type !== "doc") return undefined;
  return { revision, snapshot: snapshot as unknown as Envelope };
}

function readAcceptedTextEdit(value: unknown): AcceptedTextEdit | undefined {
  if (!isRecord(value) || !isTarget(value.target) || !isRecord(value.before)) return undefined;
  const { before, target } = value;
  if ((before.type !== "paragraph" && before.type !== "heading")
    || !isRecord(before.attrs) || before.attrs.id !== target.nodeId
    || (before.content !== undefined && (!Array.isArray(before.content)
      || !before.content.every((node) => isRecord(node) && node.type === "text" && typeof node.text === "string")))) return undefined;
  return { target, before: before as unknown as GNode };
}

function parseMessage(data: unknown): Incoming | "ignore" | undefined {
  if (typeof data !== "string") return undefined;
  let value: unknown;
  try {
    value = JSON.parse(data);
  } catch {
    return undefined;
  }
  if (!isRecord(value)) return undefined;

  switch (value.type) {
    case "snapshot": {
      const revision = readRevision(value);
      return revision && { type: "snapshot", ...revision };
    }
    case "ack": {
      const revision = readRevision(value);
      if (revision && typeof value.key === "string")
        return { type: "ack", key: value.key, ...revision, textEdit: readAcceptedTextEdit(value.textEdit) };
      return undefined;
    }
    case "error": {
      if (typeof value.code !== "string" || typeof value.message !== "string") return undefined;
      const key = typeof value.key === "string" ? value.key : undefined;
      return { type: "error", key, code: value.code, message: value.message, head: readRevision(value) };
    }
    case "presence":
      if (Array.isArray(value.peers) && value.peers.every(isPeer)) return { type: "presence", peers: value.peers };
      return undefined;
    case "annotation": {
      // Annotation broadcasts carry no revision or snapshot. kind/action stay
      // open strings so newer additive actions remain forward-compatible.
      if (typeof value.kind !== "string" || typeof value.action !== "string") return undefined;
      const event: AnnotationEvent = { type: "annotation", kind: value.kind, action: value.action };
      if (isRecord(value.thread)) event.thread = value.thread as unknown as CommentThread;
      if (isRecord(value.message)) event.message = value.message as unknown as CommentMessage;
      if (isRecord(value.suggestion)) event.suggestion = value.suggestion as unknown as Suggestion;
      return event;
    }
  }
  // Unknown message types are ignored for forward compatibility; only malformed
  // known messages (or unparseable frames) are flagged invalid (GROVE-153).
  if (typeof value.type === "string" && !knownMessageTypes.has(value.type)) return "ignore";
  return undefined;
}

function editBasis(command: Command, env: Envelope): EditBasis {
  // Text drafts retain only the affected block, which keeps a disconnected
  // typing queue from holding a copy of every other block for every keystroke.
  if (textCommands.has(command.type)) return { block: uniqueTextBlock(env, command.target.nodeId) };
  if (command.type === "document.setPageSetup") return { pageSetup: canonicalJSON(env.pageSetup) };
  return { content: canonicalJSON(env.content) };
}

function reviewOrigin(command: Command, basis: EditBasis, before: Envelope, after: Envelope, previous?: ReviewOrigin): ReviewOrigin {
  const id = command.target?.nodeId ?? "";
  let originalBlock = "block" in basis ? basis.block : id ? uniqueTextBlock(before, id) : undefined;
  if (previous && (previous.command.target?.nodeId ?? "") === id) {
    originalBlock = previous.originalBlock;
    command = previous.command;
  }
  return {
    command,
    originalBlock,
    draftBlock: id ? uniqueTextBlock(after, id) : undefined,
  };
}

function reviewDetails(origin: ReviewOrigin, head: Envelope): CollaborationReview {
  const target = origin.command.target ?? { nodeId: "", from: 0, to: 0 };
  const sharedBlock = target.nodeId ? uniqueTextBlock(head, target.nodeId) : undefined;
  const text = (block: GNode | undefined) => block && (block.content ?? []).map((run) => run.text ?? "").join("");
  const textEdit = origin.command.type === "document.insertText" || origin.command.type === "document.replaceText";
  return {
    target: { ...target },
    originalText: text(origin.originalBlock),
    sharedText: text(sharedBlock),
    draftText: (textEdit ? text(origin.draftBlock) : undefined) ?? JSON.stringify(origin.command, null, 2),
    editable: textEdit && !!origin.draftBlock && !!sharedBlock && !origin.readOnly,
  };
}

// Compare code points with their marks. If several equivalent splices explain
// a repeated substring, only positions outside all of them can be mapped.
function runes(block: GNode): string[] {
  return (block.content ?? []).flatMap((run) => {
    const marks = canonicalJSON(run.marks ?? []);
    return Array.from(run.text ?? "", (char) => char + marks);
  });
}

function inheritedStyle(tokens: readonly string[], offset: number): string {
  const token = tokens[Math.max(0, offset - 1)];
  if (!token) return "[]";
  return token.slice(token.codePointAt(0)! > 0xffff ? 2 : 1);
}

function retarget(command: Command, basis: EditBasis, head: Envelope): Command | undefined {
  if ("content" in basis) return basis.content === canonicalJSON(head.content) ? command : undefined;
  if ("pageSetup" in basis) return basis.pageSetup === canonicalJSON(head.pageSetup) ? command : undefined;

  const { nodeId, from, to } = command.target;
  const oldBlock = basis.block;
  const newBlock = uniqueTextBlock(head, nodeId);
  if (!oldBlock || !newBlock || oldBlock.type !== newBlock.type
    || canonicalJSON(oldBlock.attrs) !== canonicalJSON(newBlock.attrs)) return undefined;
  if (oldBlock === newBlock) return command;

  const before = runes(oldBlock), after = runes(newBlock);
  const commonLimit = Math.min(before.length, after.length);
  let prefix = 0, suffix = 0;
  while (prefix < commonLimit && before[prefix] === after[prefix]) prefix++;
  if (prefix === before.length && prefix === after.length) return command;
  while (suffix < commonLimit && before[before.length - suffix - 1] === after[after.length - suffix - 1]) suffix++;

  const unchanged = Math.min(commonLimit, prefix + suffix);
  const earliestStart = Math.max(0, unchanged - suffix);
  const latestEnd = before.length - unchanged + Math.min(prefix, unchanged);
  const changedBefore = before.length - unchanged;
  const beforeChange = to <= earliestStart && (from !== to || to < earliestStart || changedBefore > 0);
  if (!beforeChange && from < latestEnd) return undefined;
  const shift = beforeChange ? 0 : after.length - before.length;
  if ((command.type === "document.insertText" || command.type === "document.replaceText") && command.text
    && inheritedStyle(before, from) !== inheritedStyle(after, from + shift)) return undefined;
  return shift === 0 ? command : { ...command, target: { nodeId, from: from + shift, to: to + shift } };
}

class Session implements AnnotationSession {
  readonly #options: CollaborationOptions;
  readonly #url: string;
  readonly #schedule: NonNullable<CollaborationOptions["schedule"]>;
  readonly #createKey: () => string;
  readonly #listeners = new Set<(state: CollaborationState) => void>();
  readonly #annotationListeners = new Set<(event: AnnotationEvent) => void>();
  readonly #queue: Pending[] = [];
  readonly #undo: HistoryEntry[] = [];
  readonly #redo: HistoryEntry[] = [];
  #connection: CollaborationState["connection"] = "connecting";
  #confirmed: CollaborationRevision | null = null;
  #optimistic: Envelope | null = null;
  #draft: Envelope | null = null;
  #peers: readonly CollaborationPeer[] = [];
  #selection: Target | null = null;
  #problem?: CollaborationProblem;
  #socket?: CollaborationSocket;
  #sentKey?: string;
  #cancelReconnect?: () => void;
  #cancelAck?: () => void;
  #reconnectAttempts = 0;
  #destroyed = false;

  constructor(options: CollaborationOptions) {
    this.#options = options;
    this.#url = socketURL(options.baseUrl, options.documentId);
    this.#schedule = options.schedule ?? defaultSchedule;
    this.#createKey = options.createKey ?? defaultKey;
    this.#connect();
  }

  get state(): CollaborationState {
    return {
      connection: this.#connection,
      confirmed: this.#confirmed,
      optimistic: this.#optimistic,
      pending: this.#queue.map((item) => ({
        key: item.key,
        command: structuredClone(item.command),
        status: item.error ? "conflict" : this.#sentKey === item.key ? "in-flight" : "queued",
        error: item.error,
        ...(item.error && this.#confirmed ? { review: reviewDetails(item.review, this.#confirmed.snapshot) } : {}),
      })),
      peers: this.#peers,
      draft: this.#draft,
      error: this.#queue.find((item) => item.error)?.error ?? this.#problem,
    };
  }

  subscribe(listener: (state: CollaborationState) => void): () => void {
    this.#listeners.add(listener);
    listener(this.state);
    return () => this.#listeners.delete(listener);
  }

  subscribeAnnotations(listener: (event: AnnotationEvent) => void): () => void {
    this.#annotationListeners.add(listener);
    return () => this.#annotationListeners.delete(listener);
  }

  submit(command: Command): string {
    this.#requireOpen();
    if (!this.#confirmed || !this.#optimistic) throw new GroveError("not_ready", "Wait for the initial document snapshot");
    if (this.#queue.some((item) => item.error)) throw new GroveError("conflict", "Resolve the pending conflict before editing");
    const { item, result } = this.#makePending(command, this.#optimistic);
    if (this.#queue.length === 0) this.#prepare(item);
    this.#queue.push(item);
    this.#optimistic = result;
    this.#sendNext();
    this.#notify();
    return item.key;
  }

  undo(): boolean {
    return this.#submitHistory("undo");
  }

  redo(): boolean {
    return this.#submitHistory("redo");
  }

  setSelection(selection: Target | null): void {
    this.#requireOpen();
    if (selection !== null && !isTarget(selection)) throw new GroveError("invalid_offset", "Invalid presence selection");
    if (selection?.nodeId === this.#selection?.nodeId && selection?.from === this.#selection?.from
      && selection?.to === this.#selection?.to) return;
    this.#selection = selection && { ...selection };
    this.#sendPresence();
  }

  retry(key: string, command: Command, reviewedRevision?: number): string {
    this.#requireConflict(key);
    const { revision, snapshot } = this.#confirmed!;
    if (reviewedRevision !== undefined && reviewedRevision !== revision)
      throw new GroveError("conflict", "The shared revision changed. Review the latest text before applying a resolution.");
    const previous = this.#queue[0];
    const { item } = this.#makePending(command, snapshot, reviewedRevision !== undefined ? previous.review : undefined);
    item.history = previous.history;
    this.#queue[0] = item;
    this.#prepare(item, reviewedRevision !== undefined);
    this.#project();
    this.#sendNext();
    this.#notify();
    return item.key;
  }

  discard(key: string): void {
    this.#requireConflict(key);
    this.#queue.shift();
    this.#project();
    this.#sendNext();
    this.#notify();
  }

  reconnect(): void {
    this.#requireOpen();
    this.#closeSocket();
    this.#cancelReconnect?.();
    this.#cancelReconnect = undefined;
    this.#reconnectAttempts = 0;
    this.#connect();
    this.#notify();
  }

  destroy(): void {
    if (this.#destroyed) return;
    this.#destroyed = true;
    this.#cancelReconnect?.();
    this.#closeSocket();
    this.#connection = "closed";
    this.#notify();
    this.#listeners.clear();
    this.#annotationListeners.clear();
  }

  #notify(): void {
    if (!this.#listeners.size) return;
    const state = this.state;
    for (const listener of [...this.#listeners]) listener(state);
  }

  #requireOpen(): void {
    if (this.#destroyed) throw new GroveError("closed", "The collaboration session is closed");
  }

  #requireConflict(key: string): void {
    this.#requireOpen();
    if (this.#queue[0]?.key !== key || !this.#queue[0].error) {
      throw new GroveError("invalid_command", "Only the first conflicting edit can be resolved");
    }
  }

  #newKey(): string {
    const key = this.#createKey();
    if (!key || this.#queue.some((item) => item.key === key)) {
      throw new GroveError("invalid_command", "Collaboration submission keys must be unique");
    }
    return key;
  }

  #makePending(command: Command, before: Envelope, previous?: ReviewOrigin): { item: Pending; result: Envelope } {
    const key = this.#newKey();
    if (command.type !== "document.setPageSetup" && !isTarget(command.target))
      throw new GroveError("invalid_offset", "Invalid command target");
    const local = structuredClone(command);
    const result = apply(before, local);
    const basis = editBasis(local, before);
    const review = reviewOrigin(local, basis, before, result, previous);
    return { item: { key, command: local, basis, review }, result };
  }

  #prepare(item: Pending, reviewed = false): void {
    item.request = {
      type: reviewed ? "resolve" : "submit",
      key: item.key,
      baseRevision: this.#confirmed!.revision,
      command: item.command,
    };
  }

  #submitHistory(direction: HistoryDirection): boolean {
    if (this.#destroyed || this.#connection === "closed" || this.#queue.length) return true;
    const entry = (direction === "undo" ? this.#undo : this.#redo).at(-1);
    if (!entry || !this.#confirmed) return false;
    const { command } = entry;
    const key = this.#newKey();
    const item: Pending = {
      key, command, history: direction, basis: { block: entry.before },
      review: { command, originalBlock: entry.before, draftBlock: entry.draft, readOnly: !entry.exact },
    };
    if (entry.exact) {
      // Only the authoritative log can tell whether intervening writes overlap
      // this accepted splice, including a change whose visible text reverted.
      item.request = { type: "submit", key, baseRevision: entry.revision, command };
    } else {
      item.error = { code: "conflict", message: "Recover the draft manually to preserve its formatting." };
    }
    this.#queue.push(item);
    this.#project();
    this.#sendNext();
    this.#notify();
    return true;
  }

  #rememberHistory(item: Pending, ack: Extract<Incoming, { type: "ack" }>): void {
    const entry = ack.textEdit && inverseTextEdit(ack.textEdit, ack.snapshot);
    let stack = this.#undo;
    if (item.history === "undo") {
      this.#undo.pop();
      stack = this.#redo;
    } else if (item.history === "redo") {
      this.#redo.pop();
    } else {
      this.#redo.length = 0;
      // A newer local operation without an inverse belongs to the editor's
      // native history. Let it handle that operation before any earlier text.
      if (!ack.textEdit) this.#undo.length = 0;
    }
    if (entry) {
      stack.push({ ...entry, revision: ack.revision });
      if (stack.length > historyLimit) stack.shift();
    }
  }

  #project(): void {
    const previous = this.#optimistic;
    let current = this.#confirmed!.snapshot;
    for (const [index, item] of this.#queue.entries()) {
      if (item.error) break;
      // Keep the shared content visible until the history request is accepted.
      if (index === 0 && item.history && item.request) continue;
      const command = retarget(item.command, item.basis, current);
      if (!command) {
        item.error = { code: "conflict", message: "The document changed around this pending edit" };
        break;
      }
      try {
        const next = apply(current, command);
        item.command = command;
        item.basis = editBasis(command, current);
        if (index === 0 && !item.request) this.#prepare(item);
        current = next;
      } catch (cause) {
        item.error = { code: "conflict", message: cause instanceof Error ? cause.message : "The pending edit needs review" };
        break;
      }
    }
    this.#optimistic = current;
    const conflicting = this.#queue.find((item) => item.error);
    if (conflicting?.history && conflicting.review.draftBlock && !this.#draft) {
      const recovery = structuredClone(current);
      const block = uniqueTextBlock(recovery, conflicting.command.target.nodeId);
      if (block) {
        block.content = structuredClone(conflicting.review.draftBlock.content);
        this.#draft = recovery;
      }
    }
    this.#draft = conflicting ? this.#draft ?? previous : null;
  }

  #connect(): void {
    if (this.#destroyed) return;
    this.#connection = "connecting";
    let socket: CollaborationSocket;
    try {
      const token = typeof this.#options.token === "string" ? this.#options.token : this.#options.token();
      const factory = this.#options.socketFactory ?? ((url, protocols) => new WebSocket(url, protocols));
      socket = factory(this.#url, [protocol, annotationsProtocol, "grove.auth." + token]);
    } catch (cause) {
      this.#problem = { code: "connection_failed", message: cause instanceof Error ? cause.message : "Unable to connect" };
      this.#connection = "offline";
      this.#queueReconnect();
      return;
    }
    this.#socket = socket;
    socket.addEventListener("message", (event) => {
      if (socket !== this.#socket) return;
      const parsed = parseMessage((event as MessageEvent<unknown>).data);
      if (parsed === "ignore") return;
      if (parsed) this.#receive(parsed);
      else {
        this.#problem = { code: "invalid_message", message: "The collaboration server sent an invalid message" };
        this.#notify();
      }
    });
    socket.addEventListener("close", () => this.#disconnected(socket));
    socket.addEventListener("error", () => this.#disconnected(socket));
  }

  #closeSocket(): void {
    const socket = this.#socket;
    this.#socket = undefined;
    this.#clearAck();
    this.#peers = [];
    socket?.close();
  }

  #clearAck(): void {
    this.#cancelAck?.();
    this.#cancelAck = undefined;
    this.#sentKey = undefined;
  }

  #disconnected(socket: CollaborationSocket): void {
    if (socket !== this.#socket || this.#destroyed) return;
    this.#closeSocket();
    this.#connection = "offline";
    this.#queueReconnect();
    this.#notify();
  }

  #queueReconnect(): void {
    if (this.#cancelReconnect) return;
    const delay = Math.min(30_000, (this.#options.reconnectDelayMs ?? 250) * 2 ** this.#reconnectAttempts);
    this.#reconnectAttempts = Math.min(16, this.#reconnectAttempts + 1);
    this.#cancelReconnect = this.#schedule(() => {
      this.#cancelReconnect = undefined;
      this.#connect();
      this.#notify();
    }, delay);
  }

  #send(message: Submission | { type: "presence"; selection: Target | null }): void {
    const socket = this.#socket;
    if (!socket || socket.readyState !== socketOpen) return;
    try {
      socket.send(JSON.stringify(message));
    } catch {
      this.#disconnected(socket);
    }
  }

  #sendPresence(): void {
    if (this.#connection === "connected") this.#send({ type: "presence", selection: this.#selection });
  }

  #sendNext(): void {
    const socket = this.#socket;
    const item = this.#queue[0];
    if (!socket || socket.readyState !== socketOpen || this.#connection !== "connected"
      || !item?.request || item.error || this.#sentKey) return;

    this.#sentKey = item.key;
    this.#cancelAck = this.#schedule(() => this.#disconnected(socket), this.#options.ackTimeoutMs ?? 15_000);
    this.#send(item.request);
  }

  #acceptHead(head: CollaborationRevision): void {
    if (!this.#confirmed || head.revision > this.#confirmed.revision) this.#confirmed = head;
  }

  #receive(message: Incoming): void {
    switch (message.type) {
      case "snapshot": {
        this.#acceptHead({ revision: message.revision, snapshot: message.snapshot });
        const first = this.#connection !== "connected";
        this.#connection = "connected";
        this.#reconnectAttempts = 0;
        this.#problem = undefined;
        const firstPending = this.#queue[0];
        if (!firstPending?.request || firstPending.error || firstPending.history) this.#project();
        if (first && this.#selection) this.#sendPresence();
        break;
      }
      case "ack": {
        const item = this.#queue[0];
        if (item?.key !== message.key || this.#sentKey !== message.key) return;
        this.#clearAck();
        this.#acceptHead({ revision: message.revision, snapshot: message.snapshot });
        this.#queue.shift();
        this.#rememberHistory(item, message);
        this.#problem = undefined;
        this.#project();
        break;
      }
      case "presence":
        this.#peers = message.peers;
        break;
      case "annotation":
        // Annotation broadcasts never advance the confirmed content revision and
        // never touch the submission queue; deliver them to annotation subscribers
        // only (GROVE-153).
        for (const listener of [...this.#annotationListeners]) listener(message);
        this.#options.onAnnotation?.(message);
        return;
      case "error": {
        const problem = { code: message.code, message: message.message };
        if (message.head) this.#acceptHead(message.head);
        if (!message.key) {
          this.#problem = problem;
          if (terminal.has(message.code)) {
            this.#closeSocket();
            this.#connection = "closed";
          }
          break;
        }
        const item = this.#queue[0];
        if (!item || item.key !== message.key || this.#sentKey !== message.key) return;
        this.#clearAck();
        if (retryable.has(message.code) && this.#socket) {
          this.#problem = problem;
          this.#disconnected(this.#socket);
          return;
        }
        item.error = problem;
        this.#project();
        break;
      }
    }
    this.#sendNext();
    this.#notify();
  }
}

export function createCollaborationSession(options: CollaborationOptions): AnnotationSession {
  return new Session(options);
}
