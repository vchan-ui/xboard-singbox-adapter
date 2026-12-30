package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"testing"
)

func TestNormalizeDeviceSnapshotDeduplicatesAndSorts(t *testing.T) {
	got := normalizeDeviceSnapshot(map[string][]string{
		"12": {"203.0.113.2:443", "203.0.113.2", "[2001:db8::1]:8443", "2001:db8::1"},
	})
	want := map[string][]string{"12": {"2001:db8::1", "203.0.113.2"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeDeviceSnapshot() = %#v, want %#v", got, want)
	}
}

func TestNormalizeDeviceSnapshotPreservesEmptyUsers(t *testing.T) {
	got := normalizeDeviceSnapshot(map[string][]string{"7": {}})
	if ips, ok := got["7"]; !ok || len(ips) != 0 {
		t.Fatalf("empty user entry was not preserved: %#v", got)
	}
}

func TestXboardWSEndpointAddsNodeCredentials(t *testing.T) {
	client := XboardWSClient{URL: "wss://panel.example.test:8443/ws?tenant=main", Token: "secret", NodeID: 42}
	got, err := client.endpoint()
	if err != nil { t.Fatal(err) }
	if got != "wss://panel.example.test:8443/ws?node_id=42&tenant=main&token=secret" {
		t.Fatalf("unexpected endpoint: %s", got)
	}
}

func TestXboardWebSocketSessionAuthSyncReportAndPong(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	reportReceived := make(chan map[string][]string, 1)
	pongReceived := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "ws-secret" || r.URL.Query().Get("node_id") != "9" {
			t.Errorf("unexpected websocket auth query: %s", r.URL.RawQuery)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil { return }
		defer conn.Close()
		_ = conn.WriteJSON(map[string]any{"event": "auth.success", "data": map[string]any{"node_id": 9}})
		for i := 0; i < 2; i++ {
			_, raw, err := conn.ReadMessage()
			if err != nil { return }
			var msg struct {
				Event string `json:"event"`
				Data map[string][]string `json:"data"`
			}
			if err := json.Unmarshal(raw, &msg); err != nil { t.Errorf("decode client message: %v", err); return }
			switch msg.Event {
			case "request.devices":
			case "report.devices":
				reportReceived <- msg.Data
			default:
				t.Errorf("unexpected client event %q", msg.Event)
				return
			}
		}
		_ = conn.WriteJSON(map[string]any{"event": "sync.devices", "data": map[string]any{"users": map[string][]string{"9": {"203.0.113.9"}}}})
		_ = conn.WriteJSON(map[string]any{"event": "ping"})
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil { return }
		var pong struct { Event string `json:"event"` }
		if json.Unmarshal(raw, &pong) == nil && pong.Event == "pong" {
			pongReceived <- struct{}{}
			// Keep the authenticated session open until the client cancels it;
			// this makes the connected/disconnected callback ordering deterministic.
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			_, _, _ = conn.ReadMessage()
		}
	}))
	defer server.Close()

	snapshotReceived := make(chan map[string][]string, 1)
	stateChanges := make(chan bool, 2)
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	client := &XboardWSClient{
		URL: wsURL, Token: "ws-secret", NodeID: 9,
		Report: func(context.Context) (map[string][]string, error) {
			return map[string][]string{"9": {"192.0.2.9"}}, nil
		},
		OnDevices: func(snapshot map[string][]string) { snapshotReceived <- snapshot },
		OnState: func(connected bool) { stateChanges <- connected },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Run(ctx)

	select {
	case report := <-reportReceived:
		if !reflect.DeepEqual(report, map[string][]string{"9": {"192.0.2.9"}}) {
			t.Fatalf("unexpected report payload: %#v", report)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for report.devices")
	}
	select {
	case snapshot := <-snapshotReceived:
		if !reflect.DeepEqual(snapshot, map[string][]string{"9": {"203.0.113.9"}}) {
			t.Fatalf("unexpected global snapshot: %#v", snapshot)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for sync.devices")
	}
	select {
	case <-pongReceived:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pong")
	}
	select {
	case connected := <-stateChanges:
		if !connected {
			t.Fatal("expected authenticated WebSocket state")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for authenticated state callback")
	}
	cancel()
	select {
	case connected := <-stateChanges:
		if connected {
			t.Fatal("expected disconnected WebSocket state after cancellation")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for disconnected state callback")
	}
}

func TestDecodeDeviceSnapshotAcceptsEmptyPHPArray(t *testing.T) {
	got, err := decodeDeviceSnapshot([]byte("[]"))
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("empty PHP array should become an empty snapshot map, got %#v", got)
	}
}

func TestDecodeDeviceSnapshotRejectsMissingSnapshot(t *testing.T) {
	if _, err := decodeDeviceSnapshot(nil); err == nil {
		t.Fatal("missing snapshot should not clear the existing state")
	}
}
