# Grove data model and ERD

This model covers documents and workbooks. Both share a unit catalog,
permissions, revision history, and audit records.

## Design goals

- Store document and workbook content in Grove's versioned schemas.
- Make human and agent edits use the same versioned command processing.
- Keep product identity and authorization separate from editor content.
- Preserve immutable versions so edits can be audited and recovered.
- Execute commands in Go and record accepted transitions in a replayable operation log.
- Keep collaboration presence separate from unit records and revision history.

## ERD

```mermaid
erDiagram
    TENANT ||--o{ TENANT_MEMBERSHIP : has
    PRINCIPAL ||--o{ TENANT_MEMBERSHIP : joins
    PRINCIPAL ||--o{ EXTERNAL_IDENTITY : maps
    TENANT ||--o{ UNIT : owns
    PRINCIPAL ||--o{ UNIT : creates
    UNIT ||--o{ DOCUMENT_VERSION : versions
    DOCUMENT_VERSION |o--o| DOCUMENT_VERSION : parent_of
    PRINCIPAL ||--o{ DOCUMENT_VERSION : authors
    UNIT ||--o{ DOCUMENT_OPERATION : receives
    PRINCIPAL ||--o{ DOCUMENT_OPERATION : submits
    DOCUMENT_VERSION o|--o{ DOCUMENT_OPERATION : based_on
    DOCUMENT_OPERATION ||--o| DOCUMENT_VERSION : produces
    UNIT ||--o{ DOCUMENT_PERMISSION : grants
    PRINCIPAL ||--o{ DOCUMENT_PERMISSION : receives
    UNIT ||--o{ ASSET_REFERENCE : references
    ASSET ||--o{ ASSET_REFERENCE : attached_as
    PRINCIPAL ||--o{ AGENT_RUN : starts
    UNIT ||--o{ AGENT_RUN : targets
    AGENT_RUN ||--o{ AGENT_ACTION : contains
    DOCUMENT_OPERATION o|--o| AGENT_ACTION : records_as
    UNIT ||--o{ COMMENT_THREAD : anchors
    COMMENT_THREAD ||--o{ COMMENT_MESSAGE : contains
    COMMENT_MESSAGE ||--o{ COMMENT_MESSAGE_HISTORY : records
    UNIT ||--o{ SUGGESTION : holds

    TENANT {
      uuid id PK
      string name
      datetime created_at
    }
    PRINCIPAL {
      uuid id PK
      string kind "human|agent|service"
      string display_name
      datetime created_at
      datetime disabled_at
    }
    TENANT_MEMBERSHIP {
      uuid tenant_id PK,FK
      uuid principal_id PK,FK
      string role
      datetime created_at
    }
    EXTERNAL_IDENTITY {
      uuid id PK
      uuid principal_id FK
      string issuer
      string subject
      datetime created_at
    }
    UNIT {
      uuid id PK
      uuid tenant_id FK
      uuid created_by FK
      string kind "document|workbook|legacy document labels"
      string title
      string schema_id
      int schema_version
      bigint head_revision
      string status
      json metadata
      datetime created_at
      datetime updated_at
      datetime deleted_at
    }
    DOCUMENT_VERSION {
      uuid id PK
      uuid document_id FK
      uuid tenant_id FK
      bigint revision
      uuid parent_version_id FK
      uuid author_id FK
      string source "editor|agent|api|import|system"
      json content_snapshot
      string content_hash
      datetime created_at
    }
    DOCUMENT_OPERATION {
      uuid id PK
      uuid document_id FK
      uuid tenant_id FK
      uuid base_version_id FK
      uuid resulting_version_id FK
      uuid actor_id FK
      string operation_type
      json payload
      string idempotency_key
      string outcome
      datetime created_at
    }
    DOCUMENT_PERMISSION {
      uuid document_id PK,FK
      uuid principal_id PK,FK
      string role "owner|editor|commenter|viewer"
      uuid granted_by FK
      datetime created_at
    }
    ASSET {
      uuid id PK
      uuid tenant_id FK
      string storage_key
      string media_type
      bigint size_bytes
      string content_hash
      datetime created_at
    }
    ASSET_REFERENCE {
      uuid id PK
      uuid tenant_id FK
      uuid document_id FK
      uuid asset_id FK
      string node_id
      string usage
    }
    AGENT_RUN {
      uuid id PK
      uuid tenant_id FK
      uuid document_id FK
      uuid principal_id FK
      string status
      string toolset_version
      bigint base_revision
      bigint result_revision
      datetime started_at
      datetime completed_at
    }
    AGENT_ACTION {
      uuid id PK
      uuid agent_run_id FK
      uuid operation_id FK
      string action_name
      json input
      json result
      string status
      datetime created_at
    }
    COMMENT_THREAD {
      uuid id PK
      uuid document_id FK
      uuid tenant_id FK
      json anchor "nullable; {nodeId,from,to}"
      int orphaned
      int resolved
      uuid created_by FK
      datetime created_at
      uuid resolved_by FK
      datetime resolved_at
      bigint version "CAS counter"
      string idempotency_key
      string request_hash
      bigint message_sequence "orders message changes"
    }
    COMMENT_MESSAGE {
      uuid id PK
      uuid thread_id FK
      uuid document_id FK
      uuid tenant_id FK
      uuid author_id FK
      datetime created_at
      datetime edited_at
      string body "NFC, stream-safe; withheld when deleted"
      int deleted
      bigint version "CAS counter"
      string idempotency_key
      string request_hash
      bigint created_sequence
    }
    COMMENT_MESSAGE_HISTORY {
      uuid message_id PK, FK
      bigint superseded_at PK
      string body
      datetime edited_at
      bigint version
    }
    SUGGESTION {
      uuid id PK
      uuid document_id FK
      uuid tenant_id FK
      json command "held intent-only command"
      bigint base_revision
      json anchor "nullable; derived from command"
      int orphaned
      string status "open|accepted|rejected|withdrawn"
      uuid author_id FK
      datetime created_at
      uuid decided_by FK
      datetime decided_at
      bigint result_revision
      bigint version "CAS counter"
      string idempotency_key
      string request_hash
    }
```

## Entity notes

- **Principal** represents a human, an agent, or a service. Authentication can come from the host application's identity provider; `EXTERNAL_IDENTITY` maps issuer/subject pairs to Grove principals. Grove should not store raw provider tokens.
- **Tenant membership** provides a default access boundary. If Grove is embedded in a single-tenant product, the host can still map its organization to one tenant.
- **Unit** is the stable product record for both editors. Workbooks use the canonical `kind` of `workbook`. Documents support the `document` kind and existing caller-provided labels. The service uses `schema_id` to authorize and route requests to the document or workbook implementation. The Go catalog exposes `Unit` and `CreateUnit`.
- **Title and product metadata** belong to the `UNIT` row. Snapshot `metadata` belongs to the content envelope and can hold values such as locale.
- **Version** is an immutable snapshot stored in `DOCUMENT_VERSION`. `UNIT.head_revision` records the current revision for conditional writes. The parent of a version after revision 1 is the preceding revision. The Go service computes `content_hash` over the canonical snapshot it saves.
- **Operation** is an audited command stored in `DOCUMENT_OPERATION`. It records the base version and, for an accepted command, the resulting version. An idempotency key replays its original outcome. A revised submission after a conflict uses a new key.
- **Permission** grants access to a unit through `DOCUMENT_PERMISSION`. The Go service checks authorization for human and agent requests.
- **Tenant isolation** is structural: `DOCUMENT_VERSION`, `DOCUMENT_OPERATION`, `ASSET_REFERENCE`, and `AGENT_RUN` carry `tenant_id` with composite foreign keys (see constraints). Principal–tenant consistency is checked through membership; row-level security is optional later hardening.
- **Assets** store binary files outside the database (for example, object storage); rows keep metadata and references. The content snapshot stores Grove node metadata, not binary payloads. `ASSET_REFERENCE` uses a surrogate key so one asset can serve multiple nodes in a document. Assets referenced by any retained version are pinned; define a retention/pruning policy before uploads ship (interim policy: never delete a referenced asset).
- **Agent run/action** provide a trace of tool use and its resulting operations. Avoid storing model chain-of-thought; record tool inputs, outputs, status, principal, and revision boundaries only. `AGENT_RUN` references revisions by number (`base_revision`, `result_revision`); `(document_id, revision)` resolves to the same checkpoint that operations reference by version UUID.
- **Presence, cursor positions, and live collaboration connections** are ephemeral service state and intentionally omitted from this durable ERD. Collaboration sessions can be added when scheduled.
- **Comments and suggestions** (GROVE-41) are durable entities keyed by unit, separate from the content revision history: creating one never advances `head_revision`, changes `content_hash`, or appears in the edit history. `COMMENT_THREAD` holds a nullable anchor (`{nodeId,from,to}`) and a `resolved` flag; `COMMENT_MESSAGE` rows belong to a thread and use a `deleted` tombstone so reply order never renumbers. `SUGGESTION` stores one intent-only command plus its `base_revision`; acceptance runs it through the ordinary command path at the current head and records the acceptor on the operation while the row keeps the author. Anchors transform eagerly inside the content-accept transaction; an orphaned anchor freezes at its last valid range and the row is kept, never auto-deleted. Each entity carries a monotonic `version` CAS counter and an optional idempotency key bound to its original request. See [Comments and suggestions](COMMENTS_SUGGESTIONS.md).

## Content and addressing

Each editor has its own versioned JSON envelope. The Go service applies
commands to the relevant schema and records the accepted snapshot.

A text document can use this version 1 envelope.

```json
{
  "schema": "grove.document",
  "schemaVersion": 1,
  "content": { "type": "doc", "content": [] },
  "metadata": { "locale": "en-US" }
}
```

| Schema | Addressing | Snapshot versions |
| --- | --- | --- |
| `grove.document` | A stable block ID and Unicode code-point offsets, `{ nodeId, from, to }`. Ranges have exclusive ends. | Version 1 supports text and lists. Version 2 adds tables. |
| `grove.workbook` | A stable sheet ID and zero-based cell coordinates, `{ sheetId, row, col, toRow, toCol }`. Ranges have inclusive ends. Row and column band commands use `count`. | Version 1 supports sheets, sparse cells, and formulas. |

Historical reads and successful retries use the original snapshot version
and recorded hash. The Go service computes SHA-256 hashes over RFC 8785
canonical JSON. The TypeScript cores conform to the shared fixtures.
[Document schema](DOCUMENT_SCHEMA.md) · [Workbook addressing](../../core/workbook/model.go)

## Storage migration

`store.Open` upgrades an existing SQLite database in a transaction. Apply
all pending PostgreSQL migrations before starting upgraded service
replicas. Migration 0004 renames the former parent table in place and sets the
kind to `workbook` for `grove.workbook` rows with the older `spreadsheet`
kind. The migration preserves unit IDs, permissions, revisions, and their
recorded hashes. Foreign keys in the existing dependent tables reference
`unit` through their `document_id` columns. Migration 0005 adds the durable
`comment_thread`, `comment_message`, and `suggestion` entities with composite
`(document_id, tenant_id)` foreign keys to `unit`. Migration 0006 adds stored
annotation responses. Migration 0007 adds the per-thread message sequence,
each message's creation sequence, and `COMMENT_MESSAGE_HISTORY`, keyed by
message ID and the sequence at which the version was superseded.
[Unit migration](../../migrations/0004_units.sql) · [Comments migration](../../migrations/0005_comments_suggestions.sql) · [Reply replay migration](../../migrations/0007_annotation_reply_history.sql) · [Replica setup](COLLABORATION.md#run-across-service-replicas)

## First relational constraints

- Unique `(document_id, revision)` on `DOCUMENT_VERSION`.
- Unique `(id, tenant_id)` on `UNIT` and `ASSET` supports composite foreign keys.
- Composite foreign keys `(document_id, tenant_id)` point to `UNIT` from `DOCUMENT_VERSION`, `DOCUMENT_OPERATION`, `ASSET_REFERENCE`, `AGENT_RUN`, `COMMENT_THREAD`, `COMMENT_MESSAGE`, and `SUGGESTION`. The `(asset_id, tenant_id)` foreign key on `ASSET_REFERENCE` points to `ASSET`. `COMMENT_MESSAGE.thread_id` references `COMMENT_THREAD`. Membership checks establish principal and tenant consistency.
- Unique `(document_id, idempotency_key)` on `DOCUMENT_OPERATION` when the key is present (partial unique index). A repeated key replays the stored outcome permanently; retrying after a stale-revision rejection requires a new key.
- Unique `(document_id, idempotency_key)` on `COMMENT_THREAD`, `COMMENT_MESSAGE`, and `SUGGESTION` when the key is present (partial unique index), binding a create key to one original request per unit. Indexes on `(document_id, resolved)` and `(document_id, status)` support the open/resolved and status-filtered reads.
- Unique `(issuer, subject)` on `EXTERNAL_IDENTITY`.
- `ASSET_REFERENCE` uses a surrogate PK; partial unique `(document_id, asset_id, node_id)` where `node_id` is present, so one asset can serve multiple nodes.
- Linear history: `parent_version_id` must be the version at `revision - 1` (null only for the first revision); branching is rejected.
- The Go service computes `content_hash` over the snapshot it produces; clients submit intent-only commands, never snapshots.
- Execute the command against the locked base version, then update `UNIT.head_revision` and record the version and operation in one database transaction.
- Store snapshot JSON in PostgreSQL JSONB for the initial implementation; keep large assets in object storage. Move large snapshots to blob storage only after measurements justify it.
