// ProseMirror substrate tests: canonical round-trip fidelity, editor conformance
// against the shared corpus, and undo/redo over the PM history.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { toPM, fromPM } from "./convert.js";
import { createGroveEditor } from "./editor.js";
import {
  canonicalJSON,
  contentHash,
  normalize,
  validate,
  GroveError,
  type Envelope,
} from "./document.js";

const corpusPath = resolve(process.cwd(), "../../core/document/testdata/corpus.json");
const corpus = JSON.parse(readFileSync(corpusPath, "utf8")) as {
  cases: Array<{ name: string; base: any; command: any; expect?: any }>;
};

const normCanon = (e: Envelope): string => {
  const c = structuredClone(e);
  normalize(c);
  return canonicalJSON(c);
};

const isValid = (e: Envelope): boolean => {
  try {
    validate(e);
    return true;
  } catch {
    return false;
  }
};

for (const tc of corpus.cases) {
  test(`round-trip: ${tc.name}`, (t) => {
    if (!isValid(tc.base)) return t.skip("invalid base cannot be represented in PM");
    assert.equal(normCanon(fromPM(toPM(tc.base))), normCanon(tc.base));
    if (tc.expect?.snapshot)
      assert.equal(normCanon(fromPM(toPM(tc.expect.snapshot))), normCanon(tc.expect.snapshot));
  });

  test(`editor conforms: ${tc.name}`, (t) => {
    if (!isValid(tc.base)) return t.skip("invalid base cannot be represented in PM");
    const editor = createGroveEditor({ doc: tc.base });
    if (tc.expect?.error) {
      assert.throws(
        () => editor.apply(tc.command),
        (e: unknown) => e instanceof GroveError && e.code === tc.expect.error,
      );
      return;
    }
    editor.apply(tc.command);
    assert.equal(normCanon(editor.getEnvelope()), normCanon(tc.expect.snapshot));
    assert.equal(editor.hash(), tc.expect.hash);
  });
}

test("editor undo/redo restores prior snapshots", () => {
  const base: Envelope = {
    schema: "grove.document",
    schemaVersion: 1,
    content: {
      type: "doc",
      content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "Hello" }] }],
    },
  };
  const editor = createGroveEditor({ doc: base });
  editor.apply({ type: "document.insertText", target: { nodeId: "p1", from: 5, to: 5 }, text: "!" });
  assert.equal(editor.hash(), contentHash({ ...base, content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "Hello!" }] }] } }));
  editor.undo();
  assert.equal(normCanon(editor.getEnvelope()), normCanon(base));
  editor.redo();
  assert.equal(
    normCanon(editor.getEnvelope()),
    normCanon({ ...base, content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p1" }, content: [{ type: "text", text: "Hello!" }] }] } }),
  );
});