package connection

import (
	"errors"
	"net/netip"
	"testing"
	"time"
)

func validEvent() Event {
	return Event{
		Version: 1, Action: ActionOpened, SessionID: "session-1",
		UserUUID: "12345678-1234-1234-1234-123456789012",
		InboundTag: "node-in", Protocol: "vless",
		SourceIP: netip.MustParseAddr("203.0.113.10"),
		Transport: "tcp", OccurredAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestEventValidate(t *testing.T) {
	if err := validEvent().Validate(); err != nil {
		t.Fatal(err)
	}
	tests := []struct{name string; mutate func(*Event)}{
		{"missing uuid", func(e *Event) { e.UserUUID = "" }},
		{"invalid ip", func(e *Event) { e.SourceIP = netip.Addr{} }},
		{"unspecified ip", func(e *Event) { e.SourceIP = netip.IPv4Unspecified() }},
		{"invalid transport", func(e *Event) { e.Transport = "quic" }},
		{"invalid action", func(e *Event) { e.Action = "data" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { e:=validEvent(); tt.mutate(&e); if !errors.Is(e.Validate(), ErrInvalidEvent) { t.Fatalf("expected ErrInvalidEvent, got %v", e.Validate()) } })
	}
}

func TestTrackerOpenCloseExactlyOnce(t *testing.T) {
	tracker := NewTracker()
	open, created, err := tracker.Open(validEvent())
	if err != nil || !created || open.Action != ActionOpened { t.Fatalf("open: %#v %v %v", open, created, err) }
	_, created, err = tracker.Open(validEvent())
	if err != nil || created { t.Fatalf("duplicate open should be ignored: %v %v", created, err) }
	if tracker.ActiveCount() != 1 { t.Fatalf("active count = %d", tracker.ActiveCount()) }
	closed, ok := tracker.Close("session-1")
	if !ok || closed.Action != ActionClosed { t.Fatalf("close: %#v %v", closed, ok) }
	if _, ok := tracker.Close("session-1"); ok { t.Fatal("duplicate close should be ignored") }
	if tracker.ActiveCount() != 0 { t.Fatalf("active count = %d", tracker.ActiveCount()) }
}

func TestTrackerRejectsSessionIdentityConflict(t *testing.T) {
	tracker := NewTracker()
	if _, _, err := tracker.Open(validEvent()); err != nil { t.Fatal(err) }
	conflict := validEvent()
	conflict.UserUUID = "different-user"
	if _, _, err := tracker.Open(conflict); !errors.Is(err, ErrSessionConflict) { t.Fatalf("expected conflict, got %v", err) }
}

func TestQueueIsBoundedAndCountsDrops(t *testing.T) {
	q := NewQueue(1)
	if !q.Enqueue(validEvent()) { t.Fatal("first enqueue should succeed") }
	if q.Enqueue(validEvent()) { t.Fatal("second enqueue should be dropped") }
	if q.Dropped() != 1 { t.Fatalf("dropped = %d, want 1", q.Dropped()) }
	if got := <-q.Events(); got.SessionID != "session-1" { t.Fatalf("unexpected event: %#v", got) }
}

func TestIPv6Event(t *testing.T) {
	e := validEvent()
	e.SourceIP = netip.MustParseAddr("2001:db8::10")
	if err := e.Validate(); err != nil { t.Fatal(err) }
}


func TestTrackerApplyLifecycleAndRejectsUnknownClose(t *testing.T) {
	tracker := NewTracker()
	opened := validEvent()
	if err := tracker.Apply(opened); err != nil {
		t.Fatal(err)
	}
	if tracker.ActiveCount() != 1 {
		t.Fatalf("active count = %d, want 1", tracker.ActiveCount())
	}
	closed := opened
	closed.Action = ActionClosed
	closed.OccurredAt = opened.OccurredAt.Add(time.Second)
	if err := tracker.Apply(closed); err != nil {
		t.Fatal(err)
	}
	if tracker.ActiveCount() != 0 {
		t.Fatalf("active count = %d, want 0", tracker.ActiveCount())
	}
	if err := tracker.Apply(closed); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("expected unknown close to be rejected, got %v", err)
	}
}

func TestTrackerApplyRejectsMismatchedClose(t *testing.T) {
	tracker := NewTracker()
	opened := validEvent()
	if err := tracker.Apply(opened); err != nil {
		t.Fatal(err)
	}
	closed := opened
	closed.Action = ActionClosed
	closed.UserUUID = "different-user"
	if err := tracker.Apply(closed); !errors.Is(err, ErrSessionConflict) {
		t.Fatalf("expected close identity conflict, got %v", err)
	}
	if tracker.ActiveCount() != 1 {
		t.Fatal("mismatched close must not remove the active session")
	}
}
