# Grove reimplementation plan

Status: initial plan, revised after design review (Go-authoritative execution)
Product direction: an embeddable editor SDK and a headless agent path over the same document model and operations.
Editor order: documents, spreadsheets, then other editor types.

## 1. Reuse and ownership boundary

Grove owns its product code, data format, operation contract, SDK surface, visual identity, and tests. License-compliant reuse of open-source code is permitted where it saves work, including verbatim copying of Univer's Apache-2.0 open-source TypeScript when useful. Reuse is evaluated per component for both license and product/technical fit.

Reuse rules:

- Only Univer's Apache-2.0 open-source packages may be copied. Commercial/pro SDK modules are separately licensed and are excluded; do not copy or depend on them.
- Meet Apache-2.0 obligations for copied code: preserve copyright and license headers, include the LICENSE text and any NOTICE contents, and mark modifications. Keep a reuse ledger recording source package, version/commit, license, and what changed.
- Do not copy product assets, branding, or trademarks; Grove's visual identity stays its own.
- Grove's persistence and wire contract remain Grove-owned. Reused client code sits behind the Grove adapter and must not make storage depend on Univer's snapshot format.
- The semantic command layer must conform to the Go-authoritative contract and pass the conformance corpus. Verbatim Univer model/command code assumes Univer's own model and is not a substitute for that contract; reuse is most natural for editor UI, input handling, and utilities.

The [dependency review and copied-code ledger](DEPENDENCY_REUSE.md) records the current dependency versions, license evidence, and review steps.

If future interoperability is wanted, implement a separately documented importer/exporter from public format descriptions and test it against fixtures.

## 2. Product and system shape

```mermaid
flowchart LR
  Host[Host application] --> SDK[Grove TypeScript SDK]
  Agent[Agent or automation] --> Tools[Grove headless agent SDK / JSON API]
  SDK --> UI[Framework-neutral editor surface]
  UI --> React[Optional React bindings]
  SDK -->|intent-only commands + base revision| API[Go HTTP API]
  Tools -->|intent-only commands + base revision| API
  API --> Core[Go document core: schema, command execution, canonicalization]
  API --> Auth[Host identity adapter and Grove authorization]
  API --> DB[(PostgreSQL)]
  API --> Blob[(Object storage for assets)]
```

### Recommended technology split

- **TypeScript browser SDK:** editor integration, a conforming local command adapter for optimistic editing, client-side validation helpers, and optional agent tooling. The SDK is a client of the Go contract, not the authority for document semantics. React is an optional host/UI adapter. No Node server is used anywhere in the architecture.
- **Existing editor engine:** ProseMirror/Tiptap is the browser editing substrate only. A Grove adapter maps Grove commands to engine transactions and passes the shared conformance corpus; engine behaviors outside the Grove contract are disabled or explicitly mapped. Keep Grove's public Facade small and stable.
- **Go service:** the native Grove document model and command execution (rich-text semantics), canonical serialization and hashing, tenant/principal mapping, authorization, document CRUD, schema validation, persistence, immutable versions, idempotency, and revision compare-and-swap. Use HTTP/JSON for the first public server API. Introduce WebSocket synchronization only with collaboration requirements.
- **Storage:** PostgreSQL is the initial relational store; JSONB snapshots and operation payloads are adequate until profiling says otherwise. Store binaries in an object store.
- **Agent API:** a versioned, language-neutral JSON/HTTP tool surface for reads and intent-only writes, plus an optional headless TypeScript convenience package over the same HTTP contract. Agent actions include document/revision context, validate permissions and base revision, and return structured results/errors. Agents do not need the visual editor or a TypeScript runtime.
- **Protocol choice:** publish JSON Schemas and OpenAPI for the public API. Protobuf/gRPC can be added for internal Go service-to-service traffic if there are multiple services or measurable needs. It is not required for the embedded browser or the initial agent path.

### Important boundary

The Go service is the single authoritative implementation of Grove document semantics: it owns the document model, executes every command against the stored base snapshot, produces the canonical snapshot and hash, and is authoritative for identity, access, revision sequencing, and durable acceptance. Clients — the browser editor and agents in any language — submit intent-only commands with a base revision and idempotency key; no client submits snapshots. The browser editor applies commands optimistically through a conforming TypeScript adapter for interactive UX, then reconciles to the server's accepted result (hash comparison makes this cheap); on any divergence the server result wins.

Consequences accepted explicitly:

- **Audit is verified.** Because Go executes each command, the operation log is a replayable transition history, not claimed intent. Replaying operations from a base snapshot reproduces the stored versions.
- **Two implementations, one contract.** Go (authoritative) and the TypeScript adapter (optimistic) must agree. The shared conformance corpus is the binding contract and is mandatory from Phase 1; every new command or schema change ships with fixtures for both.
- **No Node server, ever.** Alternatives rejected: a Node command-execution or verifier sidecar, an embedded JS runtime in Go (semantics must be Go-native), and TS-only writes with read-only HTTP for other languages. The cost accepted in exchange: a Go rich-text command engine is real scope, and dual-implementation drift is a permanent maintenance surface managed by the corpus.

## 3. Phases and exit criteria

### Phase 0 — Product contract and reuse safeguards

- The [first document experience](DOCUMENT_FEATURES.md) records the supported content, formatting, editing, persistence, embed API, agent actions, and exclusions.
- Specify Grove document JSON, JSON Schema versioning, command envelopes, error codes, revision rules, and stable identifiers.
- Fix command targeting: stable node IDs, Unicode code-point offsets, and a single `{ nodeId, from, to }` range shape shared by editor and agent commands.
- Specify canonical serialization (RFC 8785 JCS, NFC text) and the `content_hash` rule; define schema upcasters for reading older immutable snapshots.
- Declare title/product metadata authoritative on the document row (REST-mutated); envelope metadata is content-scoped only.
- Define the minimal single-writer conflict policy: stale writes return a typed conflict, the editor refetches head and resets undo with a visible notice, clients distinguish pending from confirmed edits, and optimistic local state reconciles to the server's accepted snapshot.
- Specify command semantics precisely enough for independent Go and TypeScript implementations; the conformance corpus is the binding contract between them.
- Sketch authentication: host token exchange for embedded SDKs and scoped service credentials for headless agents. Define command granularity and editor coalescing so snapshot-per-command storage stays bounded.
- Specify content safety rules: node/mark/attribute allowlists, URL-scheme allowlists, and sanitization requirements for pasted or agent-authored content.
- Keep a reuse ledger for any copied code: source package, version/commit, license, preserved notices, and modifications; verify Apache-2.0 obligations before merging.
- Create dependency/license review records for runtime and test dependencies, and confirm copied Univer code comes only from Apache-2.0 open-source packages, not commercial modules.

**Exit:** reviewers can implement an editor client and an agent client against the same independent Grove contract without needing knowledge of Univer internals.

### Phase 1 — Go document core and conformance corpus

- Implement the Grove document model in Go: document, paragraph, text, heading, list, link, inline marks, stable node IDs, and schema validation.
- Implement Grove commands natively: reading/inspecting content, inserting/replacing text, formatting a range, creating paragraphs/headings/lists, and adding links, with stable error types.
- Implement canonical serialization (JCS/NFC per Phase 0), content hashing, and deterministic normalization in Go.
- Publish the conformance corpus: command cases with expected snapshots and hashes, covering code-point offset edges, mark boundaries, Unicode, empty nodes, and list nesting.
- Ship a headless CLI/test harness so the core is exercisable without an editor or HTTP layer.

**Exit:** the Go core passes the published conformance corpus; results are deterministic and hash-stable, and the corpus is sufficient for an independent client implementation.

### Phase 2 — Embeddable document editor

- Build an accessible editor surface with selection, keyboard editing, toolbar, undo/redo, basic paste handling, and Grove-owned styling.
- Provide a framework-neutral mount/lifecycle API and optional React wrapper.
- Implement application hooks for document loading/saving and current user context.
- Implement the Phase 0 conflict policy: pending/confirmed save indicator, refetch-and-reset on stale-revision rejection, and coalescing of typing into semantic commands.
- Implement the TypeScript command adapter over ProseMirror/Tiptap: it passes the same conformance corpus, applies commands optimistically, and reconciles to the accepted server snapshot.
- Keep rendering and UI plugins modular so an embedding app can supply surrounding chrome.

**Exit:** a host app can mount, configure, edit, serialize, and unmount an editor without using Grove's demo app; the TS adapter passes the shared corpus and optimistic edits reconcile cleanly with Go results.

### Phase 3 — Go service, persistence, and authorization

- Implement tenant/principal/document/version/operation storage from the ERD, including composite tenant foreign keys.
- Add document create/read/update/delete, title/metadata PATCH, cursor-paginated version and operation (audit) reads, asset upload, and intent-only command submission that executes the Phase 1 Go core inside the accept transaction.
- Enforce authorization and schema validation on every request; use database transactions for idempotency and revision compare-and-swap. Idempotency keys replay their original outcome permanently; conflict retries require a new key.
- Add external identity mapping, per-document permissions, audit metadata, and asset upload references.
- Keep host login/SSO integration behind an identity adapter rather than owning the host's account lifecycle. Implement the Phase 0 authentication sketch: short-lived Grove tokens exchanged from host identity for SDKs, and scoped service credentials for agents.
- Define asset retention before uploads ship: assets referenced by retained versions are pinned; interim policy is never delete a referenced asset.

**Exit:** editor can save/reload a document; stale writes are rejected cleanly; retries with an idempotency key do not duplicate changes.

### Phase 4 — Agent access and reviewable edits

- Ship `@grove/agent` (name provisional) as an optional headless TypeScript convenience package over the HTTP contract; agents in any language can use the JSON/HTTP tools directly.
- Publish tool definitions and JSON Schema for read document, inspect selection/content, apply intent-only command, and retrieve result/version. Writes are language-neutral; no TypeScript runtime or Node server is required.
- Require document ID, actor, permissions, and base revision; return structured validation errors and new revision.
- Apply per-principal rate limits and quotas to agent command submission; treat agent-authored content as untrusted input under the Phase 0 safety rules.
- Record agent run/action audit metadata. Audit rows record executed, verified transitions (see §2). Add an optional proposal/review workflow only if product requirements call for human approval before applying changes.

**Exit:** an agent can inspect and edit without DOM access, edits appear in the embedded editor with the same semantics, and an editor mid-session recovers cleanly when an agent revision lands.

### Phase 5 — Import/export and document completeness

- Add HTML/plain-text paste and export first, with sanitization and URL-scheme allowlists enforced on import; then DOCX import/export based on a conversion library selected after fidelity and license review.
- Add tables, images, page layout, headers/footers, comments, and suggestions only as prioritized requirements.
- Maintain explicit fidelity notes and fixture-based round-trip checks for each supported format feature.

**Exit:** documented input/output formats have known supported-feature boundaries and repeatable round-trip behavior.

### Phase 6 — Realtime collaboration (when required)

- Decide OT versus CRDT based on document behavior, offline requirements, and integration/licensing review; do not assume the decision from the reference product. The Go-native core means the chosen algorithm must exist in Go; server-ordered command logs align naturally with OT.
- Model confirmed revisions, pending local operations, acknowledgements, reconnect/retry, presence, and conflict recovery.
- Keep ephemeral presence out of durable history. Add WebSocket transport and horizontal scaling only after single-node semantics are sound.
- Evaluate the Tiptap/Yjs integration path; verify operational fit before committing to its wire format as a permanent Grove storage contract.

**Exit:** concurrent clients converge, disconnected edits recover, retries are idempotent, and users can tell pending edits from confirmed saves.

### Phase 7 — Spreadsheet editor and shared platform growth

- Define a separate Grove workbook schema and cell/range command model.
- Reuse platform concerns (SDK lifecycle, commands, plugins/extensions, persistence envelope, identity, permissions, versioning, agent tool conventions) without forcing spreadsheet data into the document schema.
- Implement grid navigation and editing, formula evaluation, [workbook file conversion](WORKBOOK_IMPORT_EXPORT.md), and collaboration as separate capabilities on the core model.
- Store documents and workbooks in the shared `UNIT` catalog. Use `workbook`
  as the workbook kind and use each unit's schema to select its command model
  and authorization path. [Unit catalog and migration](ERD.md#storage-migration)

**Exit:** documents and spreadsheets share product/service foundations while retaining type-specific content, commands, and rendering.

**Status:** the Go-authoritative workbook core in [`core/workbook`](../../core/workbook/model.go) defines the `grove.workbook@1` envelope, ordered sheets, sparse scalar cells, intent-only commands, and an 81-case conformance corpus. Formula evaluation (GROVE-94) recalculates same-sheet A1 expressions deterministically and stores calculation errors as cell values. Formula hardening (GROVE-97–101) keeps computed results within the scalar contract (range-valued results become `#VALUE!`, non-finite arithmetic `#NUM!`), bounds range evaluation with an overflow-safe span check and a cumulative per-formula budget, shifts formula references through row/column insert/delete (deleted targets become `#REF!`), evaluates every schema-accepted numeric representation (`int64`, `json.Number`) consistently, and detects circular references even when another operand errors. Contract-parity hardening (GROVE-108/110/111/114) aligns the Go and TypeScript coordinate contract at 2^53−1 — rejecting unsafe references, command targets, and structural shifts before mutation — matches Go's numeric-text coercion (`ParseFloat` underscores/exponents) and code-point string ordering, accepts trailing-decimal literals, defaults omitted cell coordinates to zero, validates command wire shapes, and omits empty metadata from the canonical snapshot. CSV and values-only XLSX conversion (GROVE-95) are available through Go and `grove-core`. The TypeScript grid editor (GROVE-93) landed in [`packages/workbook-ts`](../../packages/workbook-ts/src/index.ts): a headless workbook core that reproduces the 81-case corpus byte-for-byte (same canonical snapshots, hashes, and error codes, including the formula engine and its hardening), a framework-neutral `GroveGrid` with cell/range navigation, editing, formula display, and intent-only command submission, and a session layer with optimistic apply, coalescing, single in-flight submission, and conflict refetch-and-reset. [Workbook collaboration (GROVE-96)](COLLABORATION.md#workbook-collaboration) adds durable Go revisions and command rebasing, a WebSocket session with reconnect and conflict recovery, and a grid adapter with optimistic edits and range presence.

## 4. Initial public API sketch

TypeScript SDK (names provisional):

```ts
const grove = createGrove({ schema: 'grove.document@1' });
const doc = await grove.documents.open(documentId);
await doc.commands.insertText({ target: { nodeId, from: 0, to: 0 }, text: 'Hello' });
const snapshot = doc.toJSON();
```

Agent/headless path uses the same command contract without a visual editor. The TypeScript package is optional; any language can submit intent-only commands over HTTP:

```ts
const doc = await grove.documents.load(snapshot);
const result = await doc.commands.apply({
  type: 'document.replaceText',
  target: { nodeId, from: 0, to: 5 },
  text: 'Welcome',
});
```

```text
POST /v1/documents/{documentID}/commands
{
  "baseRevision": 12,
  "idempotencyKey": "run-42-step-3",
  "command": {
    "type": "document.replaceText",
    "target": { "nodeId": "p-7", "from": 0, "to": 5 },
    "text": "Welcome"
  }
}
```

Go API sketch (wire contract to be specified in OpenAPI):

```text
POST   /v1/documents
GET    /v1/documents/{documentID}?revision={revision}
PATCH  /v1/documents/{documentID}                      # title, product metadata, status
DELETE /v1/documents/{documentID}
POST   /v1/documents/{documentID}/commands
GET    /v1/documents/{documentID}/versions?cursor=…    # cursor-paginated
GET    /v1/documents/{documentID}/operations?cursor=…  # audit read
POST   /v1/assets                                      # upload; attach via commands
```

Command submission is intent-only: `baseRevision`, an idempotency key, and the command. The Go service executes it against the stored base snapshot and returns the accepted revision and content hash, or a typed stale-revision/validation/permission error. Clients never submit snapshots. List endpoints are cursor-paginated; permission-management endpoints are specified with Phase 3.

**Versioned contract sources.** The examples above use the single `{ nodeId, from, to }` target shape defined in Phase 0. The authoritative, versioned references are:

- Wire contract: the published OpenAPI 3.0 description served at `GET /v1/openapi.json` ([`core/service/openapi.go`](../../core/service/openapi.go)).
- Document schemas and snapshot versioning are documented in the schema reference. The binding command fixtures cover the Go and TypeScript cores. [Schema v1](../../core/document/schema_v1.json) · [Schema v2](../../core/document/schema_v2.json) · [Schema v3](../../core/document/schema_v3.json) · [Schema v4](../../core/document/schema_v4.json) · [Schema reference](DOCUMENT_SCHEMA.md) · [Conformance corpus](../../core/document/testdata/corpus.json)
- Workbook schema: `grove.workbook@1` ([`core/workbook/model.go`](../../core/workbook/model.go)); the cell/range command contract and its binding conformance corpus live in [`core/workbook/testdata/corpus.json`](../../core/workbook/testdata/corpus.json). Both content types share the platform canonicalizer ([`core/canonical`](../../core/canonical/canonical.go)).
- Document commands, revisions, and errors are described in the command reference. GROVE-8 defines the content safety rules. [Command reference](DOCUMENT_COMMANDS.md) · [Content safety](DOCUMENT_SCHEMA.md#content-safety)

## 5. Risks and decisions to resolve before implementation

- **Fidelity target:** “reimplement Univer” can mean comparable core behavior or file/API-level compatibility. This plan assumes comparable user-visible behavior with Grove-owned APIs and format.
- **Rich-text format:** ProseMirror/Tiptap speeds browser delivery but is now only the client substrate; Grove semantics live in Go. The adapter boundary and envelope/schema versioning reduce lock-in, and the conformance corpus guards Go/TS drift.
- **Go rich-text scope:** a native command engine is significant work. Keep the first command set minimal, grow it only with fixtures, and resist porting engine behaviors that are not in the Grove contract.
- **Reuse compliance:** copied Apache-2.0 code carries notice/attribution obligations and must exclude commercial modules; the reuse ledger and license review are the controls. Copied client code still has to conform to the Grove contract and pass the corpus.
- **Collaboration:** CRDT reduces central transform complexity and suits offline edits; OT can align with server-ordered command logs. Benchmark likely editing flows before choosing.
- **DOCX:** fidelity, licensing, and server/browser execution can be significant. Decide the supported subset before promising round-trip compatibility.
- **React:** use it for optional UI adapters and host integration; keep the editor core and agent SDK headless and framework-neutral.
- **gRPC/protobuf:** defer unless internal service boundaries or cross-language generated clients justify the added transport/tooling complexity.

Recorded decisions (this revision):

- **Go-authoritative execution (flipped):** all server-side semantics, including rich-text command execution, are implemented in Go. No Node server is used, ever. Clients submit intent-only commands; the HTTP write surface is language-neutral. Rejected alternatives: Node execution/verifier sidecar, embedded JS runtime in Go, TS-only writes.
- **Audit semantics:** operations are executed server-side, so the log is a verified, replayable transition history.
- **Dual-implementation conformance:** Go is authoritative; the TypeScript editor adapter is optimistic and must pass the same conformance corpus. Server results win on divergence.
- **Single-writer conflict policy:** stale writes are rejected with a typed conflict; the editor refetches head and resets undo with a visible notice until realtime collaboration is scheduled.
- **License-compliant reuse (relaxed):** verbatim copying of Univer's Apache-2.0 open-source TypeScript is permitted with notice preservation and a reuse ledger; commercial/pro modules stay excluded. Grove's persistence and the Go-authoritative contract are unchanged.

## 6. Architecture references

These links inform concepts and candidate libraries; Grove's implementation and data contracts remain independent:

- [Univer Docs concepts: plugins, snapshots, commands, and Facade API](https://docs.univer.ai/guides/docs/getting-started/quickstart)
- [Univer document body structure](https://docs.univer.ai/guides/docs/model/document-body)
- [Univer text runs and paragraphs](https://docs.univer.ai/guides/docs/model/text-runs-and-paragraphs)
- [Univer collaboration architecture](https://docs.univer.ai/server/collaboration/overview)
- [Tiptap core concepts and JSON document model](https://tiptap.dev/docs/editor/core-concepts/introduction)
- [Tiptap collaboration with Yjs](https://tiptap.dev/docs/editor/extensions/collaboration)
