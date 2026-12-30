package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestXboardRequestErrorRedactsServerToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("closed test server should not receive a request")
	}))
	baseURL := server.URL
	server.Close()

	const secret = "ci-super-secret-token"
	client := &XClient{
		cfg: Settings{BaseURL: baseURL, Token: secret, NodeID: "1", NodeType: "vless"},
		http: &http.Client{},
	}
	var response map[string]any
	err := client.get("config", &response)
	if err == nil {
		t.Fatal("expected connection error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("request error leaked server token: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected redaction marker in request error: %v", err)
	}
}
