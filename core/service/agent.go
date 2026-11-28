package service

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

// ---- per-principal rate limiting (token bucket) ----

type bucket struct {
	tokens float64
	last   time.Time
}

type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64
	burst   float64
}

func NewRateLimiter(ratePerSec, burst float64) *RateLimiter {
	return &RateLimiter{buckets: map[string]*bucket{}, rate: ratePerSec, burst: burst}
}

func (rl *RateLimiter) Allow(principal string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	b, ok := rl.buckets[principal]
	if !ok {
		b = &bucket{tokens: rl.burst, last: now}
		rl.buckets[principal] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * rl.rate
	if b.tokens > rl.burst {
		b.tokens = rl.burst
	}
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}

// ---- untrusted-content safety for agent-authored links ----

func safeHref(href string) bool {
	l := strings.ToLower(href)
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "mailto:")
}

func agentCommandSafe(cmd document.Command) bool {
	if cmd.Type == document.CmdSetLink {
		return safeHref(cmd.Href)
	}
	return true
}

// ---- audited agent apply ----

type AgentResult struct {
	*store.SubmitResult
	RunID string
}

func (s *Service) AgentApply(docID, principal string, baseRev int64, key string, cmd document.Command, toolset string) (*AgentResult, error) {
	doc, err := s.authorize(docID, principal, true)
	if err != nil {
		return nil, err
	}
	if s.Limiter != nil && !s.Limiter.Allow(principal) {
		return nil, &Error{Code: "rate_limited", Message: "principal rate limit exceeded"}
	}
	if !agentCommandSafe(cmd) {
		return nil, &Error{Code: "unsafe_content", Message: "agent link href not in allowlist"}
	}
	runID, err := s.Store.StartAgentRun(doc.TenantID, docID, principal, toolset, baseRev)
	if err != nil {
		return nil, wrap(err)
	}
	res, err := s.Store.SubmitCommand(docID, principal, baseRev, key, cmd)
	if err != nil {
		_ = s.Store.CompleteAgentRun(runID, "failed", 0)
		_ = s.Store.RecordAgentAction(runID, "", cmd.Type, "", err.Error(), "failed")
		return nil, wrap(err)
	}
	_ = s.Store.RecordAgentAction(runID, "", cmd.Type, "", res.Hash, "accepted")
	_ = s.Store.CompleteAgentRun(runID, "completed", res.Revision)
	return &AgentResult{SubmitResult: res, RunID: runID}, nil
}

// ---- agent tool definitions (language-neutral) ----

func AgentTools() []map[string]any {
	target := map[string]any{"type": "object", "properties": map[string]any{
		"nodeId": map[string]any{"type": "string"}, "from": map[string]any{"type": "integer"}, "to": map[string]any{"type": "integer"},
	}}
	cmd := map[string]any{"type": "object", "properties": map[string]any{
		"type": map[string]any{"type": "string"}, "target": target, "text": map[string]any{"type": "string"},
		"mark": map[string]any{"type": "string"}, "action": map[string]any{"type": "string"}, "href": map[string]any{"type": "string"},
		"blockType": map[string]any{"type": "string"}, "level": map[string]any{"type": "integer"}, "newId": map[string]any{"type": "string"}, "listType": map[string]any{"type": "string"},
	}}
	return []map[string]any{
		{"name": "read_document", "description": "Read a document's head snapshot and revision.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"documentId": map[string]any{"type": "string"}}, "required": []string{"documentId"}}},
		{"name": "apply_command", "description": "Submit an intent-only Grove command with base revision and idempotency key.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"documentId": map[string]any{"type": "string"}, "baseRevision": map[string]any{"type": "integer"}, "idempotencyKey": map[string]any{"type": "string"}, "command": cmd}, "required": []string{"documentId", "baseRevision", "command"}}},
		{"name": "get_version", "description": "Retrieve version history for a document.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"documentId": map[string]any{"type": "string"}}, "required": []string{"documentId"}}},
	}
}

// ---- optional proposal / human-review workflow ----

func (s *Service) CreateProposal(docID, principal string, baseRev int64, cmd document.Command) (string, error) {
	if _, err := s.authorize(docID, principal, true); err != nil {
		return "", err
	}
	raw, _ := json.Marshal(cmd)
	id, err := s.Store.CreateProposal(docID, principal, baseRev, string(raw))
	return id, wrap(err)
}

func (s *Service) ReviewProposal(id, principal string, approve bool) (*store.SubmitResult, error) {
	p, err := s.Store.GetProposal(id)
	if err != nil {
		return nil, wrap(err)
	}
	if _, err := s.authorize(p.DocumentID, principal, true); err != nil {
		return nil, err
	}
	if p.Status != "pending" {
		return nil, &Error{Code: "invalid_command", Message: "proposal not pending"}
	}
	if !approve {
		_ = s.Store.SetProposalStatus(id, "rejected")
		return nil, nil
	}
	var cmd document.Command
	if err := json.Unmarshal([]byte(p.CommandJSON), &cmd); err != nil {
		return nil, wrap(err)
	}
	res, err := s.Store.SubmitCommand(p.DocumentID, principal, p.BaseRevision, "proposal-"+id, cmd)
	if err != nil {
		return nil, wrap(err)
	}
	_ = s.Store.SetProposalStatus(id, "applied")
	return res, nil
}