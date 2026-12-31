package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sagernet/sing-box/experimental/v2rayapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type Settings struct {
	BaseURL, Token, NodeID, NodeType  string
	SingBoxBin, ConfigPath, StatePath string
	StatsAddr, CertFile, KeyFile      string
	WSURL, WSToken                    string
	PollSeconds                       int
	XboardEnabled                    bool
}

type XClient struct {
	cfg  Settings
	http *http.Client
}
type User struct {
	ID          int64  `json:"id"`
	UUID        string `json:"uuid"`
	SpeedLimit  int64  `json:"speed_limit"` // Xboard speed_limit is Mbps; zero means unlimited.
	DeviceLimit int    `json:"device_limit"`
}
type UserResponse struct {
	Users []User `json:"users"`
}
type ConfigResponse struct {
	BaseConfig struct {
		PushInterval int `json:"push_interval"`
		PullInterval int `json:"pull_interval"`
	} `json:"base_config"`
	ServerPort      int            `json:"server_port"`
	Network         string         `json:"network"`
	NetworkSettings map[string]any `json:"networkSettings"`
	TLS             int            `json:"tls"`
	Flow            string         `json:"flow"`
	TLSSettings     map[string]any `json:"tls_settings"`
	Host            string         `json:"host"`
	ServerName      string         `json:"server_name"`
	Version         int            `json:"version"`
	UpMbps          int            `json:"up_mbps"`
	DownMbps        int            `json:"down_mbps"`
	Obfs            string         `json:"obfs"`
	ObfsPassword    string         `json:"obfs-password"`
	Cipher          string         `json:"cipher"`
	Plugin          string         `json:"plugin"`
	PluginOpt       string         `json:"plugin_opts"`
	ServerKey       string         `json:"server_key"`
	CongestionControl string       `json:"congestion_control"`
	PaddingScheme   json.RawMessage `json:"padding_scheme"`
	ListenIP        string         `json:"listen_ip"`
}
type State struct {
	Last map[string]Counters `json:"last"`
}
type Counters struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}
type TrafficSample struct {
	At int64 `json:"at"`
	Up int64 `json:"up"`
	Down int64 `json:"down"`
}

type Adapter struct {
	cfg            Settings
	localStore     *LocalStore
	api            *XClient
	mu             sync.Mutex
	applyMu        sync.Mutex
	users          []User
	config         ConfigResponse
	lastConfigHash string
	lastPush       time.Time
	state          State
	child          *exec.Cmd
	childStartedAt time.Time
	childLastExit  string
	childLastError string
	standaloneRestartAttemptAt time.Time
	standaloneRestartFailures int
	syncMu         sync.Mutex
	lastSync       time.Time
	lastError      string
	manualStopped  bool
	trafficHistory []TrafficSample
	lastStatus time.Time
	systemMetrics SystemMetrics
	statusError string
	deviceSnapshot map[string][]string
	deviceSnapshotAt time.Time
	deviceSnapshotReady bool
	websocketConnected bool
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
func loadSettings() (Settings, error) {
	s := Settings{BaseURL: strings.TrimRight(env("XBOARD_BASE_URL", ""), "/"), Token: env("XBOARD_SERVER_TOKEN", ""), NodeID: env("XBOARD_NODE_ID", ""), NodeType: strings.ToLower(env("XBOARD_NODE_TYPE", "")), SingBoxBin: env("SINGBOX_BIN", "sing-box"), ConfigPath: env("SINGBOX_CONFIG_PATH", "/etc/sing-box/config.json"), StatePath: env("STATE_PATH", "/var/lib/xboard-adapter/state.json"), StatsAddr: env("SINGBOX_STATS_ADDR", "127.0.0.1:10085"), CertFile: env("TLS_CERT_FILE", "/etc/xboard/certs/fullchain.pem"), KeyFile: env("TLS_KEY_FILE", "/etc/xboard/certs/privkey.pem"), PollSeconds: 60, XboardEnabled: strings.EqualFold(env("XBOARD_ENABLED", "true"), "true"), WSURL: strings.TrimSpace(os.Getenv("XBOARD_WS_URL")), WSToken: strings.TrimSpace(os.Getenv("XBOARD_WS_TOKEN"))}
	if n, e := strconv.Atoi(env("POLL_SECONDS", "60")); e == nil && n >= 10 {
		s.PollSeconds = n
	}
	statsHost, _, statsErr := net.SplitHostPort(s.StatsAddr)
	statsIP := net.ParseIP(statsHost)
	if statsErr != nil || statsIP == nil || !statsIP.IsLoopback() {
		return s, errors.New("SINGBOX_STATS_ADDR must bind to a loopback address; the local Stats RPC is unauthenticated")
	}
	if s.XboardEnabled && (s.BaseURL == "" || s.Token == "" || s.NodeID == "") {
		return s, errors.New("XBOARD_BASE_URL, XBOARD_SERVER_TOKEN and XBOARD_NODE_ID are required when XBOARD_ENABLED=true")
	}
	if s.XboardEnabled && (s.WSURL == "") != (s.WSToken == "") {
		return s, errors.New("XBOARD_WS_URL and XBOARD_WS_TOKEN must be configured together")
	}
	if s.XboardEnabled && s.WSURL != "" {
		u, err := url.Parse(s.WSURL)
		if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" || u.Port() == "" {
			return s, errors.New("XBOARD_WS_URL must be a valid ws:// or wss:// URL including host and port")
		}
	}
	if s.XboardEnabled {
		nodeID, err := strconv.ParseInt(s.NodeID, 10, 64)
		if err != nil || nodeID <= 0 {
			return s, errors.New("XBOARD_NODE_ID must be a positive numeric node ID")
		}
		if !supportedNodeType(s.NodeType) {
			return s, fmt.Errorf("unsupported XBOARD_NODE_TYPE %q; supported: vless, trojan, hysteria, socks, shadowsocks, vmess, tuic, anytls", s.NodeType)
		}
	}
	return s, nil
}

func mustNodeID(raw string) int64 {
	n, _ := strconv.ParseInt(raw, 10, 64)
	return n
}

func supportedNodeType(t string) bool {
	switch t {
	case "vless", "trojan", "hysteria", "socks", "shadowsocks", "vmess", "tuic", "anytls":
		return true
	default:
		return false
	}
}

// loadDotEnv reads a simple KEY=VALUE file from the working directory.
// Existing process environment variables always take precedence.
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) { return nil }
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") { continue }
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok { return fmt.Errorf("%s:%d: expected KEY=VALUE", path, lineNo) }
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if key == "" { return fmt.Errorf("%s:%d: empty environment key", path, lineNo) }
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			unquoted, err := strconv.Unquote(value)
			if err != nil { return fmt.Errorf("%s:%d: invalid quoted value: %w", path, lineNo, err) }
			value = unquoted
		} else if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
			value = value[1:len(value)-1]
		}
		if _, exists := os.LookupEnv(key); !exists {
			if err := os.Setenv(key, value); err != nil { return err }
		}
	}
	return scanner.Err()
}

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if err := loadDotEnv(".env"); err != nil { log.Fatalf("load .env: %v", err) }
	log.SetOutput(io.MultiWriter(os.Stdout, dashboardLogs))
	cfg, err := loadSettings()
	if err != nil {
		log.Fatal(err)
	}
	a := &Adapter{cfg: cfg, api: &XClient{cfg: cfg, http: &http.Client{Timeout: 20 * time.Second}}, state: State{Last: map[string]Counters{}}}
	if !cfg.XboardEnabled {
		localPath := env("LOCAL_DATA_PATH", "/var/lib/xboard-adapter/local.json")
		store, storeErr := openLocalStore(localPath)
		if storeErr != nil { log.Fatalf("open standalone local store: %v", storeErr) }
		a.localStore = store
	}
	_ = a.loadState()
	if cfg.XboardEnabled {
		log.Printf("adapter started in Xboard mode: node_type=%s node_id=%s", cfg.NodeType, cfg.NodeID)
	} else {
		log.Printf("adapter started in standalone WebUI mode; Xboard API and NodeWorker are disabled")
	}
	if err := startWeb(a); err != nil {
		log.Fatalf("start Web UI: %v", err)
	}
	if !cfg.XboardEnabled {
		go a.runStandaloneWorker(context.Background())
		select {}
	}
	if err := a.loop(); err != nil {
		log.Fatal(err)
	}
}
func (a *Adapter) endpoint(path string) string {
	return a.cfg.BaseURL + "/api/v1/server/UniProxy/" + path
}
func redactValue(value, secret string) string {
	if secret == "" {
		return value
	}
	return strings.ReplaceAll(value, secret, "[REDACTED]")
}

func (x *XClient) request(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	u, err := url.Parse(x.endpoint(path))
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("token", x.cfg.Token)
	q.Set("node_id", x.cfg.NodeID)
	q.Set("node_type", x.cfg.NodeType)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	r, err := x.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Xboard HTTP request failed: %s", redactValue(err.Error(), x.cfg.Token))
	}
	return r, nil
}
func (x *XClient) endpoint(path string) string {
	return strings.TrimRight(x.cfg.BaseURL, "/") + "/api/v1/server/UniProxy/" + path
}
func (x *XClient) get(path string, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := x.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		return fmt.Errorf("Xboard GET %s: HTTP %d: %s", path, r.StatusCode, redactValue(string(b), x.cfg.Token))
	}
	return json.NewDecoder(r.Body).Decode(out)
}
func (x *XClient) post(path string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := x.request(ctx, http.MethodPost, path, strings.NewReader(string(b)))
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		return fmt.Errorf("Xboard POST %s: HTTP %d: %s", path, r.StatusCode, redactValue(string(body), x.cfg.Token))
	}
	io.Copy(io.Discard, r.Body)
	return nil
}
func (a *Adapter) loop() error {
	if err := a.syncOnce(); err != nil {
		log.Printf("initial sync failed (will retry): %v", err)
	}
	if a.cfg.WSURL != "" {
		wsClient := &XboardWSClient{URL: a.cfg.WSURL, Token: a.cfg.WSToken, NodeID: mustNodeID(a.cfg.NodeID), Report: a.collectOnlineDevicePayload, OnDevices: a.setDeviceSnapshot, OnState: a.setWebSocketConnected}
		go wsClient.Run(context.Background())
		log.Printf("Xboard WebSocket device synchronization enabled")
	} else {
		log.Printf("Xboard WebSocket device synchronization disabled: XBOARD_WS_URL/XBOARD_WS_TOKEN not configured")
	}
	t := time.NewTicker(time.Duration(a.cfg.PollSeconds) * time.Second)
	defer t.Stop()
	for range t.C {
		if err := a.syncOnce(); err != nil {
			log.Printf("sync failed: %v", err)
		}
	}
	return nil
}
func (a *Adapter) syncOnce() (retErr error) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	defer func() {
		a.mu.Lock()
		if retErr != nil { a.lastError = retErr.Error() } else { a.lastError = ""; a.lastSync = time.Now() }
		a.mu.Unlock()
	}()
	var c ConfigResponse
	if err := a.api.get("config", &c); err != nil {
		return err
	}
	var u UserResponse
	if err := a.api.get("user", &u); err != nil {
		return err
	}
	if err := validateUserLimits(u.Users); err != nil {
		return err
	}
	if a.cfg.NodeType == "hysteria" && c.Version != 2 {
		return fmt.Errorf("Xboard node is type=hysteria but version=%d; set Hysteria version to 2 for Hysteria2", c.Version)
	}
	cfgBytes, err := a.buildConfig(c, u.Users)
	if err != nil {
		return err
	}
	hash := fmt.Sprintf("%x", sum(cfgBytes))
	if hash != a.lastConfigHash {
		if err := a.installConfig(cfgBytes); err != nil {
			return err
		}
		a.lastConfigHash = hash
		log.Printf("sing-box config updated; users=%d", len(u.Users))
	} else if !a.isSingBoxRunning() && !a.isManualStopped() {
		if err := a.startSingBox(); err != nil {
			return err
		}
	}
	// User metadata can change without changing the generated inbound config.
	// Update the user view before sending metadata-only device and speed policies;
	// SyncDeviceLimits does not refresh the authoritative WebSocket IP snapshot.
	a.mu.Lock()
	a.config = c
	a.users = append([]User(nil), u.Users...)
	a.mu.Unlock()

	if err := a.pushUserDeviceLimitsToCore(); err != nil {
		log.Printf("sync Xboard user device limits to sing-box: %v", err)
	}
	if err := a.pushUserSpeedLimitsToCore(); err != nil {
		log.Printf("sync Xboard user speed limits to sing-box: %v", err)
	}

	if a.lastPush.IsZero() || time.Since(a.lastPush) >= time.Duration(max(c.BaseConfig.PushInterval, 10))*time.Second {
		if err := a.collectAndPush(); err != nil {
			return err
		}
		// Keep the HTTP /alive path as a fallback while the WebSocket is
		// disconnected. Xboard clears a node's device records on WS close;
		// without this fallback other nodes would temporarily see an incomplete
		// global device snapshot and could admit excess devices.
		if !a.isWebSocketConnected() {
			if err := a.collectAndPushAlive(); err != nil {
				return err
			}
		}
		a.lastPush = time.Now()
	}
	statusInterval := time.Duration(max(c.BaseConfig.PushInterval, 60)) * time.Second
	a.mu.Lock()
	statusDue := a.lastStatus.IsZero() || time.Since(a.lastStatus) >= statusInterval
	a.mu.Unlock()
	if statusDue {
		metrics, err := collectSystemMetrics()
		if err != nil {
			a.mu.Lock()
			a.statusError = err.Error()
			a.mu.Unlock()
			log.Printf("system metrics collection failed: %v", err)
		} else if err := a.api.post("status", metrics); err != nil {
			a.mu.Lock()
			a.statusError = err.Error()
			a.mu.Unlock()
			log.Printf("Xboard status report failed: %v", err)
		} else {
			a.mu.Lock()
			a.systemMetrics = metrics
			a.lastStatus = time.Now()
			a.statusError = ""
			a.mu.Unlock()
		}
	}
	return nil
}
func sum(b []byte) []byte { h := sha256Sum(b); return h[:] }
func (a *Adapter) buildConfig(c ConfigResponse, users []User) ([]byte, error) {
	userStats := make([]string, 0, len(users))
	inboundUsers := make([]any, 0, len(users))
	for _, u := range users {
		if u.UUID == "" {
			continue
		}
		userStats = append(userStats, u.UUID)
		switch a.cfg.NodeType {
		case "vless", "vmess":
			x := map[string]any{"name": u.UUID, "uuid": u.UUID}
			if a.cfg.NodeType == "vless" && c.Flow != "" {
				x["flow"] = c.Flow
			}
			inboundUsers = append(inboundUsers, x)
		case "trojan", "hysteria", "anytls":
			inboundUsers = append(inboundUsers, map[string]any{"name": u.UUID, "password": u.UUID})
		case "tuic":
			inboundUsers = append(inboundUsers, map[string]any{"name": u.UUID, "uuid": u.UUID, "password": u.UUID})
		case "socks":
			inboundUsers = append(inboundUsers, map[string]any{"username": u.UUID, "password": u.UUID})
		case "shadowsocks":
			password, err := shadowsocksUserPassword(c, u.UUID)
			if err != nil {
				return nil, err
			}
			inboundUsers = append(inboundUsers, map[string]any{"name": u.UUID, "password": password})
		}
	}
	in := map[string]any{"type": a.cfg.NodeType, "tag": "node-in", "listen": first(c.ListenIP, "::"), "listen_port": c.ServerPort, "users": inboundUsers}
	if c.ServerPort < 1 {
		return nil, errors.New("Xboard config missing server_port")
	}
	if a.cfg.NodeType == "shadowsocks" {
		if c.Cipher == "" {
			return nil, errors.New("Cedar shadowsocks config missing cipher")
		}
		if c.Plugin != "" {
			return nil, fmt.Errorf("Cedar Shadowsocks plugin %q is not supported by sing-box inbound; disable the server-side plugin or use a compatible backend", c.Plugin)
		}
		in["method"] = c.Cipher
		if strings.HasPrefix(c.Cipher, "2022-blake3-") {
			if c.ServerKey == "" {
				return nil, fmt.Errorf("Cedar did not return server_key for Shadowsocks 2022 cipher %q; check Cedar server config generation", c.Cipher)
			}
			in["password"] = c.ServerKey
		} else if len(users) > 0 {
			// sing-box requires a top-level password even when named users are configured.
			// Keep it aligned with the first Cedar user; per-user accounting uses users[].name.
			in["password"] = users[0].UUID
		} else {
			// sing-box requires a top-level Shadowsocks password even when no
			// Xboard users remain. Derive an unpublished sentinel from the node
			// secret so the empty-user state cannot retain the previous credential.
			sentinel := sha256.Sum256([]byte(a.cfg.Token + ":" + a.cfg.NodeID + ":no-active-users"))
			in["password"] = base64.StdEncoding.EncodeToString(sentinel[:])
		}
	}
	if a.cfg.NodeType == "tuic" {
		in["congestion_control"] = first(c.CongestionControl, "cubic")
		in["auth_timeout"] = "3s"
		in["zero_rtt_handshake"] = false
		in["heartbeat"] = "3s"
	}
	if a.cfg.NodeType == "anytls" {
		padding, err := stringArray(c.PaddingScheme)
		if err != nil {
			return nil, fmt.Errorf("invalid Cedar AnyTLS padding_scheme: %w", err)
		}
		if len(padding) > 0 {
			in["padding_scheme"] = padding
		}
	}
	if strings.EqualFold(c.Network, "tcp") && c.NetworkSettings != nil {
		header, _ := c.NetworkSettings["header"].(map[string]any)
		headerType := strings.ToLower(mapString(header, "type"))
		if headerType != "" && headerType != "none" {
			return nil, fmt.Errorf("Cedar TCP header type %q is not supported by this sing-box adapter; disable TCP header obfuscation or use a supported transport", headerType)
		}
	}
	if c.Network != "" && !strings.EqualFold(c.Network, "tcp") {
		tr, err := transport(c.Network, c.NetworkSettings)
		if err != nil {
			return nil, err
		}
		if tr != nil {
			in["transport"] = tr
		}
	}
	if a.cfg.NodeType == "hysteria" {
		in["type"] = "hysteria2"
		in["tls"] = tlsConfig(c.ServerName, a.cfg.CertFile, a.cfg.KeyFile)
		if c.UpMbps > 0 {
			in["up_mbps"] = c.UpMbps
		}
		if c.DownMbps > 0 {
			in["down_mbps"] = c.DownMbps
		}
		if c.Obfs != "" && c.ObfsPassword != "" {
			in["obfs"] = map[string]any{"type": c.Obfs, "password": c.ObfsPassword}
		}
	} else if a.cfg.NodeType == "trojan" {
		in["tls"] = tlsConfig(first(c.ServerName, c.Host), a.cfg.CertFile, a.cfg.KeyFile)
	} else if a.cfg.NodeType == "tuic" || a.cfg.NodeType == "anytls" {
		serverName := first(c.ServerName, mapString(c.TLSSettings, "server_name"))
		if serverName == "" {
			return nil, fmt.Errorf("%s requires tls_settings.server_name", a.cfg.NodeType)
		}
		in["tls"] = tlsConfig(serverName, a.cfg.CertFile, a.cfg.KeyFile)
	} else if a.cfg.NodeType == "socks" {
		// Cedar SOCKS subscription credentials are UUID:UUID. sing-box SOCKS
		// inbound has no TLS field; the protocol is served as SOCKS5 with auth.
		if c.TLS != 0 {
			return nil, errors.New("Cedar SOCKS TLS is enabled, but sing-box SOCKS inbound does not support TLS; disable TLS for this node")
		}
	} else if a.cfg.NodeType == "shadowsocks" {
		// Shadowsocks TLS is not part of the sing-box inbound protocol.
	} else {
		switch c.TLS {
		case 0:
		case 1:
			in["tls"] = tlsConfig(mapString(c.TLSSettings, "server_name"), a.cfg.CertFile, a.cfg.KeyFile)
		case 2:
			rs := c.TLSSettings
			priv := mapString(rs, "private_key")
			serverName := mapString(rs, "server_name")
			target := mapString(rs, "server_port")
			if priv == "" || serverName == "" || target == "" {
				return nil, fmt.Errorf("%s Reality requires private_key, server_name and server_port in tls_settings", a.cfg.NodeType)
			}
			host, port, ok := strings.Cut(target, ":")
			if !ok {
				host = target
				port = "443"
			}
			pn, _ := strconv.Atoi(port)
			if pn == 0 {
				pn = 443
			}
			short := mapString(rs, "short_id")
			reality := map[string]any{"enabled": true, "handshake": map[string]any{"server": host, "server_port": pn}, "private_key": priv}
			if short != "" {
				reality["short_id"] = []string{short}
			}
			in["tls"] = map[string]any{"enabled": true, "server_name": serverName, "reality": reality}
		default:
			return nil, fmt.Errorf("unsupported VLESS tls mode %d", c.TLS)
		}
	}
	root := map[string]any{"log": map[string]any{"level": "info", "timestamp": true}, "inbounds": []any{in}, "outbounds": []any{map[string]any{"type": "direct", "tag": "direct"}}, "route": map[string]any{"final": "direct"}, "experimental": map[string]any{"v2ray_api": map[string]any{"listen": a.cfg.StatsAddr, "stats": map[string]any{"enabled": true, "users": userStats}}}}
	b, err := json.MarshalIndent(root, "", "  ")
	return b, err
}
func transport(network string, settings map[string]any) (map[string]any, error) {
	if settings == nil {
		return nil, fmt.Errorf("network %s configured but networkSettings is empty; configure transport settings in Xboard", network)
	}
	switch strings.ToLower(network) {
	case "ws":
		t := map[string]any{"type": "ws"}
		if p := mapString(settings, "path"); p != "" {
			t["path"] = p
		}
		if h, ok := settings["headers"]; ok {
			t["headers"] = h
		}
		return t, nil
	case "grpc":
		t := map[string]any{"type": "grpc"}
		if s := mapString(settings, "serviceName"); s != "" {
			t["service_name"] = s
		}
		if s := mapString(settings, "service_name"); s != "" {
			t["service_name"] = s
		}
		return t, nil
	case "httpupgrade":
		t := map[string]any{"type": "httpupgrade"}
		if p := mapString(settings, "path"); p != "" {
			t["path"] = p
		}
		return t, nil
	default:
		return nil, fmt.Errorf("transport %q is not implemented in this first adapter build", network)
	}
}
func shadowsocksUserPassword(c ConfigResponse, uuid string) (string, error) {
	if !strings.HasPrefix(c.Cipher, "2022-blake3-") {
		return uuid, nil
	}
	keyLen := 0
	switch c.Cipher {
	case "2022-blake3-aes-128-gcm":
		keyLen = 16
	case "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
		keyLen = 32
	default:
		return "", fmt.Errorf("unsupported Shadowsocks 2022 cipher %q", c.Cipher)
	}
	if len(uuid) < keyLen {
		return "", fmt.Errorf("UUID length %d is shorter than required Shadowsocks 2022 user key length %d", len(uuid), keyLen)
	}
	return base64.StdEncoding.EncodeToString([]byte(uuid[:keyLen])), nil
}

func stringArray(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var values []string
	if err := json.Unmarshal(raw, &values); err == nil {
		return values, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err == nil {
		if strings.TrimSpace(value) == "" {
			return nil, nil
		}
		return strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n"), nil
	}
	return nil, fmt.Errorf("expected a string or an array of strings")
}

func tlsConfig(serverName, cert, key string) map[string]any {
	return map[string]any{"enabled": true, "server_name": serverName, "certificate_path": cert, "key_path": key}
}
func mapString(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	v, _ := m[k].(string)
	return v
}
func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
func (a *Adapter) installConfig(data []byte) error {
	if err := os.MkdirAll(filepath.Dir(a.cfg.ConfigPath), 0755); err != nil {
		return err
	}
	tmp := a.cfg.ConfigPath + ".new"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	check := exec.Command(a.cfg.SingBoxBin, "check", "-c", tmp)
	out, err := check.CombinedOutput()
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("sing-box check failed: %v: %s", err, string(out))
	}
	if err := os.Rename(tmp, a.cfg.ConfigPath); err != nil {
		return err
	}
	a.mu.Lock()
	stopped := a.manualStopped
	child := a.child
	a.mu.Unlock()
	if stopped { return nil }
	if child != nil && child.Process != nil {
		if err := child.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) { return err }
		deadline := time.Now().Add(3 * time.Second)
		for a.isSingBoxRunning() && time.Now().Before(deadline) { time.Sleep(50 * time.Millisecond) }
		if a.isSingBoxRunning() { return errors.New("timed out waiting for previous sing-box process to exit") }
	}
	return a.startSingBox()
}
func (a *Adapter) startSingBox() error {
	a.mu.Lock()
	alreadyRunning := a.child != nil
	a.mu.Unlock()
	if alreadyRunning { return errors.New("managed sing-box is already running") }
	cmd := exec.Command(a.cfg.SingBoxBin, "run", "-c", a.cfg.ConfigPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start sing-box: %w", err)
	}
	a.mu.Lock()
	a.child = cmd
	a.childStartedAt = time.Now().UTC()
	a.childLastError = ""
	a.mu.Unlock()
	go func() {
		err := cmd.Wait()
		exitText := "exited successfully"
		if err != nil {
			exitText = err.Error()
			log.Printf("sing-box exited: %v", err)
		}
		a.mu.Lock()
		if a.child == cmd {
			a.child = nil
			a.childLastExit = exitText
			if err != nil { a.childLastError = err.Error() } else { a.childLastError = "" }
		}
		a.mu.Unlock()
	}()
	time.Sleep(700 * time.Millisecond)
	if !a.isSingBoxRunning() {
		return errors.New("sing-box exited immediately after start; inspect its logs")
	}
	return nil
}
func (a *Adapter) collectAndPush() error {
	conn, err := grpc.NewClient(a.cfg.StatsAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req := &v2rayapi.QueryStatsRequest{Patterns: []string{`^user>>>.*>>>traffic>>>(uplink|downlink)$`}, Regexp: true}
	resp := new(v2rayapi.QueryStatsResponse)
	if err := conn.Invoke(ctx, "/v2ray.core.app.stats.command.StatsService/QueryStats", req, resp); err != nil {
		return fmt.Errorf("query sing-box stats: %w", err)
	}
	byUUID := map[string]Counters{}
	for _, s := range resp.Stat {
		parts := strings.Split(s.Name, ">>>")
		if len(parts) != 4 || parts[0] != "user" {
			continue
		}
		c := byUUID[parts[1]]
		switch parts[3] {
		case "uplink":
			c.Up = s.Value
		case "downlink":
			c.Down = s.Value
		}
		byUUID[parts[1]] = c
	}
	a.mu.Lock()
	users := append([]User(nil), a.users...)
	previous := State{Last: make(map[string]Counters, len(a.state.Last))}
	for k, v := range a.state.Last { previous.Last[k] = v }
	a.mu.Unlock()
	ids := map[string]int64{}
	for _, u := range users {
		ids[u.UUID] = u.ID
	}
	payload := map[string][2]int64{}
	var sampleUp, sampleDown int64
	next := State{Last: map[string]Counters{}}
	for uuid, cur := range byUUID {
		if _, ok := ids[uuid]; !ok {
			continue
		}
		prev := previous.Last[uuid]
		up := cur.Up - prev.Up
		down := cur.Down - prev.Down
		if up < 0 {
			up = cur.Up
		}
		if down < 0 {
			down = cur.Down
		}
		sampleUp += up
		sampleDown += down
		if up > 0 || down > 0 {
			payload[strconv.FormatInt(ids[uuid], 10)] = [2]int64{up, down}
		}
		next.Last[uuid] = cur
	}
	if len(payload) > 0 {
		if err := a.api.post("push", payload); err != nil {
			return err
		}
	}
	a.mu.Lock()
	a.state = next
	err = a.saveState()
	if err == nil {
		a.trafficHistory = append(a.trafficHistory, TrafficSample{At: time.Now().UnixMilli(), Up: sampleUp, Down: sampleDown})
		if len(a.trafficHistory) > 60 { a.trafficHistory = a.trafficHistory[len(a.trafficHistory)-60:] }
	}
	a.mu.Unlock()
	return err
}
// buildAlivePayload translates the core's UUID-keyed live IP snapshot into
// Xboard's numeric-user-ID payload. Including an empty list for a known user
// explicitly clears that user's devices on this node after their last session ends.
func buildAlivePayload(users []User, stats []*v2rayapi.Stat) map[string][]string {
	byUUID := make(map[string][]string, len(users))
	for _, user := range users {
		if user.UUID != "" && user.ID > 0 {
			byUUID[user.UUID] = nil
		}
	}
	for _, stat := range stats {
		if stat == nil {
			continue
		}
		parts := strings.SplitN(stat.Name, ">>>", 4)
		if len(parts) != 4 || parts[0] != "online" || parts[2] != "ip" || parts[1] == "" || parts[3] == "" {
			continue
		}
		if _, ok := byUUID[parts[1]]; !ok {
			continue
		}
		byUUID[parts[1]] = append(byUUID[parts[1]], parts[3])
	}
	idByUUID := make(map[string]string, len(users))
	for _, user := range users {
		if user.UUID != "" && user.ID > 0 {
			idByUUID[user.UUID] = strconv.FormatInt(user.ID, 10)
		}
	}
	payload := make(map[string][]string, len(byUUID))
	for uuid, ips := range byUUID {
		unique := make(map[string]struct{}, len(ips))
		for _, ip := range ips {
			unique[ip] = struct{}{}
		}
		normalized := make([]string, 0, len(unique))
		for ip := range unique {
			normalized = append(normalized, ip)
		}
		sort.Strings(normalized)
		payload[idByUUID[uuid]] = normalized
	}
	return payload
}

func (a *Adapter) collectOnlineDevicePayload(ctx context.Context) (map[string][]string, error) {
	conn, err := grpc.NewClient(a.cfg.StatsAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil { return nil, err }
	defer conn.Close()
	queryCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	request := new(v2rayapi.QueryStatsRequest)
	response := new(v2rayapi.QueryStatsResponse)
	if err := conn.Invoke(queryCtx, "/v2ray.core.app.stats.command.StatsService/QueryOnlineIPs", request, response); err != nil {
		return nil, fmt.Errorf("query sing-box online IPs: %w", err)
	}
	a.mu.Lock()
	users := append([]User(nil), a.users...)
	a.mu.Unlock()
	if len(users) == 0 { return map[string][]string{}, nil }
	return buildAlivePayload(users, response.Stat), nil
}

func (a *Adapter) collectAndPushAlive() error {
	payload, err := a.collectOnlineDevicePayload(context.Background())
	if err != nil { return err }
	if len(payload) == 0 { return nil }
	if err := a.api.post("alive", payload); err != nil {
		return fmt.Errorf("report online IPs to Xboard: %w", err)
	}
	return nil
}

func (a *Adapter) setWebSocketConnected(connected bool) {
	a.mu.Lock()
	wasConnected := a.websocketConnected
	a.websocketConnected = connected
	a.mu.Unlock()
	if connected {
		log.Printf("Xboard WebSocket authenticated; waiting for a fresh global device snapshot")
		return
	}
	if wasConnected {
		// Xboard may clear this node's device records when its WebSocket closes.
		// Invalidate the cached global snapshot immediately so Core fails open
		// instead of enforcing a now-incomplete cross-node device view.
		if err := a.invalidateDeviceSnapshotInCore(); err != nil {
			log.Printf("invalidate stale Xboard device snapshot in sing-box: %v", err)
		}
	}
	log.Printf("Xboard WebSocket disconnected; HTTP alive fallback will maintain node device state")
}

func (a *Adapter) isWebSocketConnected() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.websocketConnected
}

func (a *Adapter) setDeviceSnapshot(snapshot map[string][]string) {
	a.mu.Lock()
	a.deviceSnapshot = snapshot
	a.deviceSnapshotAt = time.Now()
	a.deviceSnapshotReady = true
	a.mu.Unlock()
	if err := a.pushDeviceSnapshotToCore(); err != nil {
		log.Printf("sync Xboard global device snapshot to sing-box: %v", err)
	}
}

func buildDeviceStateRequest(users []User, snapshot map[string][]string) *v2rayapi.QueryStatsResponse {
	request := new(v2rayapi.QueryStatsResponse)
	for _, user := range users {
		if user.UUID == "" || user.ID <= 0 {
			continue
		}
		request.Stat = append(request.Stat, &v2rayapi.Stat{Name: "limit>>>" + user.UUID, Value: int64(user.DeviceLimit)})
		ips := snapshot[strconv.FormatInt(user.ID, 10)]
		if len(ips) == 0 {
			request.Stat = append(request.Stat, &v2rayapi.Stat{Name: "device>>>" + user.UUID + ">>>", Value: 1})
			continue
		}
		for _, ip := range ips {
			request.Stat = append(request.Stat, &v2rayapi.Stat{Name: "device>>>" + user.UUID + ">>>" + ip, Value: 1})
		}
	}
	return request
}

const maxXboardSpeedLimitMbps int64 = 1<<32 - 1

func validateUserLimits(users []User) error {
	for _, user := range users {
		if user.SpeedLimit < 0 || user.SpeedLimit > maxXboardSpeedLimitMbps {
			return fmt.Errorf("user %q has invalid speed_limit %d Mbps", user.UUID, user.SpeedLimit)
		}
		if user.DeviceLimit < 0 {
			return fmt.Errorf("user %q has negative device_limit %d", user.UUID, user.DeviceLimit)
		}
	}
	return nil
}

func buildDeviceLimitsRequest(users []User) *v2rayapi.QueryStatsResponse {
	request := new(v2rayapi.QueryStatsResponse)
	for _, user := range users {
		if user.UUID == "" {
			continue
		}
		request.Stat = append(request.Stat, &v2rayapi.Stat{Name: "limit>>>" + user.UUID, Value: int64(user.DeviceLimit)})
	}
	return request
}

func (a *Adapter) pushUserDeviceLimitsToCore() error {
	a.mu.Lock()
	users := append([]User(nil), a.users...)
	a.mu.Unlock()

	request := buildDeviceLimitsRequest(users)
	conn, err := grpc.NewClient(a.cfg.StatsAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	response := new(v2rayapi.QueryStatsResponse)
	if err := conn.Invoke(ctx, "/v2ray.core.app.stats.command.StatsService/SyncDeviceLimits", request, response); err != nil {
		return fmt.Errorf("sync Xboard device limits with sing-box Core: %w", err)
	}
	return nil
}

func buildUserSpeedLimitRequest(users []User) *v2rayapi.QueryStatsResponse {
	request := new(v2rayapi.QueryStatsResponse)
	for _, user := range users {
		if user.UUID == "" {
			continue
		}
		request.Stat = append(request.Stat, &v2rayapi.Stat{Name: "speed>>>" + user.UUID, Value: user.SpeedLimit})
	}
	return request
}

func (a *Adapter) pushUserSpeedLimitsToCore() error {
	a.mu.Lock()
	users := append([]User(nil), a.users...)
	a.mu.Unlock()

	request := buildUserSpeedLimitRequest(users)
	conn, err := grpc.NewClient(a.cfg.StatsAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	response := new(v2rayapi.QueryStatsResponse)
	if err := conn.Invoke(ctx, "/v2ray.core.app.stats.command.StatsService/SyncUserSpeedLimits", request, response); err != nil {
		return fmt.Errorf("sync user speed limits with sing-box Core: %w", err)
	}
	return nil
}

func (a *Adapter) invalidateDeviceSnapshotInCore() error {
	conn, err := grpc.NewClient(a.cfg.StatsAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	response := new(v2rayapi.QueryStatsResponse)
	if err := conn.Invoke(ctx, "/v2ray.core.app.stats.command.StatsService/InvalidateDeviceState", &v2rayapi.QueryStatsResponse{}, response); err != nil {
		return fmt.Errorf("invalidate device state in sing-box Core: %w", err)
	}
	return nil
}

func (a *Adapter) pushDeviceSnapshotToCore() error {
	a.mu.Lock()
	if !a.deviceSnapshotReady {
		a.mu.Unlock()
		return nil
	}
	users := append([]User(nil), a.users...)
	snapshot := make(map[string][]string, len(a.deviceSnapshot))
	for userID, ips := range a.deviceSnapshot {
		snapshot[userID] = append([]string(nil), ips...)
	}
	a.mu.Unlock()

	request := buildDeviceStateRequest(users, snapshot)
	conn, err := grpc.NewClient(a.cfg.StatsAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	response := new(v2rayapi.QueryStatsResponse)
	if err := conn.Invoke(ctx, "/v2ray.core.app.stats.command.StatsService/SyncDeviceState", request, response); err != nil {
		return fmt.Errorf("sync device state with sing-box Core: %w", err)
	}
	return nil
}

func (a *Adapter) loadState() error {
	b, e := os.ReadFile(a.cfg.StatePath)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, &a.state)
}
func (a *Adapter) saveState() error {
	if err := os.MkdirAll(filepath.Dir(a.cfg.StatePath), 0750); err != nil {
		return err
	}
	b, e := json.Marshal(a.state)
	if e != nil {
		return e
	}
	tmp := a.cfg.StatePath + ".tmp"
	if e = os.WriteFile(tmp, b, 0600); e != nil {
		return e
	}
	return os.Rename(tmp, a.cfg.StatePath)
}

// SHA-256 helper is isolated to keep configuration hashing deterministic.
func sha256Sum(b []byte) [32]byte { return sha256.Sum256(b) }

func (a *Adapter) isManualStopped() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.manualStopped
}

func (a *Adapter) isSingBoxRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.child != nil
}
