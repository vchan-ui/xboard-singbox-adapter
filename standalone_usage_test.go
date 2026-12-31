package main

import (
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
