import assert from "node:assert/strict";
import { test } from "node:test";
import { inverseTextEdit } from "./collaboration-history.js";
import { apply, canonicalJSON, type Command, type Envelope, type GNode } from "./document.js";

function snapshot(content: GNode[]): Envelope {
  return {
    schema: "grove.document", schemaVersion: 1,
    content: { type: "doc", content: [{ type: "paragraph", attrs: { id: "p" }, content }] },
  };
}

function text(value: string): GNode {
  return { type: "text", text: value };
}

function accept(before: Envelope, from: number, to: number, value: string) {
  const command: Command = { type: "document.replaceText", target: { nodeId: "p", from, to }, text: value };
  const after = apply(before, command);
  return { after, inverse: inverseTextEdit({ target: command.target, before: before.content.content![0] }, after) };
}

test("GROVE-149: an inverse retains the committed position within repeated text", () => {
  const before = snapshot([text("aaaa")]);
  const { after, inverse } = accept(before, 1, 1, "a");
  assert.ok(inverse);
  assert.equal(inverse.exact, true);
  assert.deepEqual(inverse.command, { type: "document.replaceText", target: { nodeId: "p", from: 1, to: 2 }, text: "" });
  assert.equal(canonicalJSON(apply(after, inverse.command)), canonicalJSON(before));
});

test("GROVE-149: inverses restore deletions and count Unicode code points in replacements", () => {
  const before = snapshot([text("A🌱BC")]);
  const cases = [
    { from: 1, to: 3, replacement: "🌍", inverseTo: 2 },
    { from: 1, to: 3, replacement: "", inverseTo: 1 },
  ];
  for (const { from, to, replacement, inverseTo } of cases) {
    const { after, inverse } = accept(before, from, to, replacement);
    assert.ok(inverse);
    assert.equal(inverse.exact, true);
    assert.deepEqual(inverse.command, {
      type: "document.replaceText", target: { nodeId: "p", from, to: inverseTo }, text: "🌱B",
    });
    assert.equal(canonicalJSON(apply(after, inverse.command)), canonicalJSON(before));
  }
});

test("GROVE-149: a composing insertion expands the inverse to its affected character", () => {
  const before = snapshot([text("ex")]);
  const { after, inverse } = accept(before, 1, 1, "\u0301");
  assert.ok(inverse);
  assert.equal(inverse.exact, true);
  assert.deepEqual(inverse.command, { type: "document.replaceText", target: { nodeId: "p", from: 0, to: 1 }, text: "e" });
  assert.equal(canonicalJSON(apply(after, inverse.command)), canonicalJSON(before));
});

test("GROVE-149: mark inheritance preserves exact inverses and identifies mixed-mark drafts", () => {
  const bold = [{ type: "bold" }];
  const uniform = snapshot([{ ...text("ABCDE"), marks: bold }]);
  const exact = accept(uniform, 1, 3, "X");
  assert.ok(exact.inverse?.exact);
  assert.equal(canonicalJSON(apply(exact.after, exact.inverse.command)), canonicalJSON(uniform));

  const mixed = snapshot([text("a"), { ...text("B"), marks: bold }, { ...text("C"), marks: [{ type: "italic" }] }, text("d")]);
  const { after, inverse } = accept(mixed, 1, 3, "X");
  assert.ok(inverse);
  assert.equal(inverse.exact, false);
  assert.equal(inverse.draft, mixed.content.content![0]);
  assert.equal(inverse.before, after.content.content![0]);
  assert.deepEqual(inverse.command, {
    type: "document.replaceText", target: { nodeId: "p", from: 1, to: 2 }, text: "BC",
  });
});

test("GROVE-149: no-op acknowledgements and malformed targets cannot create inverses", () => {
  const before = snapshot([text("abc")]);
  const block = before.content.content![0];
  assert.equal(accept(before, 0, 1, "a").inverse, undefined);
  assert.equal(inverseTextEdit({ target: { nodeId: "p", from: 1, to: 4 }, before: block }, before), undefined);

  const duplicate = snapshot([text("axc")]);
  duplicate.content.content!.push(block);
  assert.equal(inverseTextEdit({ target: { nodeId: "p", from: 1, to: 2 }, before: block }, duplicate), undefined);
});
