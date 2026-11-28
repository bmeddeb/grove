// Grove-owned editor styling. Hosts can inject this stylesheet or override it;
// the editor surface does not depend on any host CSS framework.
export const groveCSS = `
.grove-editor { font-family: system-ui, sans-serif; line-height: 1.6; color: #1a1d21; }
.grove-editor:focus { outline: none; }
.grove-editor p { margin: 0 0 0.5em; }
.grove-editor h1 { font-size: 1.8em; margin: 0.6em 0 0.4em; }
.grove-editor h2 { font-size: 1.4em; margin: 0.6em 0 0.4em; }
.grove-editor ul, .grove-editor ol { padding-left: 1.4em; margin: 0 0 0.5em; }
.grove-editor code { font-family: ui-monospace, monospace; background: #f2f3f5; padding: 0.1em 0.3em; border-radius: 3px; }
.grove-editor a { color: #2563eb; text-decoration: underline; }
.grove-toolbar { display: flex; flex-wrap: wrap; gap: 4px; margin-bottom: 8px; }
.grove-toolbar button { font: inherit; padding: 2px 8px; border: 1px solid #d4d7dc; background: #fff; border-radius: 4px; cursor: pointer; }
.grove-toolbar button:hover { background: #f2f3f5; }
`;

export function injectGroveStyles(doc: Document = document): void {
  if (doc.getElementById("grove-styles")) return;
  const style = doc.createElement("style");
  style.id = "grove-styles";
  style.textContent = groveCSS;
  doc.head.appendChild(style);
}