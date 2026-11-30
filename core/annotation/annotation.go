// Package annotation holds the durable comment and suggestion model for
// Grove documents (GROVE-41). Annotations are separate entities keyed by
// unit: they never advance the content revision, change the content hash, or
// appear in the document's edit history. This package is pure Go — entity
// shapes, lifecycle rules, and validation. Persistence lives in core/store
// and authorization roles in core/service; the rules here take the actor's
// capabilities as explicit flags so they stay testable without a service.
package annotation

import (
	"time"
	"unicode/utf8"

	"github.com/bmeddeb/grove/core/collaboration"
	"github.com/bmeddeb/grove/core/document"
)

// Stable error codes for annotation lifecycle failures. Content validation
// reuses the document codes; conflict and permission_denied match the
// service's existing wire taxonomy.
const (
	CodeConflict         = "conflict"
	CodePermissionDenied = "permission_denied"
)

// MaxBodyCodePoints bounds a comment message body after normalization.
const MaxBodyCodePoints = 10000

// Anchor reuses the collaboration addressing type so comment anchors,
// suggestion anchors, and command targets can never drift apart.
type Anchor = collaboration.Anchor

// Suggestion statuses. A suggestion is a held intent: one document command
// plus the revision it was authored against.
const (
	StatusOpen      = "open"
	StatusAccepted  = "accepted"
	StatusRejected  = "rejected"
	StatusWithdrawn = "withdrawn"
)

// Thread is a durable comment thread on a document. A nil Anchor marks a
// document-level comment. Orphaned threads keep their frozen anchor and stay
// readable and resolvable; they are never auto-deleted.
type Thread struct {
	ID            string    `json:"id"`
	DocumentID    string    `json:"documentId"`
	TenantID      string    `json:"tenantId"`
	Anchor        *Anchor   `json:"anchor"`
	AnchorVersion int64     `json:"anchorVersion,omitempty"`
	Orphaned      bool      `json:"orphaned"`
	Resolved      bool      `json:"resolved"`
	CreatedBy     string    `json:"createdBy"`
	CreatedAt     time.Time `json:"createdAt"`
	ResolvedBy    string    `json:"resolvedBy,omitempty"`
	ResolvedAt    time.Time `json:"resolvedAt,omitempty"`
	Version       int64     `json:"version"`
	Messages      []Message `json:"messages,omitempty"`
}

// Message is one comment in a thread. Deletion is a tombstone: the body is
// withheld but reply order is preserved, so threads never renumber.
type Message struct {
	ID        string    `json:"id"`
	ThreadID  string    `json:"threadId"`
	TenantID  string    `json:"tenantId"`
	AuthorID  string    `json:"authorId"`
	CreatedAt time.Time `json:"createdAt"`
	EditedAt  time.Time `json:"editedAt,omitempty"`
	Body      string    `json:"body"`
	Deleted   bool      `json:"deleted"`
	Version   int64     `json:"version"`
}

// Suggestion stores the intent-only command and its authoring revision.
// Accept runs the command through the ordinary command path at the current
// head; the resulting operation records the acceptor while this row keeps
// the author ("proposed by X, accepted by Y").
type Suggestion struct {
	ID             string           `json:"id"`
	DocumentID     string           `json:"documentId"`
	TenantID       string           `json:"tenantId"`
	Command        document.Command `json:"command"`
	BaseRevision   int64            `json:"baseRevision"`
	Anchor         *Anchor          `json:"anchor"`
	AnchorVersion  int64            `json:"anchorVersion,omitempty"`
	Orphaned       bool             `json:"orphaned"`
	Status         string           `json:"status"`
	AuthorID       string           `json:"authorId"`
	CreatedAt      time.Time        `json:"createdAt"`
	DecidedBy      string           `json:"decidedBy,omitempty"`
	DecidedAt      time.Time        `json:"decidedAt,omitempty"`
	ResultRevision int64            `json:"resultRevision,omitempty"`
	Version        int64            `json:"version"`
}

func errf(code, message string) *document.Error {
	return &document.Error{Code: code, Message: message}
}

// NormalizeBody applies the document text-input rules to a comment body:
// NFC normalization with the stream-safe format, then a bound of 1 through
// MaxBodyCodePoints code points.
func NormalizeBody(body string) (string, error) {
	if !utf8.ValidString(body) {
		return "", errf(document.CodeInvalidCommand, "comment body is not valid UTF-8")
	}
	normalized := document.NormalizeString(body)
	size := utf8.RuneCountInString(normalized)
	if size < 1 || size > MaxBodyCodePoints {
		return "", errf(document.CodeInvalidCommand, "comment body must be 1 to 10000 code points")
	}
	return normalized, nil
}

// ValidateAnchor checks a thread or suggestion anchor against a snapshot.
// A nil anchor (document-level comment) is always valid.
func ValidateAnchor(anchor *Anchor, base *document.Envelope) error {
	if anchor == nil {
		return nil
	}
	return collaboration.ValidateAnchor(*anchor, base)
}

// ValidatePropose checks a suggestion at propose time: the command must be a
// known content edit (a read holds no intent) and must apply cleanly to the
// authoring snapshot. The result is discarded; acceptance later revalidates
// against the current head through the ordinary command path.
func ValidatePropose(cmd document.Command, base *document.Envelope) error {
	if cmd.Type == document.CmdRead {
		return errf(document.CodeInvalidCommand, "a suggestion must hold a content edit, not a read")
	}
	if _, err := document.Apply(base, cmd); err != nil {
		return err
	}
	return collaboration.ValidateTarget(cmd, base)
}

// AnchorFromCommand derives a suggestion's display anchor from its command
// target. Block-wide commands without a text range anchor the whole block.
func AnchorFromCommand(cmd document.Command, base *document.Envelope) *Anchor {
	if cmd.Target.NodeID == "" {
		return nil
	}
	anchor := Anchor{NodeID: cmd.Target.NodeID, From: cmd.Target.From, To: cmd.Target.To}
	if cmd.Type == document.CmdInsertText || cmd.Type == document.CmdReplaceText ||
		cmd.Type == document.CmdFormatRange || cmd.Type == document.CmdSetLink || cmd.Type == document.CmdRemoveLink {
		return &anchor
	}
	block := base.FindBlock(cmd.Target.NodeID)
	if block == nil {
		// No text block (image, table, or insertion after a non-text node):
		// a text anchor would fail validation, so anchor at document level.
		return nil
	}
	anchor.From, anchor.To = 0, len(block.TextRunes())
	return &anchor
}

func checkVersion(current, base int64) error {
	if current != base {
		return errf(CodeConflict, "base version does not match the current entity version")
	}
	return nil
}

// ValidateResolve checks a resolve transition: open thread, matching version,
// and the thread author or a principal with content write access.
func ValidateResolve(thread *Thread, actor string, canWrite bool, baseVersion int64) error {
	if err := checkVersion(thread.Version, baseVersion); err != nil {
		return err
	}
	if thread.Resolved {
		return errf(CodeConflict, "thread is already resolved")
	}
	if thread.CreatedBy != actor && !canWrite {
		return errf(CodePermissionDenied, "only the thread author or an editor may resolve")
	}
	return nil
}

// ValidateReopen checks the inverse transition on a resolved thread.
func ValidateReopen(thread *Thread, actor string, canWrite bool, baseVersion int64) error {
	if err := checkVersion(thread.Version, baseVersion); err != nil {
		return err
	}
	if !thread.Resolved {
		return errf(CodeConflict, "thread is not resolved")
	}
	if thread.CreatedBy != actor && !canWrite {
		return errf(CodePermissionDenied, "only the thread author or an editor may reopen")
	}
	return nil
}

// ValidateEdit checks a message edit: the author only, a live message, a
// matching version, and a valid normalized body.
func ValidateEdit(message *Message, actor string, canComment bool, baseVersion int64, body string) (string, error) {
	if err := checkVersion(message.Version, baseVersion); err != nil {
		return "", err
	}
	if message.Deleted {
		return "", errf(CodeConflict, "deleted messages cannot be edited")
	}
	if message.AuthorID != actor || !canComment {
		return "", errf(CodePermissionDenied, "only the message author may edit")
	}
	return NormalizeBody(body)
}

// ValidateDelete checks a message tombstone: the author only, a live
// message, and a matching version.
func ValidateDelete(message *Message, actor string, canComment bool, baseVersion int64) error {
	if err := checkVersion(message.Version, baseVersion); err != nil {
		return err
	}
	if message.Deleted {
		return errf(CodeConflict, "message is already deleted")
	}
	if message.AuthorID != actor || !canComment {
		return errf(CodePermissionDenied, "only the message author may delete")
	}
	return nil
}

// Decision names a suggestion lifecycle transition.
type Decision string

const (
	DecisionAccept   Decision = "accept"
	DecisionReject   Decision = "reject"
	DecisionWithdraw Decision = "withdraw"
)

// ValidateDecision checks a suggestion transition. Accept and reject need
// content write access; withdraw is the author's own action and also needs
// write access (a suggestion is a future content edit). Only open suggestions
// can be decided. Acceptance additionally runs the held command through the
// ordinary command path; an unresolvable conflict leaves the suggestion open.
func ValidateDecision(suggestion *Suggestion, decision Decision, actor string, canWrite bool, baseVersion int64) error {
	if err := checkVersion(suggestion.Version, baseVersion); err != nil {
		return err
	}
	if suggestion.Status != StatusOpen {
		return errf(CodeConflict, "only open suggestions can be decided")
	}
	switch decision {
	case DecisionAccept, DecisionReject:
		if !canWrite {
			return errf(CodePermissionDenied, "accepting or rejecting requires write access")
		}
	case DecisionWithdraw:
		if suggestion.AuthorID != actor || !canWrite {
			return errf(CodePermissionDenied, "only the author may withdraw a suggestion")
		}
	default:
		return errf(document.CodeInvalidCommand, "unknown suggestion decision")
	}
	return nil
}

// TransformThreadAnchor eagerly follows a thread's anchor through accepted
// content transitions, in the same store transaction that accepts the content
// command. It reports whether the anchor or orphan flag changed. Document-level
// and already-orphaned threads are untouched: an orphaned anchor freezes at
// its last valid range.
func TransformThreadAnchor(thread *Thread, transitions []collaboration.Transition) (bool, error) {
	if thread.Anchor == nil || thread.Orphaned || len(transitions) == 0 {
		return false, nil
	}
	anchor, orphaned, err := collaboration.TransformAnchor(*thread.Anchor, transitions)
	if err != nil {
		return false, err
	}
	if orphaned {
		*thread.Anchor = anchor
		thread.Orphaned = true
		return true, nil
	}
	if anchor == *thread.Anchor {
		return false, nil
	}
	*thread.Anchor = anchor
	return true, nil
}

// TransformSuggestionAnchor follows a suggestion's display anchor the same
// way. The held command is never rewritten here; acceptance rebases it
// through collaboration.Rebase at the current head.
func TransformSuggestionAnchor(suggestion *Suggestion, transitions []collaboration.Transition) (bool, error) {
	if suggestion.Anchor == nil || suggestion.Orphaned || len(transitions) == 0 {
		return false, nil
	}
	anchor, orphaned, err := collaboration.TransformAnchor(*suggestion.Anchor, transitions)
	if err != nil {
		return false, err
	}
	if orphaned {
		*suggestion.Anchor = anchor
		suggestion.Orphaned = true
		return true, nil
	}
	if anchor == *suggestion.Anchor {
		return false, nil
	}
	*suggestion.Anchor = anchor
	return true, nil
}
