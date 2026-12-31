package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStandaloneCoreStatusReportsOnlyManagedChild(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled:false}, localStore:store}
	stopped := a.standaloneCoreStatus()
	if stopped["running"] != false || stopped["managed"] != true { t.Fatalf("unexpected stopped status: %#v", stopped) }

	cmd := &exec.Cmd{Process: &os.Process{Pid: 4242}}
	a.mu.Lock()
	a.child = cmd
	a.mu.Unlock()
	running := a.standaloneCoreStatus()
	if running["running"] != true || running["pid"] != 4242 { t.Fatalf("managed child missing from status: %#v", running) }
}

func TestStandaloneCoreLifecycleAPIRequiresConfirmationAndRejectsXboard(t *testing.T) {
	server := newLocalAPITestServer(t, false)
	defer server.Close()
	for _, operation := range []string{"start", "stop", "restart"} {
		req, err := http.NewRequest(http.MethodPost, server.URL+"/api/local/core/"+operation, strings.NewReader(`{"confirm":false}`))
		if err != nil { t.Fatal(err) }
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil { t.Fatal(err) }
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnprocessableEntity { t.Errorf("%s status=%d, want 422", operation, resp.StatusCode) }
	}
	status, err := http.Get(server.URL+"/api/local/core/status")
	if err != nil { t.Fatal(err) }
	var body map[string]any
	if err := json.NewDecoder(status.Body).Decode(&body); err != nil { t.Fatal(err) }
	status.Body.Close()
	if body["managed"] != true || body["running"] != false { t.Fatalf("unexpected status response: %#v", body) }

	xboard := newLocalAPITestServer(t, true)
	defer xboard.Close()
	for _, path := range []string{"/api/local/core/status", "/api/local/core/start", "/api/local/core/stop", "/api/local/core/restart"} {
		method := http.MethodGet
		payload := ""
		if strings.HasSuffix(path, "/start") || strings.HasSuffix(path, "/stop") || strings.HasSuffix(path, "/restart") { method = http.MethodPost; payload = `{"confirm":true}` }
		req, _ := http.NewRequest(method, xboard.URL+path, strings.NewReader(payload))
		if payload != "" { req.Header.Set("Content-Type", "application/json") }
		resp, err := http.DefaultClient.Do(req)
		if err != nil { t.Fatal(err) }
		resp.Body.Close()
		if resp.StatusCode != http.StatusConflict { t.Errorf("%s status=%d, want 409", path, resp.StatusCode) }
	}
}
