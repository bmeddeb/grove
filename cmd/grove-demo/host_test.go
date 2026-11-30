package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/service"
	"github.com/bmeddeb/grove/core/store"
)

func TestDemoSessionIdentity(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "demo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := service.New(st)
	svc.Tokens = auth.NewTokenService("demo-test", time.Hour)
	host, err := seed(svc)
	if err != nil {
		t.Fatal(err)
	}
	host.address = "127.0.0.1:8080"
	origin := "http://" + host.address
	handler := host.handler(svc.Handler(), t.TempDir())

	send := func(path, requestOrigin, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, origin+path, nil)
		req.Header.Set("Origin", requestOrigin)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	if w := send("/demo/session/maya", "https://wrong.example", ""); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin session got %d", w.Code)
	}
	if w := send("/demo/agent/suggestion", origin, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated proposal got %d", w.Code)
	}
	var people []string
	for _, subject := range []string{"maya", "jon"} {
		w := send("/demo/session/"+subject, origin, "")
		var info sessionInfo
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &info) != nil {
			t.Fatalf("could not start %s's session: HTTP %d", subject, w.Code)
		}
		identity, err := svc.Tokens.VerifyIdentity(info.Token)
		if err != nil || identity.Principal != info.Person.ID || identity.AgentDocument != "" {
			t.Fatalf("invalid human credential for %s: %v", subject, err)
		}
		if info.Document != host.document || info.Workbook != host.workbook {
			t.Fatalf("%s received a different workspace", subject)
		}
		people = append(people, identity.Principal)
	}
	if people[0] == people[1] {
		t.Fatal("demo personas share a principal")
	}
	scoped, err := svc.Tokens.IssueAgent(host.agentID, host.document.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w := send("/demo/agent/suggestion", origin, scoped); w.Code != http.StatusUnauthorized {
		t.Fatalf("agent credential could invoke the host's proposal route: HTTP %d", w.Code)
	}
}
