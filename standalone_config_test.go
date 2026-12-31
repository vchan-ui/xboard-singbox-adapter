package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const standaloneTestUUID = "123e4567-e89b-42d3-a456-426614174000"

func sampleStandaloneData() LocalStoreData {
	now := time.Now().UTC()
	return LocalStoreData{
		SchemaVersion: localStoreSchemaVersion,
		NextUserID: 3,
		Node: &LocalNodeConfig{
			ID: "local-test", Name: "Test node", Enabled: true,
			Protocol: "vless", Listen: "::", ListenPort: 443,
			Transport: "ws", TransportSettings: map[string]any{"path": "/edge", "headers": map[string]any{"Host": "edge.example.test"}},
			TLSMode: "tls", TLSSettings: map[string]any{
				"server_name": "edge.example.test",
				"certificate_path": "/etc/ssl/edge/fullchain.pem",
				"key_path": "/etc/ssl/edge/privkey.pem",
			},
		},
		Users: []LocalUser{
			{ID: 1, Name: "active", UUID: standaloneTestUUID, Enabled: true, CreatedAt: now, UpdatedAt: now},
			{ID: 2, Name: "disabled", UUID: "123e4567-e89b-42d3-a456-426614174001", Enabled: false, CreatedAt: now, UpdatedAt: now},
		},
	}
}

func TestGenerateStandaloneConfigVLESSWebSocketTLS(t *testing.T) {
	raw, err := GenerateStandaloneConfig(sampleStandaloneData(), "")
	if err != nil { t.Fatal(err) }
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil { t.Fatal(err) }
	inbounds := config["inbounds"].([]any)
	inbound := inbounds[0].(map[string]any)
	if inbound["type"] != "vless" || inbound["listen_port"] != float64(443) { t.Fatalf("unexpected inbound: %#v", inbound) }
	users := inbound["users"].([]any)
	if len(users) != 1 { t.Fatalf("expected only enabled users, got %d", len(users)) }
	user := users[0].(map[string]any)
	if user["uuid"] != standaloneTestUUID { t.Fatalf("wrong user credential: %#v", user) }
	transport := inbound["transport"].(map[string]any)
	if transport["type"] != "ws" || transport["path"] != "/edge" { t.Fatalf("unexpected transport: %#v", transport) }
	tls := inbound["tls"].(map[string]any)
	if tls["enabled"] != true || tls["certificate_path"] != "/etc/ssl/edge/fullchain.pem" { t.Fatalf("unexpected TLS: %#v", tls) }
}

func TestGenerateStandaloneConfigRejectsUnsupportedOrUnsafeCombinations(t *testing.T) {
	tests := []struct {
		name string
		mutate func(*LocalNodeConfig)
		want string
	}{
		{"disabled node", func(n *LocalNodeConfig) { n.Enabled = false }, "node is disabled"},
		{"unsupported modeled protocol", func(n *LocalNodeConfig) { n.Protocol = "hysteria2" }, "not yet implemented"},
		{"SOCKS websocket", func(n *LocalNodeConfig) { n.Protocol = "socks"; n.TLSMode = "none"; n.TLSSettings = nil }, "SOCKS transport must be TCP"},
		{"missing TLS paths", func(n *LocalNodeConfig) { n.TLSSettings = map[string]any{"server_name":"edge.example.test"} }, "absolute certificate_path/key_path"},
		{"Reality over websocket", func(n *LocalNodeConfig) { n.TLSMode = "reality"; n.TLSSettings = map[string]any{"private_key":"secret","server_name":"edge.example.test","handshake_server":"origin.example.test","handshake_port":443} }, "Reality is supported only with VLESS over TCP"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := sampleStandaloneData()
			tt.mutate(data.Node)
			_, err := GenerateStandaloneConfig(data, "")
			if err == nil || !strings.Contains(err.Error(), tt.want) { t.Fatalf("error=%v, want substring %q", err, tt.want) }
		})
	}
}

func TestGenerateStandaloneConfigRejectsInvalidAddressesAndSettings(t *testing.T) {
	tests := []struct {
		name string
		stats string
		mutate func(*LocalNodeConfig)
		want string
	}{
		{"non-IP listen", "", func(n *LocalNodeConfig) { n.Listen = "example.com" }, "listen must be an IP address"},
		{"non-loopback stats", "0.0.0.0:10085", func(n *LocalNodeConfig) {}, "stats address must be a loopback"},
		{"invalid WebSocket headers", "", func(n *LocalNodeConfig) { n.TransportSettings["headers"] = "not-an-object" }, "WebSocket headers must be a JSON object"},
		{"unknown transport option", "", func(n *LocalNodeConfig) { n.TransportSettings["early_data"] = 1 }, "unsupported field"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := sampleStandaloneData()
			tt.mutate(data.Node)
			_, err := GenerateStandaloneConfig(data, tt.stats)
			if err == nil || !strings.Contains(err.Error(), tt.want) { t.Fatalf("error=%v, want substring %q", err, tt.want) }
		})
	}
}

func TestStandalonePreviewRedactsCredentialsAndDoesNotApply(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if err != nil { t.Fatal(err) }
	if err := store.Replace(sampleStandaloneData()); err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled: false}, localStore: store}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	server := httptest.NewServer(mux)
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/local/config/preview")
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK { t.Fatalf("preview status=%d", resp.StatusCode) }
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil { t.Fatal(err) }
	if result["applied"] != false { t.Fatalf("preview must not apply config: %#v", result) }
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), standaloneTestUUID) || strings.Contains(string(encoded), "privkey.pem") == false {
		t.Fatalf("preview redaction or TLS path missing: %s", encoded)
	}
	if !strings.Contains(string(encoded), "[write-only]") { t.Fatalf("expected write-only credential marker: %s", encoded) }
}

func TestStandaloneValidationEndpointRequiresConfiguredCoreAndDoesNotApply(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if err != nil { t.Fatal(err) }
	if err := store.Replace(sampleStandaloneData()); err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled: false, SingBoxBin: filepath.Join(t.TempDir(), "missing-sing-box")}, localStore: store}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	server := httptest.NewServer(mux)
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/local/config/validate")
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity { t.Fatalf("validation status=%d, want 422", resp.StatusCode) }
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil { t.Fatal(err) }
	if result["valid"] != nil || result["applied"] != nil { t.Fatalf("failed validation must not claim success or apply: %#v", result) }
}

func TestStandaloneCapabilitiesReportOnlyGeneratedProtocols(t *testing.T) {
	server := newLocalAPITestServer(t, false)
	defer server.Close()
	resp, err := http.Get(server.URL + "/api/local/capabilities")
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil { t.Fatal(err) }
	protocols := result["implemented_protocols"].([]any)
	if len(protocols) != 4 { t.Fatalf("implemented protocols=%v", protocols) }
	if result["config_generation"] != true || result["config_validation"] != true || result["config_apply"] != true || result["config_rollback"] != true { t.Fatalf("unexpected capabilities: %#v", result) }
}
