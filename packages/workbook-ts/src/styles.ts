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
.grove-grid-tabs { display: flex; gap: 4px; margin-top: 6px; align-items: center; }
.grove-grid-tab { display: flex; align-items: center; gap: 4px; font: inherit; font-size: 12px; padding: 2px 6px 2px 10px; border: 1px solid #d4d7dc; background: #fff; border-radius: 4px 4px 0 0; cursor: pointer; }
.grove-grid-tab.active { background: #e8f0fe; border-bottom-color: #e8f0fe; font-weight: 600; }
.grove-grid-tab-label { white-space: nowrap; }
.grove-grid-tab-close { font: inherit; font-size: 12px; line-height: 1; border: none; background: none; cursor: pointer; color: #6b7280; padding: 0 2px; border-radius: 3px; }
.grove-grid-tab-close:hover { background: #d4d7dc; color: #1a1d21; }
.grove-grid-tab-close:disabled { cursor: default; }
.grove-grid-tab-add { font: inherit; font-size: 14px; line-height: 1; padding: 2px 8px; border: 1px solid #d4d7dc; background: #fff; border-radius: 4px; cursor: pointer; color: #6b7280; }
.grove-grid-tab-add:hover { background: #e8f0fe; }
.grove-grid-tab-rename { font: inherit; font-size: 12px; padding: 0 2px; border: 1px solid #2563eb; border-radius: 3px; min-width: 40px; }
.grove-grid-menu { position: fixed; z-index: 1000; min-width: 168px; padding: 4px; background: #fff; border: 1px solid #d4d7dc; border-radius: 6px; box-shadow: 0 4px 12px rgba(0,0,0,0.12); display: flex; flex-direction: column; box-sizing: border-box; overflow-y: auto; }
.grove-grid-menu-item { font: inherit; font-size: 13px; text-align: left; padding: 6px 10px; border: none; background: none; border-radius: 4px; cursor: pointer; color: #1a1d21; }
.grove-grid-menu-item:hover { background: #e8f0fe; }
.grove-grid-actionerror { color: #dc2626; font-size: 12px; padding: 4px 6px; }
`;

export function injectGroveGridStyles(doc: Document = document): void {
  if (doc.getElementById("grove-grid-styles")) return;
  const style = doc.createElement("style");
  style.id = "grove-grid-styles";
  style.textContent = groveGridCSS;
  doc.head.appendChild(style);
}