package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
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
	resp,err:=http.Get(s.URL+"/api/local/users"); if err!=nil { t.Fatal(err) }; defer resp.Body.Close()
	if resp.StatusCode!=http.StatusConflict { t.Fatalf("status=%d, want 409",resp.StatusCode) }
}

 
func TestRestoreLocalSettingsPreservesRedactedSecrets(t *testing.T) {
	previous := map[string]any{
		"server_name": "edge.example.com",
		"private_key": "stored-private-key",
		"nested": map[string]any{"password": "stored-password"},
	}
	input := map[string]any{
		"server_name": "edge.example.com",
		"private_key": "[write-only]",
		"nested": map[string]any{"password": "[write-only]"},
	}
	got := restoreLocalSettings(input, previous)
	if got["private_key"] != "stored-private-key" { t.Fatalf("private key was not preserved: %#v", got) }
	nested, _ := got["nested"].(map[string]any)
	if nested["password"] != "stored-password" { t.Fatalf("nested password was not preserved: %#v", nested) }
}
