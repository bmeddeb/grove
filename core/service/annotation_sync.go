package service

import (
	"sync"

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

// annotationBroadcaster fans annotation events out to the live document sync
// sockets. It is an in-memory live-collaboration hook (like presence): events
// reach sockets connected at the time of the change. Delivery is non-blocking so
// a slow or stalled socket can never back-pressure an HTTP mutation; a socket
// that falls behind drops events and reconciles on its next poll/refetch.
type annotationBroadcaster struct {
	mu   sync.Mutex
	subs map[string]map[chan annotationEvent]struct{}
}

func (b *annotationBroadcaster) subscribe(docID string) chan annotationEvent {
	ch := make(chan annotationEvent, 64)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs == nil {
		b.subs = make(map[string]map[chan annotationEvent]struct{})
	}
	if b.subs[docID] == nil {
		b.subs[docID] = make(map[chan annotationEvent]struct{})
	}
	b.subs[docID][ch] = struct{}{}
	return ch
}

func (b *annotationBroadcaster) unsubscribe(docID string, ch chan annotationEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if set := b.subs[docID]; set != nil {
		delete(set, ch)
		if len(set) == 0 {
			delete(b.subs, docID)
		}
	}
	close(ch)
}

func (b *annotationBroadcaster) publish(docID string, ev annotationEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs[docID] {
		select {
		case ch <- ev:
		default: // subscriber behind; drop rather than block the mutation
		}
	}
}

func (b *annotationBroadcaster) listening(docID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[docID]) > 0
}

// publishAnnotation broadcasts one lifecycle event to the document's sockets.
func (s *Service) publishAnnotation(docID string, ev annotationEvent) {
	ev.Type = "annotation"
	s.annotations.publish(docID, ev)
}

// broadcastAnchored reattaches open panels after a content acceptance by pushing
// the current anchors of every live anchored thread and open suggestion. It runs
// only when a socket is listening, so the content hot path pays no annotation
// reads when nobody is connected. The held suggestion command is never rewritten
// here; only display anchors move.
func (s *Service) broadcastAnchored(docID string) {
	if !s.annotations.listening(docID) {
		return
	}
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