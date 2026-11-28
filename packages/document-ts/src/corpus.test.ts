// Conformance runner: the TypeScript core must reproduce the shared corpus
// (core/document/testdata/corpus.json) exactly — same canonical snapshot, same
// SHA-256 hash, same error codes — as the authoritative Go implementation.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { apply, contentHash, canonicalJSON, GroveError } from "./document.js";

const corpusPath = resolve(process.cwd(), "../../core/document/testdata/corpus.json");
const corpus = JSON.parse(readFileSync(corpusPath, "utf8")) as {
  cases: Array<{
    name: string;
    base: any;
    command: any;
    expect?: { snapshot?: any; hash?: string; error?: string };
  }>;
};

for (const tc of corpus.cases) {
  test(tc.name, () => {
    if (tc.expect?.error) {
      assert.throws(
        () => apply(tc.base, tc.command),
        (e: unknown) => e instanceof GroveError && e.code === tc.expect!.error,
      );
      return;
    }
    const result = apply(tc.base, tc.command);
    assert.equal(canonicalJSON(result), canonicalJSON(tc.expect!.snapshot));
    assert.equal(contentHash(result), tc.expect!.hash);
  });
}