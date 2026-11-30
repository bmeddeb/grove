import { AgentClient, type AgentInspection } from "@grove/agent"
import {
  createGroveEditor,
  GroveEditorView,
  type Envelope as DocumentEnvelope,
  type GroveEditor,
} from "@grove/document-ts"
import {
  createGroveGrid,
  type Envelope as WorkbookEnvelope,
  type GroveGrid,
} from "@grove/workbook-ts"

for (const entry of [AgentClient, createGroveEditor, GroveEditorView, createGroveGrid]) {
  if (typeof entry !== "function") {
    throw new Error("Expected a callable public SDK export")
  }
}

export function mountDocument(element: HTMLElement, doc: DocumentEnvelope): GroveEditor {
  return createGroveEditor({ element, doc })
}

export function mountWorkbook(element: HTMLElement, workbook: WorkbookEnvelope): GroveGrid {
  return createGroveGrid({ element, workbook })
}

export function inspectDocument(
  client: AgentClient,
  documentId: string,
  blockId: string,
): Promise<AgentInspection> {
  return client.inspectContent(documentId, blockId)
}
