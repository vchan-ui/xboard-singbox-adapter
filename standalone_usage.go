package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"path/filepath"
	"strconv"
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

	// Expiry/quota state is reflected in the generated config before dynamic
	// policies are pushed, because applying it may restart the managed Core.
	if a.localStore.Snapshot().PolicyApplyPending {
		snapshot := a.localStore.Snapshot()
		if snapshot.Node == nil || !snapshot.Node.Enabled {
			// A disabled/missing node cannot produce a usable replacement config.
			// Stop only the Core child owned by this adapter before clearing the
			// pending marker; never leave an old config serving suspended users.
			a.applyMu.Lock()
			stopErr := a.stopManagedSingBox()
			a.applyMu.Unlock()
			if stopErr != nil {
				return fmt.Errorf("stop managed Core for disabled standalone node: %w", stopErr)
			}
			if err := a.localStore.Update(func(data *LocalStoreData) error { data.PolicyApplyPending = false; return nil }); err != nil { return err }
		} else {
			if err := a.applyStandalonePolicyConfig(); err != nil { return fmt.Errorf("apply expiry/quota suspension: %w", err) }
			if err := a.localStore.Update(func(data *LocalStoreData) error { data.PolicyApplyPending = false; return nil }); err != nil { return fmt.Errorf("clear policy apply marker: %w", err) }
		}
	}

	if !a.isSingBoxRunning() { return nil }
	localUsers := a.localStore.Snapshot().Users
	users := make([]User, 0, len(localUsers))
	for _, user := range localUsers {
		users = append(users, User{ID:user.ID, UUID:user.UUID, SpeedLimit:user.SpeedLimit, DeviceLimit:user.DeviceLimit})
	}
	online, onlineErr := queryStandaloneOnlineIPs(ctx, a.cfg.StatsAddr, users)
	if onlineErr != nil { log.Printf("query standalone online IPs: %v", onlineErr) }
	policyErr := onlineErr
	if err := a.pushStandaloneUserPolicies(users, online, onlineErr == nil); err != nil {
		log.Printf("sync standalone speed/device limits: %v", err)
		if policyErr == nil { policyErr = err } else { policyErr = errors.Join(policyErr, err) }
	}
	if err := a.recordStandalonePolicySync(policyErr, time.Now().UTC()); err != nil {
		return fmt.Errorf("persist standalone policy sync status: %w", err)
	}
	if policyErr != nil { return fmt.Errorf("standalone policy RPC sync: %w", policyErr) }
	return nil
}

// recordStandalonePolicySync stores the last successful sync time and the
// current error separately so the panel never presents a failed attempt as a
// successful policy refresh.
func (a *Adapter) recordStandalonePolicySync(syncErr error, now time.Time) error {
	if a.localStore == nil { return errors.New("local store is not initialized") }
	message := ""
	if syncErr != nil {
		message = syncErr.Error()
		if len(message) > 1024 {
			runes := []rune(message)
			for len(string(runes)) > 1024 { runes = runes[:len(runes)-1] }
			message = string(runes)
		}
	}
	return a.localStore.Update(func(data *LocalStoreData) error {
		data.PolicySyncError = message
		if syncErr == nil { data.PolicySyncUpdatedAt = now }
		return nil
	})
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
		if err := a.ensureStandaloneCoreRunning(time.Now().UTC()); err != nil {
			log.Printf("standalone Core recovery failed: %v", err)
		}
		if err := a.syncStandalonePolicies(ctx); err != nil { log.Printf("standalone policy sync failed: %v", err) }
		select {
		case <-ctx.Done(): return
		case <-ticker.C:
		}
	}
}

// ensureStandaloneCoreRunning restarts only the adapter-owned Core process.
// It respects explicit manual stops and disabled/missing nodes, and applies an
// exponential retry delay after repeated startup failures.
func (a *Adapter) ensureStandaloneCoreRunning(now time.Time) error {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	if a.cfg.XboardEnabled || a.localStore == nil || a.isSingBoxRunning() || a.isManualStopped() {
		return nil
	}
	snapshot := a.localStore.Snapshot()
	if snapshot.Node == nil || !snapshot.Node.Enabled {
		return nil
	}
	a.mu.Lock()
	if !a.standaloneRestartAttemptAt.IsZero() && now.Sub(a.standaloneRestartAttemptAt) < standaloneRestartDelay(a.standaloneRestartFailures) {
		delay := standaloneRestartDelay(a.standaloneRestartFailures) - now.Sub(a.standaloneRestartAttemptAt)
		a.mu.Unlock()
		return fmt.Errorf("Core restart is in backoff for %s", delay.Round(time.Second))
	}
	a.standaloneRestartAttemptAt = now
	a.mu.Unlock()

	if err := a.startSingBox(); err != nil {
		a.mu.Lock()
		a.standaloneRestartFailures++
		a.childLastError = err.Error()
		a.mu.Unlock()
		return err
	}
	a.mu.Lock()
	a.standaloneRestartFailures = 0
	a.standaloneRestartAttemptAt = time.Time{}
	a.mu.Unlock()
	log.Printf("standalone Core recovered after unexpected exit")
	return nil
}

func standaloneRestartDelay(failures int) time.Duration {
	if failures < 1 { return 10 * time.Second }
	delay := 10 * time.Second
	for i := 1; i < failures && delay < 5*time.Minute; i++ { delay *= 2 }
	if delay > 5*time.Minute { return 5 * time.Minute }
	return delay
}

// buildStandaloneDeviceStateRequest creates the authoritative local device snapshot
// expected by the Core admission controller. SyncDeviceLimits alone is insufficient:
// the Core intentionally fails open until it has a fresh device snapshot.
func buildStandaloneDeviceStateRequest(users []User, onlineByUserID map[string][]string) *v2rayapi.QueryStatsResponse {
	request := new(v2rayapi.QueryStatsResponse)
	for _, user := range users {
		if user.UUID == "" || user.ID <= 0 { continue }
		request.Stat = append(request.Stat, &v2rayapi.Stat{Name: "limit>>>" + user.UUID, Value: int64(user.DeviceLimit)})
		ips := onlineByUserID[strconv.FormatInt(user.ID, 10)]
		if len(ips) == 0 {
			request.Stat = append(request.Stat, &v2rayapi.Stat{Name: "device>>>" + user.UUID + ">>>", Value: 1})
			continue
		}
		for _, ip := range ips {
			if strings.TrimSpace(ip) == "" { continue }
			request.Stat = append(request.Stat, &v2rayapi.Stat{Name: "device>>>" + user.UUID + ">>>" + ip, Value: 1})
		}
	}
	return request
}

func (a *Adapter) pushStandaloneUserPolicies(users []User, onlineByUserID map[string][]string, onlineAvailable bool) error {
	conn, err := grpc.NewClient(a.cfg.StatsAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil { return err }
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	invoke := func(name string, request *v2rayapi.QueryStatsResponse) error {
		response := new(v2rayapi.QueryStatsResponse)
		method := "/v2ray.core.app.stats.command.StatsService/" + name
		if err := conn.Invoke(ctx, method, request, response); err != nil { return fmt.Errorf("%s: %w", name, err) }
		return nil
	}
	if err := invoke("SyncUserSpeedLimits", buildUserSpeedLimitRequest(users)); err != nil { return err }
	if onlineAvailable {
		if err := invoke("SyncDeviceState", buildStandaloneDeviceStateRequest(users, onlineByUserID)); err != nil { return err }
	} else if err := invoke("SyncDeviceLimits", buildDeviceLimitsRequest(users)); err != nil {
		return err
	}
	return nil
}


