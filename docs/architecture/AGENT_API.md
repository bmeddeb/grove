# Grove agent API

A trusted host provisions a short-lived agent or service credential with
`TokenService.IssueAgent(principalID, documentID)`. The bearer token is bound
to one Grove document. The principal also needs current document permission.
Only a verified, enabled human editor or owner can decide an agent proposal.
For human token exchange, configure `Service.VerifyHostIdentity` and submit
the opaque host assertion to `POST /v1/auth/exchange` as `{ "assertion": "…" }`.

`GET /v1/agent/tools` advertises HTTP paths and JSON Schema inputs for reading
the head, inspecting content, applying a command, fetching a specific
revision, and annotating (comments and suggestions).
`GET /v1/agent/documents/{id}/inspect` takes a `nodeId`, an optional
positive `revision`, and optional `from` and `to` offsets supplied together.
Offsets count Unicode code points and the end is exclusive.

Apply an intent with `POST /v1/agent/apply` using `documentId`,
`baseRevision`, `idempotencyKey`, and `command`. The response includes
`revision`, `hash`, `snapshot`, `runId`, and `replayed`. An identical retry
returns the original run and committed result. A fresh attempt after a
conflict uses a new key. Secure, document-scoped agent submissions through the
regular document command route use the same safety policy, rate limit, and
audit transaction. Agent edits use those HTTP routes while the collaboration
WebSocket accepts interactive human writes.

Agents submit typed document commands. Grove interprets insertion and
replacement strings as literal text. A link command must pass the document
URL allowlist. Agent submissions that fail this check return
`unsafe_content`.
[Document content safety](DOCUMENT_SCHEMA.md#content-safety)

Submit proposals at `POST /v1/agent/proposals`. A reviewer calls
`POST /v1/agent/proposals/{id}/review` with an explicit boolean `approve`.
Approval checks the original agent's write access and content policy again.
Agent run metadata is available through `GET /v1/agent/runs/{id}` to verified
principals with read access to its document.

## Comments and suggestions

The toolset also advertises annotation tools over the document annotation REST
routes: `list_comments`, `create_comment`, `reply_comment`, `resolve_comment`,
`list_suggestions`, `propose_suggestion`, `accept_suggestion`, and
`reject_suggestion`. They use the same document-scoped agent credential and
the same role checks as the editor surface: commenter+ creates and replies,
the thread author or an editor resolves, and editor+ proposes and decides
suggestions. The wire contract is [COMMENTS_SUGGESTIONS.md](COMMENTS_SUGGESTIONS.md).

Agent annotation writes follow the agent submission contract. Create, reply,
and propose carry an `idempotencyKey` and replay the stored outcome on an
exact retry; a reused key with a different request returns
`idempotency_mismatch`. An exact replay never needs a rate token. Fresh agent
annotation mutations share the principal's content-write rate limit
(`rate_limited`), bodies are capped at the agent submission size
(`payload_too_large`), and a proposed or accepted link command must pass the
document URL allowlist (`unsafe_content`). Decisions carry the entity
`baseVersion` and fail with `conflict` carrying the current entity when stale;
an accept whose held command no longer rebases stays open and returns the
current head revision.

Headless propose→accept produces the same revision, hash, and snapshot as the
editor path: acceptance runs the held command through the ordinary command
path at the current head, recording the acceptor while the suggestion keeps
its author.

Apply pending PostgreSQL migrations through 0010 before deploying the service.
Agent runs and submissions reference the unit using the document ID from the
HTTP request.
[Agent submissions migration](../../migrations/0003_agent_submissions.sql) · [Unit migration](../../migrations/0004_units.sql) · [Replica setup](COLLABORATION.md#run-across-service-replicas)
