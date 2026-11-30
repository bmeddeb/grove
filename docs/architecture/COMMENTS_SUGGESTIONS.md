# Grove comments and suggestions

GROVE-41. Durable comments and suggestions for documents, separate from
ephemeral presence and from the content revision history. Workbooks are
deferred; the anchor model leaves room for them. This document is the
reviewable contract for the slice plan at the end. All slices (S1–S7) are
delivered.

## Model decision

Comments and suggestions are **separate durable entities keyed by unit**,
not fields in the content envelope and not content commands.

- The permission model already defines `commenter`, and `canWrite` excludes
  it (`core/service/service.go`). A commenter must be able to annotate
  without content write access, so annotation cannot require the content
  command path.
- Content revisions and canonical hashes stay clean: adding a comment does
  not advance `head_revision`, change `content_hash`, or appear in the
  document's edit history. Version history keeps meaning "content states".
- ERD.md defers comments and suggestions as durable entities to be added
  when scheduled; this is that scheduling.

Annotations still ride the same authority rules as everything else: Go
executes every lifecycle transition, the store records it, and the service
broadcasts it. The browser keeps no authoritative annotation state.

## Entities

### Comment thread

| Field | Meaning |
| --- | --- |
| `id` | UUID, opaque |
| `documentId`, `tenantId` | owning unit; composite FK to `unit` |
| `anchor` | `{ nodeId, from, to }` or null (document-level comment) |
| `orphaned` | true when the anchored text no longer exists |
| `resolved` | bool; resolved threads stay readable |
| `createdBy`, `createdAt` | thread author |
| `resolvedBy`, `resolvedAt` | nullable |
| `version` | monotonic CAS counter for resolve/reopen |

### Comment message

| Field | Meaning |
| --- | --- |
| `id`, `threadId`, `tenantId` | identity and ownership |
| `authorId`, `createdAt`, `editedAt` | attribution |
| `body` | plain text, NFC-normalized, stream-safe (same rules as document text input); 1–10000 code points |
| `deleted` | soft-delete tombstone; body withheld, reply order preserved |
| `version` | CAS counter for edit/delete |

The first message is created with the thread. Replies append. Editing and
deleting are restricted to the message author; deletion is a tombstone so
threads never renumber.

### Suggestion

A suggestion is a **held intent**, not a diff: it stores one Grove document
command plus the revision it was authored against.

| Field | Meaning |
| --- | --- |
| `id`, `documentId`, `tenantId` | identity and ownership |
| `command` | the intent-only command JSON, validated at propose time |
| `baseRevision` | revision the author wrote against |
| `anchor` | derived from the command target; transformed like a comment anchor for display |
| `orphaned` | true when the anchored text no longer exists; the anchor freezes |
| `status` | one of `open`, `accepted`, `rejected`, `withdrawn` |
| `authorId`, `createdAt` | proposer |
| `decidedBy`, `decidedAt`, `resultRevision` | nullable; set on accept/reject/withdraw |
| `version` | CAS counter for decisions |

Accept runs the held command through the **ordinary command path** at the
current head: the existing stale-edit rebase applies, and an unresolvable
conflict leaves the suggestion open and returns `conflict` with the current
head. A suggestion is never applied silently stale. The resulting operation
records the acceptor as actor; the suggestion row keeps the author, so
attribution is "proposed by X, accepted by Y". Reject and withdraw are
status transitions only. Authors may withdraw their own open suggestions;
any editor may accept or reject.

## Anchoring and transformation

Document anchors reuse the command addressing contract: stable block
`attrs.id`, Unicode code-point offsets, start-inclusive/end-exclusive.
Cross-block anchors are not supported, matching commands.

Anchors transform against accepted content operations **eagerly, in the
same store transaction that accepts the content command**, using the same
OT rules as `collaboration.Rebase`:

| Accepted operation | Anchor effect |
| --- | --- |
| `insertText` strictly inside the anchor | `to` grows by the inserted length |
| `insertText` at `from` | anchor shifts right (`from` and `to` grow); the anchor keeps covering the original text |
| `insertText` at `to` | no change; the anchor excludes the insertion |
| `replaceText` / deletion overlapping the anchor | clamp to the surviving original text |
| anchored range fully deleted | orphan |
| `splitBlock` | anchor stays with the retained ID, clamped to that block's remaining text; empty remainder orphans. The portion after the split does not follow (v1 limitation) |
| `mergeWithPrevious` | anchor follows the text into the previous sibling: `nodeId` becomes the sibling's, `from` shifts by the sibling's pre-merge length |
| block removed (`removeTable`, `removeImage`, merge target removal) | orphan |
| structural inserts, `setPageSetup`, mark/link commands | no anchor change |

Orphaned threads and suggestions are **kept, never auto-deleted**: the
anchor freezes at its last valid range, `orphaned` flips true, and the UI
shows them detached ("original text was removed"). Resolution and decisions
still work on orphaned items.

The transform lives in `core/collaboration` as an exported
`TransformAnchor(anchor, transitions)` beside `Rebase`, sharing its range
primitives so the two can never drift. `core/annotation` consumes it.

## Authorization

| Action | Required |
| --- | --- |
| Read threads/suggestions | `canRead` (viewer+) |
| Create thread, reply | `canComment` = owner, editor, commenter (new helper) |
| Edit/delete own message | author + `canComment` |
| Resolve/reopen thread | thread author or `canWrite` |
| Propose suggestion | `canWrite` (a suggestion is a future content edit) |
| Accept/reject suggestion | `canWrite` |
| Withdraw suggestion | author + `canWrite` |

Agent and service principals use document-scoped tokens with the same role
checks; agent keys follow the existing submission contract: keyed creates
replay without a rate token, fresh mutations share the content-write rate
limit and payload cap, and suggestion commands pass the link allowlist
([AGENT_API.md](AGENT_API.md#comments-and-suggestions)). Agent and service
creates, replies, and proposals must present a valid retry key (the
`apply_command` rules); a missing or invalid key fails with `invalid_command`
before any row or rate token. An anchored agent create must carry the positive
`baseRevision` it was inspected at so the anchor rebases deterministically.
A terminal execution conflict on a keyed agent create or propose is persisted
(migration 0011) and replayed under the original key even after the head
advances; a changed payload mismatches and a transient `rate_limited` stays
retryable. Acceptance records the revision `source` from the accepting
principal: `agent` for agent/service acceptors, `editor` for humans.

## Wire contract (additive only)

No existing error code, schema id, namespace, or field changes. New routes
reuse the existing error taxonomy: `invalid_command`, `invalid_offset`,
`node_not_found`, `permission_denied`, `not_found`, `conflict`,
`idempotency_mismatch`.

### HTTP

```
POST   /v1/documents/{id}/comments                 create thread { anchor?, baseRevision?, body, idempotencyKey? }
GET    /v1/documents/{id}/comments?status=open|resolved|all
POST   /v1/documents/{id}/comments/{threadId}/messages          reply { body, idempotencyKey? }
PATCH  /v1/documents/{id}/comments/{threadId}/messages/{msgId}  edit { body, baseVersion }
DELETE /v1/documents/{id}/comments/{threadId}/messages/{msgId}  tombstone { baseVersion }
POST   /v1/documents/{id}/comments/{threadId}/resolve           { baseVersion }
POST   /v1/documents/{id}/comments/{threadId}/reopen            { baseVersion }
POST   /v1/documents/{id}/suggestions              propose { command, baseRevision, idempotencyKey? }
GET    /v1/documents/{id}/suggestions?status=open|accepted|rejected|withdrawn|all
POST   /v1/documents/{id}/suggestions/{sid}/accept   { baseVersion }
POST   /v1/documents/{id}/suggestions/{sid}/reject   { baseVersion }
POST   /v1/documents/{id}/suggestions/{sid}/withdraw { baseVersion }
```

Creates accept an optional idempotency key, unique per unit (partial unique
index), replaying the stored outcome exactly like `DOCUMENT_OPERATION`.
Mutations carry `baseVersion` and fail with `conflict` when stale; the
response carries the current entity so the client can refetch. Every
response returns the full entity (thread with messages, or suggestion) at
its new version.

An anchored comment can supply the document revision from which its range
was selected. The server validates the range there and brings it forward to
the locked head. Omission or zero preserves the head-bound legacy request.

### Sync socket

One new broadcast type, additive to `grove.sync.v1`:

```json
{ "type": "annotation", "kind": "comment|suggestion",
  "action": "created|replied|edited|deleted|resolved|reopened|proposed|accepted|rejected|withdrawn|anchored",
  "thread": { }, "message": { }, "suggestion": { } }
```

Only the relevant payload fields are set. `anchored` broadcasts anchor
transforms after a content acceptance so open panels reattach without a
refetch. The socket sends the required content snapshot or acknowledgement
before an annotation frame. If a later event supersedes a queued anchor
update, the socket sends the later state. Existing clients must ignore
unknown message types (verified in the session integration slice).
Thread and suggestion payloads carry `anchorVersion` so REST responses and
broadcasts can reconcile anchor changes independently of lifecycle versions.
Annotation events never carry a revision or snapshot and never advance the
client's confirmed content revision.

## Storage

Migration `0005_comments_suggestions.sql`: `comment_thread`,
`comment_message`, `suggestion` with composite `(document_id, tenant_id)`
FKs to `unit`, the partial unique idempotency index, and indexes on
`(document_id, resolved)` and `(document_id, status)`. SQLite upgrades in
`store.Open`'s transaction; PostgreSQL applies 0005 before upgraded
replicas start, same rollout rule as 0004. Anchor transforms run inside
the existing accept transaction: lock unit, apply content command,
transform open anchors, write version/operation, commit.

Migration `0006_annotation_responses.sql` adds a nullable `response_json`
column to all three entities so a keyed create or reply replays the response
it first returned (GROVE-175). SQLite adds the column idempotently in
`store.Open`'s transaction; PostgreSQL must apply 0006 before upgraded
replicas start, same rollout rule as 0004/0005 — a replica started without it
cannot store or replay keyed responses. Rows created before 0006 replay the
live entity. Suggestion keys created before GROVE-174 bound a fingerprint
without the authoring revision; an exact retry recognizes that legacy
fingerprint only when the stored authoring revision matches the requested one
(GROVE-178), so a reused key against a different revision still mismatches.

Migration [0007](../../migrations/0007_annotation_reply_history.sql) adds a
per-thread message sequence and a history table for superseded message
versions. Keyed replies store the thread metadata and a sequence cutoff.
Replay uses transaction order to select the original message set and its
versions, then uses the original timestamp and ID order for display. Each
message change stores one historical version shared by all replays, and live
tombstones withhold deleted bodies. Existing messages begin at sequence zero,
and existing replay records use their original format. Apply 0007 on
PostgreSQL before starting the updated annotation writers. SQLite upgrades
on open.

The annotation outbox is shared by all service replicas. Writers append
lifecycle events and changed anchor references in the same document
transaction as the mutation. Exact annotation replays leave the outbox
untouched. Sockets resolve references and withhold tombstoned message
bodies at delivery, then recheck read access before sending each frame.
Apply [0009](../../migrations/0009_ordered_annotation_events.sql) before
starting the transactional PostgreSQL writers. Drain older service writers
at cutover so each document uses a single outbox write path.
Apply [0010](../../migrations/0010_annotation_anchor_versions.sql) before
starting writers that persist anchor versions.
Apply [0011](../../migrations/0011_annotation_conflicts.sql) before starting
writers that replay terminal keyed annotation conflicts. The
`annotation_conflict` table is namespaced by `kind` (`thread`, `suggestion`)
so it preserves the per-table annotation key spaces; SQLite creates it
idempotently on open.

## Packages and conformance

- `core/annotation` — entity model, lifecycle rules, validation. Pure Go.
- `core/collaboration` — `TransformAnchor` + shared range primitives
  (additive export).
- `core/store/store_annotations.go`, `core/service/annotation_http.go`,
  sync broadcast hook, OpenAPI additions.
- `packages/document-ts` — annotation client, session event integration,
  then the comment panel and suggestion review UI.
- Shared corpus `core/annotation/testdata/corpus.json` binds Go and TS
  byte-for-byte on anchor transformation (every row of the table above,
  plus orphan and multi-transition sequences) and suggestion accept/rebase
  outcomes. Additive cases only; existing corpora untouched.

## Slice plan

Each slice: tests green, commit + push, Kite sub-ticket synced, review
exchange with Codex before the next slice starts.

1. **S1 — design** (this doc): Kite page mirror, sub-tickets, plan posted
   on GROVE-41.
2. **S2 — Go core**: `TransformAnchor` + `core/annotation` model +
   lifecycle validation + corpus. No store/service changes.
3. **S3 — store**: migration 0005, persistence, CAS + idempotency,
   eager anchor transform in the accept transaction. SQLite + Postgres
   tests.
4. **S4 — service**: REST routes, `canComment`, sync broadcasts, OpenAPI,
   authz tests.
5. **S5 — TS client**: annotation client + session integration + corpus
   conformance in `packages/document-ts`.
6. **S6 — editor UI**: comment panel (create/reply/resolve, orphan
   display), then suggestion propose/review. May split into two tickets.
7. **S7 — agent path**: annotation tools in the agent toolset +
   AGENT_API.md contract.

## Open questions for review

1. Merge-follow vs orphan: this design follows anchors through
   `mergeWithPrevious` but clamps on split. Confirm the asymmetry is
   acceptable for v1.
2. Resolve permission: thread author or editor+. Alternative: editor+
   only.
3. Suggestion accept on conflict stays open with a `conflict` payload
   (reviewer rejects and re-proposes). Alternative: server-side auto-rebase
   with no review — rejected here because it would apply unreviewed intent.
4. ERD.md gains the three entities when S3 lands (that file is in Codex's
   lane; the edit ships with the migration slice for cross-review).
