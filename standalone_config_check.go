package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CheckStandaloneConfig asks the configured sing-box binary to validate the
// generated JSON. The temporary file is private and is always removed.
func CheckStandaloneConfig(ctx context.Context, binary string, config []byte) error {
	binary = strings.TrimSpace(binary)
	if binary == "" {
		return errors.New("SINGBOX_BIN is not configured")
	}
	if len(config) == 0 {
		return errors.New("generated sing-box config is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "xboard-singbox-check-*")
	if err != nil {
		return fmt.Errorf("create temporary validation directory: %w", err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0700); err != nil {
		return fmt.Errorf("secure temporary validation directory: %w", err)
	}
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, config, 0600); err != nil {
		return fmt.Errorf("write temporary sing-box config: %w", err)
	}

	cmd := exec.CommandContext(checkCtx, binary, "check", "-c", configPath)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(output.String())
		if len(message) > 4096 {
			message = message[:4096] + "…"
		}
		if checkCtx.Err() != nil {
			return fmt.Errorf("sing-box check timed out or was cancelled: %w", checkCtx.Err())
		}
		if message == "" {
			return fmt.Errorf("sing-box check failed: %w", err)
		}
		return fmt.Errorf("sing-box check failed: %s", message)
	}
	return nil
}
