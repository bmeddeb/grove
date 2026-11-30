# Grove SDK integration guide

Grove ships three ES module packages with TypeScript declarations. The document and workbook SDKs mount editors in a browser. The agent SDK calls the document service over HTTP and can run without a DOM. The Go service validates commands and owns confirmed snapshots, revisions, and hashes.

## Install preview artifacts

From your host application's root, install the three tarballs from the same preview build. The examples below use the packages' public imports.

```sh
npm install /path/to/preview/grove-document-ts-*.tgz \
  /path/to/preview/grove-workbook-ts-*.tgz \
  /path/to/preview/grove-agent-*.tgz
```

To produce those artifacts yourself, run this from a clean Grove checkout with Node.js 26 and npm. Print the artifact directory and use that path in the host's install command.

```sh
(
  set -e
  artifacts="$(mktemp -d)"
  for package in document-ts workbook-ts agent-ts; do
    (cd "packages/$package" && npm ci && npm pack --pack-destination "$artifacts")
  done
  printf '%s\n' "$artifacts"
)
```

The reference host uses this packaging path and installs the tarballs into a separate consumer. [Run the demo](../examples/demo/README.md)

## Provide identity and transport

1. **Run the Go service.** Open a store, create the service with `service.New`, and mount its `Handler()`. For PostgreSQL, apply the migrations in numeric order before starting the service. [Service setup and replica configuration](architecture/COLLABORATION.md#run-across-service-replicas) · [Migrations](../migrations)
2. **Authenticate people through the host.** Configure `Service.VerifyHostIdentity` and map the verified issuer and subject to a Grove principal. Exchange the host assertion at `POST /v1/auth/exchange` for a Grove bearer token. Give the SDK the principal ID and a callback that returns the current bearer. Your host manages renewal and access to each unit. [Identity and token exchange](architecture/AGENT_API.md)
3. **Choose the editor session for the workflow.** Use a REST session for a single-writer screen with host-controlled HTTP transport. Use a WebSocket session for simultaneous editors, presence, reconnect, and live annotations. Keep the session alive during a temporary disconnect so it can retry its pending writes. Use a same-origin setup when possible. Forward WebSocket upgrades if the service is behind a proxy and configure allowed origins when hosting the browser on a different origin. [WebSocket protocol](architecture/COLLABORATION.md#websocket-protocol)
4. **Provision agent access on the server.** Issue a short-lived token with `TokenService.IssueAgent(principalID, documentID)` for an enabled agent or service principal. The token binds the request to one document, and each operation also checks the principal's current permissions. Pass this token only to the trusted headless process. [Agent authorization](architecture/AGENT_API.md)

The running service serves its OpenAPI document at `GET /v1/openapi.json`. Use HTTPS outside loopback development and keep bearer tokens and credential-bearing WebSocket headers out of logs. [OpenAPI source](../core/service/openapi.go)

## Embed a collaborative document editor

Import `@grove/document-ts` to mount the framework-neutral editor. Use its `Envelope` and `Command` types for snapshots and edit intents, `CollaborationState` to show connection and save status, and `GroveEditorView` if you want the React wrapper for a standalone editor.

The host supplies a document ID and a container. This example mounts the collaborative editor with comment, suggestion, and version-history controls. Give the principal ID to the panel so it can show actions for the current user's own messages. Invoke the returned function when the host unmounts the editor or switches documents.

```ts
import {
  createAnnotationClient,
  createCollaborationSession,
  createDocumentRevisionHistoryClient,
  injectGroveStyles,
  mountCollaborativeEditor,
  type CollaborationState,
} from "@grove/document-ts"

export function mountDocument(
  element: HTMLElement,
  baseUrl: string,
  documentId: string,
  principalId: string,
  token: () => string,
  onState: (state: CollaborationState) => void,
) {
  const options = { baseUrl, documentId, token }
  injectGroveStyles(element.ownerDocument)
  const session = createCollaborationSession(options)
  const mounted = mountCollaborativeEditor({
    session,
    element,
    principalId,
    annotations: createAnnotationClient(options),
    revisionHistory: createDocumentRevisionHistoryClient(options),
  })
  const unsubscribe = session.subscribe(onState)
  return () => {
    unsubscribe()
    mounted.destroy()
    session.destroy()
  }
}
```

`state.confirmed?.revision` is the last confirmed revision. Use `state.pending` and `state.connection` to indicate unsaved work. Document block IDs are stable within the snapshot and text offsets count Unicode code points. [Public exports](../packages/document-ts/src/index.ts) · [Document commands](architecture/DOCUMENT_COMMANDS.md) · [Document format fidelity](architecture/IMPORT_EXPORT.md)

## Embed a collaborative workbook grid

Import `@grove/workbook-ts` to mount the grid. Its `Envelope` and `Command` types describe workbook snapshots and cell or range edits. Its `WorkbookCollaborationState` tracks the confirmed workbook, pending commands, and peer ranges.

The host supplies the workbook ID from `POST /v1/workbooks`, an import, or an existing record. Rows and columns in commands use zero-based addresses. Range ends are inclusive.

```ts
import {
  createWorkbookCollaborationSession,
  injectGroveGridStyles,
  mountCollaborativeWorkbookGrid,
  type WorkbookCollaborationState,
} from "@grove/workbook-ts"

export function mountWorkbook(
  element: HTMLElement,
  baseUrl: string,
  workbookId: string,
  token: () => string,
  onState: (state: WorkbookCollaborationState) => void,
) {
  injectGroveGridStyles(element.ownerDocument)
  const session = createWorkbookCollaborationSession({ baseUrl, workbookId, token })
  const mounted = mountCollaborativeWorkbookGrid({ session, element })
  const unsubscribe = session.subscribe(onState)
  return () => {
    unsubscribe()
    mounted.destroy()
    session.destroy()
  }
}
```

Treat the confirmed workbook as the saved version. For a conflicting edit, use the session's `retry` or `discard` after reviewing the current state and the retained draft. [Public exports](../packages/workbook-ts/src/index.ts) · [Workbook collaboration and commands](architecture/COLLABORATION.md#workbook-collaboration) · [CSV and XLSX fidelity](architecture/WORKBOOK_IMPORT_EXPORT.md#file-fidelity-and-limits)

## Use a REST editor session

Both `createDocumentSession` and `createWorkbookSession` take a host-supplied `GroveTransport`. Load the envelope and revision using the unit's GET route. Send commands to its `/commands` route with the key and base revision supplied by the session. Translate a typed `conflict` into the session's conflict result so it can refetch the head. Surface `idempotency_mismatch` and other errors separately.

This adapter works with either SDK's snapshot and command types.

```ts
export function createRESTTransport<Snapshot, Intent>(
  baseUrl: string,
  collection: "documents" | "workbooks",
  token: () => string,
) {
  const unit = (id: string) =>
    `${baseUrl.replace(/\/$/, "")}/v1/${collection}/${encodeURIComponent(id)}`
  const authorization = () => ({ Authorization: `Bearer ${token()}` })

  return {
    async load(id: string): Promise<{ envelope: Snapshot; revision: number }> {
      const response = await fetch(unit(id), { headers: authorization() })
      if (!response.ok) throw new Error(`Could not load Grove unit (${response.status})`)
      return response.json()
    },
    async submit(id: string, baseRevision: number, idempotencyKey: string, command: Intent) {
      const response = await fetch(`${unit(id)}/commands`, {
        method: "POST",
        headers: { ...authorization(), "Content-Type": "application/json" },
        body: JSON.stringify({ baseRevision, idempotencyKey, command }),
      })
      if (!response.ok) {
        const problem: { error?: { code?: string; message?: string } } = await response.json()
        if (response.status === 409 && problem.error?.code === "conflict") {
          return { status: "conflict" as const }
        }
        throw new Error(problem.error?.message ?? `Grove rejected the command (${response.status})`)
      }
      const result: { revision: number; snapshot: Snapshot; hash: string; replayed: boolean } =
        await response.json()
      return { status: "accepted" as const, ...result }
    },
  }
}
```

Instantiate the transport with `Envelope` and `Command` from the SDK you are mounting. Pass it into `createDocumentSession({ documentId, user, element, transport })` or `createWorkbookSession({ workbookId, user, element, transport })`. Use `onState` to show pending, confirmed, or conflict status. `flush()` attempts pending saves while the session is open. Check the state before leaving, and call `destroy()` to detach the editor and stop session work. [Document REST session](../packages/document-ts/src/session.ts) · [Workbook REST session](../packages/workbook-ts/src/session.ts)

## Inspect and write from a headless agent

`@grove/agent` exports `AgentClient`, `AgentError`, `GroveCommand`, `AgentInspection`, `AgentTool`, and `AgentVersion`. The client provides `tools()`, `readDocument()`, `inspectContent()`, `applyCommand()`, `getVersion()`, and `getVersions()`. It uses the Fetch API and opens no persistent connection. Your host handles the token lifetime and creates a new client when rotating its token.

Prepare an append against a known block before submitting. Retain the resulting callback for an exact retry after an interrupted response.

```ts
import { AgentClient, type GroveCommand } from "@grove/agent"

export async function prepareAppend(
  baseUrl: string,
  token: string,
  documentId: string,
  nodeId: string,
  text: string,
) {
  const agent = new AgentClient({ baseUrl, token })
  const block = await agent.inspectContent(documentId, nodeId)
  const command: GroveCommand = {
    type: "document.insertText",
    target: { nodeId: block.target.nodeId, from: block.length, to: block.length },
    text,
  }
  const key = crypto.randomUUID()
  return () => agent.applyCommand(documentId, block.revision, command, key)
}
```

An exact retry uses the same revision, command, and key. For a retry that must survive a process restart, persist those inputs. After a conflict, inspect again and use a new key for the revised intent. `AgentError.code` carries the service error code. [Agent client and types](../packages/agent-ts/src/agent.ts) · [Agent submission contract](architecture/AGENT_API.md)

### Use the annotation tools over REST

`AgentClient.tools()` advertises annotation tools alongside content tools. Call the annotation routes directly over HTTP with the agent's document-scoped bearer. The TypeScript agent client has convenience methods for document inspection and command submission. The document SDK separately exports `createAnnotationClient` for its comment and suggestion panels. [Annotation roles, response fields, and errors](architecture/COMMENTS_SUGGESTIONS.md#wire-contract-additive-only)

The paths below are relative to `/v1/documents/{documentId}`.

| Tool | Method and path | Input |
| --- | --- | --- |
| `list_comments` | `GET /comments` | Optional `status` query |
| `create_comment` | `POST /comments` | `body`, `idempotencyKey`, optional `anchor` and its `baseRevision` |
| `reply_comment` | `POST /comments/{threadId}/messages` | `body`, `idempotencyKey` |
| `resolve_comment` | `POST /comments/{threadId}/resolve` | `baseVersion` |
| `list_suggestions` | `GET /suggestions` | Optional `status` query |
| `propose_suggestion` | `POST /suggestions` | `command`, `baseRevision`, `idempotencyKey` |
| `accept_suggestion` | `POST /suggestions/{suggestionId}/accept` | `baseVersion` |
| `reject_suggestion` | `POST /suggestions/{suggestionId}/reject` | `baseVersion` |

For example, inspect a nonempty block and hold a replacement for review. Reuse the returned function to replay the same proposal if the response is lost.

```ts
import { AgentClient, AgentError } from "@grove/agent"

export async function prepareSuggestion(
  baseUrl: string,
  token: string,
  documentId: string,
  nodeId: string,
  replacement: string,
) {
  const agent = new AgentClient({ baseUrl, token })
  const block = await agent.inspectContent(documentId, nodeId)
  const url = `${baseUrl.replace(/\/$/, "")}/v1/documents/${encodeURIComponent(documentId)}/suggestions`
  const body = JSON.stringify({
    baseRevision: block.revision,
    idempotencyKey: crypto.randomUUID(),
    command: { type: "document.replaceText", target: block.target, text: replacement },
  })
  return async (): Promise<{ id: string; status: string; version: number }> => {
    const response = await fetch(url, {
      method: "POST",
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
      body,
    })
    const result = await response.json()
    if (!response.ok) {
      throw new AgentError(result.error?.code ?? "internal", result.error?.message ?? response.statusText)
    }
    return result
  }
}
```

An anchored comment needs the positive revision used to inspect its selection. Use a stable key for comment creation, replies, and proposals. A reused key with changed inputs yields `idempotency_mismatch`. An exact retry replays the stored result without using a new rate token, including recorded terminal conflicts. A transient `rate_limited` response can be retried with the same key.

Reviewers send the current annotation version in `baseVersion`. Accepting a suggestion writes a document revision through the normal command path. If the command can no longer rebase onto the head, the suggestion stays open and the conflict response includes the current suggestion and head revision. [Full annotation API](architecture/COMMENTS_SUGGESTIONS.md#http) · [Agent annotation and retry contract](architecture/AGENT_API.md#comments-and-suggestions)
