package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	_ = fmt.Sprintf("%s", statsAddr) // keep the address useful in verbose test output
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
