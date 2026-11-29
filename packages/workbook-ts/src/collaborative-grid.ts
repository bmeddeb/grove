import { createGroveGrid, type GroveGrid } from "./grid.js";
import type { WorkbookCollaborationSession, WorkbookCollaborationState } from "./workbook-collaboration.js";
import type { WorkbookRangeSelection } from "./workbook-sync.js";
import type { Envelope } from "./workbook.js";

export interface CollaborativeWorkbookGridOptions {
  session: Pick<WorkbookCollaborationSession, "state" | "subscribe" | "submit" | "setSelection" | "captureCellEdit">;
  element?: HTMLElement;
  minRows?: number;
  minCols?: number;
}

export interface CollaborativeWorkbookGrid {
  readonly grid: GroveGrid | undefined;
  destroy(): void;
}

function visibleSnapshot(state: WorkbookCollaborationState): Envelope | undefined {
  return state.optimistic ?? state.confirmed?.snapshot;
}

// The grid borrows its session. It can mount before the first snapshot and can
// detach without closing the session or discarding queued commands.
export function mountCollaborativeWorkbookGrid({
  session, element, minRows, minCols,
}: CollaborativeWorkbookGridOptions): CollaborativeWorkbookGrid {
  let grid: GroveGrid | undefined;
  let lastSnapshot: Envelope | undefined;
  let lastSelection: WorkbookRangeSelection | undefined;
  let submitting = false;
  let detached = false;

  const publishSelection = () => {
    if (!grid || session.state.connection === "closed") return;
    const selected = { sheetId: grid.sheetId, ...grid.selectionRange() };
    const prev = lastSelection;
    if (prev && prev.sheetId === selected.sheetId && prev.row === selected.row && prev.col === selected.col &&
      prev.toRow === selected.toRow && prev.toCol === selected.toCol) return;
    lastSelection = selected;
    session.setSelection(selected);
  };

  const submitLocal = (submit: () => string, recordKey?: (key: string) => void) => {
    if (!grid) throw new Error("collaborative grid is detached");
    submitting = true;
    try {
      // The grid applies this response locally. Ignore the synchronous echo.
      const key = submit();
      lastSnapshot = visibleSnapshot(session.state);
      if (!lastSnapshot) throw new Error("collaboration has no workbook snapshot");
      recordKey?.(key);
      return structuredClone(lastSnapshot);
    } finally {
      submitting = false;
    }
  };

  const unsubscribe = session.subscribe((state) => {
    const snapshot = visibleSnapshot(state);
    if (detached || submitting || !snapshot || snapshot === lastSnapshot) return;
    lastSnapshot = snapshot;
    if (grid) {
      // Projection stops at the first conflict. Every edit from that point on
      // has been rolled back, even while it remains in the pending queue.
      const firstConflict = state.pending.findIndex((edit) => edit.status === "conflict");
      const projected = firstConflict < 0 ? state.pending : state.pending.slice(0, firstConflict);
      const rolledBack = firstConflict < 0 ? [] : state.pending.slice(firstConflict);
      grid.adoptSnapshot(snapshot, {
        projectedKeys: new Set(projected.map((edit) => edit.key)),
        rolledBackKeys: rolledBack.map((edit) => edit.key),
      });
      return;
    }
    grid = createGroveGrid({
      workbook: snapshot, element, minRows, minCols,
      onSelection: publishSelection,
      submitCommand(command, recordKey) {
        return submitLocal(() => session.submit(command), recordKey);
      },
      captureCellEdit() {
        const submit = session.captureCellEdit?.();
        return submit && ((command) => submitLocal(() => submit(command)));
      },
    });
    publishSelection();
  });

  return {
    get grid() { return grid; },
    destroy() {
      if (detached) return;
      detached = true;
      unsubscribe();
      grid?.destroy();
      grid = undefined;
      if (lastSelection) {
        lastSelection = undefined;
        if (session.state.connection !== "closed") session.setSelection(null);
      }
    },
  };
}
