// Optional React adapter over the framework-neutral Grove editor. The core does
// not depend on React; this is a thin host convenience.
import { useEffect, useRef } from "react";
import { createGroveEditor, type GroveEditor } from "./editor.js";
import type { Envelope } from "./document.js";
import { injectGroveStyles } from "./styles.js";

export interface GroveEditorViewProps {
  doc: Envelope;
  onChange?: (env: Envelope, hash: string) => void;
  onReady?: (editor: GroveEditor) => void;
  className?: string;
}

export function GroveEditorView({ doc, onChange, onReady, className }: GroveEditorViewProps) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    injectGroveStyles(el.ownerDocument);
    const editor = createGroveEditor({ doc, element: el, onChange });
    onReady?.(editor);
    return () => editor.destroy();
    // Mount once with the initial document; hosts drive updates via the editor.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return <div ref={ref} className={"grove-editor " + (className ?? "")} />;
}