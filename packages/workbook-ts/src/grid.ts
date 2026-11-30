// Framework-neutral Grove grid editor over the grove.workbook@1 contract. The
// conforming workbook core is the command executor; this module renders a sheet as
// an HTML grid, handles cell/range navigation and editing, and submits intent-only
// workbook commands. It mounts into a DOM element when provided, or runs headlessly
// (state only) for tests and automation. Optimistic submission is pluggable via the
// submitCommand hook so a collaboration layer can own sync without reworking the UI.
import {
  apply,
  contentHash,
  findSheet,
  MAX_COORDINATE,
  normalize,
  type Command,
  type Envelope,
  type Sheet,
  type Cell,
} from "./workbook.js";

export interface CellPos {
  row: number;
  col: number;
}

export interface GridSelection {
  anchor: CellPos;
  focus: CellPos;
}

export interface GridDraftConflict extends CellPos {
  sheetId: string;
  text: string;
  reason: "cell_changed" | "sheet_removed";
}

interface SelectionBeforeEdit extends GridSelection {
  sheetId: string;
  active: CellPos;
}

interface OptimisticEdits {
  projectedKeys: ReadonlySet<string>;
  rolledBackKeys: readonly string[];
}

type CellEditSubmit = (command: Command) => Envelope;

export interface GroveGridOptions {
  workbook: Envelope;
  element?: HTMLElement;
  sheetId?: string;
  minRows?: number;
  minCols?: number;
  // An optimistic host can record the submission key for a structural command.
  submitCommand?: (command: Command, recordKey?: (key: string) => void) => Envelope;
  // Capture a submitter against the view where a cell edit begins.
  captureCellEdit?: () => CellEditSubmit | undefined;
  onChange?: (env: Envelope, hash: string) => void;
  onSelection?: (selection: GridSelection) => void;
}

// colName renders a zero-based column index as A1 letters (0 -> A, 26 -> AA).
export function colName(col: number): string {
  let n = col + 1;
  let s = "";
  while (n > 0) {
    const rem = (n - 1) % 26;
    s = String.fromCharCode(65 + rem) + s;
    n = Math.floor((n - 1) / 26);
  }
  return s;
}

// cellText renders the text an edit of this cell starts from: its formula when
// present, else its literal value as text. It is also the baseline for detecting
// an unchanged confirmation (GROVE-107).
function cellText(c: Cell | null | undefined): string {
  if (!c) return "";
  if (c.formula) return c.formula;
  const v = c.value;
  if (v === null || v === undefined) return "";
  if (typeof v === "boolean") return v ? "TRUE" : "FALSE";
  return String(v);
}

function sameEditValue(before: Cell | null, after: Cell | null): boolean {
  const formula = before?.formula;
  return formula === after?.formula && (formula !== undefined || before?.value === after?.value);
}

// displayValue renders a cell's computed value for the grid. Formula cells show
// their computed value (or error token); the formula itself appears in the formula
// bar and in edit mode.
export function displayValue(cell: Cell | null | undefined): string {
  if (!cell) return "";
  const v = cell.value;
  if (v === null || v === undefined) return "";
  if (typeof v === "boolean") return v ? "TRUE" : "FALSE";
  return String(v);
}

const isErrorToken = (s: string) => /^#(DIV\/0!|CYCLE!|REF!|VALUE!|NAME\?|NUM!)$/.test(s);

// parseEditInput converts raw editor text into a cell value: a "=" prefix stays a
// formula string, numeric text becomes a number, TRUE/FALSE become booleans, empty
// text clears the cell, anything else is a string.
export function parseEditInput(text: string): any {
  if (text.startsWith("=")) return text;
  if (text === "") return null;
  const t = text.trim();
  if (/^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/.test(t)) return Number(t);
  if (/^true$/i.test(t)) return true;
  if (/^false$/i.test(t)) return false;
  return text;
}

export class GroveGrid {
  private env: Envelope;
  private submitCommand?: GroveGridOptions["submitCommand"];
  private captureCellEdit?: GroveGridOptions["captureCellEdit"];
  private onChange?: GroveGridOptions["onChange"];
  private onSelection?: GroveGridOptions["onSelection"];
  private minRows: number;
  private minCols: number;
  // Top-left of the bounded render window. The grid renders a fixed viewport of
  // minRows x minCols cells and scrolls this origin to follow the active cell, so a
  // sparse workbook far from A1 never produces a dense table (GROVE-103).
  private rowOffset = 0;
  private colOffset = 0;

  sheetId: string;
  active: CellPos = { row: 0, col: 0 };
  anchor: CellPos = { row: 0, col: 0 };
  focus: CellPos = { row: 0, col: 0 };
  editing: { row: number; col: number; text: string; initial: string; original: Cell | null } | null = null;
  // editError holds the validation message for a rejected commit; the draft stays
  // open and the message renders beside the editor until corrected (GROVE-106).
  private editError: string | null = null;
  private draftConflict: GridDraftConflict | null = null;
  private blockedDraft: "inline" | "formulaBar" | null = null;
  private formulaBarDirty = false;
  private inlineDraftSubmit?: CellEditSubmit;
  private inlineDraftSawSnapshot = false;
  private formulaBarDraftSubmit?: CellEditSubmit;

  private table?: HTMLTableElement;
  private formulaBar?: HTMLInputElement;
  private tabs?: HTMLElement;
  private draftNotice?: HTMLElement;
  private root?: HTMLElement;
  private menu?: HTMLElement;
  private menuCleanup?: () => void;
  private actionError?: HTMLElement;
  private addBtn?: HTMLElement;
  private renaming: { sheetId: string; text: string; initial: string; opened: string } | null = null;
  private pendingRestore: (SelectionBeforeEdit & { hash: string }) | null = null;
  private readonly selectionBeforeEdits = new Map<string, SelectionBeforeEdit>();

  constructor(opts: GroveGridOptions) {
    // Adopt the host snapshot as authoritative: normalize for canonical form but
    // do NOT recalculate. Recomputing on mount could overwrite server-confirmed
    // formula values with divergent local results (GROVE-109). Local recalculation
    // happens only when an optimistic intent is applied.
    this.env = structuredClone(opts.workbook);
    normalize(this.env);
    this.submitCommand = opts.submitCommand;
    this.captureCellEdit = opts.captureCellEdit;
    this.onChange = opts.onChange;
    this.onSelection = opts.onSelection;
    this.minRows = opts.minRows ?? 20;
    this.minCols = opts.minCols ?? 10;
    this.sheetId = opts.sheetId ?? opts.workbook.content.sheets[0]?.id ?? "s1";
    if (opts.element) this.mount(opts.element);
  }

  // ---- state accessors ----

  getEnvelope(): Envelope {
    return this.env;
  }

  getSheet(): Sheet {
    return findSheet(this.env, this.sheetId) ?? this.env.content.sheets[0];
  }

  getSelection(): GridSelection {
    return { anchor: { ...this.anchor }, focus: { ...this.focus } };
  }

  // selectionRange returns the normalized inclusive rectangle of the selection.
  selectionRange(): { row: number; col: number; toRow: number; toCol: number } {
    return {
      row: Math.min(this.anchor.row, this.focus.row),
      col: Math.min(this.anchor.col, this.focus.col),
      toRow: Math.max(this.anchor.row, this.focus.row),
      toCol: Math.max(this.anchor.col, this.focus.col),
    };
  }

  cellAt(row: number, col: number): Cell | null {
    return this.getSheet().cells.find((c) => c.row === row && c.col === col) ?? null;
  }

  // formulaBarText shows the active cell's formula when present, else its literal
  // value as text (what an edit would start from).
  formulaBarText(): string {
    return cellText(this.cellAt(this.active.row, this.active.col));
  }

  // The formula bar is a single-line <input>, so the browser strips CR/LF from its
  // value. formulaBarProjection is the single-line text the bar can actually show for
  // the active cell; comparing the input against it (not the full text) tells whether
  // the user really edited the bar. A multiline quoted formula left untouched must
  // still submit its full original text, not the bar's newline-stripped value (GROVE-140).
  private formulaBarProjection(): string {
    return this.formulaBarText().replace(/[\r\n]/g, "");
  }

  private hasFormulaBarDraft(): boolean {
    return this.formulaBarDirty || this.blockedDraft === "formulaBar";
  }

  hash(): string {
    return contentHash(this.env);
  }

  // ---- navigation ----

  setActive(row: number, col: number, extend = false): void {
    row = Math.min(MAX_COORDINATE, Math.max(0, Math.trunc(row))) || 0;
    col = Math.min(MAX_COORDINATE, Math.max(0, Math.trunc(col))) || 0;
    this.active = { row, col };
    this.focus = { row, col };
    if (!extend) this.anchor = { row, col };
    this.editing = null;
    this.inlineDraftSubmit = undefined;
    this.blockedDraft = null;
    this.pendingRestore = null;
    this.selectionBeforeEdits.clear();
    this.notifySelection();
    this.render();
  }

  moveActive(dr: number, dc: number, extend = false): void {
    this.setActive(this.active.row + dr, this.active.col + dc, extend);
  }

  setSheet(id: string): void {
    if (!findSheet(this.env, id)) return;
    this.hideContextMenu();
    this.sheetId = id;
    this.active = { row: 0, col: 0 };
    this.anchor = { row: 0, col: 0 };
    this.focus = { row: 0, col: 0 };
    this.editing = null;
    this.inlineDraftSubmit = undefined;
    this.blockedDraft = null;
    this.pendingRestore = null;
    this.selectionBeforeEdits.clear();
    this.notifySelection();
    this.render();
  }

  // ---- editing ----

  beginEdit(initial?: string): void {
    this.startEdit(initial, this.captureCellEdit?.());
  }

  private startEdit(initial: string | undefined, submit: CellEditSubmit | undefined): void {
    if (this.blockedDraft) return;
    const original = this.cellAt(this.active.row, this.active.col);
    const text = initial !== undefined ? initial : cellText(original);
    this.editing = { row: this.active.row, col: this.active.col, text, initial: text, original };
    this.inlineDraftSubmit = submit;
    this.inlineDraftSawSnapshot = false;
    this.editError = null;
    this.render();
    this.focusEditor();
  }

  private focusEditor(): void {
    const input = this.table?.querySelector<HTMLInputElement>("input.grove-grid-editor");
    if (input) {
      input.focus();
      input.setSelectionRange(input.value.length, input.value.length);
    }
  }

  updateEdit(text: string): void {
    if (this.editing) this.editing.text = text;
    if (this.blockedDraft === "inline" && this.draftConflict) this.draftConflict.text = text;
  }

  cancelEdit(): void {
    this.editing = null;
    this.inlineDraftSubmit = undefined;
    this.editError = null;
    this.draftConflict = null;
    this.blockedDraft = null;
    this.render();
    this.root?.focus();
  }

  // commitEdit submits the edited cell as an intent command and moves down one row
  // (spreadsheet Enter behavior). Empty input clears the cell. Confirming an edit
  // that never changed preserves the stored literal value and type without running
  // type inference (GROVE-107). A rejected command keeps the draft, the active cell,
  // and the editor open with the typed error visible, and submits nothing (GROVE-106).
  commitEdit(moveDown = true): void {
    if (!this.editing || this.blockedDraft) return;
    const { row, col, text, initial, original } = this.editing;
    const unchanged = original !== null && text === initial && initial === cellText(original);
    if (!unchanged) {
      const value = parseEditInput(text);
      const cmd: Command =
        value === null
          ? { type: "workbook.clearCell", target: { sheetId: this.sheetId, row, col } }
          : { type: "workbook.setCell", target: { sheetId: this.sheetId, row, col }, value };
      try {
        this.applyCommand(cmd, undefined, this.inlineDraftSubmit);
      } catch (e) {
        this.editError = (e as Error).message;
        this.render();
        this.focusEditor();
        return;
      }
    }
    this.editing = null;
    this.inlineDraftSubmit = undefined;
    this.editError = null;
    if (moveDown) this.setActive(row + 1, col);
    else this.render();
    this.root?.focus();
  }

  // clearSelection deletes every cell in the selected rectangle (or the active cell).
  clearSelection(): void {
    const r = this.selectionRange();
    if (r.row === r.toRow && r.col === r.toCol) {
      this.apply({ type: "workbook.clearCell", target: { sheetId: this.sheetId, row: r.row, col: r.col } });
    } else {
      this.apply({
        type: "workbook.clearRange",
        target: { sheetId: this.sheetId, row: r.row, col: r.col, toRow: r.toRow, toCol: r.toCol },
      });
    }
  }

  // ---- structural & sheet commands ----
  // These wire the already-conforming core commands into the editor. Each routes
  // through apply() so the submitCommand hook (optimistic sync / collaboration)
  // owns submission, exactly like cell edits. The commands themselves are unchanged
  // and corpus-parity-tested; this layer only issues them and keeps the cursor sane.

  insertRows(at: number, count = 1): void {
    this.structure("workbook.insertRows", "row", at, count, true);
  }

  deleteRows(at: number, count = 1): void {
    this.structure("workbook.deleteRows", "row", at, count, false);
  }

  insertCols(at: number, count = 1): void {
    this.structure("workbook.insertCols", "col", at, count, true);
  }

  deleteCols(at: number, count = 1): void {
    this.structure("workbook.deleteCols", "col", at, count, false);
  }

  private structure(type: string, axis: "row" | "col", at: number, count: number, insert: boolean): void {
    const cmd: Command =
      axis === "row"
        ? { type, target: { sheetId: this.sheetId, row: at, count } }
        : { type, target: { sheetId: this.sheetId, col: at, count } };
    const before = {
      sheetId: this.sheetId,
      active: { ...this.active },
      ...this.getSelection(),
    };
    this.applyCommand(cmd, before);
    this.shiftDraft(axis, at, count, insert);
    this.inlineDraftSubmit = this.editing ? this.captureCellEdit?.() : undefined;
    this.inlineDraftSawSnapshot = false;
    this.shiftPositions(axis, at, count, insert);
    this.notifySelection();
    this.render();
  }

  // shiftDraft keeps an open inline draft on its content across a structural edit:
  // its address moves with the band, and a draft whose own row/column is deleted is
  // surfaced as an explicit conflict rather than silently dropped (GROVE-128).
  private shiftDraft(axis: "row" | "col", at: number, count: number, insert: boolean): void {
    this.editError = null;
    const ed = this.editing;
    if (!ed) return;
    const v = ed[axis];
    // Applying a local shift to the visible coordinates is safe only while
    // the open draft is still based on that view. Keep the original address
    // and text for review if a collaborator may have moved the target first.
    if (this.inlineDraftSawSnapshot || (!insert && v >= at && v < at + count)) {
      this.draftConflict = { sheetId: this.sheetId, row: ed.row, col: ed.col, text: ed.text, reason: "cell_changed" };
      this.blockedDraft = "inline";
      this.editing = null;
      return;
    }
    if (insert) {
      if (v >= at) ed[axis] = Math.min(MAX_COORDINATE, v + count);
    } else if (v >= at + count) {
      ed[axis] = v - count;
    }
  }

  // shiftPositions keeps the cursor and selection on the same logical content after
  // a structural insert/delete: indices at or after the band move with the cells,
  // and indices inside a deleted band clamp to its start.
  private shiftPositions(axis: "row" | "col", at: number, count: number, insert: boolean): void {
    const adjust = (p: CellPos) => {
      const v = p[axis];
      if (insert) {
        if (v >= at) p[axis] = Math.min(MAX_COORDINATE, v + count);
      } else if (v >= at + count) {
        p[axis] = v - count;
      } else if (v >= at) {
        p[axis] = at;
      }
    };
    adjust(this.active);
    adjust(this.anchor);
    adjust(this.focus);
  }

  // addSheet creates a sheet with a fresh stable id and a default name, then makes
  // it active. Returns the new id. An explicit name is honored when provided.
  addSheet(name?: string): string {
    const newId = this.nextSheetId();
    const sheetName = name ?? this.nextSheetName();
    this.apply({ type: "workbook.addSheet", target: {}, newId, name: sheetName });
    this.setSheet(newId);
    return newId;
  }

  removeSheet(id: string): void {
    const wasActive = id === this.sheetId;
    this.apply({ type: "workbook.removeSheet", target: { sheetId: id } });
    // apply() already switched sheetId when the active sheet was removed; reset the
    // cursor/draft onto the new active sheet so no stale selection lingers.
    if (wasActive) this.setSheet(this.sheetId);
  }

  renameSheet(id: string, name: string): void {
    this.apply({ type: "workbook.renameSheet", target: { sheetId: id }, name });
  }

  // nextSheetId mints a collision-resistant id that is never reused. A first-free
  // sequential id could hand a replacement sheet the id of a just-removed sheet,
  // letting a peer's stale draft land in the wrong sheet (GROVE-126). Random tokens
  // plus an existence check keep ids stable and unique; names stay independent.
  private nextSheetId(): string {
    const ids = new Set(this.env.content.sheets.map((s) => s.id));
    let id: string;
    do {
      id = `s_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 10)}`;
    } while (ids.has(id));
    return id;
  }

  private nextSheetName(): string {
    const names = new Set(this.env.content.sheets.map((s) => s.name));
    let n = 1;
    while (names.has(`Sheet${n}`)) n++;
    return `Sheet${n}`;
  }

  // ---- command execution ----

  apply(cmd: Command): Envelope {
    return this.applyCommand(cmd);
  }

  private applyCommand(cmd: Command, before?: SelectionBeforeEdit, submitCommand = this.submitCommand): Envelope {
    let key: string | undefined;
    const recordKey = before && ((submissionKey: string) => { key = submissionKey; });
    const result = submitCommand ? submitCommand(cmd, recordKey) : apply(this.env, cmd);
    if (before) {
      if (key !== undefined) this.selectionBeforeEdits.set(key, before);
      else this.pendingRestore = { ...before, hash: contentHash(this.env) };
    }
    this.env = result;
    if (!findSheet(this.env, this.sheetId)) {
      this.sheetId = this.env.content.sheets[0]?.id ?? this.sheetId;
      this.notifySelection();
    }
    this.onChange?.(this.env, contentHash(this.env));
    this.render();
    return this.env;
  }

  // Adopt collaborator updates without resetting the selection or replacing
  // mounted inputs. A draft whose target changed must be explicitly abandoned
  // before the same editor can submit against the updated value.
  adoptSnapshot(env: Envelope, edits?: OptimisticEdits): void {
    // An authoritative update invalidates any open structural menu: its captured
    // sheet/address may no longer be valid (GROVE-125).
    this.hideContextMenu();
    const incoming = structuredClone(env);
    normalize(incoming);
    // Restore from the first rolled-back edit that moved this selection. The
    // rejected suffix may contain multiple edits and the confirmed head may have
    // changed. Hosts without edit keys retain the exact-hash rollback behavior.
    let restore: SelectionBeforeEdit | null = null;
    if (this.pendingRestore && this.pendingRestore.hash === contentHash(incoming)) restore = this.pendingRestore;
    this.pendingRestore = null;
    if (edits) {
      for (const key of edits.rolledBackKeys) {
        const before = this.selectionBeforeEdits.get(key);
        if (before) {
          restore = before;
          break;
        }
      }
      for (const key of this.selectionBeforeEdits.keys()) {
        if (!edits.projectedKeys.has(key)) this.selectionBeforeEdits.delete(key);
      }
    }

    const bar = this.formulaBar;
    const inline = this.editing;
    if (inline && this.inlineDraftSubmit) this.inlineDraftSawSnapshot = true;
    const { row, col } = inline ?? this.active;
    const before = this.cellAt(row, col);
    const formulaDraft = !inline && bar && (this.hasFormulaBarDraft() ||
      (bar.ownerDocument.activeElement === bar && bar.value !== cellText(before).replace(/[\r\n]/g, "")));
    const text = inline?.text ?? (formulaDraft ? bar.value : undefined);

    this.env = incoming;
    if (restore && !findSheet(incoming, restore.sheetId)) restore = null;
    if (restore) {
      this.sheetId = restore.sheetId;
      this.active = restore.active;
      this.anchor = restore.anchor;
      this.focus = restore.focus;
      this.notifySelection();
    }
    const sheet = findSheet(this.env, this.sheetId);
    if (text !== undefined && (!sheet || !sameEditValue(before, this.cellAt(row, col)) ||
      (restore && (row !== this.active.row || col !== this.active.col)))) {
      this.draftConflict = { sheetId: this.sheetId, row, col, text, reason: sheet ? "cell_changed" : "sheet_removed" };
      this.blockedDraft = inline ? "inline" : "formulaBar";
    }
    if (!sheet) {
      this.setSheet(this.env.content.sheets[0].id);
      return;
    }
    if (restore && text === undefined) {
      this.render();
      return;
    }
    this.refreshTabs();
    this.refreshDraftNotice();
    if (bar && text === undefined) {
      const value = this.formulaBarText();
      if (bar.value !== value) bar.value = value;
    }
    if (!this.table) return;
    const restoredRange = restore ? this.selectionRange() : null;
    if (restoredRange) this.refreshNameBox();
    const byPos = new Map(sheet.cells.map((c) => [`${c.row},${c.col}`, c]));
    for (const td of this.table.querySelectorAll<HTMLTableCellElement>("td.grove-grid-cell")) {
      const r = Number(td.dataset.row), c = Number(td.dataset.col);
      const cell = displayValue(byPos.get(`${r},${c}`));
      td.classList.toggle("error", isErrorToken(cell));
      if (restoredRange) {
        td.classList.toggle("active", r === this.active.row && c === this.active.col);
        td.classList.toggle("selected", r >= restoredRange.row && r <= restoredRange.toRow &&
          c >= restoredRange.col && c <= restoredRange.toCol);
      }
      if (inline && r === row && c === col) continue;
      if (td.textContent !== cell) td.textContent = cell;
    }
  }

  // Returns the interrupted text and its original address until cancelEdit.
  getDraftConflict(): GridDraftConflict | null {
    return this.draftConflict && { ...this.draftConflict };
  }

  // reset replaces the workbook and clears selection/editing (conflict refetch).
  // The incoming envelope is authoritative: keep its confirmed values and hash
  // rather than recomputing formulas locally (GROVE-109).
  reset(env: Envelope): void {
    this.hideContextMenu();
    this.env = structuredClone(env);
    normalize(this.env);
    if (!findSheet(this.env, this.sheetId)) this.sheetId = this.env.content.sheets[0]?.id ?? "s1";
    this.active = { row: 0, col: 0 };
    this.anchor = { row: 0, col: 0 };
    this.focus = { row: 0, col: 0 };
    this.editing = null;
    this.inlineDraftSubmit = undefined;
    this.editError = null;
    this.draftConflict = null;
    this.blockedDraft = null;
    this.pendingRestore = null;
    this.selectionBeforeEdits.clear();
    this.notifySelection();
    this.render();
  }

  destroy(): void {
    this.hideContextMenu();
    this.root?.remove();
    this.root = undefined;
    this.table = undefined;
    this.formulaBar = undefined;
    this.tabs = undefined;
    this.draftNotice = undefined;
    this.addBtn = undefined;
    this.actionError = undefined;
    this.renaming = null;
  }

  private notifySelection(): void {
    this.onSelection?.(this.getSelection());
  }

  // ---- rendering ----

  private mount(element: HTMLElement): void {
    const doc = element.ownerDocument;
    const root = doc.createElement("div");
    root.className = "grove-grid";
    root.tabIndex = 0;

    const bar = doc.createElement("div");
    bar.className = "grove-grid-formulabar";
    const nameBox = doc.createElement("span");
    nameBox.className = "grove-grid-namebox";
    const input = doc.createElement("input");
    input.className = "grove-grid-formulainput";
    input.addEventListener("input", () => {
      const dirty = input.value !== this.formulaBarProjection();
      if (dirty && !this.formulaBarDirty) this.formulaBarDraftSubmit = this.captureCellEdit?.();
      if (!dirty) this.formulaBarDraftSubmit = undefined;
      this.formulaBarDirty = dirty;
      if (this.blockedDraft === "formulaBar" && this.draftConflict) this.draftConflict.text = input.value;
    });
    input.addEventListener("keydown", (e) => {
      // Keep every keystroke with the focused formula bar: stop propagation so the
      // grid never sees Backspace/Delete (which would clear the selection), printable
      // keys (which would hijack the draft into an inline edit), or Enter (which
      // would advance a second time). Text editing and arrows stay native (GROVE-102).
      e.stopPropagation();
      if (e.key === "Enter") {
        if (!this.blockedDraft) {
          // An untouched bar (its value still equals the single-line projection of the
          // cell text) submits the authoritative cell text via beginEdit with no initial,
          // preserving CR/LF in multiline quoted formulas; a real edit uses the input's
          // value (GROVE-140).
          const initial = input.value === this.formulaBarProjection() ? undefined : input.value;
          this.startEdit(initial, this.formulaBarDraftSubmit ?? this.captureCellEdit?.());
          this.commitEdit(true); // focuses the grid on success, keeps the editor on failure
        }
        e.preventDefault();
      } else if (e.key === "Escape") {
        this.cancelEdit();
        e.preventDefault();
      }
    });
    bar.appendChild(nameBox);
    bar.appendChild(input);

    const tabs = doc.createElement("div");
    tabs.className = "grove-grid-tabs";

    const table = doc.createElement("table");
    table.className = "grove-grid-table";

    root.appendChild(bar);
    root.appendChild(table);
    root.appendChild(tabs);
    element.appendChild(root);

    root.addEventListener("keydown", (e) => this.onKeyDown(e));

    this.root = root;
    this.table = table;
    this.formulaBar = input;
    this.tabs = tabs;
    this.render();
  }

  // viewport is the bounded number of rows/columns rendered at once. It is fixed
  // (minRows x minCols) regardless of how far the data or active cell extends.
  private viewport(): { rows: number; cols: number } {
    return { rows: this.minRows, cols: this.minCols };
  }

  // ensureVisible scrolls the render window so the active cell stays inside it,
  // keeping far sparse cells reachable while the DOM size stays bounded.
  private ensureVisible(): void {
    const { rows, cols } = this.viewport();
    if (this.active.row < this.rowOffset) this.rowOffset = this.active.row;
    else if (this.active.row >= this.rowOffset + rows) this.rowOffset = this.active.row - rows + 1;
    if (this.active.col < this.colOffset) this.colOffset = this.active.col;
    else if (this.active.col >= this.colOffset + cols) this.colOffset = this.active.col - cols + 1;
    this.rowOffset = Math.max(0, this.rowOffset);
    this.colOffset = Math.max(0, this.colOffset);
  }

  private refreshTabs(): void {
    const tabs = this.tabs;
    if (!tabs) return;
    const doc = tabs.ownerDocument;
    const sheets = this.env.content.sheets;
    if (this.renaming && !findSheet(this.env, this.renaming.sheetId)) this.renaming = null;

    // Persistent "add sheet" button, always last. Create and attach it before the
    // rebuild loop so insertBefore has a valid reference node.
    if (!this.addBtn) {
      const add = doc.createElement("button");
      add.type = "button";
      add.className = "grove-grid-tab-add";
      add.textContent = "+";
      add.setAttribute("aria-label", "Add sheet");
      const addSheet = () => {
        try {
          this.addSheet();
        } catch (err) {
          this.showActionError((err as Error).message);
        }
      };
      add.addEventListener("click", (e) => {
        e.stopPropagation();
        addSheet();
      });
      this.activateOnKey(add, addSheet);
      this.addBtn = add;
    }
    if (this.addBtn.parentNode !== tabs) tabs.appendChild(this.addBtn);

    const tabEls = Array.from(tabs.querySelectorAll<HTMLElement>(".grove-grid-tab"));
    const rebuild = tabEls.length !== sheets.length || sheets.some((s, i) => tabEls[i]?.dataset.sheetId !== s.id);
    if (rebuild) {
      for (const el of tabEls) el.remove();
      for (const s of sheets) {
        const tab = doc.createElement("div");
        tab.className = "grove-grid-tab";
        tab.dataset.sheetId = s.id;
        tab.setAttribute("role", "tab");
        tab.tabIndex = 0;
        tab.addEventListener("mousedown", (e) => {
          if ((e.target as HTMLElement).closest(".grove-grid-tab-close")) return;
          this.setSheet(s.id);
        });
        tab.addEventListener("dblclick", (e) => {
          if ((e.target as HTMLElement).closest(".grove-grid-tab-close")) return;
          this.setSheet(s.id);
          this.startRename(s.id);
        });
        tab.addEventListener("keydown", (e) => {
          if ((e.target as HTMLElement).closest(".grove-grid-tab-rename")) return;
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            e.stopPropagation();
            this.setSheet(s.id);
          } else if (e.key === "F2") {
            e.preventDefault();
            e.stopPropagation();
            this.setSheet(s.id);
            this.startRename(s.id);
          }
        });
        const label = doc.createElement("span");
        label.className = "grove-grid-tab-label";
        tab.appendChild(label);
        const close = doc.createElement("button");
        close.type = "button";
        close.className = "grove-grid-tab-close";
        close.textContent = "×";
        const removeSheet = () => {
          try {
            this.removeSheet(s.id);
          } catch (err) {
            this.showActionError((err as Error).message);
          }
        };
        close.addEventListener("click", (e) => {
          e.stopPropagation();
          removeSheet();
        });
        this.activateOnKey(close, removeSheet);
        tab.appendChild(close);
        tabs.insertBefore(tab, this.addBtn);
      }
    }

    const onlyOne = sheets.length <= 1;
    const current = tabs.querySelectorAll<HTMLElement>(".grove-grid-tab");
    for (const [i, s] of sheets.entries()) {
      const tab = current[i];
      if (!tab) continue;
      tab.classList.toggle("active", s.id === this.sheetId);
      tab.setAttribute("aria-selected", String(s.id === this.sheetId));
      const close = tab.querySelector<HTMLButtonElement>(".grove-grid-tab-close");
      if (close) {
        close.disabled = onlyOne;
        close.style.visibility = onlyOne ? "hidden" : "";
        close.setAttribute("aria-label", `Remove ${s.name}`);
      }
      const label = tab.querySelector<HTMLElement>(".grove-grid-tab-label");
      const input = tab.querySelector<HTMLInputElement>(".grove-grid-tab-rename");
      if (this.renaming?.sheetId === s.id) {
        if (!input) {
          label?.remove();
          const rename = doc.createElement("input");
          rename.className = "grove-grid-tab-rename";
          rename.value = this.renaming.text;
          rename.setAttribute("aria-label", `Rename ${s.name}`);
          rename.addEventListener("input", () => {
            if (this.renaming) this.renaming.text = rename.value;
          });
          rename.addEventListener("mousedown", (e) => e.stopPropagation());
          rename.addEventListener("dblclick", (e) => e.stopPropagation());
          rename.addEventListener("keydown", (e) => {
            e.stopPropagation();
            if (e.key === "Enter") {
              this.commitRename();
              e.preventDefault();
            } else if (e.key === "Escape") {
              this.cancelRename();
              e.preventDefault();
            }
          });
          rename.addEventListener("blur", () => this.commitRename());
          tab.insertBefore(rename, close);
        }
      } else {
        input?.remove();
        let lbl = label;
        if (!lbl) {
          lbl = doc.createElement("span");
          lbl.className = "grove-grid-tab-label";
          tab.insertBefore(lbl, close);
        }
        if (lbl.textContent !== s.name) lbl.textContent = s.name;
      }
    }
  }

  // ---- sheet rename ----

  private startRename(sheetId: string): void {
    const s = findSheet(this.env, sheetId);
    if (!s) return;
    this.renaming = { sheetId, text: s.name, initial: s.name, opened: s.name };
    this.refreshTabs();
    const input = this.tabs?.querySelector<HTMLInputElement>(".grove-grid-tab-rename");
    if (input) {
      // The single-line field sanitizes the stored name (it strips CR/LF), so remember
      // what it actually displays; an untouched confirmation must compare against that,
      // not the trimmed stored name (GROVE-137).
      this.renaming.opened = input.value;
      input.focus();
      input.setSelectionRange(input.value.length, input.value.length);
    }
  }

  private commitRename(): void {
    if (!this.renaming) return;
    const { sheetId, initial, opened } = this.renaming;
    const input = this.tabs?.querySelector<HTMLInputElement>(".grove-grid-tab-rename");
    const raw = input?.value ?? opened;
    const name = raw.trim();
    const s = findSheet(this.env, sheetId);
    // An untouched field (or one reverted to what it displayed at open) submits nothing,
    // so confirming it can never undo a peer's rename (GROVE-129) nor rewrite a stored
    // name whose spaces or line breaks differ from the sanitized/trimmed input (GROVE-137).
    // A draft that only adds surrounding whitespace trims back to the opening name and is
    // likewise a no-op, even if a peer renamed the sheet meanwhile (GROVE-145).
    if (!name || raw === opened || name === initial || !s) {
      this.renaming = null;
      this.render();
      return;
    }
    // The authoritative name changed while this draft was open: surface a conflict
    // and keep the draft rather than overwriting the peer's change.
    if (s.name !== initial) {
      this.showActionError(`This sheet was renamed to "${s.name}" by another editor. Press Escape to discard, then rename again.`);
      return;
    }
    try {
      this.renameSheet(sheetId, name);
    } catch (err) {
      // Rejection keeps the draft and the explanation visible; do not render them away.
      this.showActionError((err as Error).message);
      return;
    }
    this.renaming = null;
    this.render();
  }

  private cancelRename(): void {
    this.renaming = null;
    this.render();
  }

  // ---- context menu & action errors ----

  private openStructureMenu(kind: "row" | "col" | "cell", row: number, col: number, x: number, y: number): void {
    // The actions use the clicked coordinate. Keep the current selection and
    // captured edit context while either editor has a draft.
    if (!this.editing && !this.hasFormulaBarDraft()) this.setActive(row, col);
    const items: { label: string; run: () => void }[] = [];
    if (kind === "row" || kind === "cell") {
      items.push(
        { label: "Insert row above", run: () => this.insertRows(row) },
        { label: "Insert row below", run: () => this.insertRows(row + 1) },
        { label: "Delete row", run: () => this.deleteRows(row) },
      );
    }
    if (kind === "col" || kind === "cell") {
      items.push(
        { label: "Insert column left", run: () => this.insertCols(col) },
        { label: "Insert column right", run: () => this.insertCols(col + 1) },
        { label: "Delete column", run: () => this.deleteCols(col) },
      );
    }
    this.showContextMenu(x, y, items);
  }

  private showContextMenu(x: number, y: number, items: { label: string; run: () => void }[]): void {
    this.hideContextMenu();
    if (!this.root) return;
    const doc = this.root.ownerDocument;
    // Capture the sheet the menu was opened against; an action must not submit if
    // that context went stale before it was chosen (GROVE-125).
    const menuSheetId = this.sheetId;
    const editor = this.table?.querySelector<HTMLInputElement>("input.grove-grid-editor");
    const selection = editor && {
      start: editor.selectionStart ?? 0,
      end: editor.selectionEnd ?? 0,
      direction: editor.selectionDirection ?? "none",
    };
    const menu = doc.createElement("div");
    menu.className = "grove-grid-menu";
    menu.setAttribute("role", "menu");
    menu.style.left = `${x}px`;
    menu.style.top = `${y}px`;
    for (const it of items) {
      const btn = doc.createElement("button");
      btn.type = "button";
      btn.className = "grove-grid-menu-item";
      btn.setAttribute("role", "menuitem");
      btn.textContent = it.label;
      const activate = () => {
        this.hideContextMenu();
        if (this.sheetId !== menuSheetId || !findSheet(this.env, menuSheetId)) return;
        try {
          it.run();
        } catch (err) {
          this.showActionError((err as Error).message);
        }
      };
      btn.addEventListener("click", (e) => {
        e.stopPropagation();
        activate();
      });
      this.activateOnKey(btn, activate);
      menu.appendChild(btn);
    }
    this.root.appendChild(menu);
    this.menu = menu;
    this.clampMenuToViewport(menu, x, y, items.length);
    menu.querySelector<HTMLButtonElement>(".grove-grid-menu-item")?.focus();
    const onDown = (e: Event) => {
      if (!menu.contains(e.target as Node)) this.hideContextMenu();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        // The draft may have been canceled or replaced while the menu was open.
        const liveEditor = editor?.isConnected && this.table?.contains(editor) ? editor : undefined;
        this.hideContextMenu(liveEditor);
        if (liveEditor && selection) liveEditor.setSelectionRange(selection.start, selection.end, selection.direction);
      }
    };
    doc.addEventListener("mousedown", onDown, true);
    doc.addEventListener("keydown", onKey, true);
    this.menuCleanup = () => {
      doc.removeEventListener("mousedown", onDown, true);
      doc.removeEventListener("keydown", onKey, true);
    };
  }

  // clampMenuToViewport keeps the fixed-position menu inside the usable viewport so
  // every action stays reachable near an edge; it cannot be scrolled into view
  // otherwise (GROVE-131). Measurements fall back to estimates when the host reports
  // zero size (e.g. jsdom). When the menu is taller than the viewport, repositioning
  // alone cannot reveal the bottom actions, so it is pinned to the top and its height
  // capped to let the list scroll internally (GROVE-136).
  private clampMenuToViewport(menu: HTMLElement, x: number, y: number, itemCount: number): void {
    const win = menu.ownerDocument.defaultView;
    const vw = win?.innerWidth ?? 0;
    const vh = win?.innerHeight ?? 0;
    const mw = menu.offsetWidth || 168;
    const mh = menu.offsetHeight || itemCount * 30 + 8;
    const left = vw > 0 ? Math.max(0, Math.min(x, vw - mw)) : x;
    let top = vh > 0 ? Math.max(0, Math.min(y, vh - mh)) : y;
    if (vh > 0 && mh > vh) {
      top = 0;
      menu.style.maxHeight = `${vh}px`;
      menu.style.overflowY = "auto";
    }
    menu.style.left = `${left}px`;
    menu.style.top = `${top}px`;
  }

  // activateOnKey wires Enter/Space activation on a control. jsdom does not
  // synthesize a click from these keys, so explicit handling keeps keyboard
  // activation working and testable (GROVE-127).
  private activateOnKey(el: HTMLElement, action: () => void): void {
    el.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        e.stopPropagation();
        action();
      }
    });
  }

  private hideContextMenu(focusTarget = this.hasFormulaBarDraft() ? this.formulaBar : this.root): void {
    const had = !!this.menu;
    this.menu?.remove();
    this.menu = undefined;
    this.menuCleanup?.();
    this.menuCleanup = undefined;
    if (had) focusTarget?.focus();
  }

  private showActionError(message: string): void {
    if (!this.root) return;
    this.actionError?.remove();
    const el = this.root.ownerDocument.createElement("div");
    el.className = "grove-grid-actionerror";
    el.setAttribute("role", "alert");
    el.textContent = message;
    this.root.insertBefore(el, this.table ?? null);
    this.actionError = el;
  }

  private refreshDraftNotice(): void {
    if (!this.draftConflict) {
      this.draftNotice?.remove();
      this.draftNotice = undefined;
      return;
    }
    if (!this.root) return;
    if (!this.draftNotice) {
      this.draftNotice = this.root.ownerDocument.createElement("div");
      this.draftNotice.className = "grove-grid-draft-notice";
      this.draftNotice.setAttribute("role", "status");
      this.root.insertBefore(this.draftNotice, this.table ?? null);
    }
    const message = this.blockedDraft ? "This cell changed. Press Escape to discard the draft, then edit the latest value."
      : "A workbook update interrupted a draft.";
    if (this.draftNotice.textContent !== message) this.draftNotice.textContent = message;
  }

  private refreshNameBox(): void {
    const nameBox = this.root?.querySelector<HTMLElement>(".grove-grid-namebox");
    if (nameBox) nameBox.textContent = `${colName(this.active.col)}${this.active.row + 1}`;
  }

  render(): void {
    if (!this.table || !this.root) return;
    this.actionError?.remove();
    this.actionError = undefined;
    const doc = this.table.ownerDocument;
    // macOS Control-click starts with a primary mousedown before contextmenu.
    // Leave both secondary gestures to contextmenu so the clicked node stays put.
    const isSecondaryMouseDown = (event: MouseEvent) => event.button === 2 ||
      (event.button === 0 && event.ctrlKey && doc.defaultView?.navigator.platform.startsWith("Mac"));
    const sheet = this.getSheet();
    this.ensureVisible();
    const { rows, cols } = this.viewport();
    const rowStart = this.rowOffset;
    const colStart = this.colOffset;
    const sel = this.selectionRange();
    const byPos = new Map<string, Cell>();
    for (const c of sheet.cells) byPos.set(`${c.row},${c.col}`, c);

    // formula bar
    if (this.formulaBar) {
      this.formulaBar.value = this.editing ? this.editing.text : this.formulaBarText();
      this.formulaBarDirty = false;
      this.formulaBarDraftSubmit = undefined;
      this.refreshNameBox();
    }

    this.refreshTabs();
    this.refreshDraftNotice();

    // table
    this.table.textContent = "";
    const thead = doc.createElement("thead");
    const headRow = doc.createElement("tr");
    const corner = doc.createElement("th");
    corner.className = "grove-grid-corner";
    headRow.appendChild(corner);
    for (let c = colStart; c < colStart + cols; c++) {
      const th = doc.createElement("th");
      th.className = "grove-grid-colhead";
      th.textContent = colName(c);
      th.dataset.col = String(c);
      th.addEventListener("mousedown", (e) => {
        if (isSecondaryMouseDown(e)) return;
        this.setActive(this.active.row, c);
        this.root?.focus();
        e.preventDefault();
      });
      th.addEventListener("contextmenu", (e) => {
        e.preventDefault();
        this.openStructureMenu("col", this.active.row, c, e.clientX, e.clientY);
      });
      headRow.appendChild(th);
    }
    thead.appendChild(headRow);
    this.table.appendChild(thead);

    const tbody = doc.createElement("tbody");
    for (let r = rowStart; r < rowStart + rows; r++) {
      const tr = doc.createElement("tr");
      const rh = doc.createElement("th");
      rh.className = "grove-grid-rowhead";
      rh.textContent = String(r + 1);
      rh.dataset.row = String(r);
      rh.addEventListener("mousedown", (e) => {
        if (isSecondaryMouseDown(e)) return;
        this.setActive(r, this.active.col);
        this.root?.focus();
        e.preventDefault();
      });
      rh.addEventListener("contextmenu", (e) => {
        e.preventDefault();
        this.openStructureMenu("row", r, this.active.col, e.clientX, e.clientY);
      });
      tr.appendChild(rh);
      for (let c = colStart; c < colStart + cols; c++) {
        const td = doc.createElement("td");
        td.className = "grove-grid-cell";
        td.dataset.row = String(r);
        td.dataset.col = String(c);
        const cell = byPos.get(`${r},${c}`);
        const inSel = r >= sel.row && r <= sel.toRow && c >= sel.col && c <= sel.toCol;
        if (inSel) td.classList.add("selected");
        if (r === this.active.row && c === this.active.col) td.classList.add("active");
        const text = displayValue(cell);
        if (isErrorToken(text)) td.classList.add("error");

        if (this.editing && this.editing.row === r && this.editing.col === c) {
          const input = doc.createElement("input");
          input.className = "grove-grid-editor";
          input.value = this.editing.text;
          if (this.editError) input.classList.add("invalid");
          input.addEventListener("input", () => this.updateEdit(input.value));
          // Clicks and caret placement inside the editor stay with the editor: do
          // not let them bubble to the cell (which would discard the draft) or
          // restart the edit from the stored value (GROVE-105).
          input.addEventListener("mousedown", (e) => e.stopPropagation());
          input.addEventListener("dblclick", (e) => e.stopPropagation());
          // Right-clicking the editor keeps the native text menu and the draft: do
          // not let the cell handler intercept it (GROVE-128).
          input.addEventListener("contextmenu", (e) => e.stopPropagation());
          input.addEventListener("keydown", (e) => {
            if (e.key === "Enter") {
              this.commitEdit(true);
              e.preventDefault();
              e.stopPropagation();
            } else if (e.key === "Escape") {
              this.cancelEdit();
              e.preventDefault();
              e.stopPropagation();
            } else if (e.key === "Tab") {
              this.commitEdit(false);
              e.stopPropagation();
              if (this.editing) {
                // Rejected commit: keep the draft open, do not advance (GROVE-106).
                e.preventDefault();
                return;
              }
              if (e.shiftKey && c === 0) {
                // At the first column, allow focus to leave the grid (GROVE-105).
                return;
              }
              this.moveActive(0, e.shiftKey ? -1 : 1);
              e.preventDefault();
            }
          });
          td.appendChild(input);
          if (this.editError) {
            const errEl = doc.createElement("div");
            errEl.className = "grove-grid-editerror";
            errEl.textContent = this.editError;
            td.appendChild(errEl);
          }
        } else {
          td.textContent = text;
        }

        td.addEventListener("mousedown", (e) => {
          if (isSecondaryMouseDown(e)) return;
          this.setActive(r, c, e.shiftKey);
          this.root?.focus();
          e.preventDefault();
        });
        td.addEventListener("contextmenu", (e) => {
          e.preventDefault();
          this.openStructureMenu("cell", r, c, e.clientX, e.clientY);
        });
        td.addEventListener("dblclick", () => {
          this.setActive(r, c);
          this.beginEdit();
        });
        tr.appendChild(td);
      }
      tbody.appendChild(tr);
    }
    this.table.appendChild(tbody);
  }

  private onKeyDown(e: KeyboardEvent): void {
    if (this.editing) return; // the editor input handles its own keys
    // Navigation and destructive shortcuts belong to the cell surface only. A key
    // aimed at a tab, menu item, or button must activate that control, never the
    // underlying cells (GROVE-127).
    if (e.target !== this.root) return;
    const extend = e.shiftKey;
    switch (e.key) {
      case "ArrowUp":
        this.moveActive(-1, 0, extend);
        break;
      case "ArrowDown":
        this.moveActive(1, 0, extend);
        break;
      case "ArrowLeft":
        this.moveActive(0, -1, extend);
        break;
      case "ArrowRight":
        this.moveActive(0, 1, extend);
        break;
      case "Tab":
        // Shift+Tab at the first cell is a supported exit boundary: leave the
        // default action intact so keyboard focus can leave the grid (GROVE-105).
        if (e.shiftKey && this.active.col === 0) return;
        this.moveActive(0, e.shiftKey ? -1 : 1);
        break;
      case "Enter":
        this.moveActive(e.shiftKey ? -1 : 1, 0);
        break;
      case "F2":
        this.beginEdit();
        break;
      case "Delete":
      case "Backspace":
        this.clearSelection();
        break;
      case "Escape":
        if (this.draftConflict) this.cancelEdit();
        this.setActive(this.active.row, this.active.col);
        break;
      default:
        if (e.key.length === 1 && !e.ctrlKey && !e.metaKey && !e.altKey) {
          this.beginEdit(e.key);
          e.preventDefault();
          return;
        }
        return;
    }
    e.preventDefault();
  }
}

export function createGroveGrid(opts: GroveGridOptions): GroveGrid {
  return new GroveGrid(opts);
}
