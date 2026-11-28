// Framework-neutral Grove editor over ProseMirror. The conforming Grove core is
// the command executor; ProseMirror holds the document and provides the editing
// surface, keymap, and undo/redo. Mounts into a DOM element when provided, or runs
// headlessly (EditorState only) for tests and automation.
import { EditorState, Transaction } from "prosemirror-state";
import { EditorView } from "prosemirror-view";
import { history, undo, redo } from "prosemirror-history";
import { keymap } from "prosemirror-keymap";
import { baseKeymap } from "prosemirror-commands";
import { groveSchema } from "./schema.js";
import { toPM, fromPM } from "./convert.js";
import { apply, contentHash, normalize, type Command, type Envelope } from "./document.js";

export interface GroveEditorOptions {
  doc: Envelope;
  element?: HTMLElement;
  onChange?: (env: Envelope, hash: string) => void;
}

export class GroveEditor {
  state: EditorState;
  view?: EditorView;
  private env: Envelope;
  private onChange?: (env: Envelope, hash: string) => void;

  constructor(opts: GroveEditorOptions) {
    this.env = opts.doc;
    this.onChange = opts.onChange;
    this.state = EditorState.create({
      schema: groveSchema,
      doc: toPM(opts.doc),
      plugins: [
        history(),
        keymap({ ...baseKeymap, "Mod-z": undo, "Mod-y": redo, "Mod-Shift-z": redo }),
      ],
    });
    if (opts.element) {
      this.view = new EditorView(opts.element, {
        state: this.state,
        dispatchTransaction: (tr) => this.dispatch(tr),
      });
    }
  }

  private dispatch(tr: Transaction): void {
    this.state = this.state.apply(tr);
    this.view?.updateState(this.state);
    this.env = fromPM(this.state.doc);
    normalize(this.env);
    this.onChange?.(this.env, contentHash(this.env));
  }

  // apply executes a Grove command via the conforming core and syncs the PM doc,
  // recording the change in PM history so undo/redo work.
  apply(cmd: Command): Envelope {
    const result = apply(this.env, cmd);
    const pm = toPM(result);
    const tr = this.state.tr.replaceWith(0, this.state.doc.content.size, pm.content);
    this.dispatch(tr);
    return this.env;
  }

  getEnvelope(): Envelope {
    return this.env;
  }

  hash(): string {
    return contentHash(this.env);
  }

  undo(): void {
    undo(this.state, (tr) => this.dispatch(tr));
  }

  redo(): void {
    redo(this.state, (tr) => this.dispatch(tr));
  }

  destroy(): void {
    this.view?.destroy();
  }
}

export function createGroveEditor(opts: GroveEditorOptions): GroveEditor {
  return new GroveEditor(opts);
}