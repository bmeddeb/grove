package service

import (
	"encoding/json"
	"strconv"

	"github.com/bmeddeb/grove/core/annotation"
)

// annotationEvent is the additive grove.sync.v1 broadcast for comment and
// suggestion lifecycle changes. Only the relevant payload fields are set.
// Annotation events never carry a revision or snapshot and never advance the
// client's confirmed content revision.
type annotationEvent struct {
	Type       string                 `json:"type"`
	Kind       string                 `json:"kind"`
	Action     string                 `json:"action"`
	Thread     *annotation.Thread     `json:"thread,omitempty"`
	Message    *annotation.Message    `json:"message,omitempty"`
	Suggestion *annotation.Suggestion `json:"suggestion,omitempty"`
}

// publishAnnotation queues one lifecycle frame in the durable annotation outbox.
// Sockets on every replica poll the outbox through the sync refresh path, which
// revalidates read access before delivery, so a committed mutation on one
// replica reaches subscribers on all replicas (GROVE-187/188). Delivery is
// best-effort: a committed mutation is never rolled back because queuing failed.
func (s *Service) publishAnnotation(docID string, ev annotationEvent) {
	ev.Type = "annotation"
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_ = s.Store.AppendAnnotationEvent(docID, ev.Kind, ev.Action, payload, annotationEventDedup(ev))
}

// annotationEventDedup derives the replay-suppression key (GROVE-190). Only the
// keyed creates — created, replied, proposed — are idempotent; an exact retry
// returns the stored creation- or reply-time entity, so keying on the committed
// entity identity collides with the original frame and suppresses the stale
// rebroadcast. A reply is identified by its new message (the last in the
// reply-time thread), because replying does not bump the thread version. Later
// edits, replies, or decisions never collide with a genuinely new event. Every
// other action is non-keyed and never dedups.
func annotationEventDedup(ev annotationEvent) string {
	switch ev.Action {
	case "created":
		if ev.Thread != nil {
			return "comment:created:" + ev.Thread.ID + ":" + strconv.FormatInt(ev.Thread.Version, 10)
		}
	case "replied":
		if ev.Thread != nil && len(ev.Thread.Messages) > 0 {
			m := ev.Thread.Messages[len(ev.Thread.Messages)-1]
			return "comment:replied:" + m.ID + ":" + strconv.FormatInt(m.Version, 10)
		}
	case "proposed":
		if ev.Suggestion != nil {
			return "suggestion:proposed:" + ev.Suggestion.ID + ":" + strconv.FormatInt(ev.Suggestion.Version, 10)
		}
	}
	return ""
}

// broadcastAnchored reattaches open panels after a content acceptance by queuing
// the current anchors of every live anchored thread and open suggestion. The held
// suggestion command is never rewritten here; only display anchors move. Callers
// invoke it only for committed, non-replayed content mutations.
func (s *Service) broadcastAnchored(docID string) {
	if threads, err := s.Store.ListThreads(docID, "open"); err == nil {
		for i := range threads {
			if threads[i].Anchor != nil {
				s.publishAnnotation(docID, annotationEvent{Kind: "comment", Action: "anchored", Thread: &threads[i]})
			}
		}
	}
	if suggestions, err := s.Store.ListSuggestions(docID, "open"); err == nil {
		for i := range suggestions {
			if suggestions[i].Anchor != nil {
				s.publishAnnotation(docID, annotationEvent{Kind: "suggestion", Action: "anchored", Suggestion: &suggestions[i]})
			}
		}
	}
}