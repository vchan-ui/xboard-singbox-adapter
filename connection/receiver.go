package connection

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

const (
	EventPath       = "/v1/events"
	maxEventBody    = 16 << 10
)

// Receiver exposes a loopback-only HTTP ingestion handler for a patched
// sing-box event producer. The caller must bind the returned handler only to
// loopback and provide a high-entropy token. It deliberately does not report
// events to Xboard; that requires a separately verified identity mapping.
type Receiver struct {
	token string
	queue *Queue
}

func NewReceiver(token string, queue *Queue) (*Receiver, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("connection event token is required")
	}
	if queue == nil {
		return nil, errors.New("connection event queue is required")
	}
	return &Receiver{token: token, queue: queue}, nil
}

func (r *Receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != EventPath {
		http.NotFound(w, req)
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	const prefix = "Bearer "
	auth := req.Header.Get("Authorization")
	if !strings.HasPrefix(auth, prefix) ||
		subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(auth, prefix)), []byte(r.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(io.LimitReader(req.Body, maxEventBody+1))
	if err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if len(body) > maxEventBody {
		http.Error(w, "event body too large", http.StatusRequestEntityTooLarge)
		return
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	var event Event
	if err := dec.Decode(&event); err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		http.Error(w, "request must contain exactly one JSON event", http.StatusBadRequest)
		return
	}
	if err := event.Validate(); err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	if !r.queue.Enqueue(event) {
		http.Error(w, "event queue full; retry later", http.StatusTooManyRequests)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
