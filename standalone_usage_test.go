package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"unicode/utf8"
	"path/filepath"
	"testing"
	"time"
)

func standaloneUsageStore(t *testing.T, user LocalUser) *LocalStore {
	t.Helper()
	store, err := openLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if err != nil { t.Fatal(err) }
	if err := store.Update(func(data *LocalStoreData) error { data.Users = append(data.Users, user); data.NextUserID = user.ID + 1; return nil }); err != nil { t.Fatal(err) }
	return store
}

func TestAccountStandaloneUsageAccumulatesDeltasAndCoreResets(t *testing.T) {
	user := LocalUser{ID:1, Name:"usage", UUID:"11111111-1111-4111-8111-111111111111", Enabled:true}
	store := standaloneUsageStore(t, user)
	a := &Adapter{localStore:store}
	now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if _, err := a.accountStandaloneUsage(map[string]Counters{user.UUID:{Up:100, Down:200}}, true, now); err != nil { t.Fatal(err) }
	if _, err := a.accountStandaloneUsage(map[string]Counters{user.UUID:{Up:150, Down:260}}, true, now.Add(time.Minute)); err != nil { t.Fatal(err) }
	if _, err := a.accountStandaloneUsage(map[string]Counters{user.UUID:{Up:7, Down:9}}, true, now.Add(2*time.Minute)); err != nil { t.Fatal(err) }
	got := store.Snapshot().Users[0]
	if got.UploadBytes != 157 || got.DownloadBytes != 269 { t.Fatalf("usage upload/download = %d/%d, want 157/269", got.UploadBytes, got.DownloadBytes) }
	if !store.Snapshot().UsageUpdatedAt.Equal(now.Add(2*time.Minute)) { t.Fatal("usage update timestamp was not persisted") }
}

func TestAccountStandaloneUsageSuspendsAtQuotaAndMarksConfigPending(t *testing.T) {
	user := LocalUser{ID:1, Name:"quota", UUID:"22222222-2222-4222-8222-222222222222", Enabled:true, QuotaBytes:250}
	store := standaloneUsageStore(t, user)
	a := &Adapter{localStore:store}
	now := time.Now().UTC()
	if _, err := a.accountStandaloneUsage(map[string]Counters{user.UUID:{Up:100, Down:100}}, true, now); err != nil { t.Fatal(err) }
	disabled, err := a.accountStandaloneUsage(map[string]Counters{user.UUID:{Up:150, Down:100}}, true, now.Add(time.Minute))
	if err != nil { t.Fatal(err) }
	got := store.Snapshot()
	if !disabled || got.Users[0].Enabled { t.Fatal("user was not suspended at the quota boundary") }
	if got.Users[0].UploadBytes+got.Users[0].DownloadBytes != 250 { t.Fatalf("unexpected accounted total: %d", got.Users[0].UploadBytes+got.Users[0].DownloadBytes) }
	if !got.PolicyApplyPending { t.Fatal("automatic config application was not marked pending") }
}

func TestAccountStandaloneUsageExpiresEvenWhenStatsUnavailable(t *testing.T) {
	expired := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	user := LocalUser{ID:1, Name:"expired", UUID:"33333333-3333-4333-8333-333333333333", Enabled:true, ExpiresAt:&expired}
	store := standaloneUsageStore(t, user)
	a := &Adapter{localStore:store}
	disabled, err := a.accountStandaloneUsage(nil, false, expired.Add(time.Second))
	if err != nil { t.Fatal(err) }
	got := store.Snapshot()
	if !disabled || got.Users[0].Enabled || !got.PolicyApplyPending { t.Fatalf("expiry was not enforced without stats: disabled=%v user=%#v pending=%v", disabled, got.Users[0], got.PolicyApplyPending) }
}

func TestStandalonePolicyRequestsCarrySpeedAndDeviceLimits(t *testing.T) {
	users := []User{{ID:7, UUID:"44444444-4444-4444-8444-444444444444", SpeedLimit:25, DeviceLimit:3}}
	speed := buildUserSpeedLimitRequest(users)
	device := buildDeviceLimitsRequest(users)
	if len(speed.Stat)!=1 || speed.Stat[0].Name!="speed>>>"+users[0].UUID || speed.Stat[0].Value!=25 { t.Fatalf("unexpected speed policy request: %#v", speed.Stat) }
	if len(device.Stat)!=1 || device.Stat[0].Name!="limit>>>"+users[0].UUID || device.Stat[0].Value!=3 { t.Fatalf("unexpected device policy request: %#v", device.Stat) }
}

func TestStandaloneUsageAPIReportsMaskedUsersAndCapabilities(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "api-local.json"))
	if err != nil { t.Fatal(err) }
	user := LocalUser{ID:1, Name:"usage-api", UUID:"55555555-5555-4555-8555-555555555555", Enabled:true, UploadBytes:123, DownloadBytes:456}
	policyUpdated := time.Date(2026, 12, 31, 1, 2, 3, 0, time.UTC)
	if err := store.Update(func(data *LocalStoreData) error {
		data.Users = append(data.Users, user)
		data.NextUserID = 2
		data.PolicySyncUpdatedAt = policyUpdated
		data.PolicySyncError = "temporary Core RPC failure"
		return nil
	}); err != nil { t.Fatal(err) }
	a := &Adapter{cfg:Settings{XboardEnabled:false}, localStore:store}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	server := httptest.NewServer(mux)
	defer server.Close()

	resp, err := http.Get(server.URL+"/api/local/usage")
	if err != nil { t.Fatal(err) }
	var usage map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&usage); err != nil { t.Fatal(err) }
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK { t.Fatalf("usage status=%d", resp.StatusCode) }
	items, ok := usage["users"].([]any)
	if !ok || len(items)!=1 { t.Fatalf("usage response missing user: %#v", usage) }
	item := items[0].(map[string]any)
	masked := item["user"].(map[string]any)
	if masked["uuid"] != "" { t.Fatalf("credential leaked in usage response: %#v", masked) }
	if usage["policy_sync_error"] != "temporary Core RPC failure" { t.Fatalf("policy sync error missing from usage API: %#v", usage) }
	if got, ok := usage["policy_sync_updated_at"].(string); !ok || got == "" { t.Fatalf("policy sync timestamp missing from usage API: %#v", usage) }

	resp, err = http.Get(server.URL+"/api/local/capabilities")
	if err != nil { t.Fatal(err) }
	var capabilities map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&capabilities); err != nil { t.Fatal(err) }
	resp.Body.Close()
	for _, key := range []string{"traffic_accounting","quota_enforcement","expiry_enforcement","speed_limit_enforcement","device_limit_enforcement","online_ip_sync"} {
		if capabilities[key] != true { t.Errorf("capability %s = %v, want true", key, capabilities[key]) }
	}
}

func TestStandaloneDeviceStateRequestIncludesCurrentIPsAndLimits(t *testing.T) {
	users := []User{
		{ID: 7, UUID: "44444444-4444-4444-8444-444444444444", DeviceLimit: 3},
		{ID: 8, UUID: "55555555-5555-4555-8555-555555555555", DeviceLimit: 1},
	}
	online := map[string][]string{"7": {"192.0.2.10", "2001:db8::10"}, "8": {}}
	request := buildStandaloneDeviceStateRequest(users, online)
	got := make(map[string]int64, len(request.Stat))
	for _, stat := range request.Stat {
		got[stat.Name] = stat.Value
	}
	want := map[string]int64{
		"limit>>>" + users[0].UUID: 3,
		"device>>>" + users[0].UUID + ">>>192.0.2.10": 1,
		"device>>>" + users[0].UUID + ">>>2001:db8::10": 1,
		"limit>>>" + users[1].UUID: 1,
		"device>>>" + users[1].UUID + ">>>": 1,
	}
	if len(got) != len(want) {
		t.Fatalf("device state payload = %#v, want %#v", got, want)
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("device state %q = %d, want %d", name, got[name], value)
		}
	}
}

func TestRecordStandalonePolicySyncPersistsErrorAndRecovery(t *testing.T) {
	user := LocalUser{ID:1, Name:"policy-status", UUID:"66666666-6666-4666-8666-666666666666", Enabled:true}
	store := standaloneUsageStore(t, user)
	a := &Adapter{localStore:store}
	firstSuccess := time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)
	if err := a.recordStandalonePolicySync(nil, firstSuccess); err != nil { t.Fatal(err) }
	if err := a.recordStandalonePolicySync(errors.New("gRPC unavailable"), firstSuccess.Add(time.Minute)); err != nil { t.Fatal(err) }
	failed := store.Snapshot()
	if failed.PolicySyncError != "gRPC unavailable" { t.Fatalf("policy sync error = %q", failed.PolicySyncError) }
	if !failed.PolicySyncUpdatedAt.Equal(firstSuccess) { t.Fatalf("failed attempt advanced last-success timestamp: %s", failed.PolicySyncUpdatedAt) }
	if err := a.recordStandalonePolicySync(nil, firstSuccess.Add(2*time.Minute)); err != nil { t.Fatal(err) }
	recovered := store.Snapshot()
	if recovered.PolicySyncError != "" { t.Fatalf("successful sync did not clear error: %q", recovered.PolicySyncError) }
	if !recovered.PolicySyncUpdatedAt.Equal(firstSuccess.Add(2*time.Minute)) { t.Fatalf("recovery timestamp = %s", recovered.PolicySyncUpdatedAt) }
}


func TestStandalonePendingPolicyWithDisabledNodeStopsManagedCoreAndClearsPending(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "disabled-node.json"))
	if err != nil { t.Fatal(err) }
	if err := store.Update(func(data *LocalStoreData) error {
		data.Node = &LocalNodeConfig{ID:"disabled", Name:"Disabled node", Enabled:false, Protocol:"vless", Listen:"127.0.0.1", ListenPort:12345, Transport:"tcp", TLSMode:"none"}
		data.PolicyApplyPending = true
		return nil
	}); err != nil { t.Fatal(err) }
	a := &Adapter{cfg:Settings{XboardEnabled:false}, localStore:store}
	if err := a.syncStandalonePolicies(t.Context()); err != nil { t.Fatal(err) }
	got := store.Snapshot()
	if got.PolicyApplyPending { t.Fatal("pending marker was not cleared after disabled-node handling") }
	if a.isSingBoxRunning() { t.Fatal("adapter-managed Core unexpectedly running") }
}

func TestRecordStandalonePolicySyncTruncatesAtUTF8Boundary(t *testing.T) {
	store := standaloneUsageStore(t, LocalUser{ID:1, Name:"utf8", UUID:"77777777-7777-4777-8777-777777777777", Enabled:true})
	a := &Adapter{localStore:store}
	message := strings.Repeat("界", 400)
	if err := a.recordStandalonePolicySync(errors.New(message), time.Now().UTC()); err != nil { t.Fatal(err) }
	got := store.Snapshot().PolicySyncError
	if len(got) > 1024 || !utf8.ValidString(got) { t.Fatalf("stored sync error is not safely truncated: bytes=%d valid=%v", len(got), utf8.ValidString(got)) }
}


func TestStandaloneUsageCheckpointSurvivesStoreReopenAndCoreRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart-local.json")
	store, err := openLocalStore(path)
	if err != nil { t.Fatal(err) }
	user := LocalUser{ID:1, Name:"restart-usage", UUID:"88888888-8888-4888-8888-888888888888", Enabled:true}
	if err := store.Update(func(data *LocalStoreData) error {
		data.Users = append(data.Users, user)
		data.NextUserID = 2
		return nil
	}); err != nil { t.Fatal(err) }
	adapter := &Adapter{localStore:store}
	now := time.Now().UTC()
	if _, err := adapter.accountStandaloneUsage(map[string]Counters{user.UUID:{Up:1000, Down:2000}}, true, now); err != nil { t.Fatal(err) }

	// Reopen the persisted store as if the adapter process had restarted.
	reopened, err := openLocalStore(path)
	if err != nil { t.Fatal(err) }
	restarted := &Adapter{localStore:reopened}
	if _, err := restarted.accountStandaloneUsage(map[string]Counters{user.UUID:{Up:1000, Down:2000}}, true, now.Add(time.Minute)); err != nil { t.Fatal(err) }
	got := reopened.Snapshot()
	if got.Users[0].UploadBytes != 1000 || got.Users[0].DownloadBytes != 2000 {
		t.Fatalf("restarted Core counters were double-counted: upload=%d download=%d", got.Users[0].UploadBytes, got.Users[0].DownloadBytes)
	}
	if got.StatsLast[user.UUID] != (Counters{Up:1000, Down:2000}) {
		t.Fatalf("persisted traffic checkpoint was not restored: %#v", got.StatsLast)
	}
}

func TestStandalonePolicyApplyFailureKeepsPendingMarker(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "pending-local.json"))
	if err != nil { t.Fatal(err) }
	user := LocalUser{ID:1, Name:"pending", UUID:"99999999-9999-4999-8999-999999999999", Enabled:false}
	if err := store.Update(func(data *LocalStoreData) error {
		data.Node = &LocalNodeConfig{ID:"pending-node", Name:"Pending node", Enabled:true, Protocol:"vless", Listen:"127.0.0.1", ListenPort:12345, Transport:"tcp", TLSMode:"none"}
		data.Users = append(data.Users, user)
		data.NextUserID = 2
		data.PolicyApplyPending = true
		return nil
	}); err != nil { t.Fatal(err) }
	adapter := &Adapter{cfg:Settings{XboardEnabled:false, ConfigPath:filepath.Join(t.TempDir(),"sing-box.json"), SingBoxBin:filepath.Join(t.TempDir(),"missing-sing-box"), StatsAddr:"127.0.0.1:10085"}, localStore:store}
	if err := adapter.syncStandalonePolicies(t.Context()); err == nil { t.Fatal("expected config validation failure") }
	if !store.Snapshot().PolicyApplyPending { t.Fatal("failed automatic policy apply cleared the pending marker") }
}


func TestStandaloneRestartBackoffIsBounded(t *testing.T) {
	if got := standaloneRestartDelay(0); got != 10*time.Second { t.Fatalf("first retry delay = %s", got) }
	if got := standaloneRestartDelay(1); got != 10*time.Second { t.Fatalf("second retry delay = %s", got) }
	if got := standaloneRestartDelay(2); got != 20*time.Second { t.Fatalf("third retry delay = %s", got) }
	if got := standaloneRestartDelay(3); got != 40*time.Second { t.Fatalf("fourth retry delay = %s", got) }
	if got := standaloneRestartDelay(100); got != 5*time.Minute { t.Fatalf("retry delay did not cap at five minutes: %s", got) }
}
