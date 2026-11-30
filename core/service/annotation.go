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

// ---- comment threads ----

// CreateComment opens a thread (nil anchor is document-level). The optional key
// replays the stored outcome. Commenting requires the commenter role.
func (s *Service) CreateComment(docID, principal string, anchor *annotation.Anchor, body, key string) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	t, err := s.Store.CreateThread(docID, principal, anchor, body, key, canComment(role))
	if err != nil {
		return nil, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "comment", Action: "created", Thread: t})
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
	t, err := s.Store.Reply(docID, threadID, principal, body, key, canComment(role))
	if err != nil {
		return t, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "comment", Action: "replied", Thread: t})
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
	t, err := s.Store.EditMessage(docID, threadID, messageID, principal, body, baseVersion, canComment(role))
	if err != nil {
		return t, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "comment", Action: "edited", Thread: t})
	return t, nil
}

// DeleteComment tombstones the actor's own live message under CAS.
func (s *Service) DeleteComment(docID, threadID, messageID, principal string, baseVersion int64) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	t, err := s.Store.DeleteMessage(docID, threadID, messageID, principal, baseVersion, canComment(role))
	if err != nil {
		return t, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "comment", Action: "deleted", Thread: t})
	return t, nil
}

// ResolveComment resolves a thread; the thread author or an editor+ may resolve.
func (s *Service) ResolveComment(docID, threadID, principal string, baseVersion int64) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	t, err := s.Store.ResolveThread(docID, threadID, principal, baseVersion, canWrite(role))
	if err != nil {
		return t, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "comment", Action: "resolved", Thread: t})
	return t, nil
}

// ReopenComment reverses resolution under the same author-or-editor rule.
func (s *Service) ReopenComment(docID, threadID, principal string, baseVersion int64) (*annotation.Thread, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	t, err := s.Store.ReopenThread(docID, threadID, principal, baseVersion, canWrite(role))
	if err != nil {
		return t, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "comment", Action: "reopened", Thread: t})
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
	sg, err := s.Store.ProposeSuggestion(docID, principal, cmd, baseRevision, key, canWrite(role))
	if err != nil {
		return nil, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "suggestion", Action: "proposed", Suggestion: sg})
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
	sg, res, err := s.Store.AcceptSuggestion(docID, id, principal, baseVersion, canWrite(role))
	if err != nil {
		return sg, nil, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "suggestion", Action: "accepted", Suggestion: sg})
	s.broadcastAnchored(docID)
	return sg, res, nil
}

// RejectSuggestion is a status transition only; the held command is never applied.
func (s *Service) RejectSuggestion(docID, id, principal string, baseVersion int64) (*annotation.Suggestion, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	sg, err := s.Store.RejectSuggestion(docID, id, principal, baseVersion, canWrite(role))
	if err != nil {
		return sg, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "suggestion", Action: "rejected", Suggestion: sg})
	return sg, nil
}

// WithdrawSuggestion is the author's own status transition on an open suggestion.
func (s *Service) WithdrawSuggestion(docID, id, principal string, baseVersion int64) (*annotation.Suggestion, error) {
	role, err := s.annotationAccess(docID, principal)
	if err != nil {
		return nil, err
	}
	sg, err := s.Store.WithdrawSuggestion(docID, id, principal, baseVersion, canWrite(role))
	if err != nil {
		return sg, wrap(err)
	}
	s.publishAnnotation(docID, annotationEvent{Kind: "suggestion", Action: "withdrawn", Suggestion: sg})
	return sg, nil
}