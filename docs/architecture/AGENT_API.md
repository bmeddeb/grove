# Grove agent API

A trusted host provisions a short-lived agent or service credential with
`TokenService.IssueAgent(principalID, documentID)`. The bearer token is bound
to one Grove document. The principal also needs current document permission.
Only a verified, enabled human editor or owner can decide an agent proposal.
For human token exchange, configure `Service.VerifyHostIdentity` and submit
the opaque host assertion to `POST /v1/auth/exchange` as `{ "assertion": "…" }`.

`GET /v1/agent/tools` advertises HTTP paths and JSON Schema inputs for reading
the head, inspecting content, applying a command, and fetching a specific
revision. `GET /v1/agent/documents/{id}/inspect` takes a `nodeId`, an optional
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

Apply pending PostgreSQL migrations through 0004 before deploying the service.
Agent runs and submissions reference the unit using the document ID from the
HTTP request.
[Agent submissions migration](../../migrations/0003_agent_submissions.sql) · [Unit migration](../../migrations/0004_units.sql) · [Replica setup](COLLABORATION.md#run-across-service-replicas)
