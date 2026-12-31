package main

import (
	"os"
	"path/filepath"
	"time"
)

// standaloneCoreStatus reports only the child process created by this Adapter.
// It deliberately does not inspect or control processes owned by systemd or other supervisors.
func (a *Adapter) standaloneCoreStatus() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	status := map[string]any{
		"managed": true,
		"running": a.child != nil && a.child.Process != nil,
		"manually_stopped": a.manualStopped,
		"last_exit": a.childLastExit,
		"last_error": redactSecrets(a.childLastError),
		"rollback_available": a.standaloneRollbackAvailable(),
	}
	if a.child != nil && a.child.Process != nil {
		status["pid"] = a.child.Process.Pid
		status["started_at"] = a.childStartedAt
		status["uptime_seconds"] = int64(time.Since(a.childStartedAt).Seconds())
	}
	return status
}

 
func (a *Adapter) startStandaloneCore() error {
	if !filepath.IsAbs(a.cfg.ConfigPath) {
		return os.ErrInvalid
	}
	config, err := os.ReadFile(a.cfg.ConfigPath)
	if err != nil {
		return err
	}
	if err := CheckStandaloneConfig(nil, a.cfg.SingBoxBin, config); err != nil {
		return err
	}
	return a.startSingBox()
}
