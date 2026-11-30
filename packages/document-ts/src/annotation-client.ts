// Annotation REST client for Grove comments and suggestions (GROVE-41 S5).
// It mirrors the Go service wire contract (core/service/annotation_http.go):
// every mutation returns the full entity at its new version; creates accept an
// optional idempotency key that replays the stored outcome; CAS mutations carry
// baseVersion and fail with "conflict" carrying the current entity so the client
// can refetch and retry. Annotations are separate durable entities — they never
// advance the content revision or change the content hash.
import { GroveError, validate, type Command, type Envelope } from "./document.js";
import type { Anchor } from "./annotation-core.js";

// CommentMessage mirrors annotation.Message. Deletion is a tombstone: the body
// is withheld but reply order is preserved.
export interface CommentMessage {
  id: string;
  threadId: string;
  tenantId: string;
  authorId: string;
  createdAt: string;
  editedAt?: string;
  body: string;
  deleted: boolean;
  version: number;
}

// CommentThread mirrors annotation.Thread. A null anchor is a document-level
// comment; orphaned threads keep their frozen anchor and stay resolvable.
export interface CommentThread {
  id: string;
  documentId: string;
  tenantId: string;
  anchor: Anchor | null;
  anchorVersion?: number;
  orphaned: boolean;
  resolved: boolean;
  createdBy: string;
  createdAt: string;
  resolvedBy?: string;
  resolvedAt?: string;
  version: number;
  messages?: CommentMessage[];
}

// Suggestion mirrors annotation.Suggestion: a held intent (one document command
// plus its authoring revision), never applied silently stale.
export interface Suggestion {
  id: string;
  documentId: string;
  tenantId: string;
  command: Command;
  baseRevision: number;
  anchor: Anchor | null;
  anchorVersion?: number;
  orphaned: boolean;
  status: "open" | "accepted" | "rejected" | "withdrawn" | string;
  authorId: string;
  createdAt: string;
  decidedBy?: string;
  decidedAt?: string;
  resultRevision?: number;
  version: number;
}

// AnnotationEvent is the additive grove.sync.v1 annotation broadcast. It carries
// no revision or snapshot and never advances the confirmed content revision.
export interface AnnotationEvent {
  type: "annotation";
  kind: "comment" | "suggestion" | string;
  action: string;
  thread?: CommentThread;
  message?: CommentMessage;
  suggestion?: Suggestion;
}

// AnnotationConflictError is a CAS conflict (stale baseVersion, or an accept
// whose held command no longer rebases). It carries the current entity so the
// client can refetch without a second round trip; accept conflicts also carry
// the current document head revision.
export class AnnotationConflictError extends GroveError {
  constructor(
    message: string,
    public readonly thread?: CommentThread,
    public readonly suggestion?: Suggestion,
    public readonly revision?: number,
  ) {
    super("conflict", message);
    this.name = "AnnotationConflictError";
  }
}

export interface AnnotationClientOptions {
  documentId: string;
  baseUrl: string;
  token: string | (() => string);
  fetch?: (input: string, init?: RequestInit) => Promise<Response>;
}

export interface AcceptSuggestionResult {
  suggestion: Suggestion;
  revision: number;
  hash: string;
  snapshot: Envelope;
}

export interface AnnotationClient {
  listComments(status?: "open" | "resolved" | "all" | string): Promise<CommentThread[]>;
  createThread(input: { anchor?: Anchor | null; body: string; idempotencyKey?: string; baseRevision?: number }): Promise<CommentThread>;
  reply(threadId: string, input: { body: string; idempotencyKey?: string }): Promise<CommentThread>;
  editMessage(threadId: string, messageId: string, input: { body: string; baseVersion: number }): Promise<CommentThread>;
  deleteMessage(threadId: string, messageId: string, baseVersion: number): Promise<CommentThread>;
  resolveThread(threadId: string, baseVersion: number): Promise<CommentThread>;
  reopenThread(threadId: string, baseVersion: number): Promise<CommentThread>;
  listSuggestions(status?: "open" | "accepted" | "rejected" | "withdrawn" | "all" | string): Promise<Suggestion[]>;
  proposeSuggestion(input: { command: Command; baseRevision: number; idempotencyKey?: string }): Promise<Suggestion>;
  acceptSuggestion(suggestionId: string, baseVersion: number): Promise<AcceptSuggestionResult>;
  rejectSuggestion(suggestionId: string, baseVersion: number): Promise<Suggestion>;
  withdrawSuggestion(suggestionId: string, baseVersion: number): Promise<Suggestion>;
}

function restURL(baseUrl: string, path: string, query?: Record<string, string>): string {
  const url = new URL(baseUrl);
  if (url.protocol !== "http:" && url.protocol !== "https:")
    throw new TypeError("Annotation client requires an HTTP base URL");
  url.pathname = url.pathname.replace(/\/$/, "") + path;
  url.search = "";
  url.hash = "";
  if (query) for (const [k, v] of Object.entries(query)) if (v) url.searchParams.set(k, v);
  return url.toString();
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === "object" && !Array.isArray(value);

const isString = (value: unknown): value is string => typeof value === "string";
const isVersion = (value: unknown): value is number =>
  typeof value === "number" && Number.isSafeInteger(value) && value >= 1;

// invalidResponse marks a successful HTTP response whose body is not the
// expected entity shape (GROVE-200). It is a client-side error code, distinct
// from the server wire taxonomy, so a proxy HTML page or a wrong-shaped JSON
// body can never resolve as an empty list or a completed write.
function invalidResponse(detail: string): GroveError {
  return new GroveError("invalid_response", "The annotation server sent an invalid response: " + detail);
}

function isAnchor(value: unknown): value is Anchor {
  return isRecord(value) && isString(value.nodeId) && value.nodeId !== ""
    && typeof value.from === "number" && Number.isSafeInteger(value.from) && value.from >= 0
    && typeof value.to === "number" && Number.isSafeInteger(value.to) && value.to >= value.from;
}

// readMessage / readThread / readSuggestion check the durable entity shapes the
// Go service always marshals. They return undefined on any mismatch; optional
// fields (messages, timestamps) are checked only when present.
function readMessage(value: unknown): CommentMessage | undefined {
  if (!isRecord(value) || !isString(value.id) || !isString(value.threadId)
    || !isString(value.tenantId) || !isString(value.authorId) || !isString(value.createdAt)
    || !isString(value.body) || typeof value.deleted !== "boolean" || !isVersion(value.version)) return undefined;
  return value as unknown as CommentMessage;
}

function readThread(value: unknown): CommentThread | undefined {
  if (!isRecord(value) || !isString(value.id) || !isString(value.documentId)
    || !isString(value.tenantId) || !isString(value.createdBy) || !isString(value.createdAt)
    || typeof value.orphaned !== "boolean" || typeof value.resolved !== "boolean"
    || !isVersion(value.version)) return undefined;
  if (value.anchor !== null && !isAnchor(value.anchor)) return undefined;
  if (value.anchorVersion !== undefined && !isVersion(value.anchorVersion)) return undefined;
  if (value.messages !== undefined && (!Array.isArray(value.messages) || !value.messages.every(readMessage))) return undefined;
  return value as unknown as CommentThread;
}

function readSuggestion(value: unknown): Suggestion | undefined {
  if (!isRecord(value) || !isString(value.id) || !isString(value.documentId)
    || !isString(value.tenantId) || !isString(value.authorId) || !isString(value.createdAt)
    || !isString(value.status) || typeof value.orphaned !== "boolean"
    || !isVersion(value.baseRevision) || !isVersion(value.version)) return undefined;
  if (value.anchor !== null && !isAnchor(value.anchor)) return undefined;
  if (value.anchorVersion !== undefined && !isVersion(value.anchorVersion)) return undefined;
  if (!isRecord(value.command) || !isString(value.command.type)) return undefined;
  return value as unknown as Suggestion;
}

function readAcceptResult(value: unknown): AcceptSuggestionResult | undefined {
  if (!isRecord(value) || !readSuggestion(value.suggestion) || !isVersion(value.revision)
    || !isString(value.hash) || !isRecord(value.snapshot)) return undefined;
  // Reuse the document envelope validator so a returned snapshot is guaranteed
  // to load in the document API: schemaVersion, doc root, and every block rule
  // are checked exactly as apply/validate would (GROVE-200). A shallow schema
  // check let a snapshot missing schemaVersion resolve, then throw invalid_schema.
  try {
    validate(value.snapshot as unknown as Envelope);
  } catch {
    return undefined;
  }
  return value as unknown as AcceptSuggestionResult;
}

function readList<T>(value: unknown, key: string, read: (item: unknown) => T | undefined): T[] {
  if (!isRecord(value) || !Array.isArray(value[key])) throw invalidResponse(`expected a ${key} array`);
  const items: T[] = [];
  for (const item of value[key]) {
    const parsed = read(item);
    if (parsed === undefined) throw invalidResponse(`malformed ${key} entry`);
    items.push(parsed);
  }
  return items;
}

function requireEntity<T>(value: unknown, read: (v: unknown) => T | undefined, kind: string): T {
  const parsed = read(value);
  if (parsed === undefined) throw invalidResponse(`expected a ${kind}`);
  return parsed;
}

class Client implements AnnotationClient {
  readonly #documentId: string;
  readonly #baseUrl: string;
  readonly #token: string | (() => string);
  readonly #fetch: (input: string, init?: RequestInit) => Promise<Response>;

  constructor(options: AnnotationClientOptions) {
    this.#documentId = options.documentId;
    this.#baseUrl = options.baseUrl;
    this.#token = options.token;
    this.#fetch = options.fetch ?? ((input, init) => globalThis.fetch(input, init));
  }

  async #request(method: string, path: string, body?: unknown, query?: Record<string, string>): Promise<unknown> {
    const token = typeof this.#token === "string" ? this.#token : this.#token();
    const url = restURL(this.#baseUrl, "/v1/documents/" + encodeURIComponent(this.#documentId) + path, query);
    const response = await this.#fetch(url, {
      method,
      headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const text = await response.text();
    let json: unknown;
    try {
      json = text ? JSON.parse(text) : undefined;
    } catch {
      json = undefined;
    }
    if (!response.ok) {
      // Error bodies stay lenient: a conflict must keep its current entity and
      // head revision even when an intermediary rewrote part of the payload.
      const record = isRecord(json) ? json : undefined;
      const error = isRecord(record?.error) ? record.error : undefined;
      const code = isString(error?.code) ? error.code : "internal";
      const message = isString(error?.message) ? error.message : response.statusText || "annotation request failed";
      if (code === "conflict") {
        throw new AnnotationConflictError(
          message,
          readThread(record?.thread),
          readSuggestion(record?.suggestion),
          typeof record?.revision === "number" ? record.revision : undefined,
        );
      }
      throw new GroveError(code, message);
    }
    // A successful response must carry a JSON body; shape checks happen per
    // route so an HTML fallback page or wrong-shaped JSON never looks like a
    // completed read or write (GROVE-200).
    if (json === undefined) throw invalidResponse("expected a JSON body");
    return json;
  }

  async listComments(status?: string): Promise<CommentThread[]> {
    const json = await this.#request("GET", "/comments", undefined, status ? { status } : undefined);
    return readList(json, "threads", readThread);
  }

  async createThread(input: { anchor?: Anchor | null; body: string; idempotencyKey?: string; baseRevision?: number }): Promise<CommentThread> {
    const json = await this.#request("POST", "/comments", {
      anchor: input.anchor ?? null,
      body: input.body,
      ...(input.idempotencyKey ? { idempotencyKey: input.idempotencyKey } : {}),
      ...(input.baseRevision ? { baseRevision: input.baseRevision } : {}),
    });
    return requireEntity(json, readThread, "comment thread");
  }

  async reply(threadId: string, input: { body: string; idempotencyKey?: string }): Promise<CommentThread> {
    const json = await this.#request("POST", `/comments/${encodeURIComponent(threadId)}/messages`, {
      body: input.body,
      ...(input.idempotencyKey ? { idempotencyKey: input.idempotencyKey } : {}),
    });
    return requireEntity(json, readThread, "comment thread");
  }

  async editMessage(threadId: string, messageId: string, input: { body: string; baseVersion: number }): Promise<CommentThread> {
    const json = await this.#request("PATCH", `/comments/${encodeURIComponent(threadId)}/messages/${encodeURIComponent(messageId)}`, {
      body: input.body,
      baseVersion: input.baseVersion,
    });
    return requireEntity(json, readThread, "comment thread");
  }

  async deleteMessage(threadId: string, messageId: string, baseVersion: number): Promise<CommentThread> {
    const json = await this.#request("DELETE", `/comments/${encodeURIComponent(threadId)}/messages/${encodeURIComponent(messageId)}`, { baseVersion });
    return requireEntity(json, readThread, "comment thread");
  }

  async resolveThread(threadId: string, baseVersion: number): Promise<CommentThread> {
    const json = await this.#request("POST", `/comments/${encodeURIComponent(threadId)}/resolve`, { baseVersion });
    return requireEntity(json, readThread, "comment thread");
  }

  async reopenThread(threadId: string, baseVersion: number): Promise<CommentThread> {
    const json = await this.#request("POST", `/comments/${encodeURIComponent(threadId)}/reopen`, { baseVersion });
    return requireEntity(json, readThread, "comment thread");
  }

  async listSuggestions(status?: string): Promise<Suggestion[]> {
    const json = await this.#request("GET", "/suggestions", undefined, status ? { status } : undefined);
    return readList(json, "suggestions", readSuggestion);
  }

  async proposeSuggestion(input: { command: Command; baseRevision: number; idempotencyKey?: string }): Promise<Suggestion> {
    const json = await this.#request("POST", "/suggestions", {
      command: input.command,
      baseRevision: input.baseRevision,
      ...(input.idempotencyKey ? { idempotencyKey: input.idempotencyKey } : {}),
    });
    return requireEntity(json, readSuggestion, "suggestion");
  }

  async acceptSuggestion(suggestionId: string, baseVersion: number): Promise<AcceptSuggestionResult> {
    const json = await this.#request("POST", `/suggestions/${encodeURIComponent(suggestionId)}/accept`, { baseVersion });
    return requireEntity(json, readAcceptResult, "suggestion acceptance result");
  }

  async rejectSuggestion(suggestionId: string, baseVersion: number): Promise<Suggestion> {
    const json = await this.#request("POST", `/suggestions/${encodeURIComponent(suggestionId)}/reject`, { baseVersion });
    return requireEntity(json, readSuggestion, "suggestion");
  }

  async withdrawSuggestion(suggestionId: string, baseVersion: number): Promise<Suggestion> {
    const json = await this.#request("POST", `/suggestions/${encodeURIComponent(suggestionId)}/withdraw`, { baseVersion });
    return requireEntity(json, readSuggestion, "suggestion");
  }
}

export function createAnnotationClient(options: AnnotationClientOptions): AnnotationClient {
  return new Client(options);
}

// retryOnConflict retries a CAS mutation against the fresh version carried by a
// conflict response. versionOf extracts the current entity version from the
// conflict (e.g. err.thread?.version, err.suggestion?.version, or a message
// version inside err.thread.messages). It stops when attempts run out, the
// conflict carries no fresh version, or the version made no progress, so a
// persistent conflict surfaces to the caller rather than looping.
export async function retryOnConflict<T>(
  attempt: (baseVersion: number) => Promise<T>,
  initialVersion: number,
  versionOf: (err: AnnotationConflictError) => number | undefined,
  maxAttempts = 3,
): Promise<T> {
  let version = initialVersion;
  for (let n = 0; ; n++) {
    try {
      return await attempt(version);
    } catch (e) {
      if (!(e instanceof AnnotationConflictError) || n + 1 >= maxAttempts) throw e;
      const next = versionOf(e);
      if (next === undefined || next === version) throw e;
      version = next;
    }
  }
}
