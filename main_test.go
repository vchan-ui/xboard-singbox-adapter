package main

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/sagernet/sing-box/experimental/v2rayapi"
)

func testInbound(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("decode generated config: %v", err)
	}
	inbounds, ok := root["inbounds"].([]any)
	if !ok || len(inbounds) != 1 {
		t.Fatalf("expected one inbound, got %#v", root["inbounds"])
	}
	in, ok := inbounds[0].(map[string]any)
	if !ok {
		t.Fatalf("inbound has unexpected type: %T", inbounds[0])
	}
	return in
}

func buildForTest(t *testing.T, nodeType string, c ConfigResponse, users []User) map[string]any {
	t.Helper()
	a := &Adapter{cfg: Settings{NodeType: nodeType, StatsAddr: "127.0.0.1:10085", CertFile: "/cert/fullchain.pem", KeyFile: "/cert/privkey.pem"}}
	raw, err := a.buildConfig(c, users)
	if err != nil {
		t.Fatalf("buildConfig(%s): %v", nodeType, err)
	}
	return testInbound(t, raw)
}

func TestSupportedNodeTypes(t *testing.T) {
	for _, typ := range []string{"vless", "trojan", "hysteria", "socks", "shadowsocks", "vmess", "tuic", "anytls"} {
		if !supportedNodeType(typ) {
			t.Errorf("%s should be supported", typ)
		}
	}
	if supportedNodeType("http") {
		t.Fatal("http must not be enabled by this adapter")
	}
}

func TestBuildSOCKS5Inbound(t *testing.T) {
	in := buildForTest(t, "socks", ConfigResponse{ServerPort: 1080}, []User{{ID: 1, UUID: "user-uuid"}})
	if in["type"] != "socks" {
		t.Fatalf("unexpected inbound type: %v", in["type"])
	}
	users := in["users"].([]any)
	u := users[0].(map[string]any)
	if u["username"] != "user-uuid" || u["password"] != "user-uuid" {
		t.Fatalf("unexpected SOCKS5 credentials: %#v", u)
	}
}

func TestBuildShadowsocks2022Inbound(t *testing.T) {
	const uuid = "12345678-1234-1234-1234-123456789012"
	serverKey := "server-key-base64"
	in := buildForTest(t, "shadowsocks", ConfigResponse{
		ServerPort: 8388, Cipher: "2022-blake3-aes-128-gcm", ServerKey: serverKey,
	}, []User{{ID: 1, UUID: uuid}})
	if in["method"] != "2022-blake3-aes-128-gcm" || in["password"] != serverKey {
		t.Fatalf("unexpected Shadowsocks server credentials: %#v", in)
	}
	user := in["users"].([]any)[0].(map[string]any)
	want := base64.StdEncoding.EncodeToString([]byte(uuid[:16]))
	if user["name"] != uuid || user["password"] != want {
		t.Fatalf("unexpected Shadowsocks 2022 user: got %#v, want password %q", user, want)
	}
}

func TestBuildShadowsocksEmptyUsersUsesStableUnpublishedCredential(t *testing.T) {
	a := &Adapter{cfg: Settings{NodeType: "shadowsocks", Token: "test-server-secret", NodeID: "42"}}
	config := ConfigResponse{ServerPort: 8388, Cipher: "aes-128-gcm"}
	first, err := a.buildConfig(config, nil)
	if err != nil { t.Fatalf("empty Shadowsocks user snapshot rejected: %v", err) }
	second, err := a.buildConfig(config, nil)
	if err != nil { t.Fatalf("second empty snapshot rejected: %v", err) }
	var firstConfig, secondConfig map[string]any
	if err := json.Unmarshal(first, &firstConfig); err != nil { t.Fatal(err) }
	if err := json.Unmarshal(second, &secondConfig); err != nil { t.Fatal(err) }
	firstInbound := firstConfig["inbounds"].([]any)[0].(map[string]any)
	secondInbound := secondConfig["inbounds"].([]any)[0].(map[string]any)
	if firstInbound["password"] == "" || firstInbound["password"] != secondInbound["password"] {
		t.Fatalf("empty-user sentinel must be non-empty and stable: first=%v second=%v", firstInbound["password"], secondInbound["password"])
	}
	if len(firstInbound["users"].([]any)) != 0 {
		t.Fatalf("empty user snapshot retained users: %#v", firstInbound["users"])
	}
	if firstInbound["password"] == "test-server-secret" {
		t.Fatal("empty-user sentinel must not expose the Xboard server token")
	}
}

func TestBuildShadowsocksLegacyInbound(t *testing.T) {
	in := buildForTest(t, "shadowsocks", ConfigResponse{
		ServerPort: 8388, Cipher: "aes-128-gcm",
	}, []User{{ID: 1, UUID: "user-uuid"}})
	if in["method"] != "aes-128-gcm" || in["password"] != "user-uuid" {
		t.Fatalf("unexpected legacy Shadowsocks fields: %#v", in)
	}
	user := in["users"].([]any)[0].(map[string]any)
	if user["password"] != "user-uuid" {
		t.Fatalf("unexpected legacy Shadowsocks user: %#v", user)
	}
}

func TestBuildVMessInbound(t *testing.T) {
	in := buildForTest(t, "vmess", ConfigResponse{ServerPort: 443, TLS: 1, TLSSettings: map[string]any{"server_name": "vmess.example.test"}}, []User{{ID: 1, UUID: "user-uuid"}})
	if in["type"] != "vmess" || in["tls"] == nil {
		t.Fatalf("unexpected VMess inbound: %#v", in)
	}
	user := in["users"].([]any)[0].(map[string]any)
	if user["uuid"] != "user-uuid" {
		t.Fatalf("unexpected VMess user: %#v", user)
	}
}

func TestBuildTUICInbound(t *testing.T) {
	in := buildForTest(t, "tuic", ConfigResponse{
		ServerPort: 443, ServerName: "tuic.example.test", CongestionControl: "bbr",
	}, []User{{ID: 1, UUID: "user-uuid"}})
	if in["type"] != "tuic" || in["congestion_control"] != "bbr" || in["tls"] == nil {
		t.Fatalf("unexpected TUIC inbound: %#v", in)
	}
	user := in["users"].([]any)[0].(map[string]any)
	if user["uuid"] != "user-uuid" || user["password"] != "user-uuid" {
		t.Fatalf("unexpected TUIC user: %#v", user)
	}
}

func TestBuildAnyTLSInbound(t *testing.T) {
	in := buildForTest(t, "anytls", ConfigResponse{
		ServerPort: 443, ServerName: "anytls.example.test",
		PaddingScheme: json.RawMessage(`["stop=8","0=30-30"]`),
	}, []User{{ID: 1, UUID: "user-uuid"}})
	if in["type"] != "anytls" || in["tls"] == nil {
		t.Fatalf("unexpected AnyTLS inbound: %#v", in)
	}
	padding := in["padding_scheme"].([]any)
	if len(padding) != 2 || padding[0] != "stop=8" {
		t.Fatalf("unexpected AnyTLS padding: %#v", padding)
	}
	user := in["users"].([]any)[0].(map[string]any)
	if user["password"] != "user-uuid" {
		t.Fatalf("unexpected AnyTLS user: %#v", user)
	}
}

func TestBuildSOCKSRejectsTLS(t *testing.T) {
	a := &Adapter{cfg: Settings{NodeType: "socks"}}
	_, err := a.buildConfig(ConfigResponse{ServerPort: 1080, TLS: 1}, []User{{UUID: "user-uuid"}})
	if err == nil {
		t.Fatal("expected SOCKS TLS configuration to be rejected")
	}
}

func TestBuildRejectsUnsupportedTCPHeader(t *testing.T) {
	a := &Adapter{cfg: Settings{NodeType: "vmess"}}
	_, err := a.buildConfig(ConfigResponse{
		ServerPort: 443,
		Network: "tcp",
		NetworkSettings: map[string]any{
			"header": map[string]any{"type": "http"},
		},
	}, []User{{UUID: "user-uuid"}})
	if err == nil {
		t.Fatal("expected unsupported TCP HTTP header to be rejected")
	}
}

func TestBuildAlivePayloadMapsUUIDsToXboardIDs(t *testing.T) {
	users := []User{
		{ID: 21, UUID: "user-a", DeviceLimit: 2},
		{ID: 22, UUID: "user-b", DeviceLimit: 1},
		{ID: 0, UUID: "invalid-id"},
	}
	stats := []*v2rayapi.Stat{
		{Name: "online>>>user-a>>>ip>>>203.0.113.8", Value: 1},
		{Name: "online>>>user-a>>>ip>>>203.0.113.2", Value: 1},
		{Name: "online>>>user-a>>>ip>>>203.0.113.8", Value: 1},
		{Name: "online>>>user-b>>>ip>>>2001:db8::1", Value: 1},
		{Name: "online>>>unknown>>>ip>>>203.0.113.9", Value: 1},
		{Name: "malformed", Value: 1},
	}
	got := buildAlivePayload(users, stats)
	want := map[string][]string{
		"21": {"203.0.113.2", "203.0.113.8"},
		"22": {"2001:db8::1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildAlivePayload() = %#v, want %#v", got, want)
	}
}

func TestBuildAlivePayloadClearsDisconnectedKnownUsers(t *testing.T) {
	got := buildAlivePayload([]User{{ID: 7, UUID: "offline-user"}}, nil)
	want := map[string][]string{"7": {}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildAlivePayload() = %#v, want %#v", got, want)
	}
}

func TestLoadSettingsStandaloneWithoutXboardCredentials(t *testing.T) {
	t.Setenv("XBOARD_ENABLED", "false")
	t.Setenv("XBOARD_BASE_URL", "")
	t.Setenv("XBOARD_SERVER_TOKEN", "")
	t.Setenv("XBOARD_NODE_ID", "")
	t.Setenv("XBOARD_NODE_TYPE", "")
	t.Setenv("XBOARD_WS_URL", "")
	t.Setenv("XBOARD_WS_TOKEN", "")
	t.Setenv("SINGBOX_STATS_ADDR", "127.0.0.1:10085")

	cfg, err := loadSettings()
	if err != nil {
		t.Fatalf("standalone settings should load without Xboard credentials: %v", err)
	}
	if cfg.XboardEnabled {
		t.Fatal("Xboard integration must be disabled")
	}
}

func TestLoadSettingsXboardModeStillRequiresCredentials(t *testing.T) {
	t.Setenv("XBOARD_ENABLED", "true")
	t.Setenv("XBOARD_BASE_URL", "")
	t.Setenv("XBOARD_SERVER_TOKEN", "")
	t.Setenv("XBOARD_NODE_ID", "")
	t.Setenv("XBOARD_NODE_TYPE", "")
	t.Setenv("SINGBOX_STATS_ADDR", "127.0.0.1:10085")

	if _, err := loadSettings(); err == nil {
		t.Fatal("Xboard mode must continue requiring panel credentials")
	}
}
