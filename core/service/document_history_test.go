package service

import (
	"net/http"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/document"
)

func TestDocumentRevisionHistory(t *testing.T) {
	ts, st, tenant, owner, ownerToken := setup3(t)
	base := document.NewEnvelope()
	paragraph := document.NewParagraph("p")
	paragraph.Content = append(paragraph.Content, document.NewText("first"))
	base.Content.Content = append(base.Content.Content, paragraph)
	status, result := doBearer(t, ts, http.MethodPost, "/v1/documents", ownerToken, map[string]any{"tenantId": tenant, "envelope": base})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, result)
	}
	id := result["ID"].(string)
	versionsPath := "/v1/documents/" + id + "/versions"
	summaryPath := versionsPath + "?view=summary"

	editor, err := st.CreatePrincipal("human", "Second editor")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantPermission(id, editor, roleEditor, owner); err != nil {
		t.Fatal(err)
	}
	tokens := auth.NewTokenService("test-secret", time.Hour)
	editorToken := syncToken(t, tokens, editor)
	replaceWord := func(token, key, replacement string, baseRevision int64, end int) {
		t.Helper()
		status, result := doBearer(t, ts, http.MethodPost, "/v1/documents/"+id+"/commands", token, map[string]any{
			"baseRevision":   baseRevision,
			"idempotencyKey": key,
			"command": document.Command{Type: document.CmdReplaceText, Target: document.Target{
				NodeID: "p", From: 0, To: end,
			}, Text: replacement},
		})
		if status != http.StatusOK || result["revision"] != float64(baseRevision+1) {
			t.Fatalf("replace word: %d %v", status, result)
		}
	}
	replaceWord(editorToken, "edit-1", "second", 1, len("first"))
	replaceWord(ownerToken, "edit-2", "third", 2, len("second"))

	status, page := doBearer(t, ts, http.MethodGet, summaryPath+"&limit=2", editorToken, nil)
	first, ok := page["versions"].([]any)
	if status != http.StatusOK || !ok || len(first) != 2 || page["nextBefore"] != float64(2) {
		t.Fatalf("first page: %d %v", status, page)
	}
	for index, want := range []struct {
		revision int
		id, name string
	}{{3, owner, "owner"}, {2, editor, "Second editor"}} {
		summary := first[index].(map[string]any)
		createdAt, _ := summary["createdAt"].(string)
		_, timeErr := time.Parse(time.RFC3339Nano, createdAt)
		if summary["revision"] != float64(want.revision) || summary["authorId"] != want.id || summary["authorName"] != want.name || summary["source"] != "editor" || timeErr != nil || len(summary) != 5 {
			t.Fatalf("summary %d: %v", index, summary)
		}
	}

	// A newer head does not shift the exclusive cursor or change the pinned snapshot.
	replaceWord(editorToken, "edit-3", "fourth", 3, len("third"))
	status, page = doBearer(t, ts, http.MethodGet, summaryPath+"&limit=2&before=2", editorToken, nil)
	older, ok := page["versions"].([]any)
	if status != http.StatusOK || !ok || len(older) != 1 || page["nextBefore"] != nil || older[0].(map[string]any)["revision"] != float64(1) {
		t.Fatalf("older page: %d %v", status, page)
	}
	status, page = doBearer(t, ts, http.MethodGet, summaryPath+"&before=1", editorToken, nil)
	empty, ok := page["versions"].([]any)
	if status != http.StatusOK || !ok || len(empty) != 0 || page["nextBefore"] != nil {
		t.Fatalf("empty page: %d %v", status, page)
	}
	status, result = doBearer(t, ts, http.MethodGet, versionsPath+"/1", editorToken, nil)
	if status != http.StatusOK || result["revision"] != float64(1) {
		t.Fatalf("pinned preview: %d %v", status, result)
	}
	version, err := st.GetVersion(id, 1)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := result["snapshot"].(map[string]any)
	block := snapshot["content"].(map[string]any)["content"].([]any)[0].(map[string]any)
	if result["contentHash"] != version.ContentHash || block["content"].([]any)[0].(map[string]any)["text"] != "first" {
		t.Fatalf("pinned preview changed: %v", result)
	}
	status, result = doBearer(t, ts, http.MethodGet, versionsPath+"/99", editorToken, nil)
	if status != http.StatusNotFound {
		t.Fatalf("missing revision: %d %v", status, result)
	}
	for _, path := range []string{summaryPath + "&after=2", summaryPath + "&before=0", summaryPath + "&before=nope", summaryPath + "&limit=201", versionsPath + "/0"} {
		status, result := doBearer(t, ts, http.MethodGet, path, ownerToken, nil)
		if status != http.StatusBadRequest || result["error"].(map[string]any)["code"] != document.CodeInvalidCommand {
			t.Errorf("invalid history request %q: %d %v", path, status, result)
		}
	}

	viewer, err := st.CreatePrincipal("human", "Read only")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantPermission(id, viewer, roleViewer, owner); err != nil {
		t.Fatal(err)
	}
	viewerToken := syncToken(t, tokens, viewer)
	agent, err := st.CreatePrincipal("agent", "Agent editor")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.GrantPermission(id, agent, roleEditor, owner); err != nil {
		t.Fatal(err)
	}
	agentToken, err := tokens.IssueAgent(agent, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{summaryPath, versionsPath + "/1"} {
		status, _ := doBearer(t, ts, http.MethodGet, path, viewerToken, nil)
		if status != http.StatusForbidden {
			t.Errorf("viewer history request %q: %d", path, status)
		}
		status, _ = doBearer(t, ts, http.MethodGet, path, "", nil)
		if status != http.StatusUnauthorized {
			t.Errorf("unauthenticated history request %q: %d", path, status)
		}
		status, _ = doBearer(t, ts, http.MethodGet, path, agentToken, nil)
		if status != http.StatusForbidden {
			t.Errorf("agent history request %q: %d", path, status)
		}
	}
	status, result = doBearer(t, ts, http.MethodGet, versionsPath+"?after=1&limit=1", viewerToken, nil)
	if status != http.StatusOK || len(result["versions"].([]any)) != 1 {
		t.Fatalf("legacy history list: %d %v", status, result)
	}
	legacy := result["versions"].([]any)[0].(map[string]any)
	if legacy["Revision"] != float64(2) || legacy["Snapshot"] == nil || result["nextBefore"] != nil {
		t.Fatalf("legacy history response changed: %v", result)
	}
}
