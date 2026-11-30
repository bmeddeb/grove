import {
  createAnnotationClient,
  createCollaborationSession,
  createDocumentRevisionHistoryClient,
  createToolbar,
  injectGroveStyles,
  mountCollaborativeEditor,
  type Toolbar,
} from "@grove/document-ts"
import {
  createWorkbookCollaborationSession,
  injectGroveGridStyles,
  mountCollaborativeWorkbookGrid,
  type CollaborativeWorkbookGrid,
} from "@grove/workbook-ts"

type View = "document" | "workbook"

interface Person {
  subject: string
  id: string
  name: string
}

interface Unit {
  id: string
  title: string
}

interface SessionInfo {
  token: string
  person: Person
  people: Person[]
  agentId: string
  document: Unit
  workbook: Unit
}

function element<T extends HTMLElement = HTMLElement>(id: string): T {
  const node = document.getElementById(id)
  if (!node) throw new Error(`Missing demo element ${id}`)
  return node as T
}

function demoURL(subject: string, view: View): string {
  return `/?${new URLSearchParams({ as: subject, view })}`
}

function statusLabel(connection: string): string {
  return connection.charAt(0).toUpperCase() + connection.slice(1)
}

function arrangeReview(paper: HTMLElement, info: SessionInfo): () => void {
  const review = element("review")
  const suggestions = paper.querySelector(":scope > .grove-suggestions")
  if (suggestions) {
    const compose = suggestions.querySelector(".grove-suggestion-compose")
    if (compose) {
      const details = document.createElement("details")
      const summary = document.createElement("summary")
      summary.textContent = "Write a suggestion"
      details.append(summary, compose)
      suggestions.append(details)
    }
    element("agent-review").append(suggestions)
  }
  const comments = paper.querySelector(":scope > .grove-comments")
  if (comments) {
    const compose = comments.querySelector(".grove-comment-compose")
    if (compose) comments.append(compose)
    review.append(comments)
  }

  // Present the fixture names in the SDK's attribution labels without
  // replacing the principal IDs in the clients or their permission checks.
  const names = new Map(info.people.map(({ id, name }) => [id, name]))
  names.set(info.agentId, "Grove Agent")
  function labelAuthors() {
    for (const label of review.querySelectorAll(".grove-comment-meta, .grove-suggestion-meta")) {
      const text = label.textContent ?? ""
      const id = text.split(" · ", 1)[0]
      const name = names.get(id)
      if (name) label.textContent = name + text.slice(id.length)
    }
  }
  const observer = new MutationObserver(labelAuthors)
  observer.observe(review, { childList: true, subtree: true })
  labelAuthors()
  return () => observer.disconnect()
}

async function boot(): Promise<void> {
  const query = new URLSearchParams(location.search)
  let view: View = query.get("view") === "workbook" ? "workbook" : "document"
  const requestedPerson = query.get("as") === "jon" ? "jon" : "maya"
  const response = await fetch(`/demo/session/${requestedPerson}`, { method: "POST" })
  if (!response.ok) throw new Error("Could not start a Grove session. Check the demo host and reload.")
  const info: SessionInfo = await response.json()

  injectGroveStyles()
  injectGroveGridStyles()
  element("document-title").textContent = info.document.title
  element("workbook-title").textContent = info.workbook.title

  const options = { baseUrl: location.origin, token: info.token }
  const docOptions = { ...options, documentId: info.document.id }
  const doc = createCollaborationSession(docOptions)
  const workbook = createWorkbookCollaborationSession({ ...options, workbookId: info.workbook.id })
  const paper = element("editor")
  const unsupported = element("unsupported-edit")
  const editor = mountCollaborativeEditor({
    session: doc,
    element: paper,
    principalId: info.person.id,
    annotations: createAnnotationClient(docOptions),
    revisionHistory: createDocumentRevisionHistoryClient(docOptions),
    onUnsupportedEdit() {
      unsupported.textContent = "This edit could not be converted to a Grove command."
      unsupported.hidden = false
    },
  })
  // The packaged adapter owns the panels and their selection/revision checks.
  // Arrange its chrome in the host's review rail and toolbar.
  const stopReview = arrangeReview(paper, info)
  const historyPanel = paper.querySelector(":scope > .grove-revision-history")
  if (historyPanel) element("history").append(historyPanel)

  let toolbar: Toolbar | undefined
  let grid: CollaborativeWorkbookGrid | undefined
  let proposing = false
  const propose = element<HTMLButtonElement>("propose-edit")
  const agentFeedback = element("agent-feedback")
  const connection = element("connection")
  const workbookStatus = element("workbook-status")
  const workbookConflict = element("workbook-conflict")

  function showConnection() {
    const { connection: state } = view === "document" ? doc.state : workbook.state
    connection.textContent = statusLabel(state)
    connection.dataset.state = state
  }

  function refreshProposalButton() {
    propose.disabled = proposing || doc.state.connection !== "connected"
      || !doc.state.confirmed || doc.state.pending.length > 0
  }

  const stopDocument = doc.subscribe(() => {
    if (editor.editor && !toolbar) {
      editor.editor.view?.dom.classList.add("grove-editor")
      toolbar = createToolbar(editor.editor, element("toolbar"), {
        linkHref: () => window.prompt("Link URL", "https://") ?? "",
      })
      for (const [id, label] of [["bold", "B"], ["italic", "I"]]) {
        const button = toolbar.buttons.get(id)
        if (!button) continue
        button.setAttribute("aria-label", button.textContent ?? label)
        button.textContent = label
      }
    }
    refreshProposalButton()
    showConnection()
  })

  const stopWorkbook = workbook.subscribe(({ connection, confirmed, pending, peers, error }) => {
    const status = [statusLabel(connection)]
    if (confirmed) status.push(`Revision ${confirmed.revision}`)
    if (pending.length) status.push(`${pending.length} pending`)
    if (connection === "connected" && peers.length) status.push(`${peers.length} online`)
    workbookStatus.textContent = status.join(" · ")
    workbookConflict.hidden = pending[0]?.status !== "conflict"
    if (!workbookConflict.hidden) {
      element("workbook-conflict-text").textContent = error?.message ?? "This edit conflicts with a newer workbook revision."
    }
    showConnection()
  })
  element("discard-workbook-edit").addEventListener("click", () => {
    const first = workbook.state.pending[0]
    if (first?.status === "conflict") workbook.discard(first.key)
  })

  propose.addEventListener("click", async () => {
    proposing = true
    propose.textContent = "Proposing…"
    refreshProposalButton()
    try {
      const result = await fetch("/demo/agent/suggestion", {
        method: "POST",
        headers: { Authorization: `Bearer ${info.token}` },
      })
      const body: { message: string } = await result.json()
      agentFeedback.textContent = body.message
    } catch {
      agentFeedback.textContent = "Could not reach the demo agent. Try again when connected."
    } finally {
      proposing = false
      propose.textContent = "Propose edit"
      refreshProposalButton()
    }
  })

  const person = element<HTMLSelectElement>("person")
  for (const identity of info.people) person.add(new Option(identity.name, identity.subject))
  person.value = info.person.subject
  person.disabled = false
  person.addEventListener("change", () => location.assign(demoURL(person.value, view)))

  const docTab = element<HTMLAnchorElement>("documents-tab")
  const bookTab = element<HTMLAnchorElement>("workbook-tab")
  const other = info.people.find((identity) => identity.subject !== info.person.subject)!
  const peerLink = element<HTMLAnchorElement>("second-session")
  element<HTMLAnchorElement>("brand").href = demoURL(info.person.subject, "document")
  docTab.href = demoURL(info.person.subject, "document")
  bookTab.href = demoURL(info.person.subject, "workbook")

  function show(next: View) {
    view = next
    const showingBook = view === "workbook"
    element("documents").hidden = showingBook
    element("workbook").hidden = !showingBook
    docTab.setAttribute("aria-current", showingBook ? "false" : "page")
    bookTab.setAttribute("aria-current", showingBook ? "page" : "false")
    peerLink.href = demoURL(other.subject, view)
    if (showingBook && !grid) {
      grid = mountCollaborativeWorkbookGrid({ session: workbook, element: element("grid"), minRows: 15, minCols: 8 })
    }
    showConnection()
  }

  for (const [link, next] of [[docTab, "document"], [bookTab, "workbook"]] as const) {
    link.addEventListener("click", (event) => {
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
      event.preventDefault()
      history.replaceState(null, "", link.href)
      show(next)
    })
  }
  show(view)

  window.addEventListener("pagehide", (event) => {
    if (event.persisted) return
    stopDocument()
    stopWorkbook()
    stopReview()
    toolbar?.destroy()
    editor.destroy()
    grid?.destroy()
    doc.destroy()
    workbook.destroy()
  })
}

boot().catch((error: unknown) => {
  const alert = element("startup-error")
  alert.textContent = error instanceof Error ? error.message : "Could not load the Grove demo."
  alert.hidden = false
  element("connection").textContent = "Unavailable"
  element("connection").dataset.state = "offline"
})
