package main

import (
	"strings"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSumTraffic(t *testing.T) {
	last := map[string]Counters{
		"user-a": {Up: 120, Down: 340},
		"user-b": {Up: 80, Down: 60},
	}
	if got := sumTraffic(last, true); got != 200 {
		t.Fatalf("upload total = %d, want 200", got)
	}
	if got := sumTraffic(last, false); got != 400 {
		t.Fatalf("download total = %d, want 400", got)
	}
}

func TestLogRingRedactsTokenAndKeepsTail(t *testing.T) {
	t.Setenv("XBOARD_SERVER_TOKEN", "secret-token")
	r := &logRing{}
	for i := 0; i < 305; i++ {
		line := "log line"
		if i == 304 { line = "request token=secret-token" }
		_, _ = r.Write([]byte(line + "\n"))
	}
	got := r.tail(300)
	if len(got) != 300 {
		t.Fatalf("tail length = %d, want 300", len(got))
	}
	if strings.Contains(strings.Join(got, "\n"), "secret-token") {
		t.Fatal("dashboard log contains unredacted server token")
	}
	if !strings.Contains(got[len(got)-1], "[REDACTED]") {
		t.Fatalf("last line was not redacted: %q", got[len(got)-1])
	}
}

func TestRemoteWebBindRequiresCredentials(t *testing.T) {
	t.Setenv("WEB_ADDR", "0.0.0.0:9090")
	t.Setenv("WEB_USERNAME", "")
	t.Setenv("WEB_PASSWORD", "")
	if err := startWeb(&Adapter{}); err == nil {
		t.Fatal("expected remote bind without credentials to fail")
	}
}

func TestWebConfigRequiresLoopbackAndCredentialPair(t *testing.T) {
	if err := validateWebConfig("127.0.0.1:9090", "admin", "strong-password"); err != nil {
		t.Fatalf("loopback HTTP behind reverse proxy should be allowed: %v", err)
	}
	if err := validateWebConfig("0.0.0.0:9090", "admin", "strong-password"); err == nil {
		t.Fatal("expected public bind to be rejected; TLS belongs on the VPS reverse proxy")
	}
	if err := validateWebConfig("127.0.0.1:9090", "admin", ""); err == nil {
		t.Fatal("expected incomplete Basic Auth credentials to be rejected")
	}
	if err := validateWebConfig("127.0.0.1:9090", "", ""); err != nil {
		t.Fatalf("loopback SSH-tunnel access without Basic Auth should remain supported: %v", err)
	}
}


func TestStandaloneModeBlocksPanelAndCoreControls(t *testing.T) {
	a := &Adapter{cfg: Settings{XboardEnabled: false}}
	if err := requireXboardMode(a); err == nil {
		t.Fatal("standalone mode must block Xboard sync and Core start/restart actions")
	}
	a.cfg.XboardEnabled = true
	if err := requireXboardMode(a); err != nil {
		t.Fatalf("Xboard mode should allow panel actions: %v", err)
	}
}

func TestProtectedWebHandlerEnforcesAuthOriginAndSecurityHeaders(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/local/users", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handler := protectWebHandler(mux, "admin", "correct-horse-battery")

	unauthenticated := httptest.NewRecorder()
	handler.ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "/api/local/users", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthenticated.Code)
	}
	if unauthenticated.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("401 response is missing Basic Auth challenge")
	}

	wrongCredentials := httptest.NewRecorder()
	wrongRequest := httptest.NewRequest(http.MethodGet, "/api/local/users", nil)
	wrongRequest.SetBasicAuth("admin", "wrong-password")
	handler.ServeHTTP(wrongCredentials, wrongRequest)
	if wrongCredentials.Code != http.StatusUnauthorized {
		t.Fatalf("wrong credentials status = %d, want 401", wrongCredentials.Code)
	}

	crossOrigin := httptest.NewRecorder()
	crossRequest := httptest.NewRequest(http.MethodPost, "http://panel.example/api/local/users", nil)
	crossRequest.Host = "panel.example"
	crossRequest.Header.Set("Origin", "https://attacker.example")
	crossRequest.SetBasicAuth("admin", "correct-horse-battery")
	handler.ServeHTTP(crossOrigin, crossRequest)
	if crossOrigin.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", crossOrigin.Code)
	}

	allowed := httptest.NewRecorder()
	allowedRequest := httptest.NewRequest(http.MethodGet, "/api/local/users", nil)
	allowedRequest.SetBasicAuth("admin", "correct-horse-battery")
	handler.ServeHTTP(allowed, allowedRequest)
	if allowed.Code != http.StatusNoContent {
		t.Fatalf("authenticated status = %d, want 204", allowed.Code)
	}
	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options": "DENY",
		"Referrer-Policy": "no-referrer",
		"Cache-Control": "no-store",
	} {
		if got := allowed.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}
