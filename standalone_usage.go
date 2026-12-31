package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/sagernet/sing-box/experimental/v2rayapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// queryStandaloneTraffic reads cumulative counters from the local, loopback-only
// V2Ray Stats API. The UUID is used only as an internal key and is never returned.
func queryStandaloneTraffic(ctx context.Context, addr string) (map[string]Counters, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil { return nil, err }
	defer conn.Close()
	queryCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	request := &v2rayapi.QueryStatsRequest{Patterns: []string{`^user>>>.*>>>traffic>>>(uplink|downlink)$`}, Regexp: true}
	response := new(v2rayapi.QueryStatsResponse)
	if err := conn.Invoke(queryCtx, "/v2ray.core.app.stats.command.StatsService/QueryStats", request, response); err != nil {
		return nil, fmt.Errorf("query standalone sing-box traffic: %w", err)
	}
	result := make(map[string]Counters)
	for _, stat := range response.Stat {
		if stat == nil { continue }
		parts := strings.Split(stat.Name, ">>>")
		if len(parts) != 4 || parts[0] != "user" || parts[1] == "" { continue }
		c := result[parts[1]]
		switch parts[3] {
		case "uplink": c.Up = stat.Value
		case "downlink": c.Down = stat.Value
		default: continue
		}
		if c.Up < 0 || c.Down < 0 { return nil, errors.New("sing-box returned a negative traffic counter") }
		result[parts[1]] = c
	}
	return result, nil
}

func addUsage(current, delta int64) int64 {
	if delta <= 0 { return current }
	if current > math.MaxInt64-delta { return math.MaxInt64 }
	return current + delta
}

func trafficDelta(current, previous int64) int64 {
	if current < 0 { return 0 }
	if previous < 0 || current < previous { return current }
	return current - previous
}

// accountStandaloneUsage atomically persists traffic deltas, expiry and quota
// state. A Core counter reset (for example after a restart) starts a new delta
// window instead of subtracting from the previous process's counters.
func (a *Adapter) accountStandaloneUsage(counters map[string]Counters, countersAvailable bool, now time.Time) (bool, error) {
	disabledAny := false
	err := a.localStore.Update(func(data *LocalStoreData) error {
		if data.StatsLast == nil { data.StatsLast = map[string]Counters{} }
		activeUUIDs := make(map[string]struct{}, len(data.Users))
		for i := range data.Users {
			user := &data.Users[i]
			activeUUIDs[user.UUID] = struct{}{}
			if countersAvailable {
				if current, ok := counters[user.UUID]; ok {
					previous := data.StatsLast[user.UUID]
					user.UploadBytes = addUsage(user.UploadBytes, trafficDelta(current.Up, previous.Up))
					user.DownloadBytes = addUsage(user.DownloadBytes, trafficDelta(current.Down, previous.Down))
					data.StatsLast[user.UUID] = current
				}
			}
			if user.Enabled && user.ExpiresAt != nil && !user.ExpiresAt.After(now) {
				user.Enabled = false
				user.UpdatedAt = now
				disabledAny = true
			}
			if user.Enabled && user.QuotaBytes > 0 && (user.UploadBytes >= user.QuotaBytes || user.DownloadBytes >= user.QuotaBytes-user.UploadBytes) {
				user.Enabled = false
				user.UpdatedAt = now
				disabledAny = true
			}
		}
		for uuid := range data.StatsLast {
			if _, exists := activeUUIDs[uuid]; !exists { delete(data.StatsLast, uuid) }
		}
		if disabledAny { data.PolicyApplyPending = true }
		if countersAvailable { data.UsageUpdatedAt = now }
		return nil
	})
	return disabledAny, err
}

// applyStandalonePolicyConfig updates the active config after automatic expiry
// or quota suspension while preserving a stopped Core. It never starts a Core
// that was stopped before the policy change.
func (a *Adapter) applyStandalonePolicyConfig() error {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	if a.cfg.XboardEnabled { return errors.New("standalone policy apply is disabled in Xboard mode") }
	if !filepath.IsAbs(a.cfg.ConfigPath) { return errors.New("SINGBOX_CONFIG_PATH must be an absolute path") }
	raw, err := GenerateStandaloneConfig(a.localStore.Snapshot(), a.cfg.StatsAddr)
	if err != nil { return err }
	if err := CheckStandaloneConfig(nil, a.cfg.SingBoxBin, raw); err != nil { return err }
	wasRunning := a.isSingBoxRunning()
	activate := func() error {
		if !wasRunning { return nil }
		if err := a.stopManagedSingBox(); err != nil { return err }
		return a.startSingBox()
	}
	reactivate := func() error {
		if wasRunning { return a.startSingBox() }
		return nil
	}
	return applyConfigTransaction(a.cfg.ConfigPath, a.cfg.ConfigPath+".backup", raw, activate, reactivate)
}

func (a *Adapter) syncStandalonePolicies(ctx context.Context) error {
	if a.cfg.XboardEnabled || a.localStore == nil { return nil }
	var counters map[string]Counters
	var queryErr error
	if a.isSingBoxRunning() { counters, queryErr = queryStandaloneTraffic(ctx, a.cfg.StatsAddr) }
	_, accountErr := a.accountStandaloneUsage(counters, queryErr == nil && counters != nil, time.Now().UTC())
	if accountErr != nil { return accountErr }
	if queryErr != nil && a.isSingBoxRunning() { log.Printf("standalone traffic accounting unavailable: %v", queryErr) }

	// Translate local users to the adapter's shared policy request model.
	localUsers := a.localStore.Snapshot().Users
	users := make([]User, 0, len(localUsers))
	for _, user := range localUsers {
		users = append(users, User{ID:user.ID, UUID:user.UUID, SpeedLimit:user.SpeedLimit, DeviceLimit:user.DeviceLimit})
	}
	if a.isSingBoxRunning() {
		if err := a.pushStandaloneUserPolicies(users); err != nil { log.Printf("sync standalone speed/device limits: %v", err) }
	}
	// Expiry/quota state is reflected in the generated config immediately.
	if a.localStore.Snapshot().PolicyApplyPending {
		if a.localStore.Snapshot().Node == nil {
			if err := a.localStore.Update(func(data *LocalStoreData) error { data.PolicyApplyPending = false; return nil }); err != nil { return err }
			return nil
		}
		if err := a.applyStandalonePolicyConfig(); err != nil { return fmt.Errorf("apply expiry/quota suspension: %w", err) }
		if err := a.localStore.Update(func(data *LocalStoreData) error { data.PolicyApplyPending = false; return nil }); err != nil { return fmt.Errorf("clear policy apply marker: %w", err) }
	}
	return nil
}

func queryStandaloneOnlineIPs(ctx context.Context, addr string, users []User) (map[string][]string, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil { return nil, err }
	defer conn.Close()
	queryCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	response := new(v2rayapi.QueryStatsResponse)
	if err := conn.Invoke(queryCtx, "/v2ray.core.app.stats.command.StatsService/QueryOnlineIPs", &v2rayapi.QueryStatsRequest{}, response); err != nil {
		return nil, fmt.Errorf("query standalone online IPs: %w", err)
	}
	payload := buildAlivePayload(users, response.Stat)
	return payload, nil
}

func (a *Adapter) runStandaloneWorker(ctx context.Context) {
	interval := time.Duration(a.cfg.PollSeconds) * time.Second
	if interval < 10*time.Second { interval = 10*time.Second }
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := a.syncStandalonePolicies(ctx); err != nil { log.Printf("standalone policy sync failed: %v", err) }
		select {
		case <-ctx.Done(): return
		case <-ticker.C:
		}
	}
}

func (a *Adapter) pushStandaloneUserPolicies(users []User) error {
	conn, err := grpc.NewClient(a.cfg.StatsAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil { return err }
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, item := range []struct{name string; request *v2rayapi.QueryStatsResponse}{
		{name:"SyncUserSpeedLimits", request:buildUserSpeedLimitRequest(users)},
		{name:"SyncDeviceLimits", request:buildDeviceLimitsRequest(users)},
	} {
		response := new(v2rayapi.QueryStatsResponse)
		method := "/v2ray.core.app.stats.command.StatsService/"+item.name
		if err := conn.Invoke(ctx, method, item.request, response); err != nil { return fmt.Errorf("%s: %w", item.name, err) }
	}
	return nil
}


