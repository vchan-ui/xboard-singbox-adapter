package connection

import "sync/atomic"

// Queue is a bounded, non-blocking event queue. A full queue drops the new
// event and increments Dropped; callers must expose this metric operationally.
type Queue struct {
	ch      chan Event
	dropped atomic.Uint64
}

func NewQueue(capacity int) *Queue {
	if capacity < 1 {
		capacity = 1
	}
	return &Queue{ch: make(chan Event, capacity)}
}

func (q *Queue) Enqueue(event Event) bool {
	select {
	case q.ch <- event:
		return true
	default:
		q.dropped.Add(1)
		return false
	}
}

func (q *Queue) Events() <-chan Event { return q.ch }
func (q *Queue) Dropped() uint64      { return q.dropped.Load() }
