// Application session: document load/save hooks, current-user context, coalesced
// saves, and the single-writer conflict policy (pending/confirmed indicator and
// refetch-and-reset on a stale revision). The transport is abstract so this works
// against the Phase 3 Go service or a test double.
import { createGroveEditor, GroveEditor } from "./editor.js";
import type { Envelope } from "./document.js";

export interface GroveUser {
  id: string;
  displayName?: string;
}

export type SaveResult =
  | { status: "accepted"; revision: number }
  | { status: "conflict"; head: { envelope: Envelope; revision: number } };

export interface GroveTransport {
  load(documentId: string): Promise<{ envelope: Envelope; revision: number }>;
  save(documentId: string, baseRevision: number, envelope: Envelope): Promise<SaveResult>;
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
  saveDelayMs?: number;
  onState?: (state: SessionState) => void;
}

export interface DocumentSession {
  editor: GroveEditor;
  user: GroveUser;
  state: SessionState;
  flush: () => Promise<void>;
  destroy: () => void;
}

export async function createDocumentSession(opts: SessionOptions): Promise<DocumentSession> {
  const initial = await opts.transport.load(opts.documentId);
  let baseRevision = initial.revision;
  let state: SessionState = { status: "confirmed", revision: baseRevision };
  let timer: ReturnType<typeof setTimeout> | null = null;
  let saving: Promise<void> | null = null;

  const setState = (s: SessionState) => {
    state = s;
    opts.onState?.(s);
  };

  const doSave = async (): Promise<void> => {
    const result = await opts.transport.save(opts.documentId, baseRevision, editor.getEnvelope());
    if (result.status === "accepted") {
      baseRevision = result.revision;
      setState({ status: "confirmed", revision: baseRevision });
    } else {
      // Stale write: refetch head and reset the editor (clears undo), notify host.
      baseRevision = result.head.revision;
      editor.reset(result.head.envelope);
      setState({ status: "conflict", revision: baseRevision });
    }
  };

  const scheduleSave = () => {
    setState({ status: "pending", revision: baseRevision });
    if (timer) clearTimeout(timer);
    timer = setTimeout(() => {
      timer = null;
      saving = doSave();
    }, opts.saveDelayMs ?? 300);
  };

  const editor = createGroveEditor({
    doc: initial.envelope,
    element: opts.element,
    onChange: () => scheduleSave(),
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
      if (saving) await saving;
      saving = doSave();
      await saving;
    },
    destroy: () => {
      if (timer) clearTimeout(timer);
      editor.destroy();
    },
  };
}