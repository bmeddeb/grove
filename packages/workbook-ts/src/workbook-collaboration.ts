import { apply, canonicalJSON, findSheet, GroveError, type Command, type Envelope } from "./workbook.js";
import {
  readWorkbookSyncMessage,
  validWorkbookSelection,
  workbookSyncProtocol,
  workbookSyncURL,
  type WorkbookRangeSelection,
  type WorkbookSocket,
  type WorkbookSyncIncoming,
  type WorkbookSyncPeer,
  type WorkbookSyncProblem,
  type WorkbookSyncRevision,
  type WorkbookSyncSubmission,
} from "./workbook-sync.js";

export type { WorkbookRangeSelection, WorkbookSocket, WorkbookSyncPeer, WorkbookSyncProblem, WorkbookSyncRevision } from "./workbook-sync.js";

export interface WorkbookCollaborationPending {
  key: string;
  command: Command;
  status: "queued" | "in-flight" | "conflict";
  error?: WorkbookSyncProblem;
}

export interface WorkbookCollaborationState {
  connection: "connecting" | "connected" | "offline" | "closed";
  confirmed: WorkbookSyncRevision | null;
  optimistic: Envelope | null;
  pending: readonly WorkbookCollaborationPending[];
  peers: readonly WorkbookSyncPeer[];
  draft: Envelope | null;
  error?: WorkbookSyncProblem;
}

export interface WorkbookCollaborationOptions {
  workbookId: string;
  baseUrl: string;
  token: string | (() => string);
  socketFactory?: (url: string, protocols: string[]) => WorkbookSocket;
  reconnectDelayMs?: number;
  ackTimeoutMs?: number;
  schedule?: (callback: () => void, delayMs: number) => () => void;
  createKey?: () => string;
}

export interface WorkbookCollaborationSession {
  /** Snapshots and peer state are immutable inputs to the host's rendering. */
  readonly state: WorkbookCollaborationState;
  subscribe(listener: (state: WorkbookCollaborationState) => void): () => void;
  submit(command: Command): string;
  setSelection(selection: WorkbookRangeSelection | null): void;
  retry(key: string, command: Command): string;
  discard(key: string): void;
  reconnect(): void;
  destroy(): void;
}

interface Pending {
  key: string;
  command: Command;
  basis: string;
  request?: string;
  error?: WorkbookSyncProblem;
}

const maxFrameBytes = 256 << 10;
const socketOpen = 1;
const transientErrors = new Set(["internal", "unavailable", "busy", "rate_limited"]);
const terminalErrors = new Set(["unauthenticated", "permission_denied", "not_found"]);
const cellCommands = new Set(["workbook.setCell", "workbook.clearCell", "workbook.setRange", "workbook.clearRange"]);

function defaultSchedule(callback: () => void, delayMs: number): () => void {
  const timer = setTimeout(callback, delayMs);
  return () => clearTimeout(timer);
}

function defaultKey(): string {
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, "0")).join("");
}

// A queued edit without a confirmed base cannot infer row/column shifts from
// two snapshots. Only promote it when its basis matches a known revision.
// A prepared request always retains its base for the server's ordered rebase.
function editBasis(command: Command, env: Envelope): string {
  const sheet = command.target?.sheetId ? findSheet(env, command.target.sheetId) : null;
  if (cellCommands.has(command.type)) return canonicalJSON(sheet?.cells ?? null);
  if (command.type === "workbook.renameSheet") return canonicalJSON(sheet?.name ?? null);
  return canonicalJSON(env.content);
}

function requestFor(item: Pending, baseRevision: number): string {
  const message: WorkbookSyncSubmission = { type: "submit", key: item.key, baseRevision, command: item.command };
  const serialized = JSON.stringify(message);
  if (new TextEncoder().encode(serialized).length > maxFrameBytes) {
    throw new GroveError("payload_too_large", "The workbook edit exceeds the collaboration message limit");
  }
  return serialized;
}

class Session implements WorkbookCollaborationSession {
  readonly #url: string;
  readonly #schedule: NonNullable<WorkbookCollaborationOptions["schedule"]>;
  readonly #createKey: () => string;
  readonly #listeners = new Set<(state: WorkbookCollaborationState) => void>();
  readonly #queue: Pending[] = [];
  #connection: WorkbookCollaborationState["connection"] = "connecting";
  #confirmed: WorkbookSyncRevision | null = null;
  #optimistic: Envelope | null = null;
  #draft: Envelope | null = null;
  #selection: WorkbookRangeSelection | null = null;
  #peers: readonly WorkbookSyncPeer[] = [];
  #socket?: WorkbookSocket;
  #problem?: WorkbookSyncProblem;
  #sentKey?: string;
  #cancelWatchdog?: () => void;
  #cancelReconnect?: () => void;
  #reconnectAttempts = 0;
  #destroyed = false;

  constructor(private readonly options: WorkbookCollaborationOptions) {
    this.#url = workbookSyncURL(options.baseUrl, options.workbookId);
    this.#schedule = options.schedule ?? defaultSchedule;
    this.#createKey = options.createKey ?? defaultKey;
    this.#connect();
  }

  get state(): WorkbookCollaborationState {
    return {
      connection: this.#connection,
      confirmed: this.#confirmed,
      optimistic: this.#optimistic,
      pending: this.#queue.map(({ key, command, error }) => ({
        key, command: structuredClone(command), error,
        status: error ? "conflict" : key === this.#sentKey ? "in-flight" : "queued",
      })),
      peers: this.#peers,
      draft: this.#draft,
      error: this.#queue.find((item) => item.error)?.error ?? this.#problem,
    };
  }

  subscribe(listener: (state: WorkbookCollaborationState) => void): () => void {
    this.#listeners.add(listener);
    listener(this.state);
    return () => this.#listeners.delete(listener);
  }

  submit(command: Command): string {
    this.#requireOpen();
    if (!this.#confirmed || !this.#optimistic) {
      throw new GroveError("not_ready", "Wait for the initial workbook snapshot");
    }
    if (this.#queue.some((item) => item.error)) {
      throw new GroveError("conflict", "Resolve the pending conflict before editing");
    }
    const item = this.#makePending(command, this.#optimistic);
    const result = apply(this.#optimistic, item.command);
    const request = requestFor(item, this.#confirmed.revision);
    if (this.#queue.length === 0) item.request = request;
    this.#queue.push(item);
    this.#optimistic = result;
    this.#sendNext();
    this.#notify();
    return item.key;
  }

  setSelection(selection: WorkbookRangeSelection | null): void {
    this.#requireOpen();
    if (selection !== null && !validWorkbookSelection(selection)) {
      throw new GroveError("invalid_offset", "Invalid workbook presence selection");
    }
    if (canonicalJSON(selection) === canonicalJSON(this.#selection)) return;
    this.#selection = selection && { ...selection };
    this.#sendPresence();
  }

  retry(key: string, command: Command): string {
    const head = this.#requireConflict(key);
    const item = this.#makePending(command, head.snapshot);
    const result = apply(head.snapshot, item.command);
    item.request = requestFor(item, head.revision);
    this.#queue[0] = item;
    this.#project(result, 1);
    this.#sendNext();
    this.#notify();
    return item.key;
  }

  discard(key: string): void {
    const head = this.#requireConflict(key);
    this.#queue.shift();
    this.#project(head.snapshot);
    this.#sendNext();
    this.#notify();
  }

  reconnect(): void {
    this.#requireOpen();
    this.#cancelReconnect?.();
    this.#cancelReconnect = undefined;
    this.#reconnectAttempts = 0;
    this.#closeSocket();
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
  }

  #requireOpen(): void {
    if (this.#destroyed) throw new GroveError("closed", "The collaboration session is closed");
  }

  #requireConflict(key: string): WorkbookSyncRevision {
    this.#requireOpen();
    if (!this.#confirmed || this.#queue[0]?.key !== key || !this.#queue[0].error) {
      throw new GroveError("invalid_command", "Resolve the first conflicting edit in the queue");
    }
    return this.#confirmed;
  }

  #makePending(command: Command, env: Envelope): Pending {
    const key = this.#createKey();
    if (!key.trim() || key.includes("\0") || new TextEncoder().encode(key).length > 128
      || this.#queue.some((item) => item.key === key)) {
      throw new GroveError("invalid_command", "Workbook collaboration requires a unique, valid retry key");
    }
    return { key, command: structuredClone(command), basis: editBasis(command, env) };
  }

  #notify(): void {
    if (!this.#listeners.size) return;
    const state = this.state;
    for (const listener of [...this.#listeners]) listener(state);
  }

  #project(base: Envelope, start = 0): void {
    let current = base;
    for (let index = start; index < this.#queue.length; index++) {
      const item = this.#queue[index];
      if (item.error) break;
      try {
        if (item.basis !== editBasis(item.command, current)) {
          throw new GroveError("conflict", "The workbook changed around this pending edit");
        }
        const next = apply(current, item.command);
        if (index === 0 && !item.request && this.#confirmed) {
          item.request = requestFor(item, this.#confirmed.revision);
        }
        current = next;
      } catch (cause) {
        item.error = {
          code: cause instanceof GroveError ? cause.code : "conflict",
          message: cause instanceof Error ? cause.message : "Review the pending workbook edit",
        };
        break;
      }
    }
    this.#draft = this.#queue.some((item) => item.error) ? this.#draft ?? this.#optimistic : null;
    this.#optimistic = current;
  }

  #connect(): void {
    if (this.#destroyed) return;
    this.#connection = "connecting";
    let socket: WorkbookSocket;
    try {
      const token = typeof this.options.token === "string" ? this.options.token : this.options.token();
      const factory = this.options.socketFactory ?? ((url, protocols) => new WebSocket(url, protocols));
      socket = factory(this.#url, [workbookSyncProtocol, "grove.auth." + token]);
    } catch {
      this.#problem = { code: "connection_failed", message: "Unable to open the workbook connection" };
      this.#connection = "offline";
      this.#queueReconnect();
      return;
    }
    this.#socket = socket;
    socket.addEventListener("message", (event) => {
      if (socket !== this.#socket) return;
      const message = readWorkbookSyncMessage((event as MessageEvent<unknown>).data);
      if (message) this.#receive(message);
      else {
        this.#problem = { code: "invalid_message", message: "The workbook server sent an invalid message" };
        this.#notify();
      }
    });
    socket.addEventListener("close", () => this.#disconnected(socket));
    socket.addEventListener("error", () => this.#disconnected(socket));
    this.#watch(socket);
  }

  #watch(socket: WorkbookSocket): void {
    this.#cancelWatchdog?.();
    this.#cancelWatchdog = this.#schedule(() => this.#disconnected(socket), this.options.ackTimeoutMs ?? 15_000);
  }

  #clearWatch(): void {
    this.#cancelWatchdog?.();
    this.#cancelWatchdog = undefined;
    this.#sentKey = undefined;
  }

  #closeSocket(): void {
    const socket = this.#socket;
    this.#socket = undefined;
    this.#clearWatch();
    this.#peers = [];
    socket?.close();
  }

  #disconnected(socket: WorkbookSocket): void {
    if (this.#socket !== socket || this.#destroyed) return;
    this.#closeSocket();
    this.#connection = "offline";
    this.#queueReconnect();
    this.#notify();
  }

  #queueReconnect(): void {
    if (this.#cancelReconnect || this.#destroyed) return;
    const delay = Math.min(30_000, (this.options.reconnectDelayMs ?? 250) * 2 ** this.#reconnectAttempts);
    this.#reconnectAttempts = Math.min(16, this.#reconnectAttempts + 1);
    this.#cancelReconnect = this.#schedule(() => {
      this.#cancelReconnect = undefined;
      this.#connect();
      this.#notify();
    }, delay);
  }

  #send(socket: WorkbookSocket, data: string): void {
    try {
      socket.send(data);
    } catch {
      this.#disconnected(socket);
    }
  }

  #sendPresence(): void {
    if (this.#connection === "connected" && this.#socket?.readyState === socketOpen) {
      this.#send(this.#socket, JSON.stringify({ type: "presence", selection: this.#selection }));
    }
  }

  #sendNext(): void {
    const socket = this.#socket;
    const item = this.#queue[0];
    if (this.#connection !== "connected" || socket?.readyState !== socketOpen || this.#sentKey
      || !item?.request || item.error) return;
    this.#sentKey = item.key;
    this.#watch(socket);
    this.#send(socket, item.request);
  }

  #acceptHead(head: WorkbookSyncRevision): void {
    if (!this.#confirmed || head.revision > this.#confirmed.revision) {
      this.#confirmed = { revision: head.revision, snapshot: head.snapshot };
    }
  }

  #afterAck(ack: WorkbookSyncRevision): void {
    this.#acceptHead(ack);
    const head = this.#confirmed!;
    const next = this.#queue[0];
    if (next && !next.error && head.revision > ack.revision) {
      // Preserve the last known base of the next intent. Only the server has
      // the intervening operations to decide whether it can be moved safely.
      if (next.basis === editBasis(next.command, ack.snapshot)) {
        try {
          next.request = requestFor(next, ack.revision);
          return;
        } catch (error) {
          next.error = { code: "payload_too_large", message: (error as Error).message };
        }
      } else {
        next.error = { code: "conflict", message: "The workbook changed around this pending edit" };
      }
    }
    this.#project(head.snapshot);
  }

  #receive(message: WorkbookSyncIncoming): void {
    switch (message.type) {
      case "snapshot": {
        this.#acceptHead(message);
        const first = this.#connection !== "connected";
        if (first) this.#clearWatch();
        this.#connection = "connected";
        this.#reconnectAttempts = 0;
        this.#problem = undefined;
        if (!this.#queue[0]?.request || this.#queue[0].error) this.#project(this.#confirmed!.snapshot);
        if (first && this.#selection) this.#sendPresence();
        break;
      }
      case "ack":
        if (message.key !== this.#sentKey || this.#queue[0]?.key !== message.key) return;
        this.#clearWatch();
        this.#queue.shift();
        this.#problem = undefined;
        this.#afterAck(message);
        break;
      case "presence":
        this.#peers = message.peers;
        break;
      case "error": {
        const problem = { code: message.code, message: message.message };
        if (!message.key) {
          this.#problem = problem;
          if (terminalErrors.has(problem.code)) {
            this.#closeSocket();
            this.#connection = "closed";
          }
          break;
        }
        const item = this.#queue[0];
        if (!item || item.key !== message.key || this.#sentKey !== message.key) return;
        if (message.head) this.#acceptHead(message.head);
        this.#clearWatch();
        if (transientErrors.has(problem.code) && this.#socket) {
          this.#problem = problem;
          this.#disconnected(this.#socket);
          return;
        }
        item.error = problem;
        if (this.#confirmed) this.#project(this.#confirmed.snapshot);
        break;
      }
    }
    this.#sendNext();
    this.#notify();
  }
}

export function createWorkbookCollaborationSession(options: WorkbookCollaborationOptions): WorkbookCollaborationSession {
  return new Session(options);
}
