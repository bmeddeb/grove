import { SCHEMA_NAME, SCHEMA_VERSION, validValue, type Command, type Envelope } from "./workbook.js";

export const workbookSyncProtocol = "grove.sync.v1";

export interface WorkbookRangeSelection {
  sheetId: string;
  row: number;
  col: number;
  toRow: number;
  toCol: number;
}

export interface WorkbookSyncRevision {
  revision: number;
  snapshot: Envelope;
}

export interface WorkbookSyncPeer {
  id: string;
  principalId: string;
  selection: WorkbookRangeSelection | null;
}

export interface WorkbookSyncProblem {
  code: string;
  message: string;
}

export interface WorkbookSocket {
  readonly readyState: number;
  send(data: string): void;
  close(): void;
  addEventListener(type: string, listener: (event: Event) => void): void;
}

export type WorkbookSyncIncoming =
  | ({ type: "snapshot" } & WorkbookSyncRevision)
  | ({ type: "ack"; key: string; hash: string; replayed?: boolean } & WorkbookSyncRevision)
  | ({ type: "error"; key?: string; head?: WorkbookSyncRevision } & WorkbookSyncProblem)
  | { type: "presence"; peers: WorkbookSyncPeer[] };

export interface WorkbookSyncSubmission {
  type: "submit";
  key: string;
  baseRevision: number;
  command: Command;
}

export function workbookSyncURL(baseUrl: string, workbookId: string): string {
  const url = new URL(baseUrl);
  if (url.protocol === "https:") url.protocol = "wss:";
  if (url.protocol === "http:") url.protocol = "ws:";
  if (url.protocol !== "ws:" && url.protocol !== "wss:") {
    throw new TypeError("Workbook sync requires an HTTP or WebSocket base URL");
  }
  if (url.username || url.password) {
    throw new TypeError("Workbook sync base URLs cannot contain credentials");
  }
  // URL resolves dot segments even when percent-encoded.
  if (workbookId === "" || workbookId === "." || workbookId === "..") {
    throw new TypeError("Workbook sync requires a workbook ID");
  }
  url.pathname = url.pathname.replace(/\/$/, "") + "/v1/workbooks/" + encodeURIComponent(workbookId) + "/sync";
  url.search = "";
  url.hash = "";
  return url.toString();
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function isCoordinate(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

export function validWorkbookSelection(value: unknown): value is WorkbookRangeSelection {
  if (!isRecord(value)) return false;
  const { sheetId, row, col, toRow, toCol } = value;
  return typeof sheetId === "string" && sheetId !== ""
    && isCoordinate(row) && isCoordinate(col) && isCoordinate(toRow) && isCoordinate(toCol)
    && toRow >= row && toCol >= col;
}

function isPeer(value: unknown): value is WorkbookSyncPeer {
  return isRecord(value) && typeof value.id === "string" && value.id !== ""
    && typeof value.principalId === "string" && value.principalId !== ""
    && (value.selection === null || validWorkbookSelection(value.selection));
}

function hasOrderedCells(cells: unknown[]): boolean {
  let previousRow = -1;
  let previousCol = -1;
  for (const cell of cells) {
    if (!isRecord(cell) || !isCoordinate(cell.row) || !isCoordinate(cell.col)
      || !Object.hasOwn(cell, "value") || !validValue(cell.value)
      || (cell.formula !== undefined && typeof cell.formula !== "string")) {
      return false;
    }
    if (cell.row < previousRow || (cell.row === previousRow && cell.col <= previousCol)) return false;
    previousRow = cell.row;
    previousCol = cell.col;
  }
  return true;
}

function isSnapshot(value: unknown): value is Envelope {
  if (!isRecord(value) || value.schema !== SCHEMA_NAME || value.schemaVersion !== SCHEMA_VERSION
    || (value.metadata !== undefined && !isRecord(value.metadata))
    || !isRecord(value.content) || !Array.isArray(value.content.sheets) || value.content.sheets.length === 0) return false;
  // Keep formula text and computed values from the authoritative server. The
  // local evaluator can support a different set of formulas.
  const sheetIds = new Set<string>();
  for (const sheet of value.content.sheets) {
    if (!isRecord(sheet) || typeof sheet.id !== "string" || sheet.id === "" || sheetIds.has(sheet.id)
      || typeof sheet.name !== "string" || sheet.name === "" || !Array.isArray(sheet.cells) || !hasOrderedCells(sheet.cells)) {
      return false;
    }
    sheetIds.add(sheet.id);
  }
  return true;
}

function readRevision(value: Record<string, unknown>): WorkbookSyncRevision | undefined {
  const { revision, snapshot } = value;
  if (isCoordinate(revision) && revision > 0 && isSnapshot(snapshot)) return { revision, snapshot };
  return undefined;
}

/** Decode one text frame from the Go workbook sync endpoint. */
export function readWorkbookSyncMessage(data: unknown): WorkbookSyncIncoming | undefined {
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
      const head = readRevision(value);
      return head && { type: "snapshot", ...head };
    }
    case "ack": {
      const { key, hash, replayed } = value;
      if (typeof key !== "string" || key === "" || typeof hash !== "string" || hash === ""
        || (replayed !== undefined && typeof replayed !== "boolean")) return undefined;
      const head = readRevision(value);
      if (!head) return undefined;
      return { type: "ack", ...head, key, hash, ...(replayed !== undefined && { replayed }) };
    }
    case "error": {
      const { code, message, key } = value;
      if (typeof code !== "string" || code === "" || typeof message !== "string"
        || (key !== undefined && typeof key !== "string")) return undefined;
      const head = readRevision(value);
      if (!head && (value.revision !== undefined || value.snapshot !== undefined)) return undefined;
      return { type: "error", code, message, ...(key !== undefined && { key }), ...(head && { head }) };
    }
    case "presence":
      if (Array.isArray(value.peers) && value.peers.every(isPeer)) return { type: "presence", peers: value.peers };
  }
  return undefined;
}
