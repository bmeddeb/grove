package service

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/bmeddeb/grove/core/auth"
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

type AgentResult = store.AgentSubmitResult

func isAgent(kind string) bool { return kind == "agent" || kind == "service" }

func (s *Service) requireAgentWriter(docID, principal string) error {
	kind, err := s.Store.PrincipalKind(principal)
	if err != nil {
		return wrap(err)
	}
	if !isAgent(kind) {
		return &Error{Code: "permission_denied", Message: "an enabled agent or service principal is required"}
	}
	_, err = s.authorize(docID, principal, true)
	return err
}

func (s *Service) checkAgentWrite(principal string, cmd document.Command) error {
	if !agentCommandSafe(cmd) {
		return &Error{Code: "unsafe_content", Message: "agent link href not in allowlist"}
	}
	if s.Limiter != nil && !s.Limiter.Allow(principal) {
		return &Error{Code: "rate_limited", Message: "principal rate limit exceeded"}
	}
	return nil
}

func (s *Service) AgentApply(docID, principal string, baseRev int64, key string, cmd document.Command, toolset string) (*AgentResult, error) {
	if err := s.requireAgentWriter(docID, principal); err != nil {
		return nil, err
	}
	if cmd.Type == "" {
		return nil, &Error{Code: "invalid_command", Message: "command type is required"}
	}
	result, err := s.Store.SubmitAgentCommandWithPolicy(docID, principal, baseRev, key, cmd, toolset, func() error {
		return s.checkAgentWrite(principal, cmd)
	})
	return result, wrap(err)
}

func (s *Service) AgentRun(id string, identity auth.Identity) (*store.AgentRun, error) {
	run, err := s.Store.GetAgentRun(id)
	if err != nil {
		return nil, wrap(err)
	}
	if err := documentScope(identity, run.DocumentID); err != nil {
		return nil, err
	}
	if _, err := s.authorize(run.DocumentID, identity.Principal, false); err != nil {
		return nil, err
	}
	return run, nil
}

func (s *Service) CreateProposal(docID, principal string, baseRev int64, cmd document.Command) (string, error) {
	if err := s.requireAgentWriter(docID, principal); err != nil {
		return "", err
	}
	if baseRev < 1 || cmd.Type == "" {
		return "", &Error{Code: "invalid_command", Message: "a positive base revision and command are required"}
	}
	if err := s.checkAgentWrite(principal, cmd); err != nil {
		return "", err
	}
	raw, err := json.Marshal(cmd)
	if err != nil {
		return "", wrap(err)
	}
	id, err := s.Store.CreateProposal(docID, principal, baseRev, string(raw))
	return id, wrap(err)
}

func (s *Service) ReviewProposal(id, reviewer string, approve bool) (*store.SubmitResult, error) {
	kind, err := s.Store.PrincipalKind(reviewer)
	if err != nil {
		return nil, wrap(err)
	}
	if kind != "human" {
		return nil, &Error{Code: "permission_denied", Message: "an enabled human reviewer is required"}
	}
	p, err := s.Store.GetProposal(id)
	if err != nil {
		return nil, wrap(err)
	}
	if p.PrincipalID == reviewer {
		return nil, &Error{Code: "permission_denied", Message: "a proposal author cannot review it"}
	}
	if _, err := s.authorize(p.DocumentID, reviewer, true); err != nil {
		return nil, err
	}
	if p.Status != "pending" {
		return nil, &Error{Code: "proposal_not_pending", Message: "proposal has already been reviewed"}
	}
	if approve {
		if err := s.requireAgentWriter(p.DocumentID, p.PrincipalID); err != nil {
			return nil, err
		}
		var cmd document.Command
		if err := json.Unmarshal([]byte(p.CommandJSON), &cmd); err != nil {
			return nil, wrap(err)
		}
		if err := s.checkAgentWrite(p.PrincipalID, cmd); err != nil {
			return nil, err
		}
	}
	result, err := s.Store.DecideAgentProposal(id, reviewer, approve)
	return result, wrap(err)
}
