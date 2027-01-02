package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testLocalUUID = "123e4567-e89b-12d3-a456-426614174000"

func TestOpenLocalStoreCreatesPrivateFileAndReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "local.json")
	store, err := openLocalStore(path)
	if err != nil { t.Fatal(err) }
	data := store.Snapshot()
	if data.SchemaVersion != localStoreSchemaVersion || data.NextUserID != 1 || len(data.Users) != 0 {
		t.Fatalf("unexpected initial data: %#v", data)
	}
	data.Users = append(data.Users, LocalUser{
		ID: 1, Name: "test-user", UUID: testLocalUUID, Enabled: true,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	})
	data.NextUserID = 2
	if err := store.Replace(data); err != nil { t.Fatal(err) }
	info, err := os.Stat(path)
	if err != nil { t.Fatal(err) }
	if info.Mode().Perm() != 0600 { t.Fatalf("file mode = %o, want 600", info.Mode().Perm()) }
	reloaded, err := openLocalStore(path)
	if err != nil { t.Fatal(err) }
	got := reloaded.Snapshot()
	if len(got.Users) != 1 || got.Users[0].UUID != testLocalUUID || got.NextUserID != 2 {
		t.Fatalf("data did not persist: %#v", got)
	}
}

func TestLocalStoreRejectsCorruptAndUnknownSchema(t *testing.T) {
	for name, content := range map[string]string{
		"corrupt": "{not-json",
		"future-schema": `{"schema_version":99,"next_user_id":1,"users":[]}`,
		"unknown-field": `{"schema_version":1,"next_user_id":1,"users":[],"unexpected":true}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "local.json")
			if err := os.WriteFile(path, []byte(content), 0600); err != nil { t.Fatal(err) }
			if _, err := openLocalStore(path); err == nil { t.Fatal("expected invalid store to be rejected") }
		})
	}
}

func TestValidateLocalStoreRejectsInvalidUsersAndNodes(t *testing.T) {
	base := LocalStoreData{SchemaVersion: 1, NextUserID: 2, Users: []LocalUser{{
		ID: 1, Name: "user", UUID: testLocalUUID,
	}}}
	cases := []struct{name string; mutate func(*LocalStoreData)}{
		{"invalid UUID", func(d *LocalStoreData) { d.Users[0].UUID = "not-a-uuid" }},
		{"duplicate ID", func(d *LocalStoreData) { d.Users = append(d.Users, d.Users[0]) }},
		{"negative speed", func(d *LocalStoreData) { d.Users[0].SpeedLimit = -1 }},
		{"unknown protocol", func(d *LocalStoreData) { d.Node = &LocalNodeConfig{ID:"n1",Name:"node",Protocol:"unsupported",Listen:"::",ListenPort:443,Transport:"tcp",TLSMode:"tls"} }},
		{"invalid port", func(d *LocalStoreData) { d.Node = &LocalNodeConfig{ID:"n1",Name:"node",Protocol:"vless",Listen:"::",ListenPort:70000,Transport:"tcp",TLSMode:"tls"} }},
		{"unsupported transport", func(d *LocalStoreData) { d.Node = &LocalNodeConfig{ID:"n1",Name:"node",Protocol:"vless",Listen:"::",ListenPort:443,Transport:"xhttp",TLSMode:"tls"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := base
			data.Users = append([]LocalUser(nil), base.Users...)
			tc.mutate(&data)
			if err := validateLocalStoreData(data); err == nil { t.Fatal("expected validation error") }
		})
	}
}

func TestLocalStoreReplaceDoesNotAcceptEmptyPath(t *testing.T) {
	if _, err := openLocalStore(" "); err == nil || !strings.Contains(err.Error(), "LOCAL_DATA_PATH") {
		t.Fatalf("expected empty path error, got %v", err)
	}
}
