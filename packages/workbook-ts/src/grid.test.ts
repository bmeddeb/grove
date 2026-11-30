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

// GROVE-132: #NUM! (a non-finite result, e.g. overflow from numeric-text literal
// coercion) is an error token and must carry the error style on initial render and
// after a live edit, like the other five error tokens.
test("GROVE-132: #NUM! cells render with the error style", () => {
  const { grid, el } = domGrid([{ row: 0, col: 0, value: "#NUM!", formula: '="Inf"+0' }]);
  const a1 = el.querySelector('td[data-row="0"][data-col="0"]')!;
  assert.equal(a1.textContent, "#NUM!");
  assert.ok(a1.classList.contains("error"));
  grid.setActive(0, 1);
  grid.beginEdit('="1e308"*10');
  grid.commitEdit(false);
  const b1 = el.querySelector('td[data-row="0"][data-col="1"]')!;
  assert.equal(b1.textContent, "#NUM!");
  assert.ok(b1.classList.contains("error"));
  grid.destroy();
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

// GROVE-140: a multiline quoted formula keeps its line breaks when confirmed untouched
// from either editor. The single-line formula bar strips CR/LF from its displayed value,
// so an untouched Enter must submit the authoritative cell text (no command), not the
// bar's shortened projection; a genuine edit still submits the typed value.
test("untouched multiline quoted formula preserves line breaks in both editors", () => {
  const fullFormula = '="a\nb"';
  const seeded = apply(newEnvelope(), {
    type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: fullFormula,
  });
  const cmds: Command[] = [];
  const el = document.createElement("div");
  document.body.appendChild(el);
  let grid: GroveGrid;
  grid = createGroveGrid({
    workbook: seeded,
    element: el,
    submitCommand: (cmd) => {
      cmds.push(cmd);
      return apply(grid.getEnvelope(), cmd);
    },
  });
  grid.setActive(0, 0);
  assert.equal(grid.formulaBarText(), fullFormula);
  const bar = el.querySelector<HTMLInputElement>(".grove-grid-formulainput")!;
  assert.equal(bar.value, '="ab"'); // single-line bar shows the stripped projection
  bar.focus();
  bar.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds.length, 0); // untouched formula-bar confirm submits nothing
  assert.equal(grid.cellAt(0, 0)?.value, "a\nb");
  assert.equal(grid.cellAt(0, 0)?.formula, fullFormula);
  // In-cell editor: F2 then Enter without typing also preserves the line break.
  grid.setActive(0, 0);
  grid.beginEdit();
  assert.equal(grid.editing!.text, fullFormula);
  const editor = el.querySelector<HTMLInputElement>("input.grove-grid-editor")!;
  editor.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds.length, 0);
  assert.equal(grid.cellAt(0, 0)?.value, "a\nb");
  assert.equal(grid.cellAt(0, 0)?.formula, fullFormula);
  // A genuine formula-bar edit still submits the typed (single-line) value.
  grid.setActive(0, 0);
  bar.focus();
  bar.value = '="z"';
  bar.dispatchEvent(new Event("input", { bubbles: true }));
  bar.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds.length, 1);
  assert.equal(cmds[0].value, '="z"');
  assert.equal(grid.cellAt(0, 0)?.value, "z");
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
  assert.equal(cmds[0].type, "workbook.addSheet");
  assert.equal(cmds[0].newId, id);
  assert.equal(cmds[0].name, "Sheet2");
  assert.equal(grid.sheetId, id);
  assert.equal(grid.getSheet().name, "Sheet2");
  const id2 = grid.addSheet();
  assert.notEqual(id2, id); // ids are unique, not a reusable sequence
  assert.equal(grid.getEnvelope().content.sheets.length, 3);
});

test("removeSheet switches the active sheet and guards the last one", () => {
  const { grid, cmds } = gridWith();
  const id = grid.addSheet();
  grid.removeSheet(id);
  assert.equal(cmds[cmds.length - 1].type, "workbook.removeSheet");
  assert.deepEqual(cmds[cmds.length - 1].target, { sheetId: id });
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
  assert.equal(grid.sheetId, cmds[0].newId);
  assert.equal(el.querySelectorAll(".grove-grid-tab").length, 2);
  grid.destroy();
});

test("tab close removes a sheet and is disabled on the last one", () => {
  const { grid, cmds, el } = domGrid();
  assert.equal(el.querySelector<HTMLButtonElement>(".grove-grid-tab-close")!.disabled, true);
  click(el.querySelector<HTMLButtonElement>(".grove-grid-tab-add")!);
  assert.equal(grid.sheetId, cmds[0].newId);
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

// ---- GROVE-125..131: review remediation regressions ----

// GROVE-125: an open menu invalidated by an authoritative update must not submit a
// structural command against a stale sheet.
test("GROVE-125: a stale menu cannot delete data on the wrong sheet", () => {
  const { grid, cmds, el } = domGrid([{ row: 0, col: 0, value: "keep" }]);
  const id2 = grid.addSheet();
  grid.setSheet(id2);
  const rh = el.querySelector<HTMLElement>('th.grove-grid-rowhead[data-row="0"]')!;
  rh.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 10, clientY: 10 }));
  const del = Array.from(el.querySelectorAll<HTMLButtonElement>(".grove-grid-menu-item"))
    .find((b) => b.textContent === "Delete row")!;
  // A remote snapshot removes Sheet2; the grid falls back to Sheet1.
  const removed = structuredClone(grid.getEnvelope());
  removed.content.sheets = removed.content.sheets.filter((s) => s.id !== id2);
  grid.adoptSnapshot(removed);
  assert.equal(grid.sheetId, "s1");
  assert.equal(el.querySelector(".grove-grid-menu"), null); // menu invalidated
  const before = cmds.length;
  click(del); // the detached, stale item
  assert.equal(cmds.length, before); // nothing submitted
  assert.equal(grid.cellAt(0, 0)?.value, "keep"); // Sheet1's row intact
  grid.destroy();
});

// GROVE-126: new sheet ids are never reused, so a replacement cannot inherit a
// removed sheet's id.
test("GROVE-126: new sheet ids are never reused after removal", () => {
  const { grid } = gridWith();
  const id2 = grid.addSheet();
  grid.removeSheet(id2);
  const id3 = grid.addSheet();
  assert.notEqual(id3, id2);
  const ids = grid.getEnvelope().content.sheets.map((s) => s.id);
  assert.equal(new Set(ids).size, ids.length);
});

// GROVE-126: a client that skipped the removal revision detects its sheet is gone
// and blocks the draft instead of writing it into the replacement.
test("GROVE-126: a draft against a removed sheet is blocked, not redirected", () => {
  const { grid } = domGrid();
  const id2 = grid.addSheet();
  grid.setSheet(id2);
  grid.setActive(0, 0);
  grid.beginEdit("stale");
  assert.ok(grid.editing);
  const head = structuredClone(grid.getEnvelope());
  head.content.sheets = head.content.sheets.filter((s) => s.id !== id2);
  head.content.sheets.push({ id: "replacement", name: "Sheet2", cells: [] });
  grid.adoptSnapshot(head);
  const conflict = grid.getDraftConflict();
  assert.ok(conflict);
  assert.equal(conflict!.reason, "sheet_removed");
  assert.equal(conflict!.text, "stale");
  assert.notEqual(grid.sheetId, id2);
  grid.destroy();
});

// GROVE-127: keys aimed at a menu control activate it, never the underlying cells.
test("GROVE-127: menu keys activate the control, not the cells", () => {
  const { grid, cmds, el } = domGrid([{ row: 0, col: 0, value: "keep" }]);
  grid.setActive(0, 0);
  const td = el.querySelector<HTMLElement>('td[data-row="0"][data-col="0"]')!;
  td.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 5, clientY: 5 }));
  const item = el.querySelector<HTMLButtonElement>(".grove-grid-menu-item")!;
  item.focus();
  item.dispatchEvent(new KeyboardEvent("keydown", { key: "Delete", bubbles: true, cancelable: true }));
  assert.equal(grid.cellAt(0, 0)?.value, "keep"); // Delete did not clear the cell
  assert.equal(cmds.length, 0);
  item.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds[0].type, "workbook.insertRows"); // Enter activated the item
  grid.destroy();
});

// GROVE-127: sheet tabs are keyboard focusable and activatable.
test("GROVE-127: sheet tabs are keyboard focusable and activatable", () => {
  const { grid, el } = domGrid();
  const id2 = grid.addSheet();
  grid.setSheet("s1");
  const tab = el.querySelector<HTMLElement>(`.grove-grid-tab[data-sheet-id="${id2}"]`)!;
  assert.equal(tab.getAttribute("role"), "tab");
  assert.equal(tab.tabIndex, 0);
  tab.focus();
  tab.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(grid.sheetId, id2);
  grid.destroy();
});

// GROVE-128: right-clicking the editor keeps the draft and the native text menu.
test("GROVE-128: right-clicking the editor keeps the draft and native menu", () => {
  const { grid, el } = domGrid([{ row: 0, col: 0, value: "draft" }]);
  grid.setActive(0, 0);
  grid.beginEdit();
  const input = el.querySelector<HTMLInputElement>("input.grove-grid-editor")!;
  input.value = "draft2";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  const ev = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
  input.dispatchEvent(ev);
  assert.ok(grid.editing);
  assert.equal(grid.editing!.text, "draft2");
  assert.equal(ev.defaultPrevented, false); // native text menu preserved
  assert.equal(el.querySelector(".grove-grid-menu"), null); // no workbook menu
  grid.destroy();
});

// GROVE-128: opening and dismissing a header menu preserves the active draft.
test("GROVE-128: opening and dismissing a header menu preserves the draft", () => {
  const { grid, cmds, el } = domGrid([{ row: 0, col: 0, value: "draft" }]);
  grid.setActive(0, 0);
  grid.beginEdit();
  const input = el.querySelector<HTMLInputElement>("input.grove-grid-editor")!;
  input.value = "draft2";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  const rh = el.querySelector<HTMLElement>('th.grove-grid-rowhead[data-row="0"]')!;
  rh.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 10, clientY: 10 }));
  assert.ok(grid.editing);
  assert.equal(grid.editing!.text, "draft2");
  document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
  assert.equal(el.querySelector(".grove-grid-menu"), null);
  assert.ok(grid.editing); // draft survived the dismiss
  assert.equal(cmds.length, 0);
  grid.destroy();
});

// GROVE-134: the full secondary-click sequence (mousedown button 2 then contextmenu)
// on another cell or a row/column header must not discard the active draft. The
// mousedown handlers used to call setActive on a secondary click, nulling the edit
// before the contextmenu handler could preserve it.
test("GROVE-134: right-click sequence on cell and headers preserves the draft", () => {
  const { grid, cmds, el } = domGrid([{ row: 0, col: 0, value: "draft" }]);
  grid.setActive(0, 0);
  grid.beginEdit();
  const input = el.querySelector<HTMLInputElement>("input.grove-grid-editor")!;
  input.value = "draft2";
  input.dispatchEvent(new Event("input", { bubbles: true }));

  const targets: { selector: string; items: number }[] = [
    { selector: 'td[data-row="0"][data-col="1"]', items: 6 }, // another cell: row+col actions
    { selector: 'th.grove-grid-rowhead[data-row="1"]', items: 3 }, // row header: row actions
    { selector: 'th.grove-grid-colhead[data-col="1"]', items: 3 }, // column header: col actions
  ];
  for (const { selector, items } of targets) {
    const target = el.querySelector<HTMLElement>(selector)!;
    // Fire the entire secondary-click sequence, not just contextmenu.
    target.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true, button: 2 }));
    target.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 10, clientY: 10 }));
    // The draft's text and address survive, and the active cell did not jump.
    assert.ok(grid.editing, `draft lost after right-clicking ${selector}`);
    assert.equal(grid.editing!.text, "draft2");
    assert.equal(grid.editing!.row, 0);
    assert.equal(grid.editing!.col, 0);
    assert.deepEqual(grid.active, { row: 0, col: 0 });
    // The menu opened for the right-clicked target.
    const menu = el.querySelector(".grove-grid-menu");
    assert.ok(menu, `no menu for ${selector}`);
    assert.equal(el.querySelectorAll(".grove-grid-menu-item").length, items);
    // Dismissing the menu preserves the draft and submits nothing.
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
    assert.equal(el.querySelector(".grove-grid-menu"), null);
    assert.ok(grid.editing, `draft lost after dismissing menu for ${selector}`);
    assert.equal(grid.editing!.text, "draft2");
    assert.equal(grid.editing!.row, 0);
    assert.equal(grid.editing!.col, 0);
  }
  assert.equal(cmds.length, 0);
  grid.destroy();
});

test("GROVE-143: macOS Control-click preserves inline drafts and opens the clicked menu", (t) => {
  const navigator = window.navigator;
  const platformDescriptor = Object.getOwnPropertyDescriptor(navigator, "platform");
  t.after(() => {
    if (platformDescriptor) Object.defineProperty(navigator, "platform", platformDescriptor);
    else Reflect.deleteProperty(navigator, "platform");
  });
  const setPlatform = (platform: string) => Object.defineProperty(navigator, "platform", { configurable: true, value: platform });
  setPlatform("MacIntel");
  const origin = { row: 0, col: 0 };
  const controlClick = { button: 0, ctrlKey: true, bubbles: true, cancelable: true };

  for (const { selector, action, type, target } of [
    { selector: 'td[data-row="1"][data-col="1"]', action: "Insert column left", type: "workbook.insertCols", target: { col: 1 } },
    { selector: 'th.grove-grid-rowhead[data-row="1"]', action: "Insert row above", type: "workbook.insertRows", target: { row: 1 } },
    { selector: 'th.grove-grid-colhead[data-col="1"]', action: "Insert column left", type: "workbook.insertCols", target: { col: 1 } },
  ]) {
    const { grid, cmds, el } = domGrid();
    t.after(() => { grid.destroy(); el.remove(); });
    grid.beginEdit("unsaved text");
    const assertDraft = () => {
      assert.deepEqual(grid.active, origin);
      assert.ok(grid.editing);
      assert.equal(grid.editing.text, "unsaved text");
      assert.deepEqual({ row: grid.editing.row, col: grid.editing.col }, origin);
    };
    const openMenu = () => {
      const clicked = el.querySelector<HTMLElement>(selector)!;
      clicked.dispatchEvent(new MouseEvent("mousedown", controlClick));
      assertDraft();
      clicked.dispatchEvent(new MouseEvent("contextmenu", controlClick));
      const menu = el.querySelector<HTMLElement>('[role="menu"]');
      assert.ok(menu);
      assertDraft();
      return menu;
    };

    openMenu();
    document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    assert.equal(el.querySelector('[role="menu"]'), null);
    assertDraft();
    assert.deepEqual(cmds, []);

    const item = Array.from(openMenu().querySelectorAll("button")).find((button) => button.textContent === action);
    assert.ok(item);
    item.click();
    assert.deepEqual(cmds, [{ type, target: { sheetId: "s1", count: 1, ...target } }]);
  }

  for (const { platform, ctrlKey } of [{ platform: "MacIntel", ctrlKey: false }, { platform: "Linux x86_64", ctrlKey: true }]) {
    setPlatform(platform);
    const { grid, el } = domGrid();
    t.after(() => { grid.destroy(); el.remove(); });
    const clicked = el.querySelector('td[data-row="0"][data-col="1"]')!;
    clicked.dispatchEvent(new MouseEvent("mousedown", { ...controlClick, ctrlKey }));
    assert.deepEqual(grid.active, { row: 0, col: 1 });
    assert.equal(el.querySelector('[role="menu"]'), null);
  }
});

test("GROVE-142: secondary menus leave the formula-bar draft on its opening cell", (t) => {
  const { grid, cmds, el } = domGrid([
    { row: 0, col: 0, value: "opening value" },
    { row: 0, col: 1, value: "neighbor" },
  ]);
  t.after(() => { grid.destroy(); el.remove(); });
  const input = el.querySelector<HTMLInputElement>(".grove-grid-formulainput")!;
  input.focus();
  input.value = "=1+2";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  const selection = grid.getSelection();

  for (const { selector, rows, cols } of [
    { selector: 'td[data-row="0"][data-col="1"]', rows: true, cols: true },
    { selector: 'th.grove-grid-rowhead[data-row="1"]', rows: true, cols: false },
    { selector: 'th.grove-grid-colhead[data-col="1"]', rows: false, cols: true },
  ]) {
    const target = el.querySelector<HTMLElement>(selector)!;
    target.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true, button: 2 }));
    target.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, button: 2 }));

    const menu = el.querySelector<HTMLElement>(".grove-grid-menu")!;
    assert.ok(menu);
    const labels = Array.from(menu.querySelectorAll("button"), (button) => button.textContent);
    assert.equal(labels.includes("Delete row"), rows);
    assert.equal(labels.includes("Delete column"), cols);
    assert.equal(input.value, "=1+2");
    assert.deepEqual(grid.getSelection(), selection);

    document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    assert.equal(el.querySelector(".grove-grid-menu"), null);
    assert.equal(document.activeElement, input);
    assert.equal(input.value, "=1+2");
    assert.deepEqual(grid.getSelection(), selection);
    assert.equal(cmds.length, 0);
  }

  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
  assert.deepEqual(cmds, [{ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: "=1+2" }]);
  assert.equal(grid.cellAt(0, 0)?.value, 3);
  assert.equal(grid.cellAt(0, 1)?.value, "neighbor");
});

test("GROVE-144: Escape restores the inline editor and its selection", (t) => {
  const { grid, cmds, el } = domGrid([
    { row: 0, col: 0, value: "original" },
    { row: 0, col: 1, value: "neighbor" },
  ]);
  t.after(() => { grid.destroy(); el.remove(); });
  grid.beginEdit();
  const input = el.querySelector<HTMLInputElement>(".grove-grid-editor")!;
  input.value = "before selected after";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.setSelectionRange(7, 15, "backward");

  const neighbor = el.querySelector('td[data-row="0"][data-col="1"]')!;
  const secondaryClick = { button: 2, bubbles: true, cancelable: true };
  neighbor.dispatchEvent(new MouseEvent("mousedown", secondaryClick));
  neighbor.dispatchEvent(new MouseEvent("contextmenu", secondaryClick));
  assert.equal(document.activeElement, el.querySelector('[role="menuitem"]'));
  document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));

  assert.equal(el.querySelector('[role="menu"]'), null);
  assert.equal(document.activeElement, input);
  assert.equal(input.value, "before selected after");
  assert.deepEqual(grid.active, { row: 0, col: 0 });
  assert.deepEqual([input.selectionStart, input.selectionEnd, input.selectionDirection], [7, 15, "backward"]);
  assert.deepEqual(cmds, []);

  // jsdom doesn't insert text for key events. Model the native selection replacement.
  input.setRangeText("X", input.selectionStart!, input.selectionEnd!, "end");
  input.dispatchEvent(new Event("input", { bubbles: true }));
  document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.deepEqual(cmds, [{ type: "workbook.setCell", target: { sheetId: "s1", row: 0, col: 0 }, value: "before X after" }]);
  assert.equal(grid.cellAt(0, 1)?.value, "neighbor");
});

test("GROVE-144: Escape returns keyboard control to the grid after the editor is removed", (t) => {
  const { grid, cmds, el } = domGrid();
  t.after(() => { grid.destroy(); el.remove(); });
  grid.beginEdit("unsaved");
  const input = el.querySelector<HTMLInputElement>(".grove-grid-editor")!;
  const neighbor = el.querySelector('td[data-row="0"][data-col="1"]')!;
  neighbor.dispatchEvent(new MouseEvent("contextmenu", { button: 2, bubbles: true, cancelable: true }));
  grid.setActive(0, 1);
  assert.equal(input.isConnected, false);

  const menuItem = el.querySelector('[role="menuitem"]');
  assert.ok(menuItem);
  menuItem.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
  assert.equal(el.querySelector('[role="menu"]'), null);
  assert.equal(document.activeElement, el.querySelector(".grove-grid"));
  document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true, cancelable: true }));
  assert.deepEqual(grid.active, { row: 0, col: 2 });
  assert.deepEqual(cmds, []);
});

// GROVE-128: a structural edit shifts an open draft with its content and explicitly
// conflicts a draft whose band is deleted.
test("GROVE-128: a structural edit shifts an open draft and conflicts a deleted one", () => {
  const { grid } = domGrid([{ row: 1, col: 0, value: "x" }]);
  grid.setActive(1, 0);
  grid.beginEdit("draft");
  grid.insertRows(0);
  assert.ok(grid.editing);
  assert.equal(grid.editing!.row, 2); // moved with the content
  assert.equal(grid.editing!.text, "draft");
  grid.deleteRows(2);
  assert.equal(grid.editing, null);
  const conflict = grid.getDraftConflict();
  assert.ok(conflict);
  assert.equal(conflict!.text, "draft");
  grid.destroy();
});

// GROVE-129: confirming an untouched rename field never undoes a peer's change.
test("GROVE-129: confirming an untouched rename does not undo a peer change", () => {
  const { grid, cmds, el } = domGrid();
  const tab = el.querySelector<HTMLElement>('.grove-grid-tab[data-sheet-id="s1"]')!;
  tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
  const input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
  const peer = structuredClone(grid.getEnvelope());
  peer.content.sheets[0].name = "PeerName";
  grid.adoptSnapshot(peer);
  input.dispatchEvent(new Event("blur", { bubbles: true }));
  assert.equal(cmds.length, 0); // nothing submitted
  assert.equal(grid.getSheet().name, "PeerName"); // peer change preserved
  grid.destroy();
});

// GROVE-129: a rejected rename keeps the draft and the explanation visible.
test("GROVE-129: a rejected rename keeps the draft and the error visible", () => {
  const wb = newEnvelope();
  const el = document.createElement("div");
  document.body.appendChild(el);
  let grid: GroveGrid;
  grid = createGroveGrid({
    workbook: wb,
    element: el,
    submitCommand: (cmd) => {
      if (cmd.type === "workbook.renameSheet") throw new Error("rename rejected");
      return apply(grid.getEnvelope(), cmd);
    },
  });
  const tab = el.querySelector<HTMLElement>('.grove-grid-tab[data-sheet-id="s1"]')!;
  tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
  const input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
  input.value = "New";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.ok(el.querySelector(".grove-grid-tab-rename")); // draft kept
  assert.ok(el.querySelector(".grove-grid-actionerror")); // error visible
  assert.equal(grid.getSheet().name, "Sheet1"); // unchanged
  grid.destroy();
});

// GROVE-137: a stored name may legitimately carry leading/trailing spaces or embedded
// line breaks (the API does not trim). The single-line rename field displays a sanitized
// form, so confirming it untouched must submit nothing and preserve the stored name byte
// for byte — comparing the trimmed input to the stored name used to rewrite it.
test("GROVE-137: confirming an untouched rename preserves the stored name byte for byte", () => {
  for (const stored of [" Q4 ", "A\nB", "A\r\nB"]) {
    const { grid, cmds, el } = domGrid();
    grid.renameSheet("s1", stored); // valid API-created name, not trimmed on store
    assert.equal(grid.getSheet().name, stored);
    const baseline = cmds.length;
    const tab = el.querySelector<HTMLElement>('.grove-grid-tab[data-sheet-id="s1"]')!;
    // Enter without typing.
    tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
    let input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    assert.equal(cmds.length, baseline, `Enter rewrote ${JSON.stringify(stored)}`);
    assert.equal(grid.getSheet().name, stored);
    assert.equal(el.querySelector(".grove-grid-tab-rename"), null);
    // Blur without typing.
    tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
    input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
    input.dispatchEvent(new Event("blur", { bubbles: true }));
    assert.equal(cmds.length, baseline, `blur rewrote ${JSON.stringify(stored)}`);
    assert.equal(grid.getSheet().name, stored);
    grid.destroy();
  }
});

// GROVE-137: intentional edits still use the trimming policy, and an edited draft still
// conflicts with a peer rename instead of overwriting it.
test("GROVE-137: intentional edits trim and edited drafts keep conflict handling", () => {
  const { grid, cmds, el } = domGrid();
  grid.renameSheet("s1", " Q4 ");
  let baseline = cmds.length;
  const tab = el.querySelector<HTMLElement>('.grove-grid-tab[data-sheet-id="s1"]')!;
  // An intentional edit is trimmed before submission.
  tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
  let input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
  input.value = "  Q4  ";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds.length, baseline + 1);
  assert.equal(cmds[cmds.length - 1].name, "Q4");
  assert.equal(grid.getSheet().name, "Q4");
  // An edited draft against a peer rename surfaces a conflict and submits nothing.
  grid.renameSheet("s1", " Q4 ");
  baseline = cmds.length;
  tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
  input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
  const peer = structuredClone(grid.getEnvelope());
  peer.content.sheets[0].name = "Peer";
  grid.adoptSnapshot(peer);
  input.value = "Mine";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds.length, baseline);
  assert.ok(el.querySelector(".grove-grid-tab-rename")); // draft kept
  assert.ok(el.querySelector(".grove-grid-actionerror")); // conflict visible
  assert.equal(grid.getSheet().name, "Peer");
  grid.destroy();
});

// GROVE-130: a discarded optimistic structural edit restores the confirmed selection
// and republishes presence.
test("GROVE-130: a discarded structural edit restores the confirmed selection", () => {
  const wb = newEnvelope();
  wb.content.sheets[0].cells = [
    { row: 0, col: 0, value: "a" },
    { row: 1, col: 0, value: "b" },
  ];
  const el = document.createElement("div");
  document.body.appendChild(el);
  const seen: { row: number; col: number }[] = [];
  let grid: GroveGrid;
  grid = createGroveGrid({
    workbook: wb,
    element: el,
    submitCommand: (cmd) => apply(grid.getEnvelope(), cmd),
    onSelection: (s) => seen.push({ ...s.focus }),
  });
  grid.setActive(1, 0); // A2
  const confirmed = structuredClone(grid.getEnvelope());
  grid.insertRows(1); // optimistic shift moves the cursor to A3
  assert.deepEqual(grid.active, { row: 2, col: 0 });
  grid.adoptSnapshot(confirmed); // rejection + discard rolls back to the confirmed head
  assert.deepEqual(grid.active, { row: 1, col: 0 }); // restored to A2
  assert.deepEqual(grid.getSelection(), { anchor: { row: 1, col: 0 }, focus: { row: 1, col: 0 } });
  assert.deepEqual(seen[seen.length - 1], { row: 1, col: 0 }); // presence republished
  grid.destroy();
});

// GROVE-131: the menu is clamped inside a narrow viewport so every action is reachable.
test("GROVE-131: the menu stays inside a narrow viewport", () => {
  const { grid, el } = domGrid();
  const win = el.ownerDocument.defaultView!;
  const ow = win.innerWidth;
  const oh = win.innerHeight;
  Object.defineProperty(win, "innerWidth", { value: 500, configurable: true });
  Object.defineProperty(win, "innerHeight", { value: 330, configurable: true });
  try {
    const td = el.querySelector<HTMLElement>('td[data-row="4"][data-col="3"]')!;
    td.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 480, clientY: 320 }));
    const menu = el.querySelector<HTMLElement>(".grove-grid-menu")!;
    const left = parseInt(menu.style.left, 10);
    const top = parseInt(menu.style.top, 10);
    const mw = menu.offsetWidth || 168;
    const mh = menu.offsetHeight || 6 * 30 + 8;
    assert.ok(left >= 0 && left + mw <= 500);
    assert.ok(top >= 0 && top + mh <= 330);
  } finally {
    Object.defineProperty(win, "innerWidth", { value: ow, configurable: true });
    Object.defineProperty(win, "innerHeight", { value: oh, configurable: true });
  }
  grid.destroy();
});

// GROVE-136: in a viewport shorter than the menu, repositioning alone leaves the bottom
// actions clipped below the screen. The menu must cap its height to the viewport and
// scroll internally so all six actions stay reachable, while a viewport tall enough to
// fit it keeps the normal clamped placement (GROVE-131) with no height cap.
test("GROVE-136: the menu caps its height and scrolls in a short viewport", () => {
  const { grid, el } = domGrid();
  const win = el.ownerDocument.defaultView!;
  const ow = win.innerWidth;
  const oh = win.innerHeight;
  Object.defineProperty(win, "innerWidth", { value: 500, configurable: true });
  try {
    const td = el.querySelector<HTMLElement>('td[data-row="4"][data-col="3"]')!;
    // 140px tall: the six-action menu estimates 188px, so it must cap and scroll.
    Object.defineProperty(win, "innerHeight", { value: 140, configurable: true });
    td.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 480, clientY: 130 }));
    let menu = el.querySelector<HTMLElement>(".grove-grid-menu")!;
    const items = menu.querySelectorAll<HTMLElement>(".grove-grid-menu-item");
    assert.equal(items.length, 6);
    // The previously clipped bottom action is present and reachable.
    assert.equal(items[items.length - 1].textContent, "Delete column");
    assert.equal(menu.style.top, "0px");
    assert.equal(menu.style.maxHeight, "140px");
    assert.equal(menu.style.overflowY, "auto");
    assert.ok(parseInt(menu.style.maxHeight, 10) <= 140);
    // Keyboard focus reaches the last action inside the scroll container.
    items[items.length - 1].focus();
    assert.equal(el.ownerDocument.activeElement, items[items.length - 1]);
    // Dismiss, then reopen in a tall viewport: placement is retained and uncapped.
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
    assert.equal(el.querySelector(".grove-grid-menu"), null);
    Object.defineProperty(win, "innerHeight", { value: 330, configurable: true });
    td.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 480, clientY: 320 }));
    menu = el.querySelector<HTMLElement>(".grove-grid-menu")!;
    const top = parseInt(menu.style.top, 10);
    const mh = menu.offsetHeight || 6 * 30 + 8;
    assert.ok(top >= 0 && top + mh <= 330);
    assert.equal(menu.style.maxHeight, "");
  } finally {
    Object.defineProperty(win, "innerWidth", { value: ow, configurable: true });
    Object.defineProperty(win, "innerHeight", { value: oh, configurable: true });
  }
  grid.destroy();
});

// GROVE-145: a draft that only adds surrounding spaces trims back to the opening name, so
// confirming it submits nothing and never conflicts with a peer rename. Real name changes
// still trim and use the peer-conflict path, and untouched spaced/line-break names stay
// intact (GROVE-137).
test("GROVE-145: a spaces-only rename draft is a no-op, even against a peer rename", () => {
  const { grid, cmds, el } = domGrid();
  const tab = el.querySelector<HTMLElement>('.grove-grid-tab[data-sheet-id="s1"]')!;
  // Enter with only added surrounding spaces.
  tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
  let input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
  input.value = "  Sheet1  ";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
  assert.equal(cmds.length, 0);
  assert.equal(grid.getSheet().name, "Sheet1");
  assert.equal(el.querySelector(".grove-grid-tab-rename"), null);
  // Blur with only added spaces while a peer renames: preserve the peer, no conflict.
  tab.dispatchEvent(new MouseEvent("dblclick", { bubbles: true, cancelable: true }));
  input = el.querySelector<HTMLInputElement>(".grove-grid-tab-rename")!;
  input.value = "  Sheet1  ";
  input.dispatchEvent(new Event("input", { bubbles: true }));
  const peer = structuredClone(grid.getEnvelope());
  peer.content.sheets[0].name = "Peer";
  grid.adoptSnapshot(peer);
  input.dispatchEvent(new Event("blur", { bubbles: true }));
  assert.equal(cmds.length, 0);
  assert.equal(grid.getSheet().name, "Peer");
  assert.equal(el.querySelector(".grove-grid-tab-rename"), null);
  assert.equal(el.querySelector(".grove-grid-actionerror"), null);
  grid.destroy();
});