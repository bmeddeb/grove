# Grove realtime collaboration

Phase 6 implements GROVE-43 through GROVE-47. Grove's Go service remains the authority for accepted commands, immutable revisions, and the durable operation log. The browser keeps an optimistic draft and sends Grove commands over a versioned WebSocket.

## Algorithm decision

GROVE-43 retains server-ordered operational transformation in the Go core for online coediting, attributable revision history, and explicit conflict review. Grove's stable block IDs and code-point ranges let the [Go transform](../../core/collaboration/rebase.go) map an edit against accepted splices. The [store](../../core/store/commands.go) applies the transform over the authoritative log and records the resulting revision and operation in one transaction.

Edits in different blocks can proceed independently. Non-overlapping inline changes in one block shift the pending range. At the same insertion point, the accepted insertion comes first. A range excludes concurrent insertions at either boundary. An editor can undo and redo their acknowledged text edits through the same log. A historical restore becomes a new attributed revision.

Grove returns a typed conflict for overlapping changes, ambiguous block identities or offsets, changed inherited formatting, stale structural commands, or an edit older than the 128-revision rebase window. The client retains the draft for review against the current revision. After its first sync, an open browser session can queue edits during a connection outage and replay an in-flight request with its original key. The queue lives in memory for that session. [Two-replica acceptance tests](../../core/service/document_collaboration_acceptance_test.go) · [Text undo and replay tests](../../core/service/document_text_edit_ack_test.go)

### Tiptap and Yjs

GROVE-47 evaluated the open-source Tiptap collaboration extension with Yjs and Hocuspocus. Grove will continue to use ProseMirror for browser editing, Go for accepting commands, and versioned Grove JSON for durable snapshots. The existing Grove WebSocket carries typed commands and revision receipts. Adopting Yjs for shared editing would require a new authority and persistence design.

The disposable prototype used Node 24.22.3, Tiptap 3.35.1, its Yjs bridge 3.3.1, Yjs 13.6.33, Hocuspocus 4.9.0, and y-indexeddb 9.0.12. Four scenarios passed five runs each. The same scenarios also passed once on Node 26.7.0. Editors mounted in jsdom, IndexedDB used an in-memory implementation, and Hocuspocus ran on loopback with temporary file storage. [Tiptap collaboration](https://tiptap.dev/docs/editor/extensions/collaboration) · [Yjs updates](https://docs.yjs.dev/api/document-updates)

Two disconnected Tiptap editors replaced overlapping ranges of `abcdef`. Exchanging state-vector deltas brought both editors to the same text with both insertions. Replaying a delta left the state unchanged. Undo removed its local insertion, preserved the peer insertion, and restored a character both edits had deleted. Redo converged again. Grove returns a typed conflict for overlapping replacements and the editor keeps the local draft available for review. [Grove overlap and replay tests](../../core/service/document_collaboration_acceptance_test.go) · [Editor conflict-review tests](../../packages/document-ts/src/collaboration-review.test.ts)

A Yjs replica applied dependent deltas in reverse order, recovered the draft from a reopened IndexedDB connection, and merged a peer edit on reconnect. Two Tiptap clients with test read/write and read-only roles synced over a Hocuspocus WebSocket. After a server restart, a new client recovered the same content and state vector from the saved binary. Hocuspocus documents binary persistence for retaining update identities. Its Redis extension distributes updates and awareness across server instances and uses separate persistence. [Hocuspocus offline guide](https://tiptap.dev/docs/hocuspocus/guides/collaborative-editing) · [Persistence](https://tiptap.dev/docs/hocuspocus/guides/persistence) · [Redis extension](https://tiptap.dev/docs/hocuspocus/server/extensions/redis)

The standard Yjs bridge round-tripped a Grove v4 fixture's marked Unicode text, table, image, and their identifiers. It dropped the ProseMirror root attributes that carry schema version, metadata, and page setup. The reconstructed Grove envelope fell back to v3. A compatible mapping would need to preserve these fields and keep historical envelope bytes and hashes readable. [Grove ProseMirror conversion](../../packages/document-ts/src/convert.ts) · [Document schema](DOCUMENT_SCHEMA.md)

A replacement would need to validate candidate snapshots and authorize human and agent writes before broadcast, then atomically record the authenticated actor and source, immutable revision and hash, and submission outcome for replay. Hocuspocus's default persistence hook runs after applying the update and batches stores. Grove receipts attest to a durable commit. Restore, conflict review, selective undo, and annotation anchors would each need explicit mapping and parity tests. [Hocuspocus hooks](https://tiptap.dev/docs/hocuspocus/server/hooks) · [Grove store](../../core/store/commands.go) · [Grove agent API](AGENT_API.md) · [Annotation design](COMMENTS_SUGGESTIONS.md)

The evaluated open-source packages use MIT licenses. Revisit shared CRDT state if Grove needs independent, durable offline editing or changes its overlap policy. Require lossless envelope conversion, a single commit boundary for browser and agent writes, and restart and failover tests that preserve both offline edits and historical Grove revisions. Persisting a pending queue across a reload can also be evaluated with the current protocol. [Tiptap core license](https://github.com/ueberdosis/tiptap/blob/main/LICENSE.md) · [Yjs license](https://github.com/yjs/yjs/blob/main/LICENSE) · [Hocuspocus license](https://github.com/ueberdosis/hocuspocus/blob/main/LICENSE.md) · [y-indexeddb license](https://github.com/yjs/y-indexeddb/blob/master/LICENSE)

### Editing benchmarks

The transform benchmark prepares revision transitions before timing and calls
the Go transform directly. The table reports the median of five runs with
Go 1.26.5 on an Apple M4, macOS arm64. It measures transform work in memory.

| Workload | Time per operation | Allocated per operation |
| --- | ---: | ---: |
| Concurrent typing in one block | 1.31 µs | 4,144 B |
| Disjoint edits in a 100-block document | 2.92 µs | 4,144 B |
| Stale edit across 64 intervening revisions | 57.39 µs | 149,504 B |

```sh
go test -run '^$' -bench '^BenchmarkRebase$' -benchmem -benchtime=250ms -count=5 -cpu=1 ./core/collaboration
```

The store benchmark times one submission to file-backed SQLite using Grove's
default store settings. Two actors work on a 12-paragraph document, with the
fixture and intervening peer edit prepared before timing. These figures are
medians of three runs on the same machine. They cover the local Go transaction,
including the persisted revision or submission outcome, and replayed receipt
reads. Browser, network, and PostgreSQL timings require their own measurements.

| Workload | Time per operation | Allocated per operation |
| --- | ---: | ---: |
| Accept a stale edit to a different block | 594.67 µs | 124,951 B |
| Reject an overlapping stale edit for review | 414.68 µs | 61,260 B |
| Replay an accepted request after a peer edit | 91.16 µs | 40,056 B |

```sh
go test -run '^$' -bench '^BenchmarkDocumentCollaborationStore$' -benchmem -benchtime=300ms -count=3 ./core/store
```

## Connect an editor

```ts
import { createCollaborationSession, mountCollaborativeEditor } from "@grove/document-ts";

const session = createCollaborationSession({
  baseUrl: serviceUrl,
  documentId,
  token: () => currentGroveToken,
});
const mounted = mountCollaborativeEditor({ session, element: editorElement });

const unsubscribe = session.subscribe(({ connection, confirmed, pending, peers, draft }) => {
  updateStatus({ connection, revision: confirmed?.revision, pending, peers, draft });
});

// To resolve the first conflict, pass the revision shown during review.
// session.retry(pendingKey, correctedCommand, reviewedRevision);
// session.discard(pendingKey);

// When unmounting:
unsubscribe();
mounted.destroy();
session.destroy();
```

The mounted adapter sends in-block text editing, simple paragraph splits and merges, and explicit Grove toolbar commands. Native transactions that cannot be represented faithfully as one Grove command are exposed through `unsupportedDraft` and the optional `onUnsupportedEdit` callback. An authoritative replacement restores a selection when its block is still present. Hosts can use the session without a DOM and consume peer selections separately. Keep a session alive while disconnected to retain its pending queue.

Collaborative undo and redo use the session's acknowledged local text edits.
The server sends the executed target and its previous block in each text
acknowledgement. The session builds an inverse at that revision and lets the Go
log rebase it over later disjoint edits. An overlapping change enters conflict
review. If one text command cannot faithfully restore the original marks, the
editor keeps the original text available for manual recovery. Redo is the
inverse of the acknowledged undo, so it follows the undo's actual target.
After a local non-text command, the editor uses its native history until the
next acknowledged text edit.

The mounted editor shows connection, save, revision, and peer status. When an
edit conflicts, it shows the original block text, the current shared text, and
the local draft. Keep the shared text or edit a resolution. If the head advances
during review, review the latest comparison before applying. A deleted target
or structural conflict exposes the draft for manual recovery. The same review
data is available from `state.pending[0].review` to hosts using the session alone.

## Browse document revisions

Create a revision history client with the same service URL, document ID, and
human editor token as the collaboration session. Pass it to the mounted editor
to expose the **Version history** control. The preview loads a saved revision
alongside the live editor so a user can inspect changes without interrupting a draft.

```ts
import { createDocumentRevisionHistoryClient, mountCollaborativeEditor } from "@grove/document-ts";

const revisionHistory = createDocumentRevisionHistoryClient({
  baseUrl: serviceUrl,
  documentId,
  token: () => currentGroveToken,
});
const mounted = mountCollaborativeEditor({ session, element: editorElement, revisionHistory });
```

`GET /v1/documents/{id}/versions?view=summary` lists revision metadata in
descending revision order. Pass the response's `nextBefore` as `before` to load
older entries. `GET /v1/documents/{id}/versions/{revision}` loads the immutable
snapshot for a single revision. Both history reads require editor permission.
Preview images use the mounted editor's asset resolver and the existing document
asset route.

From a historical preview, choose **Restore this version**, review the changes
against the current shared revision, and confirm. Restore appends an attributed
revision and records its source revision in the operation history. Connected
editors receive the new head through their normal sync connection. Pending
writes based on a revision before the restore are checked for conflict.

The restore endpoint is `POST /v1/documents/{id}/versions/{revision}/restore`.
Provide `baseRevision` for the reviewed head and an `idempotencyKey`. On a
revision conflict the response includes the latest head for review. After an
interrupted delivery, retry with the same request and key to recover the
original result. Older revisions and their hashes remain available.

## WebSocket protocol

Connect to `GET /v1/documents/{id}/sync` with subprotocol `grove.sync.v1`. Native clients can use a verified Bearer token in `Authorization`. Browser clients offer the token in an additional `grove.auth.<token>` subprotocol. Only `grove.sync.v1` is negotiated. Use TLS outside loopback development. Behind a proxy, forward upgrades and exclude credential-bearing headers from request logs. Origins must match the service unless explicitly allowed by `Service.SyncOrigins`.

Messages are JSON objects. Selection offsets and command ranges count Unicode code points.

| Direction | Type | Fields |
| --- | --- | --- |
| Browser to Go | `submit` | `key`, `baseRevision`, `command` |
| Browser to Go | `resolve` | `key`, reviewed `baseRevision`, `command` |
| Browser to Go | `presence` | `selection` as `{ nodeId, from, to }` or null |
| Go to browser | `snapshot` | `revision`, `snapshot` |
| Go to browser | `ack` | `key`, `revision`, `snapshot`, `hash`, optional `replayed` and `textEdit` with `{ target, before }` for accepted text splices |
| Go to browser | `error` | `code`, `message`, optional `key`, and on conflict the current `revision` and `snapshot` when available |
| Go to browser | `presence` | `peers` as current connections with `id`, `principalId` and nullable `selection` |

The server sends a head snapshot on each connection. A submission key binds the actor, document, message type, original base revision, and command. A retry must resend the same request. A successful replay returns the original accepted revision and hash, even after other edits. Conflicts and document validation failures are replayed as errors. A new attempt after resolution needs a new key. The client advances its confirmed revision monotonically, including when an acknowledgement arrives for an older revision. A `resolve` frame commits only when the reviewed revision is still the head.

## Workbook collaboration

Create a workbook at `POST /v1/workbooks` with `tenantId` and optional `title`,
`metadata`, and `envelope`. The latter is a `grove.workbook@1` snapshot. Omit it
to start with an empty sheet. `GET /v1/workbooks/{id}` returns the `workbook`
record, its confirmed `envelope`, and `revision`. Read immutable snapshots by
revision with `GET /v1/workbooks/{id}/versions?after=0&limit=50`.

For a CSV or XLSX file, `POST /v1/workbooks/import` creates the workbook at
revision 1. Pass the returned `ID` to the same collaboration session. To
download the persisted workbook, `GET /v1/workbooks/{id}/export` converts the
confirmed head and returns the source revision. [Workbook file conversion](WORKBOOK_IMPORT_EXPORT.md#http-api)

The Go service can read and replay older workbook revisions that contain cells
above the shared coordinate limit of 2^53−1. In-range edits can append new
revisions while preserving those existing addresses. An edit that introduces
a new out-of-range address returns `invalid_offset`. The TypeScript grid
expects every cell address to be in range.

Submit an intent over HTTP at `POST /v1/workbooks/{id}/commands` with
`baseRevision`, `idempotencyKey`, and `command`. The result includes `revision`,
`snapshot`, `hash`, and `replayed`. Access requires a verified Grove bearer
token. Creation requires tenant write access, and command submissions require
a human principal with workbook write access. Keep the original command,
base revision, and key together when retrying.

Connect to `GET /v1/workbooks/{id}/sync` with the same `grove.sync.v1` and
authentication rules as document sync. The `submit`, `snapshot`, `ack`, and
`error` messages use workbook commands and snapshots on this endpoint.
Presence accepts `selection: null` or a rectangle with `sheetId`, `row`, `col`,
`toRow`, and `toCol`. All coordinates are zero-based, with inclusive ends.
Workbook revisions and presence are isolated by workbook ID and schema.

The Go service rebases unambiguous, disjoint stale edits and returns a conflict
with the current head on the socket when it cannot preserve the intent. Workbook
creation, revisions, and retry outcomes use the existing persistence tables.
Upgrade all replicas before enabling workbook creation so every replica applies
the content-schema check to the document routes.

In a browser, mount the TypeScript grid with a collaboration session. The
adapter waits for the initial snapshot, renders local edits optimistically, and
publishes the active sheet and selection.

```ts
import { createWorkbookCollaborationSession, mountCollaborativeWorkbookGrid } from "@grove/workbook-ts";

const session = createWorkbookCollaborationSession({
  baseUrl: "https://grove.example",
  workbookId,
  token: () => currentBearerToken,
});
const mounted = mountCollaborativeWorkbookGrid({ session, element: gridElement });

// On teardown:
mounted.destroy();
session.destroy();
```

Use `session.subscribe` to show connection status, pending edits, and peer
ranges. Queued edits live for the lifetime of the session. On reconnect the
session restores presence and resends its in-flight request with the original
base revision and key. The token callback runs on each connection attempt.

If an edit conflicts, the session shows the confirmed workbook and exposes the
local draft and pending command. Review the first conflicting command against
the confirmed snapshot, then use `session.retry(key, reviewedCommand)` or
`session.discard(key)`. An unsent edit can also require review if its local
base differs from the confirmed snapshot. If a remote update interrupts a grid
edit that has yet to be submitted, `mounted.grid?.getDraftConflict()` exposes
the draft text and original cell.

An open cell draft keeps the revision where its target was selected. When a
peer advances the head, an edit based on a confirmed view can submit from its
opening revision. The server follows the recorded row and column changes, and
the grid shows the confirmed values until acknowledgement. A draft based on
pending local edits can continue when those edits confirm in order. If the
session loses that ordering, it preserves the draft for review.

## Run across service replicas

Use `store.Open` for local SQLite. It upgrades the unit catalog on open.
Apply migrations 0001 through 0004 in order to a new PostgreSQL primary.
For an existing primary, apply pending migrations through 0004 before
starting upgraded replicas with `store.OpenPostgres(dsn)`. Coordinate the
replica restart with migration 0004 because the previous server queries
the former parent table.
Use the same token issuer and origin policy on each replica and route WebSocket
connections through a load balancer that supports upgrades. Connections can
rejoin on any replica.
[Base](../../migrations/0001_init.sql) · [Collaboration](../../migrations/0002_collaboration.sql) · [Agent submissions](../../migrations/0003_agent_submissions.sql) · [Units](../../migrations/0004_units.sql)

PostgreSQL locks the unit row before checking the head and records the accepted command, resulting version, and submission outcome in one transaction. Replicas poll the shared head and presence, with a default interval of 500 ms. Active connections renew presence every five seconds and entries expire after 30 seconds. Presence uses a separate unlogged table and never produces a revision or operation. PostgreSQL is shared authority and remains the database capacity limit. This implementation does not require sticky sessions.

### Verify replicas on PostgreSQL

Apply all four migrations to a disposable database and set
`GROVE_TEST_POSTGRES_DSN` to its connection string. The fixtures start two Go
HTTP service instances with independent store connections to that database.
The default replica tests use SQLite.

```sh
go test -race -count=1 ./core/store ./core/service -run 'Test.*Postgres'
```

GROVE-46 verified the suite on PostgreSQL 18.6. The tests cover concurrent
writers, convergence, reconnecting to a different replica, and replaying an
acknowledgement without adding another durable write. Broadcasting and clearing
presence leave both operation and version counts intact. The fixtures also
cover tables, images, and workbook synchronization.

The restore case verifies that both replicas see the new head, earlier
snapshots and attribution remain available, and a pending write based on the
pre-restore head enters conflict review. The undo cases verify exact historical
splice metadata on replay after a replica switch, safe rebase over disjoint
edits, and a typed conflict for overlap. The fixtures use a 15 ms polling
interval to exercise convergence. Deployment uses the service's configured
interval and its WebSocket proxy settings.
