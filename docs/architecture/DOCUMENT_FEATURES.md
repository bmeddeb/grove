# First document experience

This matrix describes the Grove document baseline for an embedded editor and
a headless agent. REST sessions provide the single-writer path. Hosts that want
multiple active editors can opt into the separate collaboration session.

| Area | Supported capability | Boundary |
| --- | --- | --- |
| Document content | Paragraphs, headings 1–6, text, nested bullet and ordered lists, rectangular tables, and uploaded raster images. | Top-level tables use schema version 2 or later. Top-level images use version 3. [Document schema](DOCUMENT_SCHEMA.md) |
| Page setup | Document-wide paper dimensions, four margins, and plain-text header and footer. | Schema version 4. The browser displays a flowing page preview. DOCX uses one page setup for the entire document. [Page setup](#page-setup) |
| Formatting | Bold, italic, inline code, and links. Commands set or clear links, toggle marks on a text range, switch paragraphs and headings, and wrap or unwrap lists. | A text range targets one block by `nodeId` using Unicode code-point offsets. The inline toolbar clamps a selection to its first block. Links use the allowed HTTP, HTTPS, and mailto schemes. [Commands](../../core/document/command.go) · [Editor selection](../../packages/document-ts/src/editor.ts) |
| Editing and clipboard | Type or replace text, split and merge blocks, use the toolbar, undo and redo local edits, and paste sanitized HTML or plain text. | The command-backed adapters persist edits they can represent as Grove commands. The host can receive an unsupported-edit draft when a native transaction has no matching command. [Editor](../../packages/document-ts/src/editor.ts) · [REST session](../../packages/document-ts/src/session.ts) |
| File conversion | Import HTML or the supported DOCX subset. Export HTML, plain text, or DOCX. | Plain-text file export flattens formatting. The DOCX subset covers basic text, headings, marks, and lists. [Format fidelity and limits](IMPORT_EXPORT.md) |
| Persistence | Create, read, update product metadata, and soft-delete documents. A created document starts at revision 1. Commands advance the head and produce immutable snapshots and operation history. | Title and product metadata belong to the document row. Content metadata belongs to the snapshot envelope. Only the server accepts a revision. [Persistence model](ERD.md) |
| Single-writer saves | Coalesce adjacent typing, submit intent with the base revision and a retry key, and distinguish pending edits from confirmed revisions. | On a stale revision, the session refetches the head, resets the editor and undo history, and exposes the conflict state. The host decides how to display that state. [REST session](../../packages/document-ts/src/session.ts) |
| Embedding | `createGroveEditor` mounts a framework-neutral editor. `GroveEditorView` provides a React wrapper. The package also exports a toolbar, plugin hooks, style injection, and `createDocumentSession` for host-provided persistence. | Hosts supply the container, transport, identity integration, and product UI. Grove provides editor and service components for that application. [SDK exports](../../packages/document-ts/src/index.ts) |
| Agent actions | Discover tools, read the head or a specific revision, inspect a block or code-point range, and submit an intent command. The HTTP API also exposes audit run metadata and agent proposals with human review. | Agent writes require a verified document-scoped credential and current write permission. An authorized human reviewer decides proposals. [Agent API](AGENT_API.md) |
| Collaboration | Hosts can opt into live editor sessions with revisions, presence, and draft recovery for conflicts. | The collaboration session works on Grove commands and has its own reconnect and conflict semantics. Durable offline replicas are outside this baseline. [Collaboration](COLLABORATION.md) |

The editor toolbar inserts a 2-by-2 table. SDK callers can pass dimensions
to `insertTable`. A standalone editor can paste a supported HTML table.
Command-backed editors expose a rich table paste as an unsupported draft
when the change cannot be represented by one Grove intent.

## Document images

Hosts upload an image through `POST /v1/assets`, then call
`editor.insertImage(asset.ID, alt)` with the returned ID. Select an image
and call `editor.removeSelectedImage()` to remove it from the current document.

Supply `readImage` on `GroveTransport` to load images in a REST document session.
Use the same authenticated request flow as snapshot reads. The session retries
the image read after the insertion is confirmed.

```ts
async function readImage(documentId: string, assetId: string, signal: AbortSignal) {
  const document = encodeURIComponent(documentId)
  const asset = encodeURIComponent(assetId)
  const response = await fetch(`${baseUrl}/v1/documents/${document}/assets/${asset}`, {
    headers: { Authorization: `Bearer ${token()}` },
    signal,
  })
  if (!response.ok) throw new Error("Image unavailable")
  return response.blob()
}
```

Standalone editors and collaborative mounts accept `resolveImage`, which
receives the asset ID and an abort signal. Wrap `readImage` with the document ID
to supply it there. The editor manages temporary URLs for blobs and displays
the image description while the asset is unavailable.

## Page setup

Use Page setup in the toolbar to change paper and margins or edit header and
footer text. Embedded hosts can use the same command through the editor SDK.

```ts
editor.setPageSetup({
  ...defaultPageSetup(),
  widthTwips: 11906,
  heightTwips: 16838,
  header: "Release notes",
  footer: "Grove",
})
```

`defaultPageSetup` returns Letter dimensions and one-inch margins. Call
`editor.setPageSetup(null)` to clear custom settings. In the browser the body
flows downward within the page width. Use DOCX for pagination with repeating
header and footer text.

Workbook editing uses a separate schema and command model. The Phase 7 workbook
core and its planned integrations are documented independently of this document
baseline. [Workbook plan](REIMPLEMENTATION_PLAN.md#phase-7--spreadsheet-editor-and-shared-platform-growth)
