package agent

import "time"

// Request is the adapter-independent unit of work sent to a CLI agent.
type Request struct {
	SessionID string
	Prompt    string
	Workspace string
}

// Response is the final, aggregated response from an adapter.
type Response struct {
	SessionID string
	Agent     string
	Content   string
	StartedAt time.Time
	Duration  time.Duration
}

type EventType string

const (
	EventStatus EventType = "status"
	EventText   EventType = "text"
	EventTool   EventType = "tool"
)

// Event is an incremental update emitted while an agent is running.
type Event struct {
	Type    EventType
	Message string
}

// Stream receives adapter events. Err yields at most one terminal error.
type Stream struct {
	Events <-chan Event
	Err    <-chan error
}
