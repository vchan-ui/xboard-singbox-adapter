package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnvReadsValuesWithoutOverridingProcessEnv(t *testing.T) {
	t.Setenv("XBOARD_TEST_EXISTING", "process-value")
	path := filepath.Join(t.TempDir(), ".env")
	content := "# comment\nXBOARD_TEST_EXISTING=file-value\nXBOARD_TEST_NEW=plain\nXBOARD_TEST_QUOTED=\"value with spaces\"\nXBOARD_TEST_SINGLE='single value'\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil { t.Fatal(err) }
	if err := loadDotEnv(path); err != nil { t.Fatal(err) }
	if got := os.Getenv("XBOARD_TEST_EXISTING"); got != "process-value" { t.Fatalf("existing env overwritten: %q", got) }
	for key, want := range map[string]string{
		"XBOARD_TEST_NEW": "plain",
		"XBOARD_TEST_QUOTED": "value with spaces",
		"XBOARD_TEST_SINGLE": "single value",
	} {
		if got := os.Getenv(key); got != want { t.Errorf("%s = %q, want %q", key, got, want) }
		t.Cleanup(func(){ _ = os.Unsetenv(key) })
	}
}

func TestLoadDotEnvMissingFileIsOptional(t *testing.T) {
	if err := loadDotEnv(filepath.Join(t.TempDir(), "missing.env")); err != nil { t.Fatalf("missing .env should be optional: %v", err) }
}
