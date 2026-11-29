// Application session: document load, current-user context, and intent-only
// persistence against the Go command contract (POST /v1/documents/{id}/commands
// with baseRevision + idempotencyKey). Local edits are applied optimistically by
// the conforming core, queued as Grove commands, coalesced, and submitted one at
// a time: at most one request is in flight, newer edits stay pending and are
// submitted against the last accepted revision. A stale base revision triggers
// refetch-and-reset; an accepted authoritative snapshot replaces divergent
// optimistic state.
import { createGroveEditor, GroveEditor, type ImageAssetResolver } from "./editor.js";
import { commandFor } from "./collaborative-editor.js";
import { apply, canonicalJSON, normalize, type Command, type Envelope } from "./document.js";
import { fromPM } from "./convert.js";
import type { Transaction } from "prosemirror-state";

export interface GroveUser {
  id: string;
  displayName?: string;
}

// SubmitResult mirrors the Go service: an accepted command returns the new
// revision (and, over HTTP, the authoritative snapshot/hash); a stale
// baseRevision returns the typed "conflict" error with no head attached, so the
// client refetches.
export type SubmitResult =
  | { status: "accepted"; revision: number; snapshot?: Envelope; hash?: string; replayed?: boolean }
  | { status: "conflict" };

export interface GroveTransport {
  load(documentId: string): Promise<{ envelope: Envelope; revision: number }>;
  submit(documentId: string, baseRevision: number, idempotencyKey: string, command: Command): Promise<SubmitResult>;
  readImage?(documentId: string, assetId: string, signal: AbortSignal): Promise<Blob>;
}

export type SessionStatus = "pending" | "confirmed" | "conflict";

export interface SessionState {
  status: SessionStatus;
  revision: number;
}

export interface SessionOptions {
  documentId: string;
  transport: GroveTransport;
  user: GroveUser;
  element?: HTMLElement;
  resolveImage?: ImageAssetResolver;
  saveDelayMs?: number;
  onState?: (state: SessionState) => void;
  onUnsupportedEdit?: (draft: Envelope) => void;
}

export interface DocumentSession {
  editor: GroveEditor;
  user: GroveUser;
  state: SessionState;
  flush: () => Promise<void>;
  destroy: () => void;
}

// coalesce merges consecutive insertText commands into one when they append at
// adjacent code-point offsets in the same block, so a burst of typing becomes a
// single intent submission.
export function coalesceCommands(cmds: Command[]): Command[] {
  const out: Command[] = [];
  for (const cmd of cmds) {
    const last = out[out.length - 1];
    if (
      last &&
      last.type === "document.insertText" &&
      cmd.type === "document.insertText" &&
      last.target.nodeId === cmd.target.nodeId &&
      last.target.from === last.target.to &&
      cmd.target.from === cmd.target.to &&
      cmd.target.from === last.target.from + Array.from(last.text ?? "").length
    ) {
      last.text = (last.text ?? "") + (cmd.text ?? "");
      continue;
    }
    out.push({ ...cmd, target: { ...cmd.target } });
  }
  return out;
}

export async function createDocumentSession(opts: SessionOptions): Promise<DocumentSession> {
  const initial = await opts.transport.load(opts.documentId);
  let baseRevision = initial.revision;
  let state: SessionState = { status: "confirmed", revision: baseRevision };
  let queue: Command[] = [];
  let unacknowledged: { command: Command; base: number; key: string } | null = null;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let inFlight: Promise<void> | null = null;
  let lastError = false;
  let destroyed = false;

  const setState = (s: SessionState) => {
    state = s;
    opts.onState?.(s);
  };

  // reconcile makes the authoritative snapshot the source of truth once a
  // command is accepted: with no pending edits the editor must equal the
  // snapshot; with pending edits they are replayed on top of it.
  const reconcile = (snapshot: Envelope) => {
    let expected = snapshot;
    try {
      for (const cmd of queue) expected = apply(expected, cmd);
    } catch {
      // Pending intents no longer apply to the authoritative head: drop them
      // and reset rather than keep a divergent optimistic document.
      queue = [];
      expected = snapshot;
    }
    if (canonicalJSON(editor.getEnvelope()) !== canonicalJSON(expected)) {
      editor.reset(expected);
    }
  };

  const drain = (): Promise<void> => {
    if (inFlight) return inFlight;
    if (destroyed || (!unacknowledged && queue.length === 0)) return Promise.resolve();
    lastError = false;
    if (!unacknowledged) {
      queue = coalesceCommands(queue);
      unacknowledged = { command: queue.shift()!, base: baseRevision, key: globalThis.crypto.randomUUID() };
    }
    const { command, base, key } = unacknowledged;
    const run = Promise.resolve().then(async () => {
      try {
        if (destroyed) return;
        const result = await opts.transport.submit(opts.documentId, base, key, command);
        if (destroyed) return;
        if (result.status === "accepted") {
          unacknowledged = null;
          baseRevision = result.revision;
          if (result.snapshot) reconcile(result.snapshot);
          if (command.type === "document.insertImage" && command.assetId) editor.retryImageLoad(command.assetId);
          setState({ status: queue.length ? "pending" : "confirmed", revision: baseRevision });
        } else {
          // Stale write: refetch head and reset the editor (clears undo and
          // pending intents), then notify the host.
          const head = await opts.transport.load(opts.documentId);
          if (destroyed) return;
          unacknowledged = null;
          baseRevision = head.revision;
          queue = [];
          editor.reset(head.envelope);
          setState({ status: "conflict", revision: baseRevision });
        }
      } catch {
        // A later flush retries the exact submission, including its key. Keep
        // it separate from newer edits so coalescing cannot change the intent.
        if (destroyed) return;
        lastError = true;
        setState({ status: "pending", revision: baseRevision });
      } finally {
        inFlight = null;
        if (!destroyed && !lastError && queue.length) void drain();
      }
    });
    inFlight = run;
    return run;
  };

  const enqueue = (cmd: Command) => {
    queue.push(structuredClone(cmd));
    setState({ status: "pending", revision: baseRevision });
    if (timer) clearTimeout(timer);
    timer = setTimeout(() => {
      timer = null;
      void drain();
    }, opts.saveDelayMs ?? 300);
  };

  const submitCommand = (cmd: Command): Envelope => {
    const result = apply(editor.getEnvelope(), cmd);
    enqueue(cmd);
    return result;
  };

  const submitTransaction = (tr: Transaction): Envelope | false => {
    const base = editor.getEnvelope();
    if (!tr.docChanged) return base;
    try {
      const cmd = commandFor(tr);
      const draft = fromPM(tr.doc);
      normalize(draft);
      if (cmd) {
        const result = apply(base, cmd);
        if (canonicalJSON(result.content) === canonicalJSON(draft.content)
          && canonicalJSON(result.pageSetup) === canonicalJSON(draft.pageSetup)) return submitCommand(cmd);
      }
    } catch {
      // fall through to unsupported
    }
    const draft = fromPM(tr.doc);
    normalize(draft);
    opts.onUnsupportedEdit?.(draft);
    return false;
  };

  const readImage = opts.transport.readImage?.bind(opts.transport);
  const resolveImage = opts.resolveImage ?? (readImage
    ? (assetId: string, signal: AbortSignal) => readImage(opts.documentId, assetId, signal)
    : undefined);
  const editor = createGroveEditor({
    doc: initial.envelope,
    element: opts.element,
    submitCommand,
    submitTransaction,
    resolveImage,
  });

  return {
    editor,
    user: opts.user,
    get state() {
      return state;
    },
    flush: async () => {
      if (timer) {
        clearTimeout(timer);
        timer = null;
      }
      // Wait for the in-flight request and every pending edit; drain chains
      // follow-up submissions against the accepted revision automatically. A
      // transport failure leaves the session pending for a later retry.
      while (!destroyed && (inFlight || unacknowledged || queue.length)) {
        await drain();
        if (lastError) break;
      }
    },
    destroy: () => {
      destroyed = true;
      if (timer) clearTimeout(timer);
      queue = [];
      unacknowledged = null;
      editor.destroy();
    },
  };
}
