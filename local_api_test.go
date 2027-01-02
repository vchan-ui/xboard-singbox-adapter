package main

import (
	"encoding/json"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newLocalAPITestServer(t *testing.T, xboard bool) *httptest.Server {
	t.Helper()
	store, err := openLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled:xboard}, localStore:store}
	mux:=http.NewServeMux()
	registerLocalAPI(mux,a)
	return httptest.NewServer(mux)
}

func TestLocalUserCRUDNeverListsCredential(t *testing.T) {
	s:=newLocalAPITestServer(t,false); defer s.Close()
	resp,err:=http.Post(s.URL+"/api/local/users","application/json",strings.NewReader(`{"name":"alice"}`))
	if err!=nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode!=http.StatusCreated { t.Fatalf("create status=%d",resp.StatusCode) }
	var created struct { Credential string `json:"credential"`; User LocalUser `json:"user"` }
	if err:=json.NewDecoder(resp.Body).Decode(&created); err!=nil { t.Fatal(err) }
	if created.Credential=="" || created.User.UUID!="" { t.Fatalf("unexpected create response: %#v",created) }

	resp,err=http.Get(s.URL+"/api/local/users"); if err!=nil { t.Fatal(err) }; defer resp.Body.Close()
	var listed map[string]any
	if err:=json.NewDecoder(resp.Body).Decode(&listed); err!=nil { t.Fatal(err) }
	raw,_:=json.Marshal(listed)
	if strings.Contains(string(raw),created.Credential) { t.Fatal("user credential leaked from list endpoint") }

	req,_:=http.NewRequest(http.MethodPost,s.URL+"/api/local/users/1/rotate-credential",nil)
	resp,err=http.DefaultClient.Do(req); if err!=nil { t.Fatal(err) }; defer resp.Body.Close()
	if resp.StatusCode!=http.StatusOK { t.Fatalf("rotate status=%d",resp.StatusCode) }
}

func TestLocalConfigRejectsUnsupportedProtocolAndPersistsValidNode(t *testing.T) {
	s:=newLocalAPITestServer(t,false); defer s.Close()
	body:=`{"name":"test","enabled":true,"protocol":"unknown","listen":"::","listen_port":443,"transport":"tcp","tls_mode":"tls"}`
	req,_:=http.NewRequest(http.MethodPut,s.URL+"/api/local/config",strings.NewReader(body)); req.Header.Set("Content-Type","application/json")
	resp,err:=http.DefaultClient.Do(req); if err!=nil { t.Fatal(err) }; resp.Body.Close()
	if resp.StatusCode!=http.StatusUnprocessableEntity { t.Fatalf("invalid config status=%d",resp.StatusCode) }

	body=`{"name":"test","enabled":true,"protocol":"vless","listen":"::","listen_port":443,"transport":"tcp","tls_mode":"tls"}`
	req,_=http.NewRequest(http.MethodPut,s.URL+"/api/local/config",strings.NewReader(body)); req.Header.Set("Content-Type","application/json")
	resp,err=http.DefaultClient.Do(req); if err!=nil { t.Fatal(err) }; defer resp.Body.Close()
	if resp.StatusCode!=http.StatusOK { t.Fatalf("valid config status=%d",resp.StatusCode) }
}

func TestLocalAPIUnavailableInXboardMode(t *testing.T) {
	s:=newLocalAPITestServer(t,true); defer s.Close()
	for _, path := range []string{"/api/local/capabilities", "/api/local/config", "/api/local/users"} {
		resp, err := http.Get(s.URL + path)
		if err != nil { t.Fatal(err) }
		resp.Body.Close()
		if resp.StatusCode != http.StatusConflict { t.Errorf("%s status=%d, want 409", path, resp.StatusCode) }
	}
}

 
func TestRestoreLocalSettingsPreservesRedactedSecrets(t *testing.T) {
	previous := map[string]any{
		"server_name": "edge.example.com",
		"private_key": "stored-private-key",
		"nested": map[string]any{"password": "stored-password"},
		"certificates": []any{map[string]any{"private_key": "array-private-key"}},
	}
	input := map[string]any{
		"server_name": "edge.example.com",
		"private_key": "[write-only]",
		"nested": map[string]any{"password": "[write-only]"},
		"certificates": []any{map[string]any{"private_key": "[write-only]"}},
	}
	got := restoreLocalSettings(input, previous)
	if got["private_key"] != "stored-private-key" { t.Fatalf("private key was not preserved: %#v", got) }
	nested, _ := got["nested"].(map[string]any)
	if nested["password"] != "stored-password" { t.Fatalf("nested password was not preserved: %#v", nested) }
	certs, _ := got["certificates"].([]any)
	cert, _ := certs[0].(map[string]any)
	if cert["private_key"] != "array-private-key" { t.Fatalf("array secret was not preserved: %#v", cert) }
	redacted := redactLocalSettings(previous)
	redactedCerts, _ := redacted["certificates"].([]any)
	redactedCert, _ := redactedCerts[0].(map[string]any)
	if redactedCert["private_key"] != "[write-only]" { t.Fatalf("array secret was not redacted: %#v", redactedCert) }
}

 
func TestLocalUserCRUDAndConcurrentCreation(t *testing.T) {
	s := newLocalAPITestServer(t, false)
	defer s.Close()

	const count = 24
	var wg sync.WaitGroup
	errs := make(chan error, count)
	ids := make(chan int64, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := strings.NewReader(fmt.Sprintf(`{"name":"user-%d"}`, i))
			resp, err := http.Post(s.URL+"/api/local/users", "application/json", body)
			if err != nil { errs <- err; return }
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusCreated { errs <- fmt.Errorf("create status %d", resp.StatusCode); return }
			var result struct { User LocalUser `json:"user"` }
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil { errs <- err; return }
			ids <- result.User.ID
		}(i)
	}
	wg.Wait()
	close(errs); close(ids)
	for err := range errs { t.Error(err) }
	seen := map[int64]bool{}
	for id := range ids {
		if seen[id] { t.Errorf("duplicate allocated user ID %d", id) }
		seen[id] = true
	}
	if len(seen) != count { t.Fatalf("created %d users, want %d", len(seen), count) }

	req, _ := http.NewRequest(http.MethodPut, s.URL+"/api/local/users/1", strings.NewReader(`{"name":"renamed","enabled":false,"quota_bytes":1000,"speed_limit_mbps":20,"device_limit":3}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK { t.Fatalf("update status %d", resp.StatusCode) }

	req, _ = http.NewRequest(http.MethodDelete, s.URL+"/api/local/users/1", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK { t.Fatalf("delete status %d", resp.StatusCode) }

	req, _ = http.NewRequest(http.MethodDelete, s.URL+"/api/local/users/1", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound { t.Fatalf("delete missing user status %d, want 404", resp.StatusCode) }
}

func TestLocalConfigPreservesSecretsAcrossReadAndUpdate(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled:false}, localStore:store}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	s := httptest.NewServer(mux)
	defer s.Close()
	put := func(payload string) *http.Response {
		req, _ := http.NewRequest(http.MethodPut, s.URL+"/api/local/config", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil { t.Fatal(err) }
		return resp
	}
	first := put(`{"name":"edge","protocol":"vless","listen":"::","listen_port":443,"transport":"ws","tls_mode":"tls","tls_settings":{"private_key":"original-secret","server_name":"edge.example.com"},"transport_settings":{"path":"/initial"}}`)
	if first.StatusCode != http.StatusOK { t.Fatalf("initial config status %d", first.StatusCode) }
	first.Body.Close()

	get, err := http.Get(s.URL+"/api/local/config")
	if err != nil { t.Fatal(err) }
	var current struct { Node LocalNodeConfig `json:"node"` }
	if err := json.NewDecoder(get.Body).Decode(&current); err != nil { t.Fatal(err) }
	get.Body.Close()
	if current.Node.TLSSettings["private_key"] != "[write-only]" { t.Fatalf("secret was not redacted: %#v", current.Node.TLSSettings) }

	second := put(`{"name":"edge-renamed","protocol":"vless","listen":"::","listen_port":443,"transport":"ws","tls_mode":"tls","tls_settings":{"private_key":"[write-only]","server_name":"edge.example.com"},"transport_settings":{"path":"/changed"}}`)
	if second.StatusCode != http.StatusOK { t.Fatalf("update config status %d", second.StatusCode) }
	second.Body.Close()
	if got := store.Snapshot().Node.TLSSettings["private_key"]; got != "original-secret" {
		t.Fatalf("stored private key was overwritten: %#v", got)
	}
	if got := store.Snapshot().Node.TransportSettings["path"]; got != "/changed" {
		t.Fatalf("transport settings were not updated: %#v", got)
	}
}

 
func TestLocalUserExpiryCanBeCleared(t *testing.T) {
	s := newLocalAPITestServer(t, false)
	defer s.Close()
	resp, err := http.Post(s.URL+"/api/local/users", "application/json", strings.NewReader(`{"name":"expiry-test","expires_at":"2027-01-01T00:00:00Z"}`))
	if err != nil { t.Fatal(err) }
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated { t.Fatalf("create status %d", resp.StatusCode) }
	req, _ := http.NewRequest(http.MethodPut, s.URL+"/api/local/users/1", bytes.NewBufferString(`{"expires_at":null}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK { t.Fatalf("clear expiry status %d", resp.StatusCode) }
}

func TestLocalCapabilitiesDescribeImplementedStandaloneOptions(t *testing.T) {
	s := newLocalAPITestServer(t, false)
	defer s.Close()
	resp, err := http.Get(s.URL + "/api/local/capabilities")
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK { t.Fatalf("capabilities status=%d", resp.StatusCode) }
	var got struct {
		ImplementedProtocols []string `json:"implemented_protocols"`
		ImplementedCombinations map[string][]string `json:"implemented_combinations"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil { t.Fatal(err) }
	wantProtocols := []string{"vless", "vmess", "trojan", "socks"}
	if strings.Join(got.ImplementedProtocols, ",") != strings.Join(wantProtocols, ",") {
		t.Fatalf("implemented protocols = %v, want %v", got.ImplementedProtocols, wantProtocols)
	}
	if strings.Join(got.ImplementedCombinations["socks"], ",") != "tcp" {
		t.Fatalf("SOCKS transports = %v, want [tcp]", got.ImplementedCombinations["socks"])
	}
	if len(got.ImplementedCombinations["vless"]) != 4 {
		t.Fatalf("VLESS transports = %v, want four implemented transports", got.ImplementedCombinations["vless"])
	}
}

func TestLocalUserIdentityChangesScheduleCoreConfigApply(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "local.json"))
	if err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled:false}, localStore:store}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" { req.Header.Set("Content-Type", "application/json") }
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	resetPending := func() {
		t.Helper()
		if err := store.Update(func(data *LocalStoreData) error { data.PolicyApplyPending = false; return nil }); err != nil { t.Fatal(err) }
	}
	created := call(http.MethodPost, "/api/local/users", `{"name":"alice"}`)
	if created.Code != http.StatusCreated { t.Fatalf("create status=%d body=%s", created.Code, created.Body.String()) }
	if !store.Snapshot().PolicyApplyPending { t.Fatal("creating a user did not schedule active Core config apply") }

	resetPending()
	updated := call(http.MethodPut, "/api/local/users/1", `{"enabled":false}`)
	if updated.Code != http.StatusOK { t.Fatalf("update status=%d body=%s", updated.Code, updated.Body.String()) }
	if !store.Snapshot().PolicyApplyPending { t.Fatal("changing user enabled state did not schedule active Core config apply") }

	for _, tc := range []struct{name, body string}{
		{"expiry", `{"expires_at":"2027-02-01T00:00:00Z"}`},
		{"quota", `{"quota_bytes":2048}`},
		{"speed", `{"speed_limit_mbps":25}`},
		{"device limit", `{"device_limit":2}`},
	} {
		resetPending()
		updated := call(http.MethodPut, "/api/local/users/1", tc.body)
		if updated.Code != http.StatusOK { t.Fatalf("%s update status=%d body=%s", tc.name, updated.Code, updated.Body.String()) }
		if !store.Snapshot().PolicyApplyPending { t.Errorf("%s update did not schedule active Core policy/config refresh", tc.name) }
	}
	usage := call(http.MethodGet, "/api/local/usage", "")
	if usage.Code != http.StatusOK { t.Fatalf("usage status=%d body=%s", usage.Code, usage.Body.String()) }
	var usageResponse struct {
		Users []struct { User LocalUser `json:"user"` } `json:"users"`
	}
	if err := json.NewDecoder(usage.Body).Decode(&usageResponse); err != nil { t.Fatal(err) }
	if len(usageResponse.Users) != 1 { t.Fatalf("usage returned %d users, want 1", len(usageResponse.Users)) }
	gotUser := usageResponse.Users[0].User
	if gotUser.UUID != "" || gotUser.QuotaBytes != 2048 || gotUser.SpeedLimit != 25 || gotUser.DeviceLimit != 2 || gotUser.ExpiresAt == nil {
		t.Fatalf("usage endpoint did not expose safe updated user state: %#v", gotUser)
	}

	resetPending()
	beforeInvalidExpiry := store.Snapshot().Users[0]
	invalidExpiry := call(http.MethodPut, "/api/local/users/1", `{"name":"partial-change","enabled":false,"expires_at":"not-a-timestamp","quota_bytes":8192,"speed_limit_mbps":24,"device_limit":4}`)
	if invalidExpiry.Code != http.StatusUnprocessableEntity { t.Fatalf("invalid expiry update status=%d body=%s", invalidExpiry.Code, invalidExpiry.Body.String()) }
	afterInvalidExpiry := store.Snapshot()
	gotAfterInvalidExpiry := afterInvalidExpiry.Users[0]
	expiryUnchanged := (beforeInvalidExpiry.ExpiresAt == nil && gotAfterInvalidExpiry.ExpiresAt == nil) || (beforeInvalidExpiry.ExpiresAt != nil && gotAfterInvalidExpiry.ExpiresAt != nil && gotAfterInvalidExpiry.ExpiresAt.Equal(*beforeInvalidExpiry.ExpiresAt))
	if gotAfterInvalidExpiry.Name != beforeInvalidExpiry.Name || gotAfterInvalidExpiry.Enabled != beforeInvalidExpiry.Enabled || !expiryUnchanged || gotAfterInvalidExpiry.QuotaBytes != beforeInvalidExpiry.QuotaBytes || gotAfterInvalidExpiry.SpeedLimit != beforeInvalidExpiry.SpeedLimit || gotAfterInvalidExpiry.DeviceLimit != beforeInvalidExpiry.DeviceLimit || !gotAfterInvalidExpiry.UpdatedAt.Equal(beforeInvalidExpiry.UpdatedAt) {
		t.Fatalf("rejected expiry update partially mutated user: before=%#v after=%#v", beforeInvalidExpiry, gotAfterInvalidExpiry)
	}
	if afterInvalidExpiry.PolicyApplyPending { t.Fatal("rejected expiry update changed policy pending state") }
	missingUpdate := call(http.MethodPut, "/api/local/users/999", `{"name":"missing"}`)
	if missingUpdate.Code != http.StatusNotFound { t.Fatalf("missing user update status=%d, want 404", missingUpdate.Code) }

	resetPending()
	invalid := call(http.MethodPut, "/api/local/users/1", `{"quota_bytes":-1}`)
	if invalid.Code != http.StatusUnprocessableEntity { t.Fatalf("negative limit update status=%d, want 422", invalid.Code) }
	if store.Snapshot().PolicyApplyPending { t.Fatal("rejected user update changed pending state") }

	resetPending()
	rotated := call(http.MethodPost, "/api/local/users/1/rotate-credential", "")
	if rotated.Code != http.StatusOK { t.Fatalf("rotate status=%d body=%s", rotated.Code, rotated.Body.String()) }
	if !store.Snapshot().PolicyApplyPending { t.Fatal("credential rotation did not schedule active Core config apply") }

	resetPending()
	deleted := call(http.MethodDelete, "/api/local/users/1", "")
	if deleted.Code != http.StatusOK { t.Fatalf("delete status=%d body=%s", deleted.Code, deleted.Body.String()) }
	if !store.Snapshot().PolicyApplyPending { t.Fatal("deleting a user did not schedule active Core config apply") }
}


func TestStandaloneConfigPreviewAPIIsRedactedAndDoesNotApply(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "preview-store.json"))
	if err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled:false, StatsAddr:"127.0.0.1:10085"}, localStore:store}
	mux := http.NewServeMux()
	registerLocalAPI(mux,a)
	call := func(method,path,body string) *httptest.ResponseRecorder {
		t.Helper()
		req:=httptest.NewRequest(method,path,strings.NewReader(body))
		if body!="" { req.Header.Set("Content-Type","application/json") }
		rec:=httptest.NewRecorder()
		mux.ServeHTTP(rec,req)
		return rec
	}
	saved:=call(http.MethodPut,"/api/local/config",`{"name":"preview-node","enabled":true,"protocol":"vless","listen":"127.0.0.1","listen_port":443,"transport":"tcp","tls_mode":"reality","tls_settings":{"private_key":"preview-secret","server_name":"edge.example.com","handshake_server":"edge.example.com","handshake_port":443,"short_id":"aabbccdd"}}`)
	if saved.Code!=http.StatusOK { t.Fatalf("save config status=%d body=%s",saved.Code,saved.Body.String()) }
	created:=call(http.MethodPost,"/api/local/users",`{"name":"preview-user"}`)
	if created.Code!=http.StatusCreated { t.Fatalf("create user status=%d body=%s",created.Code,created.Body.String()) }
	preview:=call(http.MethodGet,"/api/local/config/preview","")
	if preview.Code!=http.StatusOK { t.Fatalf("preview status=%d body=%s",preview.Code,preview.Body.String()) }
	var response struct { Config map[string]any `json:"config"`; Applied bool `json:"applied"` }
	if err:=json.Unmarshal(preview.Body.Bytes(),&response); err!=nil { t.Fatal(err) }
	raw,_:=json.Marshal(response.Config)
	if strings.Contains(string(raw),"preview-secret") || strings.Contains(string(raw),"123e4567-e89b-42d3-a456-426614174000") {
		t.Fatalf("preview leaked a credential: %s",raw)
	}
	if response.Applied { t.Fatal("preview endpoint must not claim config was applied") }
	if _,err:=os.Stat(a.cfg.ConfigPath); !os.IsNotExist(err) && a.cfg.ConfigPath!="" {
		t.Fatalf("preview unexpectedly wrote a config file: %v",err)
	}
	if a.isSingBoxRunning() { t.Fatal("preview unexpectedly started Core") }
}


func TestLocalUserCredentialLifecycleIsWriteOnlyAndSchedulesApply(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "credential-lifecycle.json"))
	if err != nil { t.Fatal(err) }
	a := &Adapter{cfg: Settings{XboardEnabled:false}, localStore:store}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" { req.Header.Set("Content-Type", "application/json") }
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	created := call(http.MethodPost, "/api/local/users", `{"name":"credential-user"}`)
	if created.Code != http.StatusCreated { t.Fatalf("create status=%d body=%s", created.Code, created.Body.String()) }
	var createResult struct { Credential string `json:"credential"`; User LocalUser `json:"user"` }
	if err := json.Unmarshal(created.Body.Bytes(), &createResult); err != nil { t.Fatal(err) }
	if createResult.Credential == "" || createResult.User.UUID != "" { t.Fatalf("create response must return credential once and mask user: %+v", createResult) }
	firstCredential := createResult.Credential
	if !store.Snapshot().PolicyApplyPending { t.Fatal("creating a user did not schedule config apply") }

	listed := call(http.MethodGet, "/api/local/users", "")
	if listed.Code != http.StatusOK { t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String()) }
	if strings.Contains(listed.Body.String(), firstCredential) {
		t.Fatalf("list response leaked credential material: %s", listed.Body.String())
	}

	if err := store.Update(func(data *LocalStoreData) error { data.PolicyApplyPending = false; return nil }); err != nil { t.Fatal(err) }
	rotated := call(http.MethodPost, "/api/local/users/1/rotate-credential", "")
	if rotated.Code != http.StatusOK { t.Fatalf("rotate status=%d body=%s", rotated.Code, rotated.Body.String()) }
	var rotateResult struct { Credential string `json:"credential"` }
	if err := json.Unmarshal(rotated.Body.Bytes(), &rotateResult); err != nil { t.Fatal(err) }
	if rotateResult.Credential == "" || rotateResult.Credential == firstCredential { t.Fatal("rotation did not issue a new credential") }
	if got := store.Snapshot().Users[0].UUID; got != rotateResult.Credential { t.Fatal("rotated credential was not persisted") }
	if !store.Snapshot().PolicyApplyPending { t.Fatal("credential rotation did not schedule Core config apply") }

	listedAfterRotation := call(http.MethodGet, "/api/local/users", "")
	if strings.Contains(listedAfterRotation.Body.String(), rotateResult.Credential) { t.Fatal("list endpoint exposed rotated credential") }
	missing := call(http.MethodPost, "/api/local/users/999/rotate-credential", "")
	if missing.Code != http.StatusNotFound { t.Fatalf("missing-user rotation status=%d, want 404", missing.Code) }
}


func TestStandaloneUsageAPIExposesPersistedTrafficAndOperationalState(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "usage-api.json"))
	if err != nil { t.Fatal(err) }
	user := LocalUser{ID:1, Name:"usage-visible", UUID:"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Enabled:true, QuotaBytes:1<<30, UploadBytes:12345, DownloadBytes:67890, SpeedLimit:12, DeviceLimit:2}
	usageAt := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	syncAt := usageAt.Add(-time.Minute)
	if err := store.Update(func(data *LocalStoreData) error {
		data.Users = append(data.Users, user)
		data.NextUserID = 2
		data.UsageUpdatedAt = usageAt
		data.PolicyApplyPending = true
		data.PolicySyncUpdatedAt = syncAt
		data.PolicySyncError = "test policy sync failure"
		return nil
	}); err != nil { t.Fatal(err) }

	a := &Adapter{cfg:Settings{XboardEnabled:false}, localStore:store}
	mux := http.NewServeMux()
	registerLocalAPI(mux, a)
	req := httptest.NewRequest(http.MethodGet, "/api/local/usage", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK { t.Fatalf("usage status=%d body=%s", rec.Code, rec.Body.String()) }
	var got struct {
		Users []struct { User LocalUser `json:"user"`; OnlineIPs []string `json:"online_ips"` } `json:"users"`
		UpdatedAt time.Time `json:"updated_at"`
		CoreRunning bool `json:"core_running"`
		PolicyApplyPending bool `json:"policy_apply_pending"`
		PolicySyncUpdatedAt time.Time `json:"policy_sync_updated_at"`
		PolicySyncError string `json:"policy_sync_error"`
		OnlineError string `json:"online_error"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil { t.Fatal(err) }
	if len(got.Users)!=1 { t.Fatalf("usage returned %d users, want 1", len(got.Users)) }
	u:=got.Users[0].User
	if u.UUID!="" || u.UploadBytes!=12345 || u.DownloadBytes!=67890 || u.QuotaBytes!=1<<30 || u.SpeedLimit!=12 || u.DeviceLimit!=2 {
		t.Fatalf("usage API returned incomplete or unsafe user data: %#v", u)
	}
	if !got.UpdatedAt.Equal(usageAt) || got.CoreRunning || !got.PolicyApplyPending || !got.PolicySyncUpdatedAt.Equal(syncAt) || got.PolicySyncError!="test policy sync failure" {
		t.Fatalf("usage API operational state mismatch: %#v", got)
	}
	if got.OnlineError!="" { t.Fatalf("stopped Core should not report a live query error: %q", got.OnlineError) }
	if len(got.Users[0].OnlineIPs)!=0 { t.Fatalf("stopped Core unexpectedly returned online IPs: %#v", got.Users[0].OnlineIPs) }
}


func TestStandaloneUsageUIConsumesTrafficOnlineAndPolicyStatusContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("web", "index.html"))
	if err != nil { t.Fatal(err) }
	html := string(raw)
	required := []string{
		"d.core_running",
		"x.online_ips",
		"d.online_error",
		"u.upload_bytes",
		"u.download_bytes",
		"d.policy_apply_pending",
		"d.policy_sync_updated_at",
		"d.policy_sync_error",
		"Core 已停止",
		"读取失败",
		"策略同步失败",
		"等待应用",
		"流量统计更新于",
	}
	for _, marker := range required {
		if !strings.Contains(html, marker) {
			t.Errorf("standalone usage UI is missing API/status contract marker %q", marker)
		}
	}
}

func TestDecodeLocalJSONRejectsMalformedAmbiguousAndOversizedBodies(t *testing.T) {
	tests := []struct {
		name string
		body []byte
		wantError bool
	}{
		{name: "valid object", body: []byte(`{"name":"alice"}`)},
		{name: "malformed JSON", body: []byte(`{"name":`) , wantError: true},
		{name: "unknown field", body: []byte(`{"name":"alice","admin":true}`), wantError: true},
		{name: "trailing JSON value", body: []byte(`{"name":"alice"} {"name":"bob"}`), wantError: true},
		{name: "array instead of object", body: []byte(`[{"name":"alice"}]`), wantError: true},
		{name: "oversized body", body: bytes.Repeat([]byte(" "), maxLocalAPIRequest+1), wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/local/users", bytes.NewReader(tt.body))
			rec := httptest.NewRecorder()
			var input struct { Name string `json:"name"` }
			err := decodeLocalJSON(rec, req, &input)
			if (err != nil) != tt.wantError {
				t.Fatalf("decode error = %v, wantError=%v", err, tt.wantError)
			}
			if !tt.wantError && input.Name != "alice" {
				t.Fatalf("decoded name = %q, want alice", input.Name)
			}
		})
	}
}


func TestLocalAPIRejectsInvalidCreateExpiryAndUnknownFieldsWithoutMutation(t *testing.T) {
	store, err := openLocalStore(filepath.Join(t.TempDir(), "invalid-input-store.json"))
	if err != nil { t.Fatal(err) }
	mux := http.NewServeMux()
	registerLocalAPI(mux, &Adapter{cfg: Settings{XboardEnabled: false}, localStore: store})
	server := httptest.NewServer(mux)
	defer server.Close()

	request := func(method, path, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil { t.Fatal(err) }
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil { t.Fatal(err) }
		return resp
	}
	for _, tc := range []struct{name, body string}{
		{"invalid expiry", `{"name":"bad-expiry","expires_at":"tomorrow"}`},
		{"unknown user field", `{"name":"unknown-field","is_admin":true}`},
	} {
		resp := request(http.MethodPost, "/api/local/users", tc.body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest { t.Errorf("%s status=%d, want 400", tc.name, resp.StatusCode) }
		if snapshot := store.Snapshot(); len(snapshot.Users) != 0 || snapshot.NextUserID != 1 || snapshot.PolicyApplyPending {
			t.Errorf("%s mutated local store: %#v", tc.name, snapshot)
		}
	}

	config := request(http.MethodPut, "/api/local/config", `{"name":"edge","protocol":"vless","listen":"::","listen_port":443,"transport":"tcp","tls_mode":"none","unexpected":true}`)
	config.Body.Close()
	if config.StatusCode != http.StatusBadRequest { t.Fatalf("unknown node field status=%d, want 400", config.StatusCode) }
	if store.Snapshot().Node != nil { t.Fatal("rejected node config request mutated local store") }
}
