package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxLocalAPIRequest = 64 << 10

func registerLocalAPI(mux *http.ServeMux, a *Adapter) {
	mux.HandleFunc("/api/local/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		if r.Method != http.MethodGet { methodNotAllowed(w); return }
		writeJSON(w, map[string]any{
			"mode": "standalone",
			"model_protocols": []string{"vless", "trojan", "hysteria2", "shadowsocks", "vmess", "tuic", "anytls", "socks"},
			"implemented_protocols": []string{"vless", "vmess", "trojan", "socks"},
			"implemented_transports": []string{"tcp", "ws", "grpc", "httpupgrade"},
			"implemented_combinations": map[string][]string{"vless": {"tcp", "ws", "grpc", "httpupgrade"}, "vmess": {"tcp", "ws", "grpc", "httpupgrade"}, "trojan": {"tcp", "ws", "grpc", "httpupgrade"}, "socks": {"tcp"}},
			"config_generation": true,
			"config_preview": true,
			"config_validation": true,
			"config_apply": true,
			"config_rollback": true,
			"traffic_accounting": true,
			"quota_enforcement": true,
			"expiry_enforcement": true,
			"speed_limit_enforcement": true,
			"device_limit_enforcement": true,
			"online_ip_sync": true,
		})
	})
	mux.HandleFunc("/api/local/usage", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		if r.Method != http.MethodGet { methodNotAllowed(w); return }
		data := a.localStore.Snapshot()
		localUsers := make([]User, 0, len(data.Users))
		for _, user := range data.Users {
			localUsers = append(localUsers, User{ID:user.ID, UUID:user.UUID, SpeedLimit:user.SpeedLimit, DeviceLimit:user.DeviceLimit})
		}
		online := map[string][]string{}
		var onlineErr string
		if a.isSingBoxRunning() {
			var err error
			online, err = queryStandaloneOnlineIPs(r.Context(), a.cfg.StatsAddr, localUsers)
			if err != nil { onlineErr = err.Error() }
		}
		items := make([]map[string]any, 0, len(data.Users))
		for _, user := range data.Users {
			id := strconv.FormatInt(user.ID, 10)
			items = append(items, map[string]any{"user":maskedLocalUser(user), "online_ips":online[id]})
		}
		writeJSON(w, map[string]any{"users":items, "updated_at":data.UsageUpdatedAt, "core_running":a.isSingBoxRunning(), "policy_apply_pending":data.PolicyApplyPending, "policy_sync_updated_at":data.PolicySyncUpdatedAt, "policy_sync_error":data.PolicySyncError, "online_error":onlineErr})
	})
	mux.HandleFunc("/api/local/config", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		switch r.Method {
		case http.MethodGet:
			data := a.localStore.Snapshot()
			if data.Node != nil {
				node := *data.Node
				node.TLSSettings = redactLocalSettings(node.TLSSettings)
				node.TransportSettings = redactLocalSettings(node.TransportSettings)
				node.Options = redactLocalSettings(node.Options)
				writeJSON(w, map[string]any{"node": node})
			} else { writeJSON(w, map[string]any{"node": nil}) }
		case http.MethodPut:
			var node LocalNodeConfig
			if err := decodeLocalJSON(w, r, &node); err != nil { localAPIError(w, http.StatusBadRequest, err); return }
			now := time.Now().UTC()
			node.Name = strings.TrimSpace(node.Name)
			node.Protocol = strings.ToLower(strings.TrimSpace(node.Protocol))
			node.Transport = strings.ToLower(strings.TrimSpace(node.Transport))
			node.TLSMode = strings.ToLower(strings.TrimSpace(node.TLSMode))
			if node.Listen == "" { node.Listen = "::" }
			node.UpdatedAt = now
			if err := a.localStore.Update(func(data *LocalStoreData) error {
				if data.Node != nil {
					node.ID = data.Node.ID
					node.CreatedAt = data.Node.CreatedAt
					node.TLSSettings = restoreLocalSettings(node.TLSSettings, data.Node.TLSSettings)
					node.TransportSettings = restoreLocalSettings(node.TransportSettings, data.Node.TransportSettings)
					node.Options = restoreLocalSettings(node.Options, data.Node.Options)
				} else {
					node.ID = "local-" + strconv.FormatInt(now.UnixNano(), 10)
					node.CreatedAt = now
				}
				storedNode := node
				data.Node = &storedNode
				return nil
			}); err != nil { localAPIError(w, http.StatusUnprocessableEntity, err); return }
			responseNode := node
			responseNode.TLSSettings = redactLocalSettings(node.TLSSettings)
			responseNode.TransportSettings = redactLocalSettings(node.TransportSettings)
			responseNode.Options = redactLocalSettings(node.Options)
			writeJSON(w, map[string]any{"ok": true, "node": responseNode})
		default: methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/local/config/preview", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		if r.Method != http.MethodGet { methodNotAllowed(w); return }
		data := a.localStore.Snapshot()
		raw, err := GenerateStandaloneConfig(data, a.cfg.StatsAddr)
		if err != nil { localAPIError(w, http.StatusUnprocessableEntity, err); return }
		var preview map[string]any
		if err := json.Unmarshal(raw, &preview); err != nil { localAPIError(w, http.StatusInternalServerError, err); return }
		redactGeneratedConfig(preview)
		writeJSON(w, map[string]any{"config": preview, "applied": false})
	})
	mux.HandleFunc("/api/local/config/validate", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		if r.Method != http.MethodGet { methodNotAllowed(w); return }
		data := a.localStore.Snapshot()
		raw, err := GenerateStandaloneConfig(data, a.cfg.StatsAddr)
		if err != nil { localAPIError(w, http.StatusUnprocessableEntity, err); return }
		if err := CheckStandaloneConfig(r.Context(), a.cfg.SingBoxBin, raw); err != nil {
			localAPIError(w, http.StatusUnprocessableEntity, err)
			return
		}
		writeJSON(w, map[string]any{"valid": true, "checked": true, "applied": false, "core": "configured sing-box binary"})
	})
	mux.HandleFunc("/api/local/config/apply", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		if r.Method != http.MethodPost { methodNotAllowed(w); return }
		var input struct { Confirm bool `json:"confirm"` }
		if err := decodeLocalJSON(w, r, &input); err != nil { localAPIError(w, http.StatusBadRequest, err); return }
		if !input.Confirm { localAPIError(w, http.StatusUnprocessableEntity, errors.New("explicit confirmation is required")); return }
		applied, err := a.applyStandaloneConfig()
		if err != nil { localAPIError(w, http.StatusUnprocessableEntity, err); return }
		writeJSON(w, map[string]any{"ok": true, "applied": applied, "running": a.isSingBoxRunning(), "rollback_available": a.standaloneRollbackAvailable()})
	})
	mux.HandleFunc("/api/local/config/rollback", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		if r.Method != http.MethodPost { methodNotAllowed(w); return }
		var input struct { Confirm bool `json:"confirm"` }
		if err := decodeLocalJSON(w, r, &input); err != nil { localAPIError(w, http.StatusBadRequest, err); return }
		if !input.Confirm { localAPIError(w, http.StatusUnprocessableEntity, errors.New("explicit confirmation is required")); return }
		if err := a.rollbackStandaloneConfig(); err != nil { localAPIError(w, http.StatusUnprocessableEntity, err); return }
		writeJSON(w, map[string]any{"ok": true, "rolled_back": true, "running": a.isSingBoxRunning(), "rollback_available": a.standaloneRollbackAvailable()})
	})
	mux.HandleFunc("/api/local/core/status", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		if r.Method != http.MethodGet { methodNotAllowed(w); return }
		writeJSON(w, a.standaloneCoreStatus())
	})
	for _, operation := range []string{"start", "stop", "restart"} {
		op := operation
		mux.HandleFunc("/api/local/core/"+op, func(w http.ResponseWriter, r *http.Request) {
			if a.cfg.XboardEnabled { localModeRequired(w); return }
			if r.Method != http.MethodPost { methodNotAllowed(w); return }
			var input struct { Confirm bool `json:"confirm"` }
			if err := decodeLocalJSON(w, r, &input); err != nil { localAPIError(w, http.StatusBadRequest, err); return }
			if !input.Confirm { localAPIError(w, http.StatusUnprocessableEntity, errors.New("explicit confirmation is required")); return }
			a.applyMu.Lock()
			defer a.applyMu.Unlock()
			var err error
			switch op {
			case "start":
				a.mu.Lock(); a.manualStopped = false; running := a.child != nil; a.mu.Unlock()
				if running { err = errors.New("managed sing-box is already running") } else { err = a.startStandaloneCore() }
			case "stop":
				a.mu.Lock(); a.manualStopped = true; a.mu.Unlock()
				err = a.stopManagedSingBox()
			case "restart":
				a.mu.Lock(); a.manualStopped = false; running := a.child != nil; a.mu.Unlock()
				if running { err = a.stopManagedSingBox() }
				if err == nil { err = a.startStandaloneCore() }
			}
			if err != nil {
				a.mu.Lock(); a.childLastError = err.Error(); a.mu.Unlock()
				localAPIError(w, http.StatusUnprocessableEntity, err); return
			}
			writeJSON(w, map[string]any{"ok": true, "operation": op, "status": a.standaloneCoreStatus()})
		})
	}
	mux.HandleFunc("/api/local/users", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		switch r.Method {
		case http.MethodGet:
			users := a.localStore.Snapshot().Users
			for i := range users { users[i].UUID = "" }
			writeJSON(w, map[string]any{"users": users})
		case http.MethodPost:
			var input struct { Name string `json:"name"`; Enabled *bool `json:"enabled"`; ExpiresAt *time.Time `json:"expires_at"`; QuotaBytes int64 `json:"quota_bytes"`; SpeedLimit int64 `json:"speed_limit_mbps"`; DeviceLimit int `json:"device_limit"` }
			if err := decodeLocalJSON(w, r, &input); err != nil { localAPIError(w, http.StatusBadRequest, err); return }
			input.Name = strings.TrimSpace(input.Name)
			if input.Name == "" || len(input.Name) > 128 { localAPIError(w, http.StatusUnprocessableEntity, errors.New("name must contain 1-128 characters")); return }
			if input.QuotaBytes < 0 || input.SpeedLimit < 0 || input.DeviceLimit < 0 { localAPIError(w, http.StatusUnprocessableEntity, errors.New("limits must not be negative")); return }
			uuid, err := newLocalUUID(); if err != nil { localAPIError(w, http.StatusInternalServerError, err); return }
			enabled := true; if input.Enabled != nil { enabled = *input.Enabled }
			now := time.Now().UTC()
			var user LocalUser
			if err := a.localStore.Update(func(data *LocalStoreData) error {
				user = LocalUser{ID:data.NextUserID, Name:input.Name, UUID:uuid, Enabled:enabled, ExpiresAt:input.ExpiresAt, QuotaBytes:input.QuotaBytes, SpeedLimit:input.SpeedLimit, DeviceLimit:input.DeviceLimit, CreatedAt:now, UpdatedAt:now}
				data.NextUserID++
				data.Users = append(data.Users, user)
				data.PolicyApplyPending = true
				return nil
			}); err != nil { localAPIError(w, http.StatusUnprocessableEntity, err); return }
			writeJSONStatus(w, http.StatusCreated, map[string]any{"ok":true, "user":maskedLocalUser(user), "credential":uuid})
		default: methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/local/users/", func(w http.ResponseWriter, r *http.Request) {
		if a.cfg.XboardEnabled { localModeRequired(w); return }
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/local/users/"), "/")
		parts := strings.Split(rest, "/")
		if rest == "" || len(parts) > 2 { http.NotFound(w,r); return }
		id, err := strconv.ParseInt(parts[0],10,64); if err != nil || id < 1 { http.NotFound(w,r); return }
		if len(parts)==2 && parts[1] == "rotate-credential" {
			if r.Method != http.MethodPost { methodNotAllowed(w); return }
			uuid, err := newLocalUUID(); if err != nil { localAPIError(w,500,err); return }
			found := false
			err = a.localStore.Update(func(data *LocalStoreData) error {
				for i:=range data.Users { if data.Users[i].ID==id { data.Users[i].UUID=uuid; data.Users[i].UpdatedAt=time.Now().UTC(); data.PolicyApplyPending=true; found=true; return nil } }
				return errors.New("local user not found")
			})
			if err != nil {
				if !found { http.NotFound(w,r) } else { localAPIError(w,500,err) }
				return
			}
			writeJSON(w,map[string]any{"ok":true,"credential":uuid})
			return
		}
		if len(parts)!=1 { http.NotFound(w,r); return }
		switch r.Method {
		case http.MethodPut:
			var input struct { Name *string `json:"name"`; Enabled *bool `json:"enabled"`; ExpiresAt json.RawMessage `json:"expires_at"`; QuotaBytes *int64 `json:"quota_bytes"`; SpeedLimit *int64 `json:"speed_limit_mbps"`; DeviceLimit *int `json:"device_limit"` }
			if err:=decodeLocalJSON(w,r,&input); err!=nil { localAPIError(w,400,err); return }
			if input.Name != nil { name := strings.TrimSpace(*input.Name); if name == "" || len(name) > 128 { localAPIError(w,422,errors.New("name must contain 1-128 characters")); return } }
			if (input.QuotaBytes != nil && *input.QuotaBytes < 0) || (input.SpeedLimit != nil && *input.SpeedLimit < 0) || (input.DeviceLimit != nil && *input.DeviceLimit < 0) { localAPIError(w,422,errors.New("limits must not be negative")); return }
			var updated LocalUser
			found := false
			err := a.localStore.Update(func(data *LocalStoreData) error {
				for i:=range data.Users { if data.Users[i].ID==id {
					found = true
					u:=&data.Users[i]
					if input.Name!=nil { u.Name=strings.TrimSpace(*input.Name); data.PolicyApplyPending=true }
					if input.Enabled!=nil { u.Enabled=*input.Enabled; data.PolicyApplyPending=true }
					if len(input.ExpiresAt)>0 {
						if strings.TrimSpace(string(input.ExpiresAt)) == "null" { u.ExpiresAt=nil } else {
							var expiry time.Time
							if err := json.Unmarshal(input.ExpiresAt, &expiry); err != nil { return fmt.Errorf("expires_at must be an RFC3339 timestamp or null: %w", err) }
							u.ExpiresAt=&expiry
						}
						data.PolicyApplyPending=true
					}
					if input.QuotaBytes!=nil { u.QuotaBytes=*input.QuotaBytes; data.PolicyApplyPending=true }
					if input.SpeedLimit!=nil { u.SpeedLimit=*input.SpeedLimit; data.PolicyApplyPending=true }
					if input.DeviceLimit!=nil { u.DeviceLimit=*input.DeviceLimit; data.PolicyApplyPending=true }
					u.UpdatedAt=time.Now().UTC()
					updated=*u; return nil
				} }
				return errors.New("local user not found")
			})
			if err!=nil { if !found { http.NotFound(w,r) } else { localAPIError(w,422,err) }; return }
			writeJSON(w,map[string]any{"ok":true,"user":maskedLocalUser(updated)})
		case http.MethodDelete:
			found := false
			err := a.localStore.Update(func(data *LocalStoreData) error {
				for i:=range data.Users { if data.Users[i].ID==id {
					data.Users=append(data.Users[:i],data.Users[i+1:]...)
					data.PolicyApplyPending=true
					found=true; return nil
				} }
				return errors.New("local user not found")
			})
			if err!=nil { if !found { http.NotFound(w,r) } else { localAPIError(w,500,err) }; return }
			writeJSON(w,map[string]any{"ok":true})
		default: methodNotAllowed(w)
		}
	})
}

func decodeLocalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body==nil { return errors.New("request body is required") }
	r.Body=http.MaxBytesReader(w,r.Body,maxLocalAPIRequest)
	dec:=json.NewDecoder(r.Body); dec.DisallowUnknownFields()
	if err:=dec.Decode(dst); err!=nil { return err }
	if err:=dec.Decode(new(any)); err!=io.EOF { return errors.New("request must contain one JSON object") }
	return nil
}
func methodNotAllowed(w http.ResponseWriter) { http.Error(w,"method not allowed",http.StatusMethodNotAllowed) }
func localModeRequired(w http.ResponseWriter) { writeJSONStatus(w,http.StatusConflict,map[string]any{"ok":false,"error":"local management API is available only when XBOARD_ENABLED=false"}) }
func localAPIError(w http.ResponseWriter, code int, err error) { writeJSONStatus(w,code,map[string]any{"ok":false,"error":err.Error()}) }
func newLocalUUID() (string,error) {
	var b [16]byte
	if _,err:=rand.Read(b[:]); err!=nil { return "",err }
	b[6]=(b[6]&0x0f)|0x40; b[8]=(b[8]&0x3f)|0x80
	h:=hex.EncodeToString(b[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s",h[:8],h[8:12],h[12:16],h[16:20],h[20:]),nil
}
func maskedLocalUser(u LocalUser) LocalUser { u.UUID=""; return u }
func redactLocalSettings(in map[string]any) map[string]any {
	if in==nil { return nil }
	out:=make(map[string]any,len(in))
	for k,v:=range in {
		lower:=strings.ToLower(k)
		if strings.Contains(lower,"password") || strings.Contains(lower,"private") || strings.Contains(lower,"secret") || strings.Contains(lower,"uuid") || strings.Contains(lower,"key") { out[k]="[write-only]"; continue }
		if nested,ok:=v.(map[string]any); ok { out[k]=redactLocalSettings(nested) } else if list,ok:=v.([]any); ok { out[k]=redactLocalSettingsList(list) } else { out[k]=v }
	}
	return out
}

 
// restoreLocalSettings makes redacted write-only values round-trip safely through
// the management UI. A literal "[write-only]" keeps the previous stored secret.
func redactLocalSettingsList(input []any) []any {
	out := make([]any, len(input))
	for i, value := range input {
		switch item := value.(type) {
		case map[string]any:
			out[i] = redactLocalSettings(item)
		case []any:
			out[i] = redactLocalSettingsList(item)
		default:
			out[i] = value
		}
	}
	return out
}

func restoreLocalSettings(input, previous map[string]any) map[string]any {
	if input == nil { return nil }
	out := make(map[string]any, len(input))
	for key, value := range input {
		if marker, ok := value.(string); ok && marker == "[write-only]" {
			if old, exists := previous[key]; exists { out[key] = old; continue }
		}
		if nested, ok := value.(map[string]any); ok {
			oldNested, _ := previous[key].(map[string]any)
			out[key] = restoreLocalSettings(nested, oldNested)
		} else if list, ok := value.([]any); ok {
			oldList, _ := previous[key].([]any)
			out[key] = restoreLocalSettingsList(list, oldList)
		} else {
			out[key] = value
		}
	}
	return out
}

func restoreLocalSettingsList(input, previous []any) []any {
	out := make([]any, len(input))
	for i, value := range input {
		switch item := value.(type) {
		case map[string]any:
			var old map[string]any
			if i < len(previous) { old, _ = previous[i].(map[string]any) }
			out[i] = restoreLocalSettings(item, old)
		case []any:
			var old []any
			if i < len(previous) { old, _ = previous[i].([]any) }
			out[i] = restoreLocalSettingsList(item, old)
		default:
			out[i] = value
		}
	}
	return out
}

func redactGeneratedConfig(config map[string]any) {
	if experimental, ok := config["experimental"].(map[string]any); ok {
		if api, ok := experimental["v2ray_api"].(map[string]any); ok {
			if stats, ok := api["stats"].(map[string]any); ok {
				if users, ok := stats["users"].([]any); ok {
					for i := range users { users[i] = "[write-only]" }
					stats["users"] = users
				}
			}
		}
	}
	inbounds, _ := config["inbounds"].([]any)
	for _, rawInbound := range inbounds {
		inbound, _ := rawInbound.(map[string]any)
		users, _ := inbound["users"].([]any)
		for _, rawUser := range users {
			user, _ := rawUser.(map[string]any)
			for _, key := range []string{"name", "uuid", "password", "username"} {
				if _, exists := user[key]; exists { user[key] = "[write-only]" }
			}
		}
		if tls, ok := inbound["tls"].(map[string]any); ok {
			if reality, ok := tls["reality"].(map[string]any); ok {
				if _, exists := reality["private_key"]; exists { reality["private_key"] = "[write-only]" }
			}
		}
	}
}
