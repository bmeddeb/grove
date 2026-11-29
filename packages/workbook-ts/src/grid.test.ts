// Grid editor tests: navigation, editing, formula display, intent-command
// submission, and DOM rendering. Runs headlessly for logic and under jsdom for the
// rendered surface.
import "./domsetup.js";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  createGroveGrid,
  GroveGrid,
  colName,
  displayValue,
  parseEditInput,
} from "./grid.js";
import { apply, contentHash, newEnvelope, type Command, type Envelope } from "./workbook.js";

function gridWith(cells: Envelope["content"]["sheets"][0]["cells"] = []): {
  grid: GroveGrid;
  cmds: Command[];
} {
  const wb = newEnvelope();
  wb.content.sheets[0].cells = cells;
  const cmds: Command[] = [];
  let grid: GroveGrid;
  grid = createGroveGrid({
    workbook: wb,
    submitCommand: (cmd) => {
      cmds.push(cmd);
      return apply(grid.getEnvelope(), cmd);
    },
  });
  return { grid, cmds };
}

test("colName", () => {
  assert.equal(colName(0), "A");
  assert.equal(colName(25), "Z");
  assert.equal(colName(26), "AA");
  assert.equal(colName(27), "AB");
});

test("parseEditInput", () => {
  assert.equal(parseEditInput("=A1+1"), "=A1+1");
  assert.equal(parseEditInput("42"), 42);
  assert.equal(parseEditInput("2.5"), 2.5);
  assert.equal(parseEditInput("TRUE"), true);
  assert.equal(parseEditInput("false"), false);
  assert.equal(parseEditInput(""), null);
  assert.equal(parseEditInput("hello"), "hello");
});

test("displayValue", () => {
  assert.equal(displayValue(null), "");
  assert.equal(displayValue({ row: 0, col: 0, value: null }), "");
  assert.equal(displayValue({ row: 0, col: 0, value: 7 }), "7");
  assert.equal(displayValue({ row: 0, col: 0, value: true }), "TRUE");
  assert.equal(displayValue({ row: 0, col: 0, value: "#DIV/0!", formula: "=1/0" }), "#DIV/0!");
});

test("navigation and selection", () => {
  const { grid } = gridWith();
  grid.moveActive(2, 3);
  assert.deepEqual(grid.active, { row: 2, col: 3 });
  grid.moveActive(-10, -10); // clamps at zero
  assert.deepEqual(grid.active, { row: 0, col: 0 });
  grid.setActive(1, 1);
  grid.moveActive(2, 2, true); // extend selection
  assert.deepEqual(grid.getSelection(), { anchor: { row: 1, col: 1 }, focus: { row: 3, col: 3 } });
  assert.deepEqual(grid.selectionRange(), { row: 1, col: 1, toRow: 3, toCol: 3 });
});

test("editing submits setCell intent", () => {
  const { grid, cmds } = gridWith();
  grid.setActive(0, 0);
  grid.beginEdit("42");
  grid.commitEdit(true);
  assert.equal(cmds.length, 1);
  assert.equal(cmds[0].type, "workbook.setCell");
  assert.equal(cmds[0].value, 42);
  assert.deepEqual(grid.active, { row: 1, col: 0 }); // Enter moves down
  assert.equal(grid.cellAt(0, 0)?.value, 42);
});

test("editing a formula stores formula and shows computed value", () => {
  const { grid, cmds } = gridWith([
    { row: 0, col: 0, value: 10 },
    { row: 0, col: 1, value: 20 },
  ]);
  grid.setActive(0, 2);
  grid.beginEdit("=A1+B1");
  grid.commitEdit(false);
  assert.equal(cmds[0].value, "=A1+B1");
  const c = grid.cellAt(0, 2)!;
  assert.equal(c.formula, "=A1+B1");
  assert.equal(c.value, 30);
  assert.equal(displayValue(c), "30");
  assert.equal(grid.formulaBarText(), "=A1+B1");
});

test("empty edit clears the cell", () => {
  const { grid, cmds } = gridWith([{ row: 0, col: 0, value: "x" }]);
  grid.setActive(0, 0);
  grid.beginEdit("");
  grid.commitEdit(false);
  assert.equal(cmds[0].type, "workbook.clearCell");
  assert.equal(grid.cellAt(0, 0), null);
});

test("clearSelection issues clearRange for a rectangle", () => {
  const { grid, cmds } = gridWith([
    { row: 0, col: 0, value: 1 },
    { row: 1, col: 1, value: 2 },
  ]);
  grid.setActive(0, 0);
  grid.moveActive(1, 1, true);
  grid.clearSelection();
  assert.equal(cmds[0].type, "workbook.clearRange");
  assert.deepEqual(cmds[0].target, { sheetId: "s1", row: 0, col: 0, toRow: 1, toCol: 1 });
  assert.equal(grid.getSheet().cells.length, 0);
});

test("renders a grid into the DOM", () => {
  const wb = newEnvelope();
  // Authoritative snapshot: formula cells carry their server-computed values.
  wb.content.sheets[0].cells = [
    { row: 0, col: 0, value: 5 },
    { row: 0, col: 1, value: 10, formula: "=A1*2" },
    { row: 1, col: 0, value: "#DIV/0!", formula: "=1/0" },
  ];
  const el = document.createElement("div");
  document.body.appendChild(el);
  const grid = createGroveGrid({ workbook: wb, element: el, minRows: 3, minCols: 3 });
  const table = el.querySelector("table.grove-grid-table")!;
  assert.ok(table);
  const cells = table.querySelectorAll("td.grove-grid-cell");
  assert.equal(cells.length, 9);
  const b1 = table.querySelector('td[data-row="0"][data-col="1"]')!;
  assert.equal(b1.textContent, "10"); // computed formula value
  const a2 = table.querySelector('td[data-row="1"][data-col="0"]')!;
  assert.equal(a2.textContent, "#DIV/0!");
  assert.ok(a2.classList.contains("error"));
  assert.ok(table.querySelector('td[data-row="0"][data-col="0"]')!.classList.contains("active"));
  assert.equal(el.querySelector(".grove-grid-namebox")!.textContent, "A1");
  grid.destroy();
  assert.equal(el.querySelector(".grove-grid"), null);
});

test("keyboard navigation moves the active cell", () => {
  const wb = newEnvelope();
  const el = document.createElement("div");
  document.body.appendChild(el);
  const grid = createGroveGrid({ workbook: wb, element: el, minRows: 5, minCols: 5 });
  const root = el.querySelector<HTMLElement>(".grove-grid")!;
  root.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }));
  root.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
  assert.deepEqual(grid.active, { row: 1, col: 1 });
  root.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", shiftKey: true, bubbles: true }));
  assert.deepEqual(grid.selectionRange(), { row: 1, col: 1, toRow: 1, toCol: 2 });
  grid.destroy();
});

// GROVE-102: keystrokes in the focused formula bar stay with the bar. Ordinary
// editing issues no clear commands, and Enter commits once and advances once.
test("formula bar editing keeps keystrokes and does not clear cells", () => {
  const wb = newEnvelope();
  wb.content.sheets[0].cells = [
    { row: 0, col: 0, value: 1 },
    { row: 0, col: 1, value: 2 },
    { row: 1, col: 0, value: 3 },
    { row: 1, col: 1, value: 4 },
  ];
  const cmds: Command[] = [];
  const el = document.createElement("div");
  document.body.appendChild(el);
  let grid: GroveGrid;
  grid = createGroveGrid({
    workbook: wb,
    element: el,
    submitCommand: (cmd) => {
      cmds.push(cmd);
      return apply(grid.getEnvelope(), cmd);
    },
  });
  grid.setActive(0, 0);
  grid.moveActive(1, 1, true); // multi-cell selection (0,0)-(1,1), active (1,1)
  const input = el.querySelector<HTMLInputElement>(".grove-grid-formulainput")!;
  input.focus();
  for (const key of ["Backspace", "Delete", "a", "ArrowLeft", "ArrowRight", "Escape"]) {
    input.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
  }
  assert.equal(cmds.length, 0); // no clear/hijack commands from formula-bar typing
  assert.equal(grid.cellAt(0, 0)?.value, 1);
  assert.equal(grid.cellAt(1, 1)?.value, 4);

  input.value = "99";
  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  assert.equal(cmds.length, 1); // committed once
  assert.equal(cmds[0].type, "workbook.setCell");
  assert.equal(cmds[0].value, 99);
  assert.deepEqual(cmds[0].target, { sheetId: "s1", row: 1, col: 1 });
  assert.deepEqual(grid.active, { row: 2, col: 1 }); // advanced exactly once
  grid.destroy();
});

// GROVE-103: a sparse workbook far from A1 renders a bounded window, and far cells
// stay reachable as navigation scrolls the window.
test("sparse far cells render a bounded reachable window", () => {
  const wb = newEnvelope();
  wb.content.sheets[0].cells = [{ row: 100, col: 100, value: "far" }];
  const el = document.createElement("div");
  document.body.appendChild(el);
  const grid = createGroveGrid({ workbook: wb, element: el, minRows: 20, minCols: 10 });
  const table = el.querySelector("table.grove-grid-table")!;
  assert.equal(table.querySelectorAll("td.grove-grid-cell").length, 200); // bounded 20x10
  grid.setActive(100, 100);
  assert.equal(table.querySelectorAll("td.grove-grid-cell").length, 200); // still bounded
  const far = table.querySelector('td[data-row="100"][data-col="100"]')!;
  assert.ok(far);
  assert.equal(far.textContent, "far");
  grid.setActive(0, 0); // scroll back
  assert.equal(table.querySelectorAll("td.grove-grid-cell").length, 200);
  assert.ok(table.querySelector('td[data-row="0"][data-col="0"]'));
  grid.destroy();
});

// GROVE-105: clicks inside the inline editor keep the draft, commit restores grid
// focus, and Shift+Tab at the first cell is a usable exit boundary.
test("inline edit keeps clicks, restores focus, and allows Shift+Tab exit", () => {
  const wb = newEnvelope();
  wb.content.sheets[0].cells = [{ row: 0, col: 0, value: "draft" }];
  const el = document.createElement("div");
  document.body.appendChild(el);
  const grid = createGroveGrid({ workbook: wb, element: el });
  grid.setActive(0, 0);
  grid.beginEdit();
  let input = el.querySelector<HTMLInputElement>("input.grove-grid-editor")!;
  input.value = "draft2";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true }));
  assert.ok(grid.editing); // click inside the input did not discard the draft
  assert.equal(grid.editing!.text, "draft2");
  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(grid.cellAt(0, 0)?.value, "draft2");
  assert.equal(document.activeElement, el.querySelector(".grove-grid")); // focus restored
  grid.setActive(0, 0);
  const root = el.querySelector<HTMLElement>(".grove-grid")!;
  const ev = new KeyboardEvent("keydown", { key: "Tab", shiftKey: true, bubbles: true, cancelable: true });
  root.dispatchEvent(ev);
  assert.equal(ev.defaultPrevented, false); // not consumed: focus may leave the grid
  assert.deepEqual(grid.active, { row: 0, col: 0 });
  grid.destroy();
});

// GROVE-106: an invalid formula keeps the draft, active cell, and editor open with
// the typed error visible; nothing is submitted until the draft is corrected.
test("invalid formula keeps the draft and surfaces the error", () => {
  const wb = newEnvelope();
  const cmds: Command[] = [];
  const el = document.createElement("div");
  document.body.appendChild(el);
  let grid: GroveGrid;
  grid = createGroveGrid({
    workbook: wb,
    element: el,
    submitCommand: (cmd) => {
      const out = apply(grid.getEnvelope(), cmd); // throws before recording on rejection
      cmds.push(cmd);
      return out;
    },
  });
  grid.setActive(0, 0);
  grid.beginEdit("=1+");
  const press = (key: string) => {
    const input = el.querySelector<HTMLInputElement>("input.grove-grid-editor")!;
    input.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
  };
  press("Enter");
  assert.equal(cmds.length, 0); // no invalid command submitted
  assert.ok(grid.editing); // draft kept
  assert.equal(grid.editing!.text, "=1+");
  assert.deepEqual(grid.active, { row: 0, col: 0 }); // did not advance
  assert.ok(el.querySelector(".grove-grid-editerror")); // error surfaced
  assert.ok(el.querySelector("input.grove-grid-editor")); // still editable
  press("Tab"); // Tab on invalid input also keeps the draft
  assert.equal(cmds.length, 0);
  assert.ok(grid.editing);
  const input = el.querySelector<HTMLInputElement>("input.grove-grid-editor")!;
  input.value = "=1+2";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds.length, 1); // only the corrected edit is submitted
  assert.equal(cmds[0].value, "=1+2");
  assert.equal(grid.cellAt(0, 0)?.value, 3);
  assert.equal(grid.editing, null);
  assert.equal(el.querySelector(".grove-grid-editerror"), null);
  grid.destroy();
});

// GROVE-107: confirming an unchanged edit preserves the stored literal value and
// type (no inference), for numeric-, boolean-, and formula-looking strings, via
// both inline and formula-bar confirmation.
test("confirming an unchanged cell preserves its literal type", () => {
  const wb = newEnvelope();
  wb.content.sheets[0].cells = [
    { row: 0, col: 0, value: "00123" },
    { row: 0, col: 1, value: "TRUE" },
    { row: 0, col: 2, value: "=1+1" },
  ];
  const cmds: Command[] = [];
  const el = document.createElement("div");
  document.body.appendChild(el);
  let grid: GroveGrid;
  grid = createGroveGrid({
    workbook: wb,
    element: el,
    submitCommand: (cmd) => {
      cmds.push(cmd);
      return apply(grid.getEnvelope(), cmd);
    },
  });
  for (const col of [0, 1, 2]) {
    grid.setActive(0, col);
    grid.beginEdit(); // F2 from stored content
    grid.commitEdit(true);
  }
  assert.equal(cmds.length, 0); // unchanged confirmations issue no commands
  assert.equal(grid.cellAt(0, 0)?.value, "00123");
  assert.equal(grid.cellAt(0, 1)?.value, "TRUE");
  assert.equal(grid.cellAt(0, 2)?.value, "=1+1");
  // Formula-bar confirmation of an unchanged cell also preserves it.
  grid.setActive(0, 0);
  const bar = el.querySelector<HTMLInputElement>(".grove-grid-formulainput")!;
  bar.focus();
  bar.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds.length, 0);
  assert.equal(grid.cellAt(0, 0)?.value, "00123");
  // A genuinely changed edit still infers type.
  grid.setActive(0, 0);
  grid.beginEdit("123");
  grid.commitEdit(false);
  assert.equal(cmds.length, 1);
  assert.equal(cmds[0].value, 123);
  grid.destroy();
});

// GROVE-109: mount and reset adopt authoritative formula values instead of
// recomputing them locally, even when local recalculation would diverge.
test("mount and reset keep authoritative formula values", () => {
  const wb = newEnvelope();
  // Deliberately divergent: local recalculation of =1>0 would yield true.
  wb.content.sheets[0].cells = [{ row: 0, col: 0, value: false, formula: "=1>0" }];
  const el = document.createElement("div");
  document.body.appendChild(el);
  const grid = createGroveGrid({ workbook: wb, element: el });
  assert.equal(grid.cellAt(0, 0)?.value, false); // authority, not local recalc
  assert.equal(grid.hash(), contentHash(wb));
  const other = newEnvelope();
  other.content.sheets[0].cells = [{ row: 0, col: 0, value: true, formula: "=1>0" }];
  grid.reset(other);
  assert.equal(grid.cellAt(0, 0)?.value, true);
  assert.equal(grid.hash(), contentHash(other));
  grid.destroy();
});

// ---- GROVE-124: structural & sheet-management UI wirings ----

// Mounted grid that records submitted intents, mirroring gridWith for DOM tests.
function domGrid(
  cells: Envelope["content"]["sheets"][0]["cells"] = [],
  opts: { minRows?: number; minCols?: number } = {},
): { grid: GroveGrid; cmds: Command[]; el: HTMLElement } {
  const wb = newEnvelope();
  wb.content.sheets[0].cells = cells;
  const cmds: Command[] = [];
  const el = document.createElement("div");
  document.body.appendChild(el);
  let grid: GroveGrid;
  grid = createGroveGrid({
    workbook: wb,
    element: el,
    minRows: opts.minRows ?? 5,
    minCols: opts.minCols ?? 4,
    submitCommand: (cmd) => {
      cmds.push(cmd);
      return apply(grid.getEnvelope(), cmd);
    },
  });
  return { grid, cmds, el };
}

const click = (node: Element) => node.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));

test("insertRows shifts cells and moves the cursor with them", () => {
  const { grid, cmds } = gridWith([
    { row: 0, col: 0, value: "a" },
    { row: 1, col: 0, value: "b" },
  ]);
  grid.setActive(1, 0);
  grid.insertRows(0);
  assert.equal(cmds[0].type, "workbook.insertRows");
  assert.deepEqual(cmds[0].target, { sheetId: "s1", row: 0, count: 1 });
  assert.equal(grid.cellAt(1, 0)?.value, "a");
  assert.equal(grid.cellAt(2, 0)?.value, "b");
  assert.deepEqual(grid.active, { row: 2, col: 0 }); // cursor followed the content down
});

test("deleteRows removes the band and clamps a cursor inside it", () => {
  const { grid, cmds } = gridWith([
    { row: 0, col: 0, value: "a" },
    { row: 1, col: 0, value: "b" },
    { row: 2, col: 0, value: "c" },
  ]);
  grid.setActive(1, 0);
  grid.deleteRows(1);
  assert.equal(cmds[0].type, "workbook.deleteRows");
  assert.deepEqual(cmds[0].target, { sheetId: "s1", row: 1, count: 1 });
  assert.equal(grid.cellAt(0, 0)?.value, "a");
  assert.equal(grid.cellAt(1, 0)?.value, "c");
  assert.deepEqual(grid.active, { row: 1, col: 0 }); // deleted band clamps to its start
});

test("insertCols and deleteCols issue column-band commands", () => {
  const { grid, cmds } = gridWith([
    { row: 0, col: 0, value: "a" },
    { row: 0, col: 1, value: "b" },
  ]);
  grid.setActive(0, 1);
  grid.insertCols(0);
  assert.deepEqual(cmds[0].target, { sheetId: "s1", col: 0, count: 1 });
  assert.equal(grid.cellAt(0, 1)?.value, "a");
  assert.deepEqual(grid.active, { row: 0, col: 2 });
  grid.deleteCols(0);
  assert.equal(cmds[1].type, "workbook.deleteCols");
  assert.deepEqual(cmds[1].target, { sheetId: "s1", col: 0, count: 1 });
  assert.equal(grid.cellAt(0, 0)?.value, "a");
});

test("addSheet generates unique ids/names and activates the new sheet", () => {
  const { grid, cmds } = gridWith();
  const id = grid.addSheet();
  assert.equal(id, "s2");
  assert.equal(cmds[0].type, "workbook.addSheet");
  assert.equal(cmds[0].newId, "s2");
  assert.equal(cmds[0].name, "Sheet2");
  assert.equal(grid.sheetId, "s2");
  assert.equal(grid.getSheet().name, "Sheet2");
  const id2 = grid.addSheet();
  assert.equal(id2, "s3");
  assert.equal(grid.getEnvelope().content.sheets.length, 3);
});

test("removeSheet switches the active sheet and guards the last one", () => {
  const { grid, cmds } = gridWith();
  grid.addSheet(); // s2 active
  grid.removeSheet("s2");
  assert.equal(cmds[cmds.length - 1].type, "workbook.removeSheet");
  assert.deepEqual(cmds[cmds.length - 1].target, { sheetId: "s2" });
  assert.equal(grid.sheetId, "s1");
  assert.equal(grid.getEnvelope().content.sheets.length, 1);
  assert.throws(() => grid.removeSheet("s1"), /cannot remove the last sheet/);
});

test("renameSheet issues a rename intent", () => {
  const { grid, cmds } = gridWith();
  grid.renameSheet("s1", "Data");
  assert.equal(cmds[0].type, "workbook.renameSheet");
  assert.deepEqual(cmds[0].target, { sheetId: "s1" });
  assert.equal(cmds[0].name, "Data");
  assert.equal(grid.getSheet().name, "Data");
});

test("row header context menu inserts a row and dismisses", () => {
  const { grid, cmds, el } = domGrid([
    { row: 0, col: 0, value: "a" },
    { row: 1, col: 0, value: "b" },
  ]);
  const rh = el.querySelector<HTMLElement>('th.grove-grid-rowhead[data-row="1"]')!;
  rh.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 10, clientY: 10 }));
  const items = Array.from(el.querySelectorAll<HTMLButtonElement>(".grove-grid-menu-item"));
  assert.equal(items.length, 3); // row-only actions
  click(items.find((b) => b.textContent === "Insert row above")!);
  assert.equal(cmds[0].type, "workbook.insertRows");
  assert.deepEqual(cmds[0].target, { sheetId: "s1", row: 1, count: 1 });
  assert.equal(el.querySelector(".grove-grid-menu"), null);
  grid.destroy();
});

test("cell context menu offers row and column actions", () => {
  const { grid, cmds, el } = domGrid();
  const td = el.querySelector<HTMLElement>('td[data-row="0"][data-col="1"]')!;
  td.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 5, clientY: 5 }));
  const items = Array.from(el.querySelectorAll<HTMLButtonElement>(".grove-grid-menu-item"));
  assert.equal(items.length, 6);
  click(items.find((b) => b.textContent === "Delete column")!);
  assert.equal(cmds[0].type, "workbook.deleteCols");
  assert.deepEqual(cmds[0].target, { sheetId: "s1", col: 1, count: 1 });
  grid.destroy();
});

test("tab add button creates and activates a sheet", () => {
  const { grid, cmds, el } = domGrid();
  click(el.querySelector<HTMLButtonElement>(".grove-grid-tab-add")!);
  assert.equal(cmds[0].type, "workbook.addSheet");
  assert.equal(cmds[0].newId, "s2");
  assert.equal(grid.sheetId, "s2");
  assert.equal(el.querySelectorAll(".grove-grid-tab").length, 2);
  grid.destroy();
});

test("tab close removes a sheet and is disabled on the last one", () => {
  const { grid, cmds, el } = domGrid();
  assert.equal(el.querySelector<HTMLButtonElement>(".grove-grid-tab-close")!.disabled, true);
  click(el.querySelector<HTMLButtonElement>(".grove-grid-tab-add")!);
  assert.equal(grid.sheetId, "s2");
  const closes = el.querySelectorAll<HTMLButtonElement>(".grove-grid-tab-close");
  assert.equal(closes.length, 2);
  assert.equal(closes[1].disabled, false);
  click(closes[1]);
  assert.equal(cmds[cmds.length - 1].type, "workbook.removeSheet");
  assert.equal(grid.sheetId, "s1");
  assert.equal(el.querySelectorAll(".grove-grid-tab").length, 1);
  grid.destroy();
});

test("double-clicking a tab renames the sheet inline", () => {
  const { grid, cmds, el } = domGrid();
  const tab = el.querySelector<HTMLElement>('.grove-grid-tab[data-sheet-id="s1"]')!;
  tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
  const input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
  assert.ok(input);
  input.value = "Data";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds[0].type, "workbook.renameSheet");
  assert.equal(cmds[0].name, "Data");
  assert.equal(grid.getSheet().name, "Data");
  assert.equal(el.querySelector(".grove-grid-tab-rename"), null);
  assert.equal(el.querySelector(".grove-grid-tab-label")!.textContent, "Data");
  grid.destroy();
});