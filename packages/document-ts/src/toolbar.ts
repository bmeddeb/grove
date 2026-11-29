// Framework-neutral toolbar: builds DOM buttons wired to editor commands and
// plugin-contributed items. Hosts may supply their own chrome instead.
import type { GroveEditor } from "./editor.js";
import { defaultToolbarItems, type GrovePlugin, type ToolbarItem } from "./plugins.js";

export interface ToolbarOptions {
  plugins?: GrovePlugin[];
  linkHref?: () => string;
}

export interface Toolbar {
  items: ToolbarItem[];
  buttons: Map<string, HTMLButtonElement>;
  destroy: () => void;
}

export function createToolbar(editor: GroveEditor, container: HTMLElement, opts: ToolbarOptions = {}): Toolbar {
  const plugins = opts.plugins ?? [];
  const items: ToolbarItem[] = [
    ...defaultToolbarItems(opts.linkHref),
    { id: "insert-table", label: "Insert table", run: (e) => { e.insertTable(); e.view?.focus(); } },
    { id: "remove-table", label: "Remove table", run: (e) => { e.removeSelectedTable(); e.view?.focus(); } },
    ...plugins.flatMap((p) => p.toolbarItems ?? []),
  ];
  const buttons = new Map<string, HTMLButtonElement>();
  const cleanups: Array<() => void> = [];

  for (const item of items) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.textContent = item.label;
    btn.dataset.groveItem = item.id;
    const onClick = () => item.run(editor);
    btn.addEventListener("click", onClick);
    container.appendChild(btn);
    buttons.set(item.id, btn);
    cleanups.push(() => {
      btn.removeEventListener("click", onClick);
      btn.remove();
    });
  }

  for (const p of plugins) {
    p.onMount?.(editor);
    p.chrome?.(container, editor);
  }

  return {
    items,
    buttons,
    destroy: () => cleanups.forEach((fn) => fn()),
  };
}
