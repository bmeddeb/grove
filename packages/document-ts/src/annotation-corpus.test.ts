// Conformance runner: the TypeScript collaboration core must reproduce the
// shared annotation corpus (core/annotation/testdata/corpus.json) exactly —
// same anchor transform outcomes and same suggestion rebase outcomes — as the
// authoritative Go implementation (GROVE-41 S5). Cases are additive; the
// document and workbook corpora are untouched.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { apply, canonicalJSON, type Envelope, type Command } from "./document.js";
import { transformAnchor, rebase, ConflictError, type Transition, type Anchor } from "./annotation-core.js";

const corpusPath = resolve(process.cwd(), "../../core/annotation/testdata/corpus.json");
const corpus = JSON.parse(readFileSync(corpusPath, "utf8")) as {
  anchorCases: Array<{
    name: string;
    base: Envelope;
    anchor: Anchor;
    commands: Command[];
    expect: { anchor: Anchor; orphaned: boolean };
  }>;
  suggestionCases: Array<{
    name: string;
    base: Envelope;
    command: Command;
    transitions: Command[];
    expect: { outcome: string; command: Command };
  }>;
};

// fold mirrors the Go runner: Before is the raw (unnormalized) input envelope,
// After is the result of document.Apply, oldest first.
function fold(base: Envelope, commands: Command[]): Transition[] {
  const transitions: Transition[] = [];
  let current = base;
  for (const cmd of commands) {
    const after = apply(current, cmd);
    transitions.push({ before: current, after, command: cmd });
    current = after;
  }
  return transitions;
}

for (const tc of corpus.anchorCases) {
  test(`anchor: ${tc.name}`, () => {
    const transitions = fold(tc.base, tc.commands);
    const { anchor, orphaned } = transformAnchor(tc.anchor, transitions);
    assert.equal(canonicalJSON(anchor), canonicalJSON(tc.expect.anchor));
    assert.equal(orphaned, tc.expect.orphaned);
  });
}

for (const tc of corpus.suggestionCases) {
  test(`suggestion: ${tc.name}`, () => {
    const transitions = fold(tc.base, tc.transitions);
    if (tc.expect.outcome === "rebased") {
      const got = rebase(tc.command, transitions);
      assert.equal(canonicalJSON(got), canonicalJSON(tc.expect.command));
    } else if (tc.expect.outcome === "conflict") {
      let thrown: unknown = null;
      try {
        rebase(tc.command, transitions);
      } catch (e) {
        thrown = e;
      }
      assert.ok(thrown instanceof ConflictError, `expected conflict, got ${String(thrown)}`);
      // A conflict must leave the held command intact.
      assert.equal(canonicalJSON((thrown as ConflictError).command), canonicalJSON(tc.command));
    } else {
      assert.fail(`unknown expected outcome ${tc.expect.outcome}`);
    }
  });
}