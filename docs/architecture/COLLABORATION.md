# Grove realtime collaboration

Phase 6 implements GROVE-43 through GROVE-47. Grove's Go service remains the authority for accepted commands, immutable revisions, and the durable operation log. The browser keeps an optimistic draft and sends Grove commands over a versioned WebSocket.

## Algorithm decision

Use server-ordered operational transformation for the current Grove command set. Grove already has stable block IDs, code-point ranges, an authoritative executor, and a linear version history. An accepted operation gives the next edit an exact splice and revision to transform against. Edits in different blocks can proceed independently. Non-overlapping inline changes in one block shift the pending range. At the same insertion point, the accepted insertion comes first. A range excludes concurrent insertions at either boundary.

Grove returns a typed conflict for overlapping changes, ambiguous block identities or offsets, changed inherited formatting, stale structural commands, or an edit older than the 128-revision rebase window. The client retains the local draft and lets the host replace the conflicting intent against the current revision or discard it explicitly. Structural commands can be submitted at the current head. Reconnect recovery works while the client session remains alive. The browser queue does not persist across a page reload.

### Tiptap and Yjs

The open-source Tiptap collaboration extension binds ProseMirror to a Yjs document and has its own undo history and awareness model. Yjs updates can merge in any order and use state vectors for differential sync. Hocuspocus provides WebSocket sync, while y-indexeddb provides browser persistence for offline work. These are a good fit if offline replicas and Yjs binary updates are the source of truth. The Tiptap core and Yjs use MIT licenses, and the Hocuspocus server package declares MIT. [Tiptap collaboration](https://tiptap.dev/docs/editor/extensions/collaboration), [Yjs document updates](https://docs.yjs.dev/api/document-updates), [Tiptap offline guide](https://tiptap.dev/docs/hocuspocus/guides/collaborative-editing), [Tiptap license](https://github.com/ueberdosis/tiptap/blob/main/LICENSE.md), [Yjs license](https://github.com/yjs/yjs/blob/main/LICENSE), [Hocuspocus server license](https://github.com/ueberdosis/hocuspocus/blob/main/packages/server/package.json)

For Grove, accepting Yjs updates would require a Go implementation of the update format plus validation and faithful translation into attributable Grove commands, or a separately authoritative JavaScript service. A browser-side binding alone would leave the headless Go and agent paths outside that command history. Hocuspocus also introduces a JavaScript runtime and another synchronization/persistence path. The Phase 6 implementation keeps the existing ProseMirror surface and Grove protocol. Revisit a CRDT if durable offline replicas or automatic resolution of overlapping edits become product requirements.

### Transform benchmark

Measured with Go 1.26.5 on an Apple M4, macOS arm64. The fixtures prepare revision transitions before timing and exercise the same Go transform used by the store. These times exclude SQL, serialization, network, and rendering.

| Workload | Time per operation | Allocated per operation |
| --- | ---: | ---: |
| Concurrent typing in one block | 1.32 µs | 4,144 B |
| Disjoint edits in a 100-block document | 2.74 µs | 4,144 B |
| Stale edit across 64 intervening revisions | 54.21 µs | 149,504 B |

Run `go test -run '^$' -bench . -benchmem ./core/collaboration` to reproduce the measurements. The multi-replica tests also exercise actual transaction ordering, presence, reconnect and replay against a shared database.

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

To exercise two independent services against PostgreSQL, apply all four
migrations to a disposable database and set `GROVE_TEST_POSTGRES_DSN` before
running `go test ./core/store ./core/service -run 'Test.*Postgres'`. The regular
Go suite exercises the same path with local SQLite.
