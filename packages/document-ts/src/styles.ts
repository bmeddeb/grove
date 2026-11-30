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
.grove-editor table { border-collapse: collapse; margin: 0.5em 0 1em; }
.grove-editor td, .grove-editor th { border: 1px solid #d4d7dc; min-width: 3em; padding: 0.3em 0.5em; text-align: start; vertical-align: top; }
.grove-editor th { background: #f2f3f5; }
.grove-editor td > :last-child, .grove-editor th > :last-child { margin-bottom: 0; }
.grove-editor .grove-doc-image { margin: 0.5em 0 1em; }
.grove-editor .grove-doc-image img { display: block; max-width: 100%; height: auto; }
.grove-editor .grove-doc-image.ProseMirror-selectednode { outline: 2px solid #2563eb; }
.grove-page-preview { display: flex; flex-direction: column; box-sizing: border-box; max-width: 100%; margin-inline: auto; border: 1px solid #d4d7dc; background: #fff; }
.grove-page-preview > .ProseMirror { flex: 1; min-width: 0; overflow-wrap: anywhere; }
.grove-page-header, .grove-page-footer { display: flex; align-items: center; box-sizing: border-box; white-space: pre-wrap; overflow-wrap: anywhere; color: #525963; font: 0.875rem/1.4 system-ui, sans-serif; }
.grove-toolbar { display: flex; flex-wrap: wrap; gap: 4px; margin-bottom: 8px; }
.grove-toolbar button { font: inherit; padding: 2px 8px; border: 1px solid #d4d7dc; background: #fff; border-radius: 4px; cursor: pointer; }
.grove-toolbar button:hover { background: #f2f3f5; }
.grove-page-setup { flex-basis: 100%; max-width: 36rem; }
.grove-page-setup fieldset { border: 1px solid #d4d7dc; display: grid; grid-template-columns: repeat(auto-fit, minmax(11rem, 1fr)); gap: 0.75rem; padding: 0.75rem; }
.grove-page-setup label { display: grid; gap: 0.25rem; font-size: 0.875rem; }
.grove-page-setup :is(input,select,textarea) { box-sizing: border-box; width: 100%; padding: 0.3rem; font: inherit; }
.grove-page-setup-actions { display: flex; flex-wrap: wrap; gap: 0.5rem; margin-top: 0.5rem; }
.grove-page-setup [role=alert] { font-size: 0.875rem; color: #a02720; }
.grove-revision-history { color: #1a1d21; font: 0.9375rem/1.5 system-ui, sans-serif; margin-block-end: 0.75rem; }
.grove-revision-history button, .grove-revision-history select { font: inherit; color: inherit; border: 1px solid #d4d7dc; border-radius: 4px; background: #fff; padding: 0.25rem 0.55rem; }
.grove-revision-history button:hover:not(:disabled) { cursor: pointer; background: #f2f3f5; }
.grove-revision-history button[aria-pressed=true] { border-color: #2563eb; background: #eef4ff; }
.grove-revision-history > section { border: 1px solid #d4d7dc; padding: 0.85rem; margin-block-start: 0.35rem; }
.grove-revision-history h2 { margin: 0 0 0.3rem; font-size: 1.2rem; }
.grove-revision-columns { display: grid; grid-template-columns: minmax(9rem, 0.8fr) minmax(0, 3fr); gap: 1rem; padding-block-start: 0.4rem; }
.grove-revision-columns ul { list-style: none; padding: 0; }
.grove-revision-columns li { margin-block-end: 0.5rem; }
.grove-revision-metadata { color: #4f5863; font-size: 0.82rem; overflow-wrap: anywhere; }
.grove-revision-preview:not(:empty) { border: 1px solid #d4d7dc; border-radius: 4px; margin-block-end: 0.6rem; padding: 0.75rem; overflow-wrap: anywhere; overflow-x: auto; }
.grove-revision-comparison h3 { font-size: 1rem; }
.grove-revision-comparison p { white-space: pre-wrap; overflow-wrap: anywhere; }
.grove-revision-comparison del { background: #ffebe8; }
.grove-revision-comparison ins { background: #e1f5e8; }
@media (max-width: 38rem) { .grove-revision-columns { grid-template-columns: minmax(0, 1fr); } }
`;

export function injectGroveStyles(doc: Document = document): void {
  if (doc.getElementById("grove-styles")) return;
  const style = doc.createElement("style");
  style.id = "grove-styles";
  style.textContent = groveCSS;
  doc.head.appendChild(style);
}
