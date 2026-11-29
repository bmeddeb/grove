// Application session: workbook load, current-user context, and intent-only
// persistence against the Go workbook command contract. Local edits are applied
// optimistically by the conforming core, queued as Grove commands, coalesced, and
// submitted one at a time: at most one request is in flight, newer edits stay
// pending and are submitted against the last accepted revision. A stale base
// revision triggers refetch-and-reset; an accepted authoritative snapshot replaces
// divergent optimistic state. The optimistic-sync plumbing is intentionally thin
// so a collaboration layer (GROVE-96) can extend it without reworking the grid.
import { createGroveGrid, GroveGrid } from "./grid.js";
import { apply, canonicalJSON, type Command, type Envelope } from "./workbook.js";

export interface GroveUser {
  id: string;
  displayName?: string;
}

export type SubmitResult =
  | { status: "accepted"; revision: number; snapshot?: Envelope; hash?: string; replayed?: boolean }
  | { status: "conflict" };

export interface GroveTransport {
  load(workbookId: string): Promise<{ envelope: Envelope; revision: number }>;
  submit(workbookId: string, baseRevision: number, idempotencyKey: string, command: Command): Promise<SubmitResult>;
}

export type SessionStatus = "pending" | "confirmed" | "conflict";

export interface SessionState {
  status: SessionStatus;
  revision: number;
}

export interface SessionOptions {
  workbookId: string;
  transport: GroveTransport;
  user: GroveUser;
  element?: HTMLElement;
  saveDelayMs?: number;
  onState?: (state: SessionState) => void;
}

export interface WorkbookSession {
  grid: GroveGrid;
  user: GroveUser;
  state: SessionState;
  flush: () => Promise<void>;
  destroy: () => void;
}

// coalesce merges consecutive setCell commands aimed at the same cell into one
// carrying the latest value, so a burst of edits becomes a single intent.
export function coalesceCommands(cmds: Command[]): Command[] {
  const out: Command[] = [];
  for (const cmd of cmds) {
    const last = out[out.length - 1];
    if (
      last &&
      last.type === "workbook.setCell" &&
      cmd.type === "workbook.setCell" &&
      last.target.sheetId === cmd.target.sheetId &&
      last.target.row === cmd.target.row &&
      last.target.col === cmd.target.col
    ) {
      last.value = cmd.value;
      continue;
    }
    out.push({ ...cmd, target: { ...cmd.target } });
  }
  return out;
}

export async function createWorkbookSession(opts: SessionOptions): Promise<WorkbookSession> {
  const initial = await opts.transport.load(opts.workbookId);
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

  const reconcile = (snapshot: Envelope) => {
    let expected = snapshot;
    try {
      for (const cmd of queue) expected = apply(expected, cmd);
    } catch {
      queue = [];
      expected = snapshot;
    }
    if (canonicalJSON(grid.getEnvelope()) !== canonicalJSON(expected)) grid.reset(expected);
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
        const result = await opts.transport.submit(opts.workbookId, base, key, command);
        if (destroyed) return;
        if (result.status === "accepted") {
          unacknowledged = null;
          baseRevision = result.revision;
          if (result.snapshot) reconcile(result.snapshot);
          setState({ status: queue.length ? "pending" : "confirmed", revision: baseRevision });
        } else {
          const head = await opts.transport.load(opts.workbookId);
          if (destroyed) return;
          unacknowledged = null;
          baseRevision = head.revision;
          queue = [];
          grid.reset(head.envelope);
          setState({ status: "conflict", revision: baseRevision });
        }
      } catch {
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
    queue.push(cmd);
    setState({ status: "pending", revision: baseRevision });
    if (timer) clearTimeout(timer);
    timer = setTimeout(() => {
      timer = null;
      void drain();
    }, opts.saveDelayMs ?? 300);
  };

  const submitCommand = (cmd: Command): Envelope => {
    const result = apply(grid.getEnvelope(), cmd);
    enqueue(cmd);
    return result;
  };

  const grid = createGroveGrid({
    workbook: initial.envelope,
    element: opts.element,
    submitCommand,
  });

  return {
    grid,
    user: opts.user,
    get state() {
      return state;
    },
    flush: async () => {
      if (timer) {
        clearTimeout(timer);
        timer = null;
      }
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
      grid.destroy();
    },
  };
}