package service

import (
	"github.com/bmeddeb/grove/core/annotation"
	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
)

// canComment is the commenting capability: owner, editor, or commenter. It is
// additive to canRead/canWrite; viewers read annotations but cannot create them.
func canComment(role string) bool {
	return role == roleOwner || role == roleEditor || role == roleCommenter
}

// annotationAccess authorizes read access to a document and returns the
// effective role so annotation handlers can resolve the canComment/canWrite
// flags the store expects. The store re-checks the flag and the author/version
// rules; this gate establishes that the principal may reach the document at all.
func (s *Service) annotationAccess(docID, principal string) (string, error) {
	unit, err := s.authorize(docID, principal, false)
	if err != nil {
		return "", err
	}
	role, err := s.Store.PermissionRole(docID, principal)
	if err != nil {
		return "", wrap(err)
	}
	if role == "" {
		role, err = s.Store.MembershipRole(unit.TenantID, principal)
		if err != nil {
			return "", wrap(err)
		}
	}
	return role, nil
}

// annotationAgentPolicy resolves the agent submission policy for an annotation
// mutation (GROVE-155). Agent and service principals share the content-write
// safety policy and rate limit; human bearers keep their role-only checks and
// get a nil check. For keyed creates the check runs inside the store after
// replay resolution, so an exact retry never needs a rate token — exactly like
// agent command submissions.
func (s *Service) annotationAgentPolicy(principal string, cmd document.Command) (func() error, error) {
	kind, err := s.Store.PrincipalKind(principal)
	if err != nil {
		return nil, wrap(err)
	}
	if !isAgent(kind) {
		return nil, nil
	}
	return func() error { return s.checkAgentWrite(principal, cmd) }, nil
}

// ---- comment threads ----

// CreateComment opens a thread (nil anchor is document-level). The optional key
// replays the stored outcome. Commenting requires the commenter role.
func (s *Service) CreateComment(docID, principal string, anchor *annotation.Anchor, body, key string, baseRevision int64) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, err
	}
	if check != nil {
		// Agent/service creates share the agent apply retry-key rules; an invalid
		// key fails before any row or rate token (GROVE-208).
		if err := store.ValidateIdempotencyKey(key); err != nil {
			return nil, wrap(err)
		}
		if anchor != nil {
			// An anchored agent comment must name the inspected revision so the
			// store rebases the anchor instead of silently binding it to the
			// current head (GROVE-209). The requirement lives inside the policy
			// check, after replay resolution, so previously committed keyed
			// replays still replay.
			policy := check
			check = func() error {
				if baseRevision < 1 {
					return &Error{Code: "invalid_command", Message: "an anchored comment requires the revision the selection was inspected at"}
				}
				return policy()
			}
		}
	}
	t, err := s.Store.CreateThreadWithPolicy(docID, principal, anchor, body, key, canComment(role), baseRevision, check)
	if err != nil {
		return nil, wrap(err)
	}
	return t, nil
}

// ListComments reads threads filtered by status (open, resolved, all).
func (s *Service) ListComments(docID, principal, status string) ([]annotation.Thread, error) {
	if _, err := s.annotationAccess(docID, principal); err != nil {
		return nil, err
	}
	threads, err := s.Store.ListThreads(docID, status)
	return threads, wrap(err)
}

// ReplyComment appends a message to a thread and returns the full thread.
func (s *Service) ReplyComment(docID, threadID, principal, body, key string) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := store.ValidateIdempotencyKey(key); err != nil {
			return nil, wrap(err)
		}
	}
	t, err := s.Store.ReplyWithPolicy(docID, threadID, principal, body, key, canComment(role), check)
	if err != nil {
		return t, wrap(err)
	}
	return t, nil
}

// EditComment edits the actor's own live message under CAS. On a stale
// baseVersion the store returns the current thread alongside the conflict so the
// client can refetch.
func (s *Service) EditComment(docID, threadID, messageID, principal, body string, baseVersion int64) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	// CAS mutations have no keyed replay, so the agent policy runs up front.
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	t, err := s.Store.EditMessage(docID, threadID, messageID, principal, body, baseVersion, canComment(role))
	if err != nil {
		return t, wrap(err)
	}
	return t, nil
}

// DeleteComment tombstones the actor's own live message under CAS.
func (s *Service) DeleteComment(docID, threadID, messageID, principal string, baseVersion int64) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	t, err := s.Store.DeleteMessage(docID, threadID, messageID, principal, baseVersion, canComment(role))
	if err != nil {
		return t, wrap(err)
	}
	return t, nil
}

// ResolveComment resolves a thread; the thread author or an editor+ may resolve.
func (s *Service) ResolveComment(docID, threadID, principal string, baseVersion int64) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	t, err := s.Store.ResolveThread(docID, threadID, principal, baseVersion, canWrite(role))
	if err != nil {
		return t, wrap(err)
	}
	return t, nil
}

// ReopenComment reverses resolution under the same author-or-editor rule.
func (s *Service) ReopenComment(docID, threadID, principal string, baseVersion int64) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	t, err := s.Store.ReopenThread(docID, threadID, principal, baseVersion, canWrite(role))
	if err != nil {
		return t, wrap(err)
	}
	return t, nil
}

// ---- suggestions ----

// ProposeSuggestion holds a content edit against its authoring revision.
// Proposing requires write access: a suggestion is a future content edit.
func (s *Service) ProposeSuggestion(docID, principal string, cmd document.Command, baseRevision int64, key string) (*annotation.Suggestion, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	// A suggestion is a future content edit, so an agent proposer passes the
	// same command safety policy (link allowlist) and rate limit as agent apply.
	check, err := s.annotationAgentPolicy(principal, cmd)
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := store.ValidateIdempotencyKey(key); err != nil {
			return nil, wrap(err)
		}
	}
	sg, err := s.Store.ProposeSuggestionWithPolicy(docID, principal, cmd, baseRevision, key, canWrite(role), check)
	if err != nil {
		return nil, wrap(err)
	}
	return sg, nil
}

// ListSuggestions reads suggestions filtered by status.
func (s *Service) ListSuggestions(docID, principal, status string) ([]annotation.Suggestion, error) {
	if _, err := s.annotationAccess(docID, principal); err != nil {
		return nil, err
	}
	suggestions, err := s.Store.ListSuggestions(docID, status)
	return suggestions, wrap(err)
}

// AcceptSuggestion runs the held command through the ordinary command path at
// the current head. On an unresolvable conflict the suggestion stays open and the
// store returns it alongside the conflict; the resulting operation records the
// acceptor while the row keeps the author. Acceptance also reanchors open
// annotations, so an anchored broadcast follows the content acceptance.
func (s *Service) AcceptSuggestion(docID, id, principal string, baseVersion int64) (*annotation.Suggestion, *store.SubmitResult, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, nil, err
	}
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, nil, err
	}
	if check != nil {
		// Policy follows the executing principal: re-check the held command's
		// safety (mirrors ReviewProposal) and consume a rate token before the
		// CAS. Acceptance has no keyed replay, so the check runs up front.
		held, err := s.Store.GetSuggestion(docID, id)
		if err != nil {
			return nil, nil, wrap(err)
		}
		if err := s.checkAgentWrite(principal, held.Command); err != nil {
			return nil, nil, err
		}
	}
	sg, res, err := s.Store.AcceptSuggestion(docID, id, principal, baseVersion, canWrite(role))
	if err != nil {
		return sg, nil, wrap(err)
	}
	return sg, res, nil
}

// RejectSuggestion is a status transition only; the held command is never applied.
func (s *Service) RejectSuggestion(docID, id, principal string, baseVersion int64) (*annotation.Suggestion, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	sg, err := s.Store.RejectSuggestion(docID, id, principal, baseVersion, canWrite(role))
	if err != nil {
		return sg, wrap(err)
	}
	return sg, nil
}

// WithdrawSuggestion is the author's own status transition on an open suggestion.
func (s *Service) WithdrawSuggestion(docID, id, principal string, baseVersion int64) (*annotation.Suggestion, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	check, err := s.annotationAgentPolicy(principal, document.Command{})
	if err != nil {
		return nil, err
	}
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	sg, err := s.Store.WithdrawSuggestion(docID, id, principal, baseVersion, canWrite(role))
	if err != nil {
		return sg, wrap(err)
	}
	return sg, nil
}
