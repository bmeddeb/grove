// Modular UI plugin contract: hosts and extensions contribute toolbar items,
// mount hooks, and surrounding chrome without touching the editor core.
import type { GroveEditor } from "./editor.js";

export interface ToolbarItem {
  id: string;
  label: string;
  run: (editor: GroveEditor) => void;
  isActive?: (editor: GroveEditor) => boolean;
}

export interface GrovePlugin {
  id: string;
  toolbarItems?: ToolbarItem[];
  onMount?: (editor: GroveEditor) => void;
  chrome?: (container: HTMLElement, editor: GroveEditor) => void;
}

const fmt = (mark: string): ToolbarItem => ({
  id: mark,
  label: mark[0].toUpperCase() + mark.slice(1),
  run: (e) => {
    const t = e.selectionRangeTarget();
    if (t && t.to > t.from)
      e.apply({ type: "document.formatRange", target: t, mark, action: "toggle" });
  },
});

const block = (blockType: string, level: number | undefined, label: string): ToolbarItem => ({
  id: `block-${blockType}-${level ?? 0}`,
  label,
  run: (e) => {
    const t = e.selectionBlockTarget();
    if (t) e.apply({ type: "document.setBlockType", target: t, blockType, level });
  },
});

const list = (listType: string, label: string): ToolbarItem => ({
  id: listType,
  label,
  run: (e) => {
    const t = e.selectionBlockTarget();
    if (t) e.apply({ type: "document.toggleList", target: t, listType });
  },
});

export function defaultToolbarItems(linkHref: () => string = () => "https://example.com"): ToolbarItem[] {
  return [
    fmt("bold"),
    fmt("italic"),
    fmt("code"),
    {
      id: "link",
      label: "Link",
      run: (e) => {
        const t = e.selectionRangeTarget();
        if (t && t.to > t.from) e.apply({ type: "document.setLink", target: t, href: linkHref() });
      },
    },
    block("heading", 1, "H1"),
    block("heading", 2, "H2"),
    block("paragraph", undefined, "Text"),
    list("bulletList", "Bullet"),
    list("orderedList", "Number"),
    { id: "undo", label: "Undo", run: (e) => e.undo() },
    { id: "redo", label: "Redo", run: (e) => e.redo() },
  ];
}