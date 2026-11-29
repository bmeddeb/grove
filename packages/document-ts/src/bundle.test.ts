// GROVE-56: the editor package must bundle for browsers with no Node shims.
// esbuild resolves every import for platform=browser; a Node builtin (e.g.
// node:crypto) would either fail resolution or leak a "node:" specifier into the
// output. Hashing uses @noble/hashes, which is browser-safe and corpus-tested.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = fileURLToPath(new URL(".", import.meta.url));
// Bundle the compiled public entry (dist/index.js), exactly what consumers ship.
const entry = resolve(here, "index.js");

test("editor bundles for the browser without Node builtins", async () => {
  const result = await build({
    entryPoints: [entry],
    bundle: true,
    write: false,
    platform: "browser",
    format: "esm",
    packages: "bundle",
    logLevel: "silent",
    // React is an optional peer for the wrapper; mark nothing external so any
    // accidental Node-only dependency surfaces as a resolution error.
  });
  const code = result.outputFiles.map((f) => f.text).join("\n");
  assert.ok(code.length > 0, "produced a bundle");
  assert.ok(!/node:[a-z_]+/.test(code), "no node: builtin specifiers in the browser bundle");
  assert.ok(!/require\(["'](?:crypto|node:crypto)["']\)/.test(code), "no Node crypto require");
});