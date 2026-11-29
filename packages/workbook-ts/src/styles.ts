// Grove-owned grid styling. Hosts can inject this stylesheet or override it; the
// grid surface does not depend on any host CSS framework.
export const groveGridCSS = `
.grove-grid { font-family: system-ui, sans-serif; color: #1a1d21; outline: none; }
.grove-grid-formulabar { display: flex; align-items: center; gap: 6px; margin-bottom: 6px; }
.grove-grid-namebox { min-width: 48px; padding: 2px 6px; border: 1px solid #d4d7dc; border-radius: 4px; font: inherit; text-align: center; background: #fff; }
.grove-grid-formulainput { flex: 1; padding: 2px 6px; border: 1px solid #d4d7dc; border-radius: 4px; font: inherit; }
.grove-grid-table { border-collapse: collapse; table-layout: fixed; }
.grove-grid-table th, .grove-grid-table td { border: 1px solid #e2e5e9; padding: 0; height: 24px; }
.grove-grid-corner, .grove-grid-colhead, .grove-grid-rowhead { background: #f7f8fa; color: #6b7280; font-weight: 500; font-size: 12px; text-align: center; min-width: 40px; }
.grove-grid-rowhead { min-width: 32px; }
.grove-grid-cell { min-width: 80px; max-width: 240px; padding: 0 4px; font-size: 13px; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; cursor: cell; background: #fff; }
.grove-grid-cell.selected { background: #e8f0fe; }
.grove-grid-cell.active { outline: 2px solid #2563eb; outline-offset: -2px; }
.grove-grid-cell.error { color: #dc2626; }
.grove-grid-editor { width: 100%; height: 100%; border: none; outline: none; padding: 0 4px; font: inherit; font-size: 13px; box-sizing: border-box; }
.grove-grid-tabs { display: flex; gap: 4px; margin-top: 6px; }
.grove-grid-tab { font: inherit; font-size: 12px; padding: 2px 10px; border: 1px solid #d4d7dc; background: #fff; border-radius: 4px 4px 0 0; cursor: pointer; }
.grove-grid-tab.active { background: #e8f0fe; border-bottom-color: #e8f0fe; font-weight: 600; }
`;

export function injectGroveGridStyles(doc: Document = document): void {
  if (doc.getElementById("grove-grid-styles")) return;
  const style = doc.createElement("style");
  style.id = "grove-grid-styles";
  style.textContent = groveGridCSS;
  doc.head.appendChild(style);
}