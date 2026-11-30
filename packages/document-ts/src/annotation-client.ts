// Annotation REST client for Grove comments and suggestions (GROVE-41 S5).
// It mirrors the Go service wire contract (core/service/annotation_http.go):
// every mutation returns the full entity at its new version; creates accept an
// optional idempotency key that replays the stored outcome; CAS mutations carry
// baseVersion and fail with "conflict" carrying the current entity so the client
// can refetch and retry. Annotations are separate durable entities — they never
// advance the content revision or change the content hash.
import { GroveError, type Command, type Envelope } from "./document.js";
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
  createThread(input: { anchor?: Anchor | null; body: string; idempotencyKey?: string }): Promise<CommentThread>;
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

  async #request(method: string, path: string, body?: unknown, query?: Record<string, string>): Promise<any> {
    const token = typeof this.#token === "string" ? this.#token : this.#token();
    const url = restURL(this.#baseUrl, "/v1/documents/" + encodeURIComponent(this.#documentId) + path, query);
    const response = await this.#fetch(url, {
      method,
      headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const text = await response.text();
    let json: any;
    try {
      json = text ? JSON.parse(text) : undefined;
    } catch {
      json = undefined;
    }
    if (!response.ok) {
      const error = isRecord(json?.error) ? json.error : undefined;
      const code = typeof error?.code === "string" ? error.code : "internal";
      const message = typeof error?.message === "string" ? error.message : response.statusText || "annotation request failed";
      if (code === "conflict") {
        throw new AnnotationConflictError(
          message,
          isRecord(json?.thread) ? (json.thread as CommentThread) : undefined,
          isRecord(json?.suggestion) ? (json.suggestion as Suggestion) : undefined,
          typeof json?.revision === "number" ? json.revision : undefined,
        );
      }
      throw new GroveError(code, message);
    }
    return json;
  }

  async listComments(status?: string): Promise<CommentThread[]> {
    const json = await this.#request("GET", "/comments", undefined, status ? { status } : undefined);
    return Array.isArray(json?.threads) ? json.threads : [];
  }

  async createThread(input: { anchor?: Anchor | null; body: string; idempotencyKey?: string }): Promise<CommentThread> {
    return this.#request("POST", "/comments", {
      anchor: input.anchor ?? null,
      body: input.body,
      ...(input.idempotencyKey ? { idempotencyKey: input.idempotencyKey } : {}),
    });
  }

  async reply(threadId: string, input: { body: string; idempotencyKey?: string }): Promise<CommentThread> {
    return this.#request("POST", `/comments/${encodeURIComponent(threadId)}/messages`, {
      body: input.body,
      ...(input.idempotencyKey ? { idempotencyKey: input.idempotencyKey } : {}),
    });
  }

  async editMessage(threadId: string, messageId: string, input: { body: string; baseVersion: number }): Promise<CommentThread> {
    return this.#request("PATCH", `/comments/${encodeURIComponent(threadId)}/messages/${encodeURIComponent(messageId)}`, {
      body: input.body,
      baseVersion: input.baseVersion,
    });
  }

  async deleteMessage(threadId: string, messageId: string, baseVersion: number): Promise<CommentThread> {
    return this.#request("DELETE", `/comments/${encodeURIComponent(threadId)}/messages/${encodeURIComponent(messageId)}`, { baseVersion });
  }

  async resolveThread(threadId: string, baseVersion: number): Promise<CommentThread> {
    return this.#request("POST", `/comments/${encodeURIComponent(threadId)}/resolve`, { baseVersion });
  }

  async reopenThread(threadId: string, baseVersion: number): Promise<CommentThread> {
    return this.#request("POST", `/comments/${encodeURIComponent(threadId)}/reopen`, { baseVersion });
  }

  async listSuggestions(status?: string): Promise<Suggestion[]> {
    const json = await this.#request("GET", "/suggestions", undefined, status ? { status } : undefined);
    return Array.isArray(json?.suggestions) ? json.suggestions : [];
  }

  async proposeSuggestion(input: { command: Command; baseRevision: number; idempotencyKey?: string }): Promise<Suggestion> {
    return this.#request("POST", "/suggestions", {
      command: input.command,
      baseRevision: input.baseRevision,
      ...(input.idempotencyKey ? { idempotencyKey: input.idempotencyKey } : {}),
    });
  }

  async acceptSuggestion(suggestionId: string, baseVersion: number): Promise<AcceptSuggestionResult> {
    return this.#request("POST", `/suggestions/${encodeURIComponent(suggestionId)}/accept`, { baseVersion });
  }

  async rejectSuggestion(suggestionId: string, baseVersion: number): Promise<Suggestion> {
    return this.#request("POST", `/suggestions/${encodeURIComponent(suggestionId)}/reject`, { baseVersion });
  }

  async withdrawSuggestion(suggestionId: string, baseVersion: number): Promise<Suggestion> {
    return this.#request("POST", `/suggestions/${encodeURIComponent(suggestionId)}/withdraw`, { baseVersion });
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