import { readFileSync } from "node:fs"
import { AgentClient, AgentError } from "@grove/agent"

interface Input {
  baseUrl: string
  documentId: string
  token: string
}

async function propose({ baseUrl, documentId, token }: Input) {
  const agent = new AgentClient({ baseUrl, token })
  const block = await agent.inspectContent(documentId, "pilot")
  const original = "short feedback loop"
  const index = block.text.indexOf(original)
  if (index < 0) {
    const message = block.text.includes("weekly feedback loop")
      ? "The suggested wording is already in the document."
      : "The sample phrase has changed. Restore the original wording to try this edit again."
    return { status: 409, message }
  }
  const from = Array.from(block.text.slice(0, index)).length
  const response = await fetch(`${baseUrl}/v1/documents/${encodeURIComponent(documentId)}/suggestions`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` },
    body: JSON.stringify({
      baseRevision: block.revision,
      // At the same revision an exact retry returns the same held suggestion.
      idempotencyKey: `demo-weekly-feedback:${block.revision}`,
      command: {
        type: "document.replaceText",
        target: { nodeId: block.target.nodeId, from, to: from + Array.from(original).length },
        text: "weekly feedback loop",
      },
    }),
  })
  const result = await response.json()
  if (!response.ok) return { status: response.status, message: result.error?.message ?? "Could not propose the edit." }
  return { status: response.status, suggestionId: result.id, message: "Grove Agent proposed an edit for review." }
}

try {
  const input: Input = JSON.parse(readFileSync(0, "utf8"))
  process.stdout.write(JSON.stringify(await propose(input)))
} catch (error) {
  const message = error instanceof AgentError && error.code === "node_not_found"
    ? "The sample paragraph was removed. Restore it to try the demo suggestion again."
    : "The agent could not read the document."
  process.stdout.write(JSON.stringify({ status: 409, message }))
}
