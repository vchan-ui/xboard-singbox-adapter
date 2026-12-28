package connection

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReceiverAcceptsAuthenticatedEvent(t *testing.T) {
	queue := NewQueue(2)
	receiver, err := NewReceiver("test-secret", queue)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(validEvent())
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, EventPath, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-secret")
	rec := httptest.NewRecorder()
	receiver.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusAccepted, rec.Body.String())
	}
	select {
	case got := <-queue.Events():
		if got.SessionID != "session-1" || got.UserUUID != validEvent().UserUUID {
			t.Fatalf("unexpected event: %#v", got)
		}
	default:
		t.Fatal("accepted event was not queued")
	}
}

func TestReceiverRejectsUnauthorizedAndInvalidEvents(t *testing.T) {
	receiver, err := NewReceiver("test-secret", NewQueue(2))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		path string
		method string
		auth string
		body string
		want int
	}{
		{"unauthorized", EventPath, http.MethodPost, "Bearer wrong", `{}`, http.StatusUnauthorized},
		{"wrong path", "/other", http.MethodPost, "Bearer test-secret", `{}`, http.StatusNotFound},
		{"wrong method", EventPath, http.MethodGet, "Bearer test-secret", `{}`, http.StatusMethodNotAllowed},
		{"invalid event", EventPath, http.MethodPost, "Bearer test-secret", `{}`, http.StatusBadRequest},
		{"trailing JSON", EventPath, http.MethodPost, "Bearer test-secret", `{} {}`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, bytes.NewBufferString(tt.body))
			req.Header.Set("Authorization", tt.auth)
			rec := httptest.NewRecorder()
			receiver.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestReceiverReportsQueueBackpressure(t *testing.T) {
	queue := NewQueue(1)
	if !queue.Enqueue(validEvent()) {
		t.Fatal("failed to fill queue")
	}
	receiver, err := NewReceiver("test-secret", queue)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(validEvent())
	req := httptest.NewRequest(http.MethodPost, EventPath, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-secret")
	rec := httptest.NewRecorder()
	receiver.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
	if queue.Dropped() != 1 {
		t.Fatalf("dropped = %d, want 1", queue.Dropped())
	}
}

func TestNewReceiverRequiresSecretAndQueue(t *testing.T) {
	if _, err := NewReceiver("", NewQueue(1)); err == nil {
		t.Fatal("expected empty token to be rejected")
	}
	if _, err := NewReceiver("secret", nil); err == nil {
		t.Fatal("expected nil queue to be rejected")
	}
}
