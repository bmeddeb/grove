package annotation

// Event is the additive grove.sync.v1 annotation broadcast. The server tracks
// content dependencies internally. The wire event does not advance content.
type Event struct {
	Type       string      `json:"type"`
	Kind       string      `json:"kind"`
	Action     string      `json:"action"`
	Thread     *Thread     `json:"thread,omitempty"`
	Message    *Message    `json:"message,omitempty"`
	Suggestion *Suggestion `json:"suggestion,omitempty"`
}
