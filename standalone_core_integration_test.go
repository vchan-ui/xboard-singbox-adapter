package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This test starts the exact pinned sing-box binary built by CI. It exercises
// the adapter's protobuf/gRPC client against the Core's registered RPC methods,
// including the callbacks wired by box.New (not a mocked gRPC server).
func TestStandaloneCorePolicyRPCIntegration(t *testing.T) {
	binary := os.Getenv("SINGBOX_BIN")
	if binary == "" {
		t.Skip("SINGBOX_BIN is not set; CI runs this against the pinned Core binary")
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("SINGBOX_BIN is not available: %v", err)
	}

	inboundPort := reserveStandaloneTCPPort(t)
	statsPort := reserveStandaloneTCPPort(t)
	statsAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(statsPort))
	user := LocalUser{
		ID: 1, Name: "core-rpc", UUID: "123e4567-e89b-42d3-a456-426614174000",
		Enabled: true, SpeedLimit: 12, DeviceLimit: 2,
	}
	data := LocalStoreData{
		SchemaVersion: localStoreSchemaVersion,
		NextUserID: 2,
		Node: &LocalNodeConfig{
			ID: "core-rpc-test", Name: "Core RPC test", Enabled: true,
			Protocol: "vless", Listen: "127.0.0.1", ListenPort: inboundPort,
			Transport: "tcp", TLSMode: "none",
		},
		Users: []LocalUser{user},
	}
	config, err := GenerateStandaloneConfig(data, statsAddr)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "sing-box.json")
	if err := os.WriteFile(configPath, config, 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "run", "-c", configPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start pinned sing-box Core: %v", err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()

	users := []User{{ID: user.ID, UUID: user.UUID, SpeedLimit: user.SpeedLimit, DeviceLimit: user.DeviceLimit}}
	deadline := time.Now().Add(15 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		probeCtx, probeCancel := context.WithTimeout(context.Background(), time.Second)
		_, lastErr = queryStandaloneTraffic(probeCtx, statsAddr)
		probeCancel()
		if lastErr == nil {
			break
		}
		select {
		case <-time.After(100 * time.Millisecond):
		}
	}
	if lastErr != nil {
		t.Fatalf("pinned Core StatsService did not become ready: %v", lastErr)
	}

	queryCtx, queryCancel := context.WithTimeout(context.Background(), 3*time.Second)
	online, err := queryStandaloneOnlineIPs(queryCtx, statsAddr, users)
	queryCancel()
	if err != nil {
		t.Fatalf("QueryOnlineIPs against pinned Core: %v", err)
	}
	if _, ok := online["1"]; !ok {
		t.Fatalf("online snapshot did not preserve empty local user: %#v", online)
	}

	adapter := &Adapter{cfg: Settings{StatsAddr: statsAddr}}
	if err := adapter.pushStandaloneUserPolicies(users, online, true); err != nil {
		t.Fatalf("Core rejected speed/device policy synchronization: %v", err)
	}

	// Exercise the fallback RPC independently as well; it updates the Core's
	// per-user device limits without pretending a fresh IP snapshot exists.
	if err := adapter.pushStandaloneUserPolicies(users, nil, false); err != nil {
		t.Fatalf("Core rejected speed/device limit fallback synchronization: %v", err)
	}

	// Verify the Stats RPC remains queryable after the policy updates.
	verifyCtx, verifyCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer verifyCancel()
	if _, err := queryStandaloneTraffic(verifyCtx, statsAddr); err != nil {
		t.Fatalf("QueryStats after policy RPC updates: %v", err)
	}
	t.Logf("pinned Core accepted QueryStats, QueryOnlineIPs, SyncUserSpeedLimits, SyncDeviceState and SyncDeviceLimits on %s", statsAddr)
}

func reserveStandaloneTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}


// TestStandaloneCoreClientTrafficPolicies drives authenticated client traffic
// through two real sing-box client processes into the pinned Core. The clients
// bind distinct loopback source addresses so the device admission check sees
// two distinct devices, rather than two sockets from one IP.
func TestStandaloneCoreClientTrafficPolicies(t *testing.T) {
	binary := os.Getenv("SINGBOX_BIN")
	if binary == "" { t.Skip("SINGBOX_BIN is not set; CI runs this against the pinned Core binary") }
	if _, err := os.Stat(binary); err != nil { t.Fatalf("SINGBOX_BIN unavailable: %v", err) }

	const userUUID = "123e4567-e89b-42d3-a456-426614174000"
	inboundPort := reserveStandaloneTCPPort(t)
	statsPort := reserveStandaloneTCPPort(t)
	statsAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(statsPort))
	payload := bytes.Repeat([]byte("xboard-singbox-policy-test-"), 24*1024)
	holdStarted := make(chan struct{}, 1)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download":
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		case "/upload":
			count, _ := io.Copy(io.Discard, r.Body)
			_, _ = fmt.Fprintf(w, "%d", count)
		case "/hold":
			select { case holdStarted <- struct{}{}: default: }
			<-r.Context().Done()
		case "/ping":
			_, _ = io.WriteString(w, "ok")
		default:
			http.NotFound(w, r)
		}
	}))
	defer httpServer.Close()
	targetPort := httpServer.Listener.Addr().(*net.TCPAddr).Port

	data := LocalStoreData{
		SchemaVersion: localStoreSchemaVersion, NextUserID: 2,
		Node: &LocalNodeConfig{ID:"client-policy-test", Name:"Client policy test", Enabled:true, Protocol:"vless", Listen:"127.0.0.1", ListenPort:inboundPort, Transport:"tcp", TLSMode:"none"},
		Users: []LocalUser{{ID:1, Name:"client-policy", UUID:userUUID, Enabled:true, SpeedLimit:1, DeviceLimit:1}},
	}
	serverConfig, err := GenerateStandaloneConfig(data, statsAddr)
	if err != nil { t.Fatal(err) }
	serverPath := filepath.Join(t.TempDir(), "server.json")
	if err := os.WriteFile(serverPath, serverConfig, 0600); err != nil { t.Fatal(err) }
	serverCmd := startStandaloneTestCore(t, binary, serverPath)
	defer stopStandaloneTestCore(serverCmd)
	waitStandaloneStatsService(t, statsAddr)

	store, err := openLocalStore(filepath.Join(t.TempDir(), "client-policy-usage.json"))
	if err != nil { t.Fatal(err) }
	if err := store.Update(func(data *LocalStoreData) error {
		data.Users = []LocalUser{{ID:1, Name:"client-policy", UUID:userUUID, Enabled:true, SpeedLimit:1, DeviceLimit:1}}
		data.NextUserID = 2
		return nil
	}); err != nil { t.Fatal(err) }
	adapter := &Adapter{cfg: Settings{XboardEnabled:false, StatsAddr:statsAddr}, localStore:store, child:serverCmd}
	users := []User{{ID:1, UUID:userUUID, SpeedLimit:1, DeviceLimit:1}}
	online, err := queryStandaloneOnlineIPs(context.Background(), statsAddr, users)
	if err != nil { t.Fatalf("initial QueryOnlineIPs: %v", err) }
	if err := adapter.pushStandaloneUserPolicies(users, online, true); err != nil {
		t.Fatalf("apply real Core speed/device policies: %v", err)
	}

	clientA, socksA := startStandaloneVLESSClient(t, binary, userUUID, inboundPort, "127.0.0.2")
	defer stopStandaloneTestCore(clientA)
	clientB, socksB := startStandaloneVLESSClient(t, binary, userUUID, inboundPort, "127.0.0.3")
	defer stopStandaloneTestCore(clientB)

	// Download direction: a 1 Mbps policy must materially slow a 650+ KiB
	// transfer after the Core's bounded initial burst.
	downloadURL := fmt.Sprintf("http://127.0.0.1:%d/download", targetPort)
	started := time.Now()
	if output, err := exec.Command("curl", "--fail", "--silent", "--show-error", "--max-time", "20", "--socks5-hostname", socksA, downloadURL, "-o", os.DevNull).CombinedOutput(); err != nil {
		t.Fatalf("download through authenticated VLESS client: %v: %s", err, output)
	}
	downloadElapsed := time.Since(started)
	if downloadElapsed < 2*time.Second {
		t.Fatalf("download was not rate limited: %d bytes completed in %s (expected >= 2s)", len(payload), downloadElapsed)
	}

	// Upload direction: send the same payload and verify the opposite traffic
	// direction is also shaped by the per-user limiter.
	uploadPath := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(uploadPath, payload, 0600); err != nil { t.Fatal(err) }
	uploadURL := fmt.Sprintf("http://127.0.0.1:%d/upload", targetPort)
	started = time.Now()
	if output, err := exec.Command("curl", "--fail", "--silent", "--show-error", "--max-time", "20", "--socks5-hostname", socksA, "--data-binary", "@"+uploadPath, uploadURL, "-o", os.DevNull).CombinedOutput(); err != nil {
		t.Fatalf("upload through authenticated VLESS client: %v: %s", err, output)
	}
	uploadElapsed := time.Since(started)
	if uploadElapsed < 2*time.Second {
		t.Fatalf("upload was not rate limited: %d bytes completed in %s (expected >= 2s)", len(payload), uploadElapsed)
	}

	// Hold one connection open from source IP .2, then verify the live Core
	// reports that IP and rejects a second unique IP (.3) at a one-device cap.
	holdURL := fmt.Sprintf("http://127.0.0.1:%d/hold", targetPort)
	holdCmd := exec.Command("curl", "--silent", "--show-error", "--max-time", "12", "--socks5-hostname", socksA, holdURL, "-o", os.DevNull)
	if err := holdCmd.Start(); err != nil { t.Fatal(err) }
	defer func() { if holdCmd.Process != nil { _ = holdCmd.Process.Kill(); _ = holdCmd.Wait() } }()
	select {
	case <-holdStarted:
	case <-time.After(5*time.Second):
		t.Fatal("first client did not establish the held VLESS connection")
	}

	queryCtx, queryCancel := context.WithTimeout(context.Background(), 3*time.Second)
	liveIPs, err := queryStandaloneOnlineIPs(queryCtx, statsAddr, users)
	queryCancel()
	if err != nil { t.Fatalf("QueryOnlineIPs during live client session: %v", err) }
	foundFirstIP := false
	for _, ip := range liveIPs["1"] { if ip == "127.0.0.2" { foundFirstIP = true } }
	if !foundFirstIP { t.Fatalf("Core online IP snapshot did not contain first client IP: %#v", liveIPs) }

	pingURL := fmt.Sprintf("http://127.0.0.1:%d/ping", targetPort)
	output, secondErr := exec.Command("curl", "--fail", "--silent", "--show-error", "--max-time", "5", "--socks5-hostname", socksB, pingURL, "-o", os.DevNull).CombinedOutput()
	if secondErr == nil {
		t.Fatalf("second unique device unexpectedly connected despite device_limit=1: %s", output)
	}

	// Confirm real authenticated traffic reached the Core's per-user counters.
	statsCtx, statsCancel := context.WithTimeout(context.Background(), 3*time.Second)
	counters, err := queryStandaloneTraffic(statsCtx, statsAddr)
	statsCancel()
	if err != nil { t.Fatalf("query real traffic counters: %v", err) }
	usage, ok := counters[userUUID]
	if !ok || usage.Up <= 0 || usage.Down <= 0 {
		t.Fatalf("Core user traffic counters were not populated: %#v", counters)
	}
	// Run the same worker policy-sync path used in production so the API
	// status reflects a real successful Core policy synchronization, not a
	// test-only status fixture.
	if err := adapter.syncStandalonePolicies(context.Background()); err != nil {
		t.Fatalf("sync real Core user policies and account traffic: %v", err)
	}
	usageMux := http.NewServeMux()
	registerLocalAPI(usageMux, adapter)
	usageRequest := httptest.NewRequest(http.MethodGet, "/api/local/usage", nil)
	usageResponse := httptest.NewRecorder()
	usageMux.ServeHTTP(usageResponse, usageRequest)
	if usageResponse.Code != http.StatusOK {
		t.Fatalf("live usage API status=%d body=%s", usageResponse.Code, usageResponse.Body.String())
	}
	var apiUsage struct {
		Users []struct {
			User LocalUser `json:"user"`
			OnlineIPs []string `json:"online_ips"`
		} `json:"users"`
		CoreRunning bool `json:"core_running"`
		PolicyApplyPending bool `json:"policy_apply_pending"`
		PolicySyncUpdatedAt time.Time `json:"policy_sync_updated_at"`
		PolicySyncError string `json:"policy_sync_error"`
		OnlineError string `json:"online_error"`
	}
	if err := json.NewDecoder(usageResponse.Body).Decode(&apiUsage); err != nil { t.Fatal(err) }
	if !apiUsage.CoreRunning || len(apiUsage.Users) != 1 { t.Fatalf("live usage API state mismatch: %#v", apiUsage) }
	if apiUsage.PolicyApplyPending || apiUsage.PolicySyncUpdatedAt.IsZero() || apiUsage.PolicySyncError != "" || apiUsage.OnlineError != "" {
		t.Fatalf("usage API did not expose successful live policy sync state: pending=%v synced_at=%s sync_error=%q online_error=%q", apiUsage.PolicyApplyPending, apiUsage.PolicySyncUpdatedAt, apiUsage.PolicySyncError, apiUsage.OnlineError)
	}
	apiUser := apiUsage.Users[0].User
	if apiUser.UUID != "" || apiUser.UploadBytes <= 0 || apiUser.DownloadBytes <= 0 {
		t.Fatalf("live usage API did not expose safe persisted traffic totals: %#v", apiUser)
	}
	apiHasLiveIP := false
	for _, ip := range apiUsage.Users[0].OnlineIPs { if ip == "127.0.0.2" { apiHasLiveIP = true } }
	if !apiHasLiveIP { t.Fatalf("live usage API did not expose Core online IP snapshot: %#v", apiUsage.Users[0].OnlineIPs) }
	t.Logf("real client policy checks passed: upload=%s download=%s counters=%+v online_ips=%v; API totals=%d/%d; second unique IP rejected", uploadElapsed, downloadElapsed, usage, apiUsage.Users[0].OnlineIPs, apiUser.UploadBytes, apiUser.DownloadBytes)
}

func startStandaloneTestCore(t *testing.T, binary, configPath string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(binary, "run", "-c", configPath)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil { t.Fatalf("start sing-box Core: %v", err) }
	// Keep a bounded startup diagnostic available if readiness times out.
	_ = output
	return cmd
}

func stopStandaloneTestCore(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil { return }
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

func waitStandaloneStatsService(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(15*time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, lastErr = queryStandaloneTraffic(ctx, addr)
		cancel()
		if lastErr == nil { return }
		time.Sleep(100*time.Millisecond)
	}
	t.Fatalf("pinned Core StatsService did not become ready: %v", lastErr)
}

func startStandaloneVLESSClient(t *testing.T, binary, uuid string, serverPort int, sourceIP string) (*exec.Cmd, string) {
	t.Helper()
	socksPort := reserveStandaloneTCPPort(t)
	config := map[string]any{
		"log": map[string]any{"level":"error"},
		"inbounds": []any{map[string]any{"type":"socks","tag":"socks-in","listen":"127.0.0.1","listen_port":socksPort}},
		"outbounds": []any{
			map[string]any{"type":"vless","tag":"proxy","server":"127.0.0.1","server_port":serverPort,"uuid":uuid,"inet4_bind_address":sourceIP},
			map[string]any{"type":"direct","tag":"direct"},
		},
		"route": map[string]any{"final":"proxy"},
	}
	raw, err := json.Marshal(config)
	if err != nil { t.Fatal(err) }
	path := filepath.Join(t.TempDir(), "client-"+sourceIP+".json")
	if err := os.WriteFile(path, raw, 0600); err != nil { t.Fatal(err) }
	if output, err := exec.Command(binary, "check", "-c", path).CombinedOutput(); err != nil {
		t.Fatalf("validate VLESS client config for %s: %v: %s", sourceIP, err, output)
	}
	cmd := startStandaloneTestCore(t, binary, path)
	waitStandaloneTCP(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort)))
	return cmd, net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort))
}

func waitStandaloneTCP(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(10*time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil { _ = conn.Close(); return }
		time.Sleep(50*time.Millisecond)
	}
	t.Fatalf("TCP listener %s did not become ready", addr)
}


// TestStandaloneCoreConfigLifecycle uses the pinned real Core binary to exercise
// adapter-managed start, config replacement, process restart and rollback.
func TestStandaloneCoreConfigLifecycle(t *testing.T) {
	binary := os.Getenv("SINGBOX_BIN")
	if binary == "" { t.Skip("SINGBOX_BIN is not set; CI runs this against the pinned Core binary") }
	if _, err := os.Stat(binary); err != nil { t.Fatalf("SINGBOX_BIN unavailable: %v", err) }

	initialPort := reserveStandaloneTCPPort(t)
	replacementPort := reserveStandaloneTCPPort(t)
	statsAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(reserveStandaloneTCPPort(t)))
	store, err := openLocalStore(filepath.Join(t.TempDir(), "lifecycle-store.json"))
	if err != nil { t.Fatal(err) }
	user := LocalUser{ID:1, Name:"lifecycle-user", UUID:"123e4567-e89b-42d3-a456-426614174000", Enabled:true}
	if err := store.Update(func(data *LocalStoreData) error {
		data.Node = &LocalNodeConfig{ID:"lifecycle-node", Name:"Lifecycle test", Enabled:true, Protocol:"vless", Listen:"127.0.0.1", ListenPort:initialPort, Transport:"tcp", TLSMode:"none"}
		data.Users = []LocalUser{user}
		data.NextUserID = 2
		return nil
	}); err != nil { t.Fatal(err) }

	configPath := filepath.Join(t.TempDir(), "active-sing-box.json")
	adapter := &Adapter{cfg:Settings{XboardEnabled:false, SingBoxBin:binary, ConfigPath:configPath, StatsAddr:statsAddr}, localStore:store}
	defer func() { _ = adapter.stopManagedSingBox() }()

	applied, err := adapter.applyStandaloneConfig()
	if err != nil { t.Fatalf("first real Core config apply/start: %v", err) }
	if !applied || !adapter.isSingBoxRunning() { t.Fatal("first apply did not start the managed Core") }
	waitStandaloneStatsService(t, statsAddr)
	assertStandaloneConfigListenPort(t, configPath, initialPort)

	if err := store.Update(func(data *LocalStoreData) error {
		data.Node.ListenPort = replacementPort
		return nil
	}); err != nil { t.Fatal(err) }
	applied, err = adapter.applyStandaloneConfig()
	if err != nil { t.Fatalf("replace config and restart real Core: %v", err) }
	if !applied || !adapter.isSingBoxRunning() { t.Fatal("replacement apply did not leave the managed Core running") }
	waitStandaloneStatsService(t, statsAddr)
	assertStandaloneConfigListenPort(t, configPath, replacementPort)
	assertStandaloneConfigListenPort(t, configPath+".backup", initialPort)

	// A valid config that cannot bind its port must not displace the active
	// Core. The transaction should restore the previous files and process.
	blockedListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	blockedPort := blockedListener.Addr().(*net.TCPAddr).Port
	if err := store.Update(func(data *LocalStoreData) error {
		data.Node.ListenPort = blockedPort
		return nil
	}); err != nil { _ = blockedListener.Close(); t.Fatal(err) }
	if _, err := adapter.applyStandaloneConfig(); err == nil {
		_ = blockedListener.Close()
		t.Fatal("apply unexpectedly succeeded while the candidate port was occupied")
	}
	_ = blockedListener.Close()
	if !adapter.isSingBoxRunning() { t.Fatal("previous Core was not restored after failed apply") }
	waitStandaloneStatsService(t, statsAddr)
	assertStandaloneConfigListenPort(t, configPath, replacementPort)
	assertStandaloneConfigListenPort(t, configPath+".backup", initialPort)

	// Likewise, if the saved rollback config cannot bind, rollback must
	// preserve the replacement config and bring its Core back.
	rollbackBlocker, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(initialPort)))
	if err != nil { t.Fatalf("reserve original port to force rollback activation failure: %v", err) }
	if err := adapter.rollbackStandaloneConfig(); err == nil {
		_ = rollbackBlocker.Close()
		t.Fatal("rollback unexpectedly succeeded while the saved config port was occupied")
	}
	_ = rollbackBlocker.Close()
	if !adapter.isSingBoxRunning() { t.Fatal("replacement Core was not restored after failed rollback") }
	waitStandaloneStatsService(t, statsAddr)
	assertStandaloneConfigListenPort(t, configPath, replacementPort)
	assertStandaloneConfigListenPort(t, configPath+".backup", initialPort)

	if err := adapter.rollbackStandaloneConfig(); err != nil { t.Fatalf("rollback real Core config: %v", err) }
	if !adapter.isSingBoxRunning() { t.Fatal("Core was not running after rollback") }
	waitStandaloneStatsService(t, statsAddr)
	assertStandaloneConfigListenPort(t, configPath, initialPort)
	assertStandaloneConfigListenPort(t, configPath+".backup", replacementPort)
	t.Logf("real Core lifecycle passed: initial port %d -> replacement %d -> rollback %d; managed process running", initialPort, replacementPort, initialPort)
}

func mustReadStandaloneConfig(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil { t.Fatalf("read config %s: %v", path, err) }
	return raw
}

func assertStandaloneConfigListenPort(t *testing.T, path string, want int) {
	t.Helper()
	var config struct { Inbounds []struct { ListenPort int `json:"listen_port"` } `json:"inbounds"` }
	if err := json.Unmarshal(mustReadStandaloneConfig(t, path), &config); err != nil { t.Fatalf("decode config %s: %v", path, err) }
	if len(config.Inbounds) != 1 || config.Inbounds[0].ListenPort != want {
		t.Fatalf("config %s listen port = %#v, want %d", path, config.Inbounds, want)
	}
}


// TestStandaloneCoreAutomaticRecovery exercises an unexpected real Core
// process exit and verifies that explicit manual stops and disabled nodes are
// never undone by the background recovery mechanism.
func TestStandaloneCoreAutomaticRecovery(t *testing.T) {
	binary := os.Getenv("SINGBOX_BIN")
	if binary == "" { t.Skip("SINGBOX_BIN is not set; CI runs this against the pinned Core binary") }
	if _, err := os.Stat(binary); err != nil { t.Fatalf("SINGBOX_BIN unavailable: %v", err) }

	newAdapter := func(t *testing.T, nodeEnabled bool) (*Adapter, string) {
		t.Helper()
		listenPort := reserveStandaloneTCPPort(t)
		statsAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(reserveStandaloneTCPPort(t)))
		store, err := openLocalStore(filepath.Join(t.TempDir(), "recovery-store.json"))
		if err != nil { t.Fatal(err) }
		if err := store.Update(func(data *LocalStoreData) error {
			data.Node = &LocalNodeConfig{ID:"recovery-node", Name:"Recovery test", Enabled:nodeEnabled, Protocol:"vless", Listen:"127.0.0.1", ListenPort:listenPort, Transport:"tcp", TLSMode:"none"}
			data.Users = []LocalUser{{ID:1, Name:"recovery-user", UUID:"123e4567-e89b-42d3-a456-426614174000", Enabled:true}}
			data.NextUserID = 2
			return nil
		}); err != nil { t.Fatal(err) }
		configPath := filepath.Join(t.TempDir(), "active.json")
		a := &Adapter{cfg:Settings{SingBoxBin:binary, ConfigPath:configPath, StatsAddr:statsAddr}, localStore:store}
		return a, statsAddr
	}

	t.Run("unexpected process exit is recovered", func(t *testing.T) {
		adapter, statsAddr := newAdapter(t, true)
		defer func() { _ = adapter.stopManagedSingBox() }()
		if _, err := adapter.applyStandaloneConfig(); err != nil { t.Fatalf("initial apply: %v", err) }
		waitStandaloneStatsService(t, statsAddr)
		adapter.mu.Lock()
		child := adapter.child
		adapter.mu.Unlock()
		if child == nil || child.Process == nil { t.Fatal("managed Core process missing before forced exit") }
		if err := child.Process.Kill(); err != nil { t.Fatalf("kill managed Core to simulate crash: %v", err) }
		deadline := time.Now().Add(5*time.Second)
		for adapter.isSingBoxRunning() && time.Now().Before(deadline) { time.Sleep(25*time.Millisecond) }
		if adapter.isSingBoxRunning() { t.Fatal("managed Core did not exit after forced termination") }
		if err := adapter.ensureStandaloneCoreRunning(time.Now().UTC()); err != nil { t.Fatalf("automatic recovery: %v", err) }
		if !adapter.isSingBoxRunning() { t.Fatal("automatic recovery did not start a new Core process") }
		waitStandaloneStatsService(t, statsAddr)
	})

	t.Run("manual stop is respected", func(t *testing.T) {
		adapter, statsAddr := newAdapter(t, true)
		defer func() { _ = adapter.stopManagedSingBox() }()
		if _, err := adapter.applyStandaloneConfig(); err != nil { t.Fatalf("initial apply: %v", err) }
		waitStandaloneStatsService(t, statsAddr)
		mux := http.NewServeMux()
		registerLocalAPI(mux, adapter)
		request := httptest.NewRequest(http.MethodPost, "/api/local/core/stop", bytes.NewBufferString(`{"confirm":true}`))
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != http.StatusOK { t.Fatalf("manual stop API returned HTTP %d: %s", response.Code, response.Body.String()) }
		if err := adapter.ensureStandaloneCoreRunning(time.Now().UTC()); err != nil { t.Fatalf("recovery check after manual stop: %v", err) }
		if adapter.isSingBoxRunning() { t.Fatal("automatic recovery restarted a manually stopped Core") }
	})

	t.Run("disabled node is not restarted", func(t *testing.T) {
		adapter, _ := newAdapter(t, false)
		if err := adapter.ensureStandaloneCoreRunning(time.Now().UTC()); err != nil { t.Fatalf("recovery check for disabled node: %v", err) }
		if adapter.isSingBoxRunning() { _ = adapter.stopManagedSingBox(); t.Fatal("automatic recovery started Core for a disabled node") }
	})
}


// TestStandaloneConfigAPIEndToEnd exercises the public standalone config
// endpoints against the pinned sing-box binary: validate, confirmed apply,
// reconfigure/restart, and confirmed rollback.
func TestStandaloneConfigAPIEndToEnd(t *testing.T) {
	binary := os.Getenv("SINGBOX_BIN")
	if binary == "" {
		t.Skip("SINGBOX_BIN is not set; CI runs this against the pinned Core binary")
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatalf("SINGBOX_BIN is unavailable: %v", err)
	}

	firstPort := reserveStandaloneTCPPort(t)
	secondPort := reserveStandaloneTCPPort(t)
	statsPort := reserveStandaloneTCPPort(t)
	statsAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(statsPort))
	store, err := openLocalStore(filepath.Join(t.TempDir(), "api-e2e-store.json"))
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "sing-box.json")
	a := &Adapter{
		cfg: Settings{
			XboardEnabled: false,
			SingBoxBin: binary,
			ConfigPath: configPath,
			StatsAddr: statsAddr,
		},
		localStore: store,
	}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	saveNode := func(port int) {
		t.Helper()
		body := fmt.Sprintf(`{"name":"api-e2e-node","enabled":true,"protocol":"vless","listen":"127.0.0.1","listen_port":%d,"transport":"tcp","tls_mode":"none"}`, port)
		rec := call(http.MethodPut, "/api/local/config", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("save node on port %d: status=%d body=%s", port, rec.Code, rec.Body.String())
		}
	}
	assertEndpoint := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := call(method, path, body)
		if rec.Code != want {
			t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec
	}
	saveNode(firstPort)
	assertEndpoint(http.MethodPost, "/api/local/users", `{"name":"api-e2e-user"}`, http.StatusCreated)

	validate := assertEndpoint(http.MethodGet, "/api/local/config/validate", "", http.StatusOK)
	var validation struct {
		Valid bool `json:"valid"`
		Checked bool `json:"checked"`
		Applied bool `json:"applied"`
	}
	if err := json.Unmarshal(validate.Body.Bytes(), &validation); err != nil {
		t.Fatal(err)
	}
	if !validation.Valid || !validation.Checked || validation.Applied {
		t.Fatalf("unexpected validation response: %+v", validation)
	}
	assertEndpoint(http.MethodPost, "/api/local/config/apply", `{"confirm":false}`, http.StatusUnprocessableEntity)
	applied := assertEndpoint(http.MethodPost, "/api/local/config/apply", `{"confirm":true}`, http.StatusOK)
	var applyResult struct {
		Applied bool `json:"applied"`
		Running bool `json:"running"`
		RollbackAvailable bool `json:"rollback_available"`
	}
	if err := json.Unmarshal(applied.Body.Bytes(), &applyResult); err != nil {
		t.Fatal(err)
	}
	if !applyResult.Applied || !applyResult.Running || applyResult.RollbackAvailable {
		t.Fatalf("unexpected initial apply response: %+v", applyResult)
	}
	defer func() {
		if a.isSingBoxRunning() {
			_ = a.stopManagedSingBox()
		}
	}()
	waitStandaloneStatsService(t, statsAddr)
	assertStandaloneAPIConfigPort(t, configPath, firstPort)

	saveNode(secondPort)
	secondApply := assertEndpoint(http.MethodPost, "/api/local/config/apply", `{"confirm":true}`, http.StatusOK)
	if err := json.Unmarshal(secondApply.Body.Bytes(), &applyResult); err != nil {
		t.Fatal(err)
	}
	if !applyResult.Applied || !applyResult.Running || !applyResult.RollbackAvailable {
		t.Fatalf("unexpected re-apply response: %+v", applyResult)
	}
	waitStandaloneStatsService(t, statsAddr)
	assertStandaloneAPIConfigPort(t, configPath, secondPort)

	assertEndpoint(http.MethodPost, "/api/local/config/rollback", `{"confirm":false}`, http.StatusUnprocessableEntity)
	rolledBack := assertEndpoint(http.MethodPost, "/api/local/config/rollback", `{"confirm":true}`, http.StatusOK)
	var rollbackResult struct {
		RolledBack bool `json:"rolled_back"`
		Running bool `json:"running"`
		RollbackAvailable bool `json:"rollback_available"`
	}
	if err := json.Unmarshal(rolledBack.Body.Bytes(), &rollbackResult); err != nil {
		t.Fatal(err)
	}
	if !rollbackResult.RolledBack || !rollbackResult.Running || !rollbackResult.RollbackAvailable {
		t.Fatalf("unexpected rollback response: %+v", rollbackResult)
	}
	waitStandaloneStatsService(t, statsAddr)
	assertStandaloneAPIConfigPort(t, configPath, firstPort)
	assertStandaloneAPIConfigPort(t, configPath+".backup", secondPort)
}

func assertStandaloneAPIConfigPort(t *testing.T, path string, want int) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config %s: %v", path, err)
	}
	var config struct {
		Inbounds []struct {
			ListenPort int `json:"listen_port"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatalf("decode config %s: %v", path, err)
	}
	if len(config.Inbounds) != 1 || config.Inbounds[0].ListenPort != want {
		t.Fatalf("config %s listen_port mismatch: got=%+v want=%d", path, config.Inbounds, want)
	}
}
