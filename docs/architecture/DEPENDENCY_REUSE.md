# Dependency review and copied-code ledger

This record covers the dependencies declared by the Grove Go module and both
TypeScript packages. The Go license labels below come from the root license
files at the pinned versions in the local module cache. The TypeScript direct
dependency versions and declared licenses come from the lockfiles and were
checked against the installed packages' root license files. The transitive
TypeScript summary reflects lockfile declarations. Platform-specific components
and bundled notices require review when selecting the files to distribute.

## Go dependencies

The Go runtime and test package graph in the local build uses the modules below.
Go's standard library supplies the remaining build and test facilities, including
the ZIP and XML APIs used for DOCX. [Go manifest](../../go.mod) · [Checksums](../../go.sum)

| Direct module | Pinned version | Use | Root license |
| --- | --- | --- | --- |
| `github.com/coder/websocket` | `v1.8.15` | Collaboration WebSocket transport | ISC |
| `github.com/google/uuid` | `v1.6.0` | Store identifiers | BSD-3-Clause |
| `github.com/jackc/pgx/v5` | `v5.11.0` | PostgreSQL driver | MIT |
| `golang.org/x/net` | `v0.63.0` | HTML parsing | BSD-3-Clause |
| `golang.org/x/text` | `v0.44.0` | Unicode NFC normalization | BSD-3-Clause |
| `modernc.org/sqlite` | `v1.63.0` | SQLite driver for local service and tests | BSD-3-Clause |

| Indirect module | Pinned version | Root license |
| --- | --- | --- |
| `github.com/dustin/go-humanize` | `v1.1.0` | MIT |
| `github.com/jackc/pgpassfile` | `v1.0.0` | MIT |
| `github.com/jackc/pgservicefile` | `v0.0.0-20240606120523-5a60cdf6a761` | MIT |
| `github.com/jackc/puddle/v2` | `v2.2.2` | MIT |
| `github.com/mattn/go-isatty` | `v0.0.24` | MIT |
| `github.com/ncruces/go-strftime` | `v1.1.0` | MIT |
| `github.com/remyoudompheng/bigfft` | `v0.0.0-20230129092748-24d4a6f8daec` | BSD-3-Clause |
| `golang.org/x/sync` | `v0.25.0` | BSD-3-Clause |
| `golang.org/x/sys` | `v0.50.0` | BSD-3-Clause |
| `modernc.org/libc` | `v1.80.1` | BSD-3-Clause |
| `modernc.org/mathutil` | `v1.7.1` | BSD-3-Clause |
| `modernc.org/memory` | `v1.12.1` | BSD-3-Clause |

## TypeScript dependencies

| Package | Direct dependency and locked version | Use | Root license |
| --- | --- | --- | --- |
| `@grove/document-ts` | `@noble/hashes` `2.2.0` | Browser-compatible content hashing | MIT |
| `@grove/document-ts` | `prosemirror-commands` `1.7.2`, `prosemirror-history` `1.5.2`, `prosemirror-keymap` `1.2.3`, `prosemirror-model` `1.25.13`, `prosemirror-state` `1.4.4`, `prosemirror-view` `1.44.0` | Editor model and interaction | MIT |
| `@grove/document-ts` | `react` `19.3.1`, `react-dom` `19.3.1` | React embedding | MIT |
| `@grove/document-ts` | `@types/react` `19.3.3` | Public declarations for the React adapter | MIT |
| `@grove/document-ts` | `jsdom` `31.0.1` | DOM test harness | MIT |
| `@grove/document-ts` | `@types/jsdom` `30.0.0`, `@types/node` `26.6.11`, `@types/react-dom` `19.3.0` | Build and test types | MIT |
| `@grove/document-ts` | `esbuild` `0.28.2` | Browser bundle regression test | MIT |
| `@grove/document-ts`, `@grove/agent` | `typescript` `5.9.3` | Compiler | Apache-2.0 |
| `@grove/agent` | `@types/node` `22.20.7` | Build and test types | MIT |

The document lockfile includes MIT, BSD-2-Clause, BSD-3-Clause, BlueOak-1.0.0,
ISC, and Apache-2.0 declarations across its full selected package versions,
including platform packages and the DOM harness. The agent lockfile contains
only development entries, with MIT or Apache-2.0 declarations. These are the
recorded declarations, including for transitive packages whose files were
outside the direct-dependency review. [Document lockfile](../../packages/document-ts/package-lock.json) · [Agent lockfile](../../packages/agent-ts/package-lock.json)

## Copied-code ledger

There are zero copied-code entries in this baseline. A tracked-file search for
Univer declarations and imports found zero matches in the dependency manifests,
lockfiles, application code, and migrations. Architecture references discuss
Univer as a design reference and a potential source. An attributed source entry
or a documented provenance review supplies evidence for a copied snippet.
[Reuse policy](REIMPLEMENTATION_PLAN.md#1-reuse-and-ownership-boundary)

For each future copied-code entry, record the upstream project and package, exact
version or commit, upstream paths and Grove destinations, license and source
file evidence, preserved copyright and NOTICE locations, local changes, and the
review date and reviewer.

## Review before merging a dependency change or copied code

1. Record why Grove needs the package or code and whether it runs in production,
   tests, or build tooling. Record the resolved version or source commit.
2. Check the exact upstream source and its license and notices. For Univer,
   verify that the exact package and copied files belong to the Apache-2.0
   open-source edition. Treat missing or conflicting evidence as unresolved.
   Commercial and pro modules are outside the reuse scope.
3. For copied Apache-2.0 source, preserve the relevant copyright and license
   headers, include the license text and any applicable upstream NOTICE content,
   and mark modified files. Record the notice locations and changes in the
   copied-code ledger.
4. Update the dependency review alongside the manifest and lockfile. Inspect
   notices for the packages included in a distribution, including transitive and
   platform-specific code selected for that release.
