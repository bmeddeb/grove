import { apply, canonicalJSON, findBlock, type Command, type Envelope, type GNode, type Target } from "./document.js";

export interface AcceptedTextEdit {
  target: Target;
  before: GNode;
}

export function uniqueTextBlock(env: Envelope, id: string): GNode | undefined {
  let block: GNode | undefined;
  const visit = (node: GNode): boolean => {
    if ((node.type === "paragraph" || node.type === "heading") && node.attrs?.id === id) {
      if (block) return false;
      block = node;
    }
    return (node.content ?? []).every(visit);
  };
  return visit(env.content) ? block : undefined;
}

interface InlineRune {
  text: string;
  marks: string;
}

function inlineRunes(block: GNode): InlineRune[] {
  return (block.content ?? []).flatMap((run) => {
    const marks = canonicalJSON(run.marks ?? []);
    return Array.from(run.text ?? "", (text) => ({ text, marks }));
  });
}

function sameRune(a: InlineRune, b: InlineRune): boolean {
  return a.text === b.text && a.marks === b.marks;
}

/** Build an inverse against the actual acknowledged revision, using its committed splice. */
export function inverseTextEdit(edit: AcceptedTextEdit, after: Envelope):
  { command: Command; before: GNode; draft: GNode; exact: boolean } | undefined {
  const { nodeId, from, to } = edit.target;
  const draft = edit.before;
  try {
    const before = uniqueTextBlock(after, nodeId);
    if (!before || before.type !== draft.type || draft.attrs?.id !== nodeId
      || canonicalJSON(before.attrs) !== canonicalJSON(draft.attrs)) return undefined;
    const oldText = inlineRunes(draft);
    const newText = inlineRunes(before);
    if (!Number.isSafeInteger(from) || !Number.isSafeInteger(to) || from < 0 || from > to || to > oldText.length)
      return undefined;
    if (oldText.length === newText.length && oldText.every((rune, i) => sameRune(rune, newText[i])))
      return undefined;

    // Start with the recorded splice to disambiguate repeated text. Include
    // neighboring text only where the accepted edit changed it, such as NFC
    // composition across an insertion boundary.
    const shared = Math.min(oldText.length, newText.length);
    let prefix = 0;
    while (prefix < Math.min(from, shared) && sameRune(oldText[prefix], newText[prefix])) prefix++;
    let suffix = 0;
    const suffixLimit = Math.min(oldText.length - to, shared - prefix);
    while (suffix < suffixLimit
      && sameRune(oldText[oldText.length - 1 - suffix], newText[newText.length - 1 - suffix])) suffix++;

    const command: Command = {
      type: "document.replaceText",
      target: { nodeId, from: prefix, to: newText.length - suffix },
      text: oldText.slice(prefix, oldText.length - suffix).map((rune) => rune.text).join(""),
    };
    // Test exactness on the edited block. A single replaceText inherits one
    // mark set and may be unable to restore deleted formatting exactly.
    const local: Envelope = { schema: after.schema, schemaVersion: after.schemaVersion, content: { type: "doc", content: [before] } };
    const restored = findBlock(apply(local, command), nodeId);
    const restoredText = restored ? inlineRunes(restored) : [];
    const exact = restored !== null && restoredText.length === oldText.length
      && restoredText.every((rune, i) => sameRune(rune, oldText[i]));
    return { command, before, draft, exact };
  } catch {
    return undefined;
  }
}
