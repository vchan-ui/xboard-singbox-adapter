package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// atomicWriteFile writes in the target directory, fsyncs the file, renames it
// into place, and fsyncs the directory so a successful return is durable.
func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".xboard-config-*")
	if err != nil {
		return fmt.Errorf("create temporary config: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set temporary config permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("atomically replace %s: %w", path, err)
	}
	if runtime.GOOS != "windows" {
		dirFile, err := os.Open(dir)
		if err == nil {
			err = dirFile.Sync()
			_ = dirFile.Close()
		}
		if err != nil {
			return fmt.Errorf("sync config directory: %w", err)
		}
	}
	return nil
}

func readOptionalFile(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return data, true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return nil, false, err
}

func restoreOptionalFile(path string, data []byte, existed bool) error {
	if existed {
		return atomicWriteFile(path, data, 0600)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// applyConfigTransaction preserves the current config as the rollback point.
// If activation fails, both config and previous rollback point are restored.
func applyConfigTransaction(configPath, backupPath string, candidate []byte, activate, reactivatePrevious func() error) error {
	if filepath.Clean(configPath) == filepath.Clean(backupPath) {
		return errors.New("active config and backup paths must differ")
	}
	previous, hadPrevious, err := readOptionalFile(configPath)
	if err != nil {
		return fmt.Errorf("read current config: %w", err)
	}
	oldBackup, hadOldBackup, err := readOptionalFile(backupPath)
	if err != nil {
		return fmt.Errorf("read existing rollback config: %w", err)
	}
	if hadPrevious {
		if err := atomicWriteFile(backupPath, previous, 0600); err != nil {
			_ = restoreOptionalFile(backupPath, oldBackup, hadOldBackup)
			return fmt.Errorf("save rollback config: %w", err)
		}
	}
	if err := atomicWriteFile(configPath, candidate, 0600); err != nil {
		restoreErr := restoreOptionalFile(configPath, previous, hadPrevious)
		backupErr := restoreOptionalFile(backupPath, oldBackup, hadOldBackup)
		return errors.Join(err, restoreErr, backupErr)
	}
	if activate == nil {
		return nil
	}
	if err := activate(); err != nil {
		restoreErr := restoreOptionalFile(configPath, previous, hadPrevious)
		backupErr := restoreOptionalFile(backupPath, oldBackup, hadOldBackup)
		var runtimeErr error
		if hadPrevious && reactivatePrevious != nil {
			runtimeErr = reactivatePrevious()
		}
		return errors.Join(fmt.Errorf("activate new config: %w", err), restoreErr, backupErr, runtimeErr)
	}
	return nil
}

// rollbackConfigTransaction validates the backup before entry, then swaps the
// active and backup files. On activation failure the original pair is restored.
func rollbackConfigTransaction(configPath, backupPath string, activate, reactivatePrevious func() error) error {
	if filepath.Clean(configPath) == filepath.Clean(backupPath) {
		return errors.New("active config and backup paths must differ")
	}
	active, hadActive, err := readOptionalFile(configPath)
	if err != nil {
		return fmt.Errorf("read current config: %w", err)
	}
	backup, hadBackup, err := readOptionalFile(backupPath)
	if err != nil {
		return fmt.Errorf("read rollback config: %w", err)
	}
	if !hadBackup {
		return errors.New("no rollback config is available")
	}
	if err := atomicWriteFile(configPath, backup, 0600); err != nil {
		restoreErr := restoreOptionalFile(configPath, active, hadActive)
		return errors.Join(fmt.Errorf("install rollback config: %w", err), restoreErr)
	}
	if hadActive {
		if err := atomicWriteFile(backupPath, active, 0600); err != nil {
			restoreErr := restoreOptionalFile(configPath, active, hadActive)
			backupErr := restoreOptionalFile(backupPath, backup, hadBackup)
			return errors.Join(fmt.Errorf("preserve current config before rollback: %w", err), restoreErr, backupErr)
		}
	} else if err := os.Remove(backupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		restoreErr := restoreOptionalFile(configPath, active, hadActive)
		backupErr := restoreOptionalFile(backupPath, backup, hadBackup)
		return errors.Join(fmt.Errorf("remove consumed rollback config: %w", err), restoreErr, backupErr)
	}
	if activate == nil {
		return nil
	}
	if err := activate(); err != nil {
		restoreErr := restoreOptionalFile(configPath, active, hadActive)
		backupErr := restoreOptionalFile(backupPath, backup, hadBackup)
		var runtimeErr error
		if hadActive && reactivatePrevious != nil {
			runtimeErr = reactivatePrevious()
		}
		return errors.Join(fmt.Errorf("activate rollback config: %w", err), restoreErr, backupErr, runtimeErr)
	}
	return nil
}


// stopManagedSingBox stops only the child process owned by this adapter.
func (a *Adapter) stopManagedSingBox() error {
	a.mu.Lock()
	child := a.child
	a.mu.Unlock()
	if child == nil || child.Process == nil {
		return nil
	}
	if err := child.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
		if killErr := child.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			return fmt.Errorf("signal and kill managed sing-box: %w", killErr)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for a.isSingBoxRunning() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if a.isSingBoxRunning() {
		if err := child.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("force-stop managed sing-box: %w", err)
		}
		deadline = time.Now().Add(3 * time.Second)
		for a.isSingBoxRunning() && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if a.isSingBoxRunning() {
		return errors.New("timed out waiting for managed sing-box to exit")
	}
	return nil
}

func (a *Adapter) applyStandaloneConfig() (bool, error) {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	if a.cfg.XboardEnabled {
		return false, errors.New("standalone config apply is disabled in Xboard mode")
	}
	if !filepath.IsAbs(a.cfg.ConfigPath) {
		return false, errors.New("SINGBOX_CONFIG_PATH must be an absolute path")
	}
	raw, err := GenerateStandaloneConfig(a.localStore.Snapshot(), a.cfg.StatsAddr)
	if err != nil {
		return false, err
	}
	if err := CheckStandaloneConfig(nil, a.cfg.SingBoxBin, raw); err != nil {
		return false, err
	}
	wasRunning := a.isSingBoxRunning()
	stoppedPrevious := false
	activate := func() error {
		if wasRunning {
			if err := a.stopManagedSingBox(); err != nil { return err }
			stoppedPrevious = true
		}
		return a.startSingBox()
	}
	reactivatePrevious := func() error {
		if wasRunning && stoppedPrevious { return a.startSingBox() }
		return nil
	}
	backupPath := a.cfg.ConfigPath + ".backup"
	err = applyConfigTransaction(a.cfg.ConfigPath, backupPath, raw, activate, reactivatePrevious)
	if err != nil {
		return false, err
	}
	return true, nil
}

func (a *Adapter) rollbackStandaloneConfig() error {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	if a.cfg.XboardEnabled {
		return errors.New("standalone config rollback is disabled in Xboard mode")
	}
	if !filepath.IsAbs(a.cfg.ConfigPath) {
		return errors.New("SINGBOX_CONFIG_PATH must be an absolute path")
	}
	backupPath := a.cfg.ConfigPath + ".backup"
	backup, exists, err := readOptionalFile(backupPath)
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("no rollback config is available")
	}
	if err := CheckStandaloneConfig(nil, a.cfg.SingBoxBin, backup); err != nil {
		return fmt.Errorf("saved rollback config failed sing-box check: %w", err)
	}
	wasRunning := a.isSingBoxRunning()
	stoppedPrevious := false
	activate := func() error {
		if wasRunning {
			if err := a.stopManagedSingBox(); err != nil { return err }
			stoppedPrevious = true
		}
		return a.startSingBox()
	}
	reactivatePrevious := func() error {
		if wasRunning && stoppedPrevious { return a.startSingBox() }
		return nil
	}
	return rollbackConfigTransaction(a.cfg.ConfigPath, backupPath, activate, reactivatePrevious)
}

func (a *Adapter) standaloneRollbackAvailable() bool {
	_, err := os.Stat(a.cfg.ConfigPath + ".backup")
	return err == nil
}
