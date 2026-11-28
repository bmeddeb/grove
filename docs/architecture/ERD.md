# Grove data model and ERD

Status: proposal, revised after design review
Scope: document editing foundation; spreadsheets and other unit types follow later.

## Design goals

- Store Grove-owned document data, not a copy of another editor's private storage model.
- Make human and agent edits use the same versioned document operations.
- Keep product identity and authorization separate from editor content.
- Preserve immutable versions so edits can be audited and recovered.
- Make audit semantics explicit: commands are executed server-side in Go; the operation log is a verified, replayable transition history.
- Keep collaboration presence ephemeral; it does not belong in durable document rows.

## ERD

```mermaid
erDiagram
    TENANT ||--o{ TENANT_MEMBERSHIP : has
    PRINCIPAL ||--o{ TENANT_MEMBERSHIP : joins
    PRINCIPAL ||--o{ EXTERNAL_IDENTITY : maps
    TENANT ||--o{ DOCUMENT : owns
    PRINCIPAL ||--o{ DOCUMENT : creates
    DOCUMENT ||--o{ DOCUMENT_VERSION : versions
    DOCUMENT_VERSION |o--o| DOCUMENT_VERSION : parent_of
    PRINCIPAL ||--o{ DOCUMENT_VERSION : authors
    DOCUMENT ||--o{ DOCUMENT_OPERATION : receives
    PRINCIPAL ||--o{ DOCUMENT_OPERATION : submits
    DOCUMENT_VERSION o|--o{ DOCUMENT_OPERATION : based_on
    DOCUMENT_OPERATION ||--o| DOCUMENT_VERSION : produces
    DOCUMENT ||--o{ DOCUMENT_PERMISSION : grants
    PRINCIPAL ||--o{ DOCUMENT_PERMISSION : receives
    DOCUMENT ||--o{ ASSET_REFERENCE : references
    ASSET ||--o{ ASSET_REFERENCE : attached_as
    PRINCIPAL ||--o{ AGENT_RUN : starts
    DOCUMENT ||--o{ AGENT_RUN : targets
    AGENT_RUN ||--o{ AGENT_ACTION : contains
    DOCUMENT_OPERATION o|--o| AGENT_ACTION : records_as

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
    DOCUMENT {
      uuid id PK
      uuid tenant_id FK
      uuid created_by FK
      string kind "document|spreadsheet|..."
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
```

## Entity notes

- **Principal** represents a human, an agent, or a service. Authentication can come from the host application's identity provider; `EXTERNAL_IDENTITY` maps issuer/subject pairs to Grove principals. Grove should not store raw provider tokens.
- **Tenant membership** provides a default access boundary. If Grove is embedded in a single-tenant product, the host can still map its organization to one tenant.
- **Document** is the stable product object. `kind` allows the API and storage envelope to grow to spreadsheets, while the content schema remains type-specific.
- **Title and product metadata** are authoritative on the `DOCUMENT` row and are mutated through document REST endpoints, not content commands. Envelope `metadata` is content-scoped (for example, locale) and must not duplicate product fields.
- **Document version** is an immutable checkpoint containing a versioned Grove snapshot. The current revision is denormalized on `DOCUMENT` for conditional writes. Checkpoints may be created for each accepted command initially; later, snapshots can be periodic with operations retained between them. History is strictly linear: `parent_version_id` is the version at `revision - 1` (null only for the first revision); compare-and-swap on `head_revision` rejects branching. `content_hash` is SHA-256 over the canonically serialized snapshot, computed by the Go service when it executes a command and produces the version.
- **Document operation** is an auditable record of an executed command. The Go service executes the command against the base version, so the log is a verified, replayable transition history rather than claimed intent. `base_version_id` plus idempotency key supports stale-write detection and safe retries. `outcome` records accepted or rejected submissions; rejected requests do not advance the head revision. `resulting_version_id` links an accepted operation to the version it produced and is null for rejected ones. An idempotency key replays its original outcome permanently; retrying after a stale-revision rejection requires a new key.
- **Document permission** is an explicit per-document override; tenant roles remain the default. Authorization is always checked by the Go service, including agent calls.
- **Tenant isolation** is structural: `DOCUMENT_VERSION`, `DOCUMENT_OPERATION`, `ASSET_REFERENCE`, and `AGENT_RUN` carry `tenant_id` with composite foreign keys (see constraints). Principal–tenant consistency is checked through membership; row-level security is optional later hardening.
- **Assets** store binary files outside the database (for example, object storage); rows keep metadata and references. The content snapshot stores Grove node metadata, not binary payloads. `ASSET_REFERENCE` uses a surrogate key so one asset can serve multiple nodes in a document. Assets referenced by any retained version are pinned; define a retention/pruning policy before uploads ship (interim policy: never delete a referenced asset).
- **Agent run/action** provide a trace of tool use and its resulting operations. Avoid storing model chain-of-thought; record tool inputs, outputs, status, principal, and revision boundaries only. `AGENT_RUN` references revisions by number (`base_revision`, `result_revision`); `(document_id, revision)` resolves to the same checkpoint that operations reference by version UUID.
- **Presence, cursor positions, and live collaboration connections** are ephemeral service state and intentionally omitted from this durable ERD. Comments, suggestions, and collaboration sessions can be added when those features are scheduled.

## Proposed document content boundary

Use a Grove-owned, versioned JSON document schema. For the first milestone, the TypeScript editor core can build on ProseMirror/Tiptap's schema, transaction, and command model, while Grove defines its own supported nodes, marks, stable node IDs, operation names, and persistence envelope. Go implements this contract natively and is the authoritative command executor; the browser editor conforms to it through an adapter. This is a practical implementation choice, not a commitment to Univer's index-based body representation or storage format. Keep conversion at explicit import/export boundaries.

Suggested envelope:

```json
{
  "schema": "grove.document",
  "schemaVersion": 1,
  "content": { "type": "doc", "content": [] },
  "metadata": { "locale": "en-US" }
}
```

The content schema and operation payloads should have published JSON Schemas. Clients submit intent-only commands with a base revision; the Go service executes the command against the stored base snapshot, produces the new snapshot and canonical hash, and atomically accepts it only if the document head still matches. The response is an accepted new revision or a typed conflict/validation error. The TypeScript editor applies commands optimistically for interactive UX and reconciles to the authoritative accepted result; agents may call the same HTTP contract from any language. No client submits snapshots, and no Node server exists in the architecture.

Contract details fixed for the first milestone:

- **Targeting and offsets.** Commands target stable node IDs. Text positions are Unicode code-point offsets within a node's text; ranges use one shape, `{ nodeId, from, to }`, with insertions expressed as `from == to`. The Go core executes these directly; the TypeScript adapter maps them to engine positions for optimistic editing.
- **Canonical serialization.** Snapshots are hashed as SHA-256 over RFC 8785 (JCS) canonical JSON with NFC-normalized text. The Go service is the canonical producer; the TypeScript adapter must match it byte-for-byte, enforced by the shared conformance corpus.
- **Schema evolution.** Stored snapshots are immutable and may use older schema versions. Readers upcast through registered, tested upcasters (v1 → v2 → …); every new schema version ships with its upcaster and fixtures.
- **Title and metadata authority.** `DOCUMENT.title` and `DOCUMENT.metadata` are the product source of truth, mutated through document REST endpoints. Envelope `metadata` is content-scoped and must not duplicate product fields.

## First relational constraints

- Unique `(document_id, revision)` on `DOCUMENT_VERSION`.
- Unique `(id, tenant_id)` on `DOCUMENT` and `ASSET` so child tables can use composite foreign keys.
- Composite foreign keys `(document_id, tenant_id)` → `DOCUMENT` on `DOCUMENT_VERSION`, `DOCUMENT_OPERATION`, `ASSET_REFERENCE`, and `AGENT_RUN`; `(asset_id, tenant_id)` → `ASSET` on `ASSET_REFERENCE`. Principal–tenant consistency is checked through membership; row-level security is optional later hardening.
- Unique `(document_id, idempotency_key)` on `DOCUMENT_OPERATION` when the key is present (partial unique index). A repeated key replays the stored outcome permanently; retrying after a stale-revision rejection requires a new key.
- Unique `(issuer, subject)` on `EXTERNAL_IDENTITY`.
- `ASSET_REFERENCE` uses a surrogate PK; partial unique `(document_id, asset_id, node_id)` where `node_id` is present, so one asset can serve multiple nodes.
- Linear history: `parent_version_id` must be the version at `revision - 1` (null only for the first revision); branching is rejected.
- The Go service computes `content_hash` over the snapshot it produces; clients submit intent-only commands, never snapshots.
- Execute the command against the locked base version, then update `DOCUMENT.head_revision`, insert version, insert operation (with `resulting_version_id`), and set the operation outcome in one database transaction.
- Store snapshot JSON in PostgreSQL JSONB for the initial implementation; keep large assets in object storage. Move large snapshots to blob storage only after measurements justify it.