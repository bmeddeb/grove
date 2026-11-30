package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/bmeddeb/grove/core/auth"
)

type demoHost struct {
	auth        auth.Adapter
	issuer      string
	address     string
	document    sampleUnit
	workbook    sampleUnit
	people      []person
	agentID     string
	agentScript string
}

func (h *demoHost) handler(api http.Handler, assets string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/v1/", api)
	mux.HandleFunc("POST /demo/session/{person}", h.session)
	mux.HandleFunc("POST /demo/agent/suggestion", h.propose)
	static := http.FileServer(http.Dir(assets))
	for _, path := range []string{"/{$}", "/app.js", "/app.css"} {
		mux.Handle("GET "+path, static)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// This host trusts local persona selection. Keep its identity endpoint
		// on the exact loopback origin, including against DNS rebinding.
		if r.Host != h.address {
			http.Error(w, "Open the loopback URL printed by the Grove host", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/demo/") &&
			r.Header.Get("Origin") != "http://"+h.address {
			http.Error(w, "The demo requires a same-origin request", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

type sessionInfo struct {
	Token    string     `json:"token"`
	Person   person     `json:"person"`
	People   []person   `json:"people"`
	AgentID  string     `json:"agentId"`
	Document sampleUnit `json:"document"`
	Workbook sampleUnit `json:"workbook"`
}

func (h *demoHost) session(w http.ResponseWriter, r *http.Request) {
	for _, person := range h.people {
		if person.Subject != r.PathValue("person") {
			continue
		}
		token, err := h.auth.Exchange(h.issuer, person.Subject)
		if err != nil {
			reply(w, http.StatusInternalServerError, map[string]string{"message": "Could not start the demo session."})
			return
		}
		reply(w, http.StatusOK, sessionInfo{
			Token: token, Person: person, People: h.people, AgentID: h.agentID,
			Document: h.document, Workbook: h.workbook,
		})
		return
	}
	reply(w, http.StatusNotFound, map[string]string{"message": "Unknown demo user."})
}

func (h *demoHost) isDemoUser(r *http.Request) bool {
	fields := strings.Fields(r.Header.Get("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return false
	}
	id, err := h.auth.Tokens.Verify(fields[1])
	if err != nil {
		return false
	}
	for _, person := range h.people {
		if id == person.ID {
			return true
		}
	}
	return false
}

type agentInput struct {
	BaseURL    string `json:"baseUrl"`
	DocumentID string `json:"documentId"`
	Token      string `json:"token"`
}

type agentResult struct {
	Status       int    `json:"status"`
	Message      string `json:"message"`
	SuggestionID string `json:"suggestionId,omitempty"`
}

func (h *demoHost) propose(w http.ResponseWriter, r *http.Request) {
	if !h.isDemoUser(r) {
		reply(w, http.StatusUnauthorized, agentResult{Message: "Start a demo session before proposing an edit."})
		return
	}
	token, err := h.auth.Tokens.IssueAgent(h.agentID, h.document.ID)
	if err != nil {
		reply(w, http.StatusInternalServerError, agentResult{Message: "Could not start the demo agent."})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	input, _ := json.Marshal(agentInput{BaseURL: "http://" + h.address, DocumentID: h.document.ID, Token: token})
	// The headless process receives its scoped bearer only over stdin.
	command := exec.CommandContext(ctx, "node", h.agentScript)
	command.Env = []string{}
	command.Stdin = bytes.NewReader(input)
	output, err := command.Output()
	if err != nil {
		reply(w, http.StatusBadGateway, agentResult{Message: "The demo agent could not run. Check that Node is available on the host."})
		return
	}
	var result agentResult
	if err := json.Unmarshal(output, &result); err != nil || result.Status < 200 || result.Status > 599 {
		reply(w, http.StatusBadGateway, agentResult{Message: "The demo agent returned an invalid result."})
		return
	}
	reply(w, result.Status, result)
}

func reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
