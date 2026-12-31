package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sameFileContent(path string, expected []byte) bool {
	actual, err := os.ReadFile(path)
	return err == nil && string(actual) == string(expected)
}

func TestApplyConfigTransactionBacksUpAndInstalls(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "config.json")
	backup := active + ".backup"
	if err := os.WriteFile(active, []byte("old-config"), 0600); err != nil { t.Fatal(err) }
	activated := false
	err := applyConfigTransaction(active, backup, []byte("new-config"), func() error {
		activated = true
		if !sameFileContent(active, []byte("new-config")) { t.Fatal("candidate config was not installed before activation") }
		return nil
	}, nil)
	if err != nil { t.Fatal(err) }
	if !activated { t.Fatal("activation callback was not called") }
	if !sameFileContent(active, []byte("new-config")) { t.Fatal("active config does not contain candidate") }
	if !sameFileContent(backup, []byte("old-config")) { t.Fatal("previous config was not backed up") }
}

func TestApplyConfigTransactionRestoresFilesAndRuntimeOnFailure(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "config.json")
	backup := active + ".backup"
	if err := os.WriteFile(active, []byte("known-good"), 0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(backup, []byte("older-backup"), 0600); err != nil { t.Fatal(err) }
	reactivated := false
	err := applyConfigTransaction(active, backup, []byte("bad-candidate"), func() error {
		return os.ErrInvalid
	}, func() error {
		reactivated = true
		if !sameFileContent(active, []byte("known-good")) { t.Fatal("runtime recovery ran before config restoration") }
		return nil
	})
	if err == nil { t.Fatal("expected activation error") }
	if !reactivated { t.Fatal("previous runtime was not reactivated") }
	if !sameFileContent(active, []byte("known-good")) { t.Fatal("active config was not restored") }
	if !sameFileContent(backup, []byte("older-backup")) { t.Fatal("previous rollback point was not restored") }
}

func TestApplyConfigTransactionWithoutPreviousConfigRemovesFailedCandidate(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "config.json")
	backup := active + ".backup"
	err := applyConfigTransaction(active, backup, []byte("candidate"), func() error {
		return os.ErrInvalid
	}, nil)
	if err == nil { t.Fatal("expected activation error") }
	if _, err := os.Stat(active); !os.IsNotExist(err) { t.Fatalf("failed candidate should be removed, stat err=%v", err) }
	if _, err := os.Stat(backup); !os.IsNotExist(err) { t.Fatalf("backup should not be created without an old config, stat err=%v", err) }
}

func TestRollbackConfigTransactionSwapsCurrentAndBackup(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "config.json")
	backup := active + ".backup"
	if err := os.WriteFile(active, []byte("new-config"), 0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(backup, []byte("old-config"), 0600); err != nil { t.Fatal(err) }
	err := rollbackConfigTransaction(active, backup, func() error { return nil }, nil)
	if err != nil { t.Fatal(err) }
	if !sameFileContent(active, []byte("old-config")) { t.Fatal("old config was not restored") }
	if !sameFileContent(backup, []byte("new-config")) { t.Fatal("current config was not retained as next rollback point") }
}

func TestRollbackConfigTransactionRestoresPairOnActivationFailure(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "config.json")
	backup := active + ".backup"
	if err := os.WriteFile(active, []byte("current"), 0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(backup, []byte("previous"), 0600); err != nil { t.Fatal(err) }
	reactivated := false
	err := rollbackConfigTransaction(active, backup, func() error { return os.ErrInvalid }, func() error {
		reactivated = true
		if !sameFileContent(active, []byte("current")) { t.Fatal("current config not restored before reactivation") }
		return nil
	})
	if err == nil { t.Fatal("expected activation error") }
	if !reactivated { t.Fatal("previous runtime was not reactivated") }
	if !sameFileContent(active, []byte("current")) || !sameFileContent(backup, []byte("previous")) {
		t.Fatal("config pair was not restored after failed rollback")
	}
}

func TestStandaloneApplyAPIRequiresExplicitConfirmation(t *testing.T) {
	server := newLocalAPITestServer(t, false)
	defer server.Close()
	req, err := http.NewRequest(http.MethodPost, server.URL+"/api/local/config/apply", strings.NewReader(`{"confirm":false}`))
	if err != nil { t.Fatal(err) }
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity { t.Fatalf("apply status=%d, want 422", resp.StatusCode) }
}
