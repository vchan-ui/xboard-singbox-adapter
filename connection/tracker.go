package connection

import (
	"fmt"
	"sync"
	"time"
)

type Tracker struct {
	mu       sync.Mutex
	sessions map[string]Event
	now      func() time.Time
}

func NewTracker() *Tracker {
	return &Tracker{sessions: make(map[string]Event), now: time.Now}
}

// Open records a session once. Repeated opens for the same session are ignored.
func (t *Tracker) Open(event Event) (Event, bool, error) {
	event.Version = 1
	event.Action = ActionOpened
	if event.OccurredAt.IsZero() {
		event.OccurredAt = t.now().UTC()
	}
	if err := event.Validate(); err != nil {
		return Event{}, false, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if existing, ok := t.sessions[event.SessionID]; ok {
		if existing.UserUUID != event.UserUUID || existing.SourceIP != event.SourceIP ||
			existing.Protocol != event.Protocol || existing.Transport != event.Transport ||
			existing.InboundTag != event.InboundTag {
			return Event{}, false, fmt.Errorf("%w: %s", ErrSessionConflict, event.SessionID)
		}
		return existing, false, nil
	}
	t.sessions[event.SessionID] = event
	return event, true, nil
}

// Close emits at most one close event and removes the session from active state.
func (t *Tracker) Close(sessionID string) (Event, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	event, ok := t.sessions[sessionID]
	if !ok {
		return Event{}, false
	}
	delete(t.sessions, sessionID)
	event.Action = ActionClosed
	event.OccurredAt = t.now().UTC()
	return event, true
}

func (t *Tracker) ActiveCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.sessions)
}


// Apply updates active-session state from a validated lifecycle event.
// Close events must match an existing session; unknown or conflicting closes
// are rejected rather than silently corrupting online-IP accounting.
func (t *Tracker) Apply(event Event) error {
	if err := event.Validate(); err != nil {
		return err
	}
	switch event.Action {
	case ActionOpened:
		_, _, err := t.Open(event)
		return err
	case ActionClosed:
		t.mu.Lock()
		defer t.mu.Unlock()
		existing, ok := t.sessions[event.SessionID]
		if !ok {
			return fmt.Errorf("%w: close for unknown session", ErrInvalidEvent)
		}
		if existing.UserUUID != event.UserUUID || existing.SourceIP != event.SourceIP ||
			existing.Protocol != event.Protocol || existing.Transport != event.Transport ||
			existing.InboundTag != event.InboundTag {
			return fmt.Errorf("%w: close identity mismatch", ErrSessionConflict)
		}
		delete(t.sessions, event.SessionID)
		return nil
	default:
		return ErrInvalidEvent
	}
}
