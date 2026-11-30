# Grove

Grove is an embeddable document and spreadsheet editor with a Go service and a headless agent API. The browser SDKs render and apply edits optimistically. The Go service validates commands, persists immutable revisions, and returns canonical snapshots and content hashes.

## What Grove supports

- **Documents** — Rich text, nested lists, tables, images, and page setup. Collaborative sessions add presence, comments, suggestions, revision history, and restore. [Document features](docs/architecture/DOCUMENT_FEATURES.md) · [Comments and suggestions](docs/architecture/COMMENTS_SUGGESTIONS.md)
- **Workbooks** — An embeddable grid with multiple sheets, cell and range editing, formula evaluation, and collaborative sessions. CSV and values-only XLSX conversion are available through Go and the CLI. [Workbook collaboration](docs/architecture/COLLABORATION.md#workbook-collaboration) · [Workbook file fidelity](docs/architecture/WORKBOOK_IMPORT_EXPORT.md)
- **Agents** — Discover tools, inspect document content, submit commands with retry keys, and work with comments and suggestions using document-scoped credentials. Agents can use the REST API directly or the TypeScript client for document reads, inspection, and command submission. [Agent API](docs/architecture/AGENT_API.md)

## Quick start

From the repository root, use Go 1.26 and Node.js 26 with npm. Each TypeScript package has its own lockfile.

```sh
go test -race ./...
(
  set -e
  for package in document-ts workbook-ts agent-ts; do
    (cd "packages/$package" && npm ci && npm test)
  done
)
```

The Go suites use SQLite for local persistence tests. Set up a disposable database separately to exercise PostgreSQL.

Try a workbook conversion with the core CLI. The first command streams CSV into a Grove snapshot. The second converts the snapshot back to CSV.

```sh
printf 'Item,Count\nNotebook,2\n' |
  go run ./cmd/grove-core workbook-import csv |
  go run ./cmd/grove-core workbook-export csv
```

## SDK documentation

Start with the [SDK integration guide](docs/SDK_GUIDE.md) for preview artifact installation, host identity, editor sessions, and agent examples.

| SDK | Start here | Public API |
| --- | --- | --- |
| `@grove/document-ts` | [Document editor and React embedding](docs/architecture/DOCUMENT_FEATURES.md) · [Connect a collaborative editor](docs/architecture/COLLABORATION.md#connect-an-editor) | [Document SDK exports](packages/document-ts/src/index.ts) |
| `@grove/workbook-ts` | [Connect a workbook grid](docs/architecture/COLLABORATION.md#workbook-collaboration) · [Import and export workbooks](docs/architecture/WORKBOOK_IMPORT_EXPORT.md) | [Workbook SDK exports](packages/workbook-ts/src/index.ts) |
| `@grove/agent` | [Agent credentials, tool discovery, writes, and retries](docs/architecture/AGENT_API.md) | [TypeScript client and types](packages/agent-ts/src/agent.ts) |

The framework-neutral editor and grid can both run in memory. This example takes two containers supplied by the host and returns a teardown function.

```ts
import {
  createGroveEditor,
  injectGroveStyles,
  SCHEMA_NAME,
  SCHEMA_VERSION,
} from "@grove/document-ts"
import { createGroveGrid, injectGroveGridStyles, newEnvelope } from "@grove/workbook-ts"

export function mountEditors(documentElement: HTMLElement, workbookElement: HTMLElement) {
  injectGroveStyles(documentElement.ownerDocument)
  injectGroveGridStyles(workbookElement.ownerDocument)

  const editor = createGroveEditor({
    element: documentElement,
    doc: {
      schema: SCHEMA_NAME,
      schemaVersion: SCHEMA_VERSION,
      content: {
        type: "doc",
        content: [
          {
            type: "paragraph",
            attrs: { id: "p1" },
            content: [{ type: "text", text: "Hello, Grove." }],
          },
        ],
      },
    },
  })
  const grid = createGroveGrid({ element: workbookElement, workbook: newEnvelope() })

  return () => {
    editor.destroy()
    grid.destroy()
  }
}
```

### Connect to the Go service

1. Open a store with `store.Open` for SQLite or `store.OpenPostgres` for PostgreSQL. Initialize PostgreSQL with the SQL files in [`migrations/`](migrations) in numeric order.
2. Construct the service with `service.New` and mount `Handler()` in the host's Go HTTP server. Configure its token service and host identity verifier so clients can exchange a verified host assertion at `POST /v1/auth/exchange`.
3. Use a document or workbook session to connect the editor to the service. For live collaboration, mount the SDK's collaborative adapters. A trusted host can issue a short-lived document-scoped token for an agent.

The service publishes its REST contract at `GET /v1/openapi.json`. [Go handler](core/service/http.go) · [Host identity and agent credentials](docs/architecture/AGENT_API.md) · [WebSocket protocol](docs/architecture/COLLABORATION.md#websocket-protocol)

### Verify PostgreSQL integration

With the `psql` client installed, set `GROVE_TEST_POSTGRES_DSN` to the connection string for a fresh disposable PostgreSQL database. Run this from the repository root to initialize the schema and exercise the PostgreSQL tests.

```sh
(
  set -e
  : "${GROVE_TEST_POSTGRES_DSN:?Set a disposable PostgreSQL DSN}"
  export GROVE_TEST_POSTGRES_DSN
  for migration in migrations/*.sql; do
    psql "$GROVE_TEST_POSTGRES_DSN" -X -v ON_ERROR_STOP=1 -f "$migration"
  done
  go test -race -count=1 ./core/store ./core/service -run 'Test.*Postgres'
)
```

For deployment and replica setup, see [Collaboration operations](docs/architecture/COLLABORATION.md#run-across-service-replicas).

## Demo and screenshots

The reference demo runs the document editor, suggestion review, and workbook grid against the Go service. Follow the local setup and walkthrough to try it with two editor sessions and a headless agent. [Run the demo](examples/demo/README.md#start-locally) · [Demo walkthrough](examples/demo/README.md#try-the-workflow) · [SDK integration guide](docs/SDK_GUIDE.md)

### Document review

![Field notes editor with two collaborators online, a pending Grove Agent suggestion, and a comment in the review pane](docs/images/demo-document.webp)

Open **Field notes** as Maya, then choose **Open as Jon**. Click **Propose edit** to see the agent’s suggested wording. Accept it to update both sessions, then use **Version history** to see the earlier wording.

### Workbook

![Launch budget workbook with Travel quantity set to 4 and cell D5 showing a total of 3000 from the SUM formula](docs/images/demo-workbook.webp)

Open **Launch budget** and change the Travel quantity in B3 to 4. The Travel total recalculates to 1,400 and the budget total to 3,000. Select D5 to see its formula.

## Repository map

| Path | Contents |
| --- | --- |
| [`core/document`](core/document) and [`core/workbook`](core/workbook) | Go models, commands, schemas, and conformance fixtures |
| [`core/service`](core/service) and [`core/store`](core/store) | HTTP and WebSocket endpoints, authorization, persistence, and revision history |
| [`packages`](packages) | Document editor, workbook grid, and headless agent TypeScript SDKs |
| [`cmd/grove-core`](cmd/grove-core) | CLI for applying commands, hashing snapshots, and converting workbook files |
| [`migrations`](migrations) | PostgreSQL schema migrations |
| [`docs/architecture`](docs/architecture) | Architecture, SDK examples, API contracts, and supported format boundaries |

[Architecture and roadmap](docs/architecture/REIMPLEMENTATION_PLAN.md) · [Dependency and reuse ledger](docs/architecture/DEPENDENCY_REUSE.md) · [Developer preview milestone](https://kite.meddeb.me/kite/browse/GROVE-217/)
