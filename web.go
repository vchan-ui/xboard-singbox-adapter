package main

import (
	"embed"
	"crypto/subtle"
	"io/fs"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html
var webAssets embed.FS

type logRing struct {
	mu sync.Mutex
	lines []string
}
func redactSecrets(value string) string {
	if token := os.Getenv("XBOARD_SERVER_TOKEN"); token != "" { value = strings.ReplaceAll(value, token, "[REDACTED]") }
	return value
}

func (r *logRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line == "" { continue }
		line = redactSecrets(line)
		r.lines = append(r.lines, line)
		if len(r.lines) > 300 { r.lines = r.lines[len(r.lines)-300:] }
	}
	return len(p), nil
}
func (r *logRing) tail(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n > len(r.lines) { n = len(r.lines) }
	out := append([]string(nil), r.lines[len(r.lines)-n:]...)
	return out
}
var dashboardLogs = &logRing{}

func startWeb(a *Adapter) error {
	addr := strings.TrimSpace(env("WEB_ADDR", "127.0.0.1:9090"))
	user, pass := os.Getenv("WEB_USERNAME"), os.Getenv("WEB_PASSWORD")
	if err := validateWebConfig(addr, user, pass); err != nil {
		return err
	}
	webFS, err := fs.Sub(webAssets, "web")
	if err != nil { return err }
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" { http.NotFound(w, r); return }
		http.FileServer(http.FS(webFS)).ServeHTTP(w, r)
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet { http.Error(w, "method not allowed", http.StatusMethodNotAllowed); return }
		a.mu.Lock()
		running := a.child != nil
		status := map[string]any{
			"version": "v0.4.0", "running": running, "manually_stopped": a.manualStopped,
			"run_mode": map[bool]string{true: "xboard", false: "standalone"}[a.cfg.XboardEnabled],
			"xboard_enabled": a.cfg.XboardEnabled,
			"node_id": a.cfg.NodeID, "node_type": a.cfg.NodeType,
			"panel": a.cfg.BaseURL, "listen_port": a.config.ServerPort,
			"users": len(a.users), "poll_seconds": a.cfg.PollSeconds,
			"stats_addr": a.cfg.StatsAddr, "last_sync": a.lastSync,
			"last_error": redactSecrets(a.lastError), "traffic_up": sumTraffic(a.state.Last, true), "traffic_down": sumTraffic(a.state.Last, false), "system_metrics": a.systemMetrics, "last_status": a.lastStatus, "status_error": redactSecrets(a.statusError),
		}
		a.mu.Unlock()
		writeJSON(w, status)
	})
	mux.HandleFunc("/api/traffic", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet { http.Error(w, "method not allowed", http.StatusMethodNotAllowed); return }
		a.mu.Lock()
		samples := append([]TrafficSample(nil), a.trafficHistory...)
		a.mu.Unlock()
		writeJSON(w, map[string]any{"samples": samples})
	})
	mux.HandleFunc("/api/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet { http.Error(w, "method not allowed", http.StatusMethodNotAllowed); return }
		writeJSON(w, map[string]any{"lines": dashboardLogs.tail(150)})
	})
	mux.HandleFunc("/api/sync", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { http.Error(w, "method not allowed", http.StatusMethodNotAllowed); return }
		if err := requireXboardMode(a); err != nil {
			writeJSONStatus(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if err := a.syncOnce(); err != nil {
			a.mu.Lock(); a.lastError = err.Error(); a.mu.Unlock()
			writeJSONStatus(w, http.StatusBadGateway, map[string]any{"ok": false, "error": redactSecrets(err.Error())})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "message": "配置同步完成"})
	})
	mux.HandleFunc("/api/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { http.Error(w, "method not allowed", http.StatusMethodNotAllowed); return }
		if err := requireXboardMode(a); err != nil {
			writeJSONStatus(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		a.syncMu.Lock()
		defer a.syncMu.Unlock()
		a.mu.Lock()
		a.manualStopped = false
		running := a.child != nil
		a.mu.Unlock()
		if !running { if err := a.startSingBox(); err != nil { a.mu.Lock(); a.lastError = err.Error(); a.mu.Unlock(); writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": redactSecrets(err.Error())}); return } }
		writeJSON(w, map[string]any{"ok": true, "message": "sing-box 已启动"})
	})
	mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { http.Error(w, "method not allowed", http.StatusMethodNotAllowed); return }
		a.syncMu.Lock()
		defer a.syncMu.Unlock()
		a.mu.Lock()
		a.manualStopped = true
		child := a.child
		a.mu.Unlock()
		if child != nil && child.Process != nil {
			if err := child.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) { writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": redactSecrets(err.Error())}); return }
			deadline := time.Now().Add(3*time.Second)
			for a.isSingBoxRunning() && time.Now().Before(deadline) { time.Sleep(50*time.Millisecond) }
			if a.isSingBoxRunning() { writeJSONStatus(w, http.StatusGatewayTimeout, map[string]any{"ok": false, "error": "timed out waiting for sing-box to exit"}); return }
		}
		writeJSON(w, map[string]any{"ok": true, "message": "sing-box 已停止；配置同步仍会继续"})
	})
	mux.HandleFunc("/api/restart", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { http.Error(w, "method not allowed", http.StatusMethodNotAllowed); return }
		if err := requireXboardMode(a); err != nil {
			writeJSONStatus(w, http.StatusConflict, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		a.syncMu.Lock()
		defer a.syncMu.Unlock()
		a.mu.Lock()
		a.manualStopped = false
		child := a.child
		a.mu.Unlock()
		if child != nil && child.Process != nil {
			if err := child.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": redactSecrets(err.Error())}); return
			}
			deadline := time.Now().Add(3*time.Second)
			for a.isSingBoxRunning() && time.Now().Before(deadline) { time.Sleep(50*time.Millisecond) }
			if a.isSingBoxRunning() { writeJSONStatus(w, http.StatusGatewayTimeout, map[string]any{"ok": false, "error": "timed out waiting for sing-box to exit"}); return }
		}
		if err := a.startSingBox(); err != nil {
			a.mu.Lock(); a.lastError = err.Error(); a.mu.Unlock()
			writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()}); return
		}
		writeJSON(w, map[string]any{"ok": true, "message": "sing-box 已重启"})
	})

	handler := protectWebHandler(mux, user, pass)
	listener, err := net.Listen("tcp", addr)
	if err != nil { return errors.New("failed to bind Web UI listener; verify WEB_ADDR and port availability") }
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5*time.Second}
	log.Printf("Web UI local HTTP listener started")
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && serveErr != http.ErrServerClosed {
			log.Printf("Web UI stopped: %v", serveErr)
		}
	}()
	return nil
}

func protectWebHandler(next http.Handler, user, pass string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		if (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete || r.Method == http.MethodPatch) && r.Header.Get("Origin") != "" {
			origin, err := url.Parse(r.Header.Get("Origin"))
			if err != nil || origin.Host != r.Host || (origin.Scheme != "http" && origin.Scheme != "https") {
				http.Error(w, "cross-origin request rejected", http.StatusForbidden)
				return
			}
		}
		if user != "" || pass != "" {
			u, p, ok := r.BasicAuth()
			if !ok || subtle.ConstantTimeCompare([]byte(u), []byte(user)) != 1 || subtle.ConstantTimeCompare([]byte(p), []byte(pass)) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="Xboard Adapter"`)
				http.Error(w, "authentication required", http.StatusUnauthorized)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func validateWebConfig(addr, user, pass string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil { return fmt.Errorf("WEB_ADDR must be host:port: %w", err) }
	ip := net.ParseIP(host)
	isLoopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	if !isLoopback {
		return errors.New("Web UI must bind to loopback only; expose it through the VPS HTTPS reverse proxy")
	}
	if (strings.TrimSpace(user) == "") != (strings.TrimSpace(pass) == "") {
		return errors.New("WEB_USERNAME and WEB_PASSWORD must be configured together")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any) { writeJSONStatus(w, http.StatusOK, v) }
func writeJSONStatus(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func sumTraffic(last map[string]Counters, upload bool) int64 {
	var total int64
	for _, c := range last { if upload { total += c.Up } else { total += c.Down } }
	return total
}

func requireXboardMode(a *Adapter) error {
	if a == nil || !a.cfg.XboardEnabled {
		return errors.New("该操作需要启用 Xboard 联动；独立 WebUI 模式暂不提供节点配置编辑和 sing-box 启停功能")
	}
	return nil
}
