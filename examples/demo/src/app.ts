import {
  createAnnotationClient,
  createCollaborationSession,
  createDocumentRevisionHistoryClient,
  createToolbar,
  injectGroveStyles,
  mountCollaborativeEditor,
  type CollaborationState,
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

// The state fields both collaboration sessions share.
interface LiveState {
  connection: CollaborationState["connection"]
  confirmed: { revision: number } | null
  pending: readonly Pick<CollaborationState["pending"][number], "status">[]
  peers: readonly { principalId: string }[]
}

const svg = (paths: string) =>
  `<svg viewBox="0 0 20 20" aria-hidden="true"><path d="${paths}"/></svg>`

// Keep the visual order and keyboard order aligned.
const TOOLBAR_ICONS = {
  undo: svg("M7.5 5 4 8.5 7.5 12M4.5 8.5H12a4 4 0 0 1 0 8h-2"),
  redo: svg("M12.5 5 16 8.5 12.5 12M15.5 8.5H8a4 4 0 0 0 0 8h2"),
  "block-paragraph-0": "<span>¶</span>",
  "block-heading-1": "<span>H1</span>",
  "block-heading-2": "<span>H2</span>",
  bold: "<b>B</b>",
  italic: "<i>I</i>",
  code: svg("M7 6 3 10l4 4M13 6l4 4-4 4"),
  link: svg("M8.6 11.4a3 3 0 0 0 4.2 0l2.6-2.6a3 3 0 0 0-4.2-4.2l-.9.9M11.4 8.6a3 3 0 0 0-4.2 0l-2.6 2.6a3 3 0 0 0 4.2 4.2l.9-.9"),
  bulletList: svg("M8 5.5h9M8 10h9M8 14.5h9M3.8 5.5h.01M3.8 10h.01M3.8 14.5h.01"),
  orderedList: svg("M8.5 5.5h8.5M8.5 10h8.5M8.5 14.5h8.5M3 4.2l1.2-.7V8M2.8 11.8c.2-.5.6-.8 1.2-.8.7 0 1.1.4 1.1 1 0 1-2.3 1.7-2.3 3h2.4"),
  "insert-table": svg("M2.75 4h9.5v12h-9.5zM2.75 8h9.5M7.5 4v12M15.75 7.75v5.5M13 10.5h5.5"),
  "remove-table": svg("M2.75 4h9.5v12h-9.5zM2.75 8h9.5M7.5 4v12M13 10.5h5.5"),
  "page-setup": svg("M5 2.75h10v14.5H5zM7.75 6.25h4.5M7.75 9.25h4.5M7.75 12.25h2.5"),
}

function element<T extends HTMLElement = HTMLElement>(id: string): T {
  const node = document.getElementById(id)
  if (!node) throw new Error(`Missing demo element ${id}`)
  return node as T
}

function demoURL(subject: string, view: View): string {
  return `/?${new URLSearchParams({ as: subject, view })}`
}

function initials(name: string): string {
  return name.split(/\s+/).map((part) => part[0]).join("").slice(0, 2).toUpperCase()
}

function showStatus(target: HTMLElement, { connection, confirmed, pending }: LiveState) {
  let label = "Connecting"
  let state: LiveState["connection"] | "saving" | "conflict" = connection
  if (connection === "offline") label = "Offline"
  else if (connection === "closed") label = "Disconnected"
  else if (connection === "connected") {
    if (pending[0]?.status === "conflict") {
      state = "conflict"
      label = "Review needed"
    } else {
      state = pending.length ? "saving" : "connected"
      label = pending.length ? "Saving" : "Saved"
    }
  }
  target.dataset.state = state
  target.textContent = confirmed ? `${label} · Rev ${confirmed.revision}` : label
}

function arrangeReview(paper: HTMLElement, info: SessionInfo): () => void {
  const review = element("review")
  const suggestions = paper.querySelector(":scope > .grove-suggestions")
  if (suggestions) {
    const compose = suggestions.querySelector(".grove-suggestion-compose")
    if (compose) {
      const details = document.createElement("details")
      const summary = document.createElement("summary")
      summary.textContent = "Write your own suggestion"
      details.append(summary, compose)
      suggestions.append(details)
    }
    review.append(suggestions)
  }
  const comments = paper.querySelector(":scope > .grove-comments")
  if (comments) {
    const compose = comments.querySelector(".grove-comment-compose")
    if (compose) comments.append(compose)
    review.append(comments)
  }

  // Present the fixture names in the SDK's attribution labels without
  // replacing the principal IDs in the clients or their permission checks.
  const people = new Map(info.people.map(({ id, name, subject }) => [id, { name, who: subject }]))
  people.set(info.agentId, { name: "Grove Agent", who: "agent" })
  function labelAuthors() {
    for (const label of review.querySelectorAll<HTMLElement>(".grove-comment-meta, .grove-suggestion-meta")) {
      const text = label.textContent ?? ""
      const person = people.get(text.split(" · ", 1)[0])
      if (!person) continue
      label.textContent = person.name + text.slice(text.indexOf(" · ") < 0 ? text.length : text.indexOf(" · "))
      label.dataset.who = person.who
      label.dataset.initials = person.who === "agent" ? "✦" : initials(person.name)
    }
  }
  const observer = new MutationObserver(labelAuthors)
  observer.observe(review, { childList: true, subtree: true })
  labelAuthors()
  return () => observer.disconnect()
}

function renderPresence(target: HTMLElement, info: SessionInfo, state: LiveState) {
  const here = [info.person.id, ...state.peers.map((peer) => peer.principalId)]
  const unique = [...new Set(here)]
  const people = new Map(info.people.map((person) => [person.id, person]))
  const key = unique.join()
  if (target.dataset.key === key) return
  target.dataset.key = key
  target.replaceChildren(...unique.map((id) => {
    const person = people.get(id)
    const isAgent = id === info.agentId
    const name = isAgent ? "Grove Agent" : person?.name ?? "Guest"
    const avatar = document.createElement("span")
    avatar.className = "avatar"
    avatar.dataset.who = isAgent ? "agent" : person?.subject ?? "guest"
    avatar.textContent = isAgent ? "✦" : initials(name)
    avatar.title = id === info.person.id ? `${name} (you)` : name
    avatar.setAttribute("role", "img")
    avatar.setAttribute("aria-label", avatar.title)
    return avatar
  }))
}

// Right-align numbers so the budget reads like a ledger.
function alignNumbers(grid: HTMLElement): () => void {
  const numeric = /^-?[\d,]*\.?\d+%?$/
  const mark = () => {
    for (const cell of grid.querySelectorAll<HTMLElement>("td.grove-grid-cell")) {
      cell.classList.toggle("num", numeric.test(cell.textContent?.trim() ?? ""))
    }
  }
  const observer = new MutationObserver(mark)
  observer.observe(grid, { childList: true, subtree: true, characterData: true })
  mark()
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
  element("document-file").textContent = info.document.title
  element("workbook-file").textContent = info.workbook.title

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
  // Arrange its chrome in the host's review rail and top bar.
  const stopReview = arrangeReview(paper, info)
  const historyPanel = paper.querySelector(":scope > .grove-revision-history")
  if (historyPanel) element("history").append(historyPanel)

  let toolbar: Toolbar | undefined
  let grid: CollaborativeWorkbookGrid | undefined
  let stopAlign: (() => void) | undefined
  let proposing = false
  const app = element("app")
  const propose = element<HTMLButtonElement>("propose-edit")
  const agentFeedback = element("agent-feedback")
  const connection = element("connection")
  const presence = element("presence")
  const workbookStatus = element("workbook-status")
  const workbookConflict = element("workbook-conflict")

  function refreshChrome() {
    const state = view === "document" ? doc.state : workbook.state
    showStatus(connection, state)
    renderPresence(presence, info, state)
  }

  function refreshProposalButton() {
    propose.disabled = proposing || doc.state.connection !== "connected"
      || !doc.state.confirmed || doc.state.pending.length > 0
  }

  const stopDocument = doc.subscribe(() => {
    if (editor.editor && !toolbar) {
      editor.editor.view?.dom.classList.add("grove-editor")
      const toolbarElement = element("toolbar")
      toolbar = createToolbar(editor.editor, toolbarElement, {
        linkHref: () => window.prompt("Link URL", "https://") ?? "",
      })
      const pageSetupForm = toolbarElement.querySelector(".grove-page-setup")
      for (const [id, icon] of Object.entries(TOOLBAR_ICONS)) {
        const button = toolbar.buttons.get(id)
        if (!button) continue
        const label = button.textContent ?? id
        button.setAttribute("aria-label", label)
        button.title = label
        button.innerHTML = icon
        toolbarElement.insertBefore(button, pageSetupForm)
      }
    }
    refreshProposalButton()
    refreshChrome()
  })

  const stopWorkbook = workbook.subscribe(({ connection, confirmed, pending, peers, error }) => {
    const status: string[] = [connection]
    if (confirmed) status.push(`revision ${confirmed.revision}`)
    if (pending.length) status.push(`${pending.length} pending`)
    if (connection === "connected" && peers.length) status.push(`${peers.length} online`)
    workbookStatus.textContent = `Workbook ${status.join(", ")}`
    workbookConflict.hidden = pending[0]?.status !== "conflict"
    if (!workbookConflict.hidden) {
      element("workbook-conflict-text").textContent = error?.message ?? "This edit conflicts with a newer workbook revision."
    }
    refreshChrome()
  })
  element("discard-workbook-edit").addEventListener("click", () => {
    const first = workbook.state.pending[0]
    if (first?.status === "conflict") workbook.discard(first.key)
  })

  propose.addEventListener("click", async () => {
    proposing = true
    propose.textContent = "Reading the document…"
    propose.dataset.busy = "true"
    refreshProposalButton()
    try {
      const result = await fetch("/demo/agent/suggestion", {
        method: "POST",
        headers: { Authorization: `Bearer ${info.token}` },
      })
      const body: { message: string } = await result.json()
      agentFeedback.textContent = body.message
      agentFeedback.dataset.tone = result.ok ? "ok" : "warn"
    } catch {
      agentFeedback.textContent = "Could not reach the demo agent. Try again when connected."
      agentFeedback.dataset.tone = "warn"
    } finally {
      proposing = false
      propose.textContent = "Propose edit"
      delete propose.dataset.busy
      refreshProposalButton()
    }
  })

  const person = element<HTMLSelectElement>("person")
  for (const identity of info.people) person.add(new Option(identity.name, identity.subject))
  person.value = info.person.subject
  person.disabled = false
  person.addEventListener("change", () => location.assign(demoURL(person.value, view)))
  const selfAvatar = element("self-avatar")
  selfAvatar.textContent = initials(info.person.name)
  selfAvatar.dataset.who = info.person.subject

  const docTab = element<HTMLAnchorElement>("documents-tab")
  const bookTab = element<HTMLAnchorElement>("workbook-tab")
  const other = info.people.find((identity) => identity.subject !== info.person.subject)!
  const peerLink = element<HTMLAnchorElement>("second-session")
  peerLink.firstChild!.textContent = `Open as ${other.name.split(" ")[0]} `
  element<HTMLAnchorElement>("brand").href = demoURL(info.person.subject, "document")
  docTab.href = demoURL(info.person.subject, "document")
  bookTab.href = demoURL(info.person.subject, "workbook")

  function show(next: View) {
    view = next
    const showingBook = view === "workbook"
    app.dataset.view = view
    element("documents").hidden = showingBook
    element("workbook").hidden = !showingBook
    element("review").hidden = showingBook
    element("history").hidden = showingBook
    element("unit-title").textContent = showingBook ? info.workbook.title : info.document.title
    document.title = `${showingBook ? info.workbook.title : info.document.title} · Grove demo`
    docTab.setAttribute("aria-current", showingBook ? "false" : "page")
    bookTab.setAttribute("aria-current", showingBook ? "page" : "false")
    peerLink.href = demoURL(other.subject, view)
    if (showingBook && !grid) {
      const gridElement = element("grid")
      grid = mountCollaborativeWorkbookGrid({ session: workbook, element: gridElement, minRows: 15, minCols: 8 })
      stopAlign = alignNumbers(gridElement)
    }
    presence.dataset.key = ""
    refreshChrome()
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
  app.dataset.ready = "true"

  window.addEventListener("pagehide", (event) => {
    if (event.persisted) return
    stopDocument()
    stopWorkbook()
    stopReview()
    stopAlign?.()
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
