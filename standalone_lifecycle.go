package main

import (
	"os"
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

// managedProcessExists is kept small so tests can verify that status is based
// only on the Adapter-owned process handle, never a system-wide process scan.
func managedProcessExists(process *os.Process) bool {
	return process != nil
}
