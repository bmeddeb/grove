// Framework-neutral Grove editor over ProseMirror. The conforming Grove core is
// the command executor; ProseMirror holds the document and provides the editing
// surface, keymap, and undo/redo. Mounts into a DOM element when provided, or runs
// headlessly (EditorState only) for tests and automation.
import { EditorState, NodeSelection, Selection, TextSelection, Transaction, type Command as PMCommand } from "prosemirror-state";
import { Slice, type Node as PMNode } from "prosemirror-model";
import { EditorView } from "prosemirror-view";
import { history, undo, redo } from "prosemirror-history";
import { keymap } from "prosemirror-keymap";
import { baseKeymap } from "prosemirror-commands";
import { groveSchema } from "./schema.js";
import { toPM, fromPM, pmSchemaVersion } from "./convert.js";
import { sanitizeHTML, plainTextNodes } from "./paste.js";
import { apply, canonicalJSON, contentHash, GroveError, IMAGE_SCHEMA_VERSION, normalize, normalizeString, SCHEMA_NAME, SCHEMA_VERSION, TABLE_SCHEMA_VERSION, validate, type Command, type Envelope, type PageSetup } from "./document.js";
import { imageNodeView, type ImageAssetResolver } from "./image.js";
import { PagePreview } from "./page-preview.js";

export type { ImageAssetResolver } from "./image.js";

export interface GroveEditorOptions {
  doc: Envelope;
  element?: HTMLElement;
  onChange?: (env: Envelope, hash: string) => void;
  submitCommand?: (command: Command) => Envelope;
  submitTransaction?: (transaction: Transaction) => Envelope | false;
  /** Return true when the host handles the history action. */
  handleHistory?: (direction: "undo" | "redo") => boolean;
  onSelection?: (selection: Selection) => void;
  resolveImage?: ImageAssetResolver;
}

export function newBlockId(): string {
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, "0")).join("");
}

// Native ProseMirror commands (Enter/split, paste) copy block attrs verbatim,
// which duplicates stable IDs. Grove requires unique block IDs, so reassign a
// fresh ID to any block whose ID already appeared earlier in the document.
function ensureUniqueBlockIds(tr: Transaction): void {
  if (!tr.docChanged) return;
  const seen = new Set<string>();
  const fixes: Array<{ pos: number; attrs: Record<string, any> }> = [];
  tr.doc.descendants((node, pos) => {
    if (!["paragraph", "heading", "table", "image"].includes(node.type.name)) return;
    const id = node.attrs.id as string;
    if (!id || seen.has(id)) fixes.push({ pos, attrs: { ...node.attrs, id: newBlockId() } });
    else seen.add(id);
  });
  for (const fix of fixes) tr.setNodeMarkup(fix.pos, undefined, fix.attrs);
}

function normalizePastedBlock(tr: Transaction): void {
  const { $from } = tr.selection;
  const runs: PMNode[] = [];
  let changed = false;
  let caret = 0;
  $from.parent.forEach((node, offset) => {
    const original = node.text!;
    const text = normalizeString(original);
    if (text !== original) changed = true;
    runs.push(text === original ? node : groveSchema.text(text, node.marks));
    if (offset < $from.parentOffset) caret += normalizeString(original.slice(0, $from.parentOffset - offset)).length;
  });
  if (changed) {
    const start = $from.start();
    tr.replaceWith(start, $from.end(), runs);
    tr.setSelection(TextSelection.create(tr.doc, start + caret));
  }
}

export class GroveEditor {
  state: EditorState;
  view?: EditorView;
  private env: Envelope;
  private onChange?: (env: Envelope, hash: string) => void;
  private submitCommand?: GroveEditorOptions["submitCommand"];
  private submitTransaction?: GroveEditorOptions["submitTransaction"];
  private readonly handleHistory?: GroveEditorOptions["handleHistory"];
  private onSelection?: GroveEditorOptions["onSelection"];
  private readonly retryImageLoads = new Set<(assetId: string) => void>();
  private pagePreview?: PagePreview;

  constructor(opts: GroveEditorOptions) {
    this.env = opts.doc;
    this.onChange = opts.onChange;
    this.submitCommand = opts.submitCommand;
    this.submitTransaction = opts.submitTransaction;
    this.handleHistory = opts.handleHistory;
    this.onSelection = opts.onSelection;
    this.state = this.createState(opts.doc);
    if (opts.element) {
      const resolveImage = opts.resolveImage;
      this.view = new EditorView(opts.element, {
        state: this.state,
        dispatchTransaction: (tr) => this.dispatchNative(tr),
        nodeViews: resolveImage ? {
          image: (node, view) => imageNodeView(node, view.dom.ownerDocument, resolveImage, this.retryImageLoads),
        } : undefined,
        // Browser menu and gesture undo can arrive without a keyboard event.
        handleDOMEvents: this.handleHistory ? {
          beforeinput: (view, event) => {
            if (!view.editable) return false;
            if (event.inputType !== "historyUndo" && event.inputType !== "historyRedo") return false;
            const handled = this.handleHistory?.(event.inputType === "historyUndo" ? "undo" : "redo") ?? false;
            if (handled) event.preventDefault();
            return handled;
          },
        } : undefined,
        // Route native clipboard events through Grove's sanitizing paste handler
        // instead of ProseMirror's default clipboard parsing, so the content
        // allowlist (marks, safe link schemes, dropped scripts) governs Cmd/Ctrl+V.
        handlePaste: (_view: EditorView, event: ClipboardEvent) => {
          const data = event.clipboardData;
          if (!data) return false;
          const html = data.getData("text/html");
          const text = data.getData("text/plain");
          if (!html && !text) return false;
          this.paste(html || null, text || null);
          return true;
        },
      });
      this.pagePreview = new PagePreview(this.view);
      this.pagePreview.update(this.env.pageSetup);
    }
  }

  private readonly undoCommand: PMCommand = (state, dispatch) =>
    dispatch && this.handleHistory?.("undo") ? true : undo(state, dispatch);

  private readonly redoCommand: PMCommand = (state, dispatch) =>
    dispatch && this.handleHistory?.("redo") ? true : redo(state, dispatch);

  private createState(env: Envelope): EditorState {
    return EditorState.create({
      schema: groveSchema,
      doc: toPM(env),
      plugins: [
        history(),
        keymap({ ...baseKeymap, "Mod-z": this.undoCommand, "Mod-y": this.redoCommand, "Mod-Shift-z": this.redoCommand }),
      ],
    });
  }

  private dispatchNative(tr: Transaction, inlinePaste = false): void {
    // With a submitTransaction hook the host owns intent conversion (and split
    // IDs); otherwise fix duplicated block IDs from native commands here.
    if (!this.submitTransaction) ensureUniqueBlockIds(tr);
    if (tr.docChanged) {
      const version = Math.max(pmSchemaVersion(tr.doc), this.env.schemaVersion);
      if (version !== tr.doc.attrs.schemaVersion) tr.setDocAttribute("schemaVersion", version);
    }
    const result = this.submitTransaction?.(tr);
    if (result === false) {
      this.view?.updateState(this.state);
      return;
    }
    // A combining character can compose with existing text after the core
    // accepts the paste. Keep the rendered cursor aligned with core offsets.
    if (inlinePaste && result) normalizePastedBlock(tr);
    this.dispatch(tr, result);
  }

  private dispatch(tr: Transaction, submitted?: Envelope): void {
    if (!submitted && tr.docChanged) {
      const { content, schemaVersion, pageSetup } = fromPM(tr.doc);
      const rebuilt = { ...this.env, schemaVersion, content };
      if (pageSetup) rebuilt.pageSetup = pageSetup;
      else delete rebuilt.pageSetup;
      normalize(rebuilt);
      if (schemaVersion >= TABLE_SCHEMA_VERSION) {
        try {
          validate(rebuilt);
        } catch (error) {
          if (!(error instanceof GroveError)) throw error;
          // A native edit can fit the ProseMirror tree while violating Grove's schema.
          this.view?.updateState(this.state);
          return;
        }
      }
      submitted = rebuilt;
    }
    this.state = this.state.apply(tr);
    this.view?.updateState(this.state);
    if (submitted) {
      this.env = submitted;
      this.pagePreview?.update(this.env.pageSetup);
    }
    // Only content changes trigger a save; selection-only transactions notify
    // onSelection but never onChange.
    if (tr.docChanged) {
      this.onChange?.(this.env, contentHash(this.env));
    }
    this.onSelection?.(this.state.selection);
  }

  // apply executes a Grove command via the conforming core and syncs the PM doc,
  // recording the change in PM history so undo/redo work.
  apply(cmd: Command): Envelope {
    const result = this.submitCommand ? this.submitCommand(cmd) : apply(this.env, cmd);
    const pm = toPM(result);
    const tr = this.state.tr;
    // Keep the body selection and its native view nodes for layout-only edits.
    if (cmd.type !== "document.setPageSetup" || !tr.doc.content.eq(pm.content))
      tr.replaceWith(0, tr.doc.content.size, pm.content);
    if (tr.doc.attrs.schemaVersion !== result.schemaVersion)
      tr.setDocAttribute("schemaVersion", result.schemaVersion);
    if (canonicalJSON(tr.doc.attrs.pageSetup) !== canonicalJSON(result.pageSetup))
      tr.setDocAttribute("pageSetup", pm.attrs.pageSetup);
    if (cmd.type === "document.insertTable") {
      tr.doc.descendants((node, pos) => {
        if (node.type.name === "paragraph" && node.attrs.id === `${cmd.newId}:1`)
          tr.setSelection(TextSelection.create(tr.doc, pos + 1));
      });
    } else if (cmd.type === "document.insertImage") {
      tr.doc.forEach((node, pos) => {
        if (node.type.name === "image" && node.attrs.id === cmd.newId)
          tr.setSelection(NodeSelection.create(tr.doc, pos));
      });
    } else if (cmd.type === "document.removeTable" || cmd.type === "document.removeImage") {
      const type = cmd.type === "document.removeTable" ? "table" : "image";
      let removedAt = 0;
      this.state.doc.forEach((node, pos) => {
        if (node.type.name === type && node.attrs.id === cmd.target.nodeId) removedAt = pos;
      });
      tr.setSelection(Selection.near(tr.doc.resolve(Math.min(removedAt, tr.doc.content.size))));
    }
    this.dispatch(tr, result);
    return this.env;
  }

  getEnvelope(): Envelope {
    return this.env;
  }

  setPageSetup(pageSetup?: PageSetup | null): Envelope {
    return this.apply({
      type: "document.setPageSetup", target: { nodeId: "", from: 0, to: 0 }, pageSetup,
    });
  }

  // Insert a rectangular table after the current top-level block or table.
  insertTable(rows = 2, cols = 2): Envelope {
    const selected = this.selectionRootBlock();
    const nodeId = selected?.attrs.id ?? "";
    return this.apply({
      type: "document.insertTable", target: { nodeId, from: 0, to: 0 },
      newId: newBlockId(), rows, cols,
    });
  }

  removeSelectedTable(): void {
    const selected = this.selectionRootBlock();
    if (selected?.type.name !== "table") return;
    this.apply({
      type: "document.removeTable", target: { nodeId: selected.attrs.id, from: 0, to: 0 },
    });
  }

  // Attach an uploaded image after the current addressable root block.
  insertImage(assetId: string, alt?: string): Envelope {
    const nodeId = this.selectionRootBlock()?.attrs.id ?? "";
    return this.apply({
      type: "document.insertImage", target: { nodeId, from: 0, to: 0 },
      newId: newBlockId(), assetId, ...(alt !== undefined ? { alt } : {}),
    });
  }

  removeSelectedImage(): void {
    const selected = this.selectionRootBlock();
    if (selected?.type.name !== "image") return;
    this.apply({
      type: "document.removeImage", target: { nodeId: selected.attrs.id, from: 0, to: 0 },
    });
  }

  // An optimistic upload reference can become readable after server confirmation.
  retryImageLoad(assetId: string): void {
    for (const retry of this.retryImageLoads) retry(assetId);
  }

  private selectionRootBlock() {
    const selection = this.state.selection;
    if (selection instanceof NodeSelection && selection.$from.depth === 0) return selection.node;
    return selection.$from.depth > 0 ? selection.$from.node(1) : null;
  }

  // selectionBlockTarget maps the current selection to its block's full code-point
  // range, for block-level toolbar actions.
  selectionBlockTarget(): { nodeId: string; from: number; to: number } | null {
    const { $from } = this.state.selection;
    for (let d = $from.depth; d > 0; d--) {
      const node = $from.node(d);
      if (node.type.name === "paragraph" || node.type.name === "heading") {
        return {
          nodeId: node.attrs.id,
          from: 0,
          to: Array.from(node.textContent).length,
        };
      }
    }
    return null;
  }

  // selectionRangeTarget maps the current selection to a Grove code-point range
  // within its block, for inline toolbar actions (bold/italic/code/link). Offsets
  // count Unicode code points (so emoji count as one), matching the Grove core.
  // A selection extending past the block is clamped to the block's text.
  selectionRangeTarget(): { nodeId: string; from: number; to: number } | null {
    const sel = this.state.selection;
    const { $from } = sel;
    let blockDepth = 0;
    let nodeId = "";
    for (let d = $from.depth; d > 0; d--) {
      const node = $from.node(d);
      if (node.type.name === "paragraph" || node.type.name === "heading") {
        blockDepth = d;
        nodeId = node.attrs.id;
        break;
      }
    }
    if (!blockDepth) return null;
    const blockStart = $from.start(blockDepth);
    const blockEnd = $from.end(blockDepth);
    const fromPos = Math.max(sel.from, blockStart);
    const toPos = Math.min(sel.to, blockEnd);
    const from = Array.from(this.state.doc.textBetween(blockStart, fromPos, "")).length;
    const to = Array.from(this.state.doc.textBetween(blockStart, toPos, "")).length;
    return { nodeId, from, to };
  }

  // insertNodes inserts Grove inline/block nodes at the current selection.
  insertNodes(nodes: Envelope["content"][]): void {
    const schemaVersion = nodes.some((node) => node.type === "image") ? IMAGE_SCHEMA_VERSION
      : nodes.some((node) => node.type === "table") ? TABLE_SCHEMA_VERSION : SCHEMA_VERSION;
    const pm = toPM({ schema: SCHEMA_NAME, schemaVersion, content: { type: "doc", content: nodes } });
    const { $to } = this.state.selection;
    const tr = schemaVersion > SCHEMA_VERSION
      ? this.state.tr.insert($to.depth > 0 ? $to.after(1) : $to.pos, pm.content)
      : this.state.tr.replaceSelection(new Slice(pm.content, 0, 0));
    this.dispatchNative(tr);
  }

  // paste sanitizes clipboard HTML/plain text into Grove nodes and inserts them.
  paste(html: string | null, text: string | null): void {
    const selection = this.state.selection;
    if (this.submitTransaction && !html && text && !/[\r\n]/.test(text)
      && selection instanceof TextSelection && selection.$from.sameParent(selection.$to) && selection.$from.parent.isTextblock) {
      const { parent, parentOffset } = selection.$from;
      // Grove inherits from the preceding character or from the first character
      // at offset zero. ProseMirror can choose different marks for a replacement.
      const marks = parent.childAfter(Math.max(0, parentOffset - 1)).node?.marks;
      const inline = groveSchema.text(normalizeString(text), marks);
      this.dispatchNative(this.state.tr.replaceSelectionWith(inline, false).scrollIntoView(), true);
      return;
    }
    const nodes = html ? sanitizeHTML(html) : plainTextNodes(text ?? "");
    if (nodes.length) this.insertNodes(nodes);
  }

  hash(): string {
    return contentHash(this.env);
  }

  undo(): void {
    this.undoCommand(this.state, (tr) => this.dispatchNative(tr));
  }

  redo(): void {
    this.redoCommand(this.state, (tr) => this.dispatchNative(tr));
  }

  destroy(): void {
    this.view?.destroy();
    this.pagePreview?.destroy();
  }

  // reset replaces the document and clears ProseMirror's local history.
  reset(env: Envelope): void {
    const state = this.createState(env);
    this.env = env;
    this.state = state;
    this.view?.updateState(this.state);
    this.pagePreview?.update(env.pageSetup);
  }
}

export function createGroveEditor(opts: GroveEditorOptions): GroveEditor {
  return new GroveEditor(opts);
}
