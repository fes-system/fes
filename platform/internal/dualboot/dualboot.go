// SPDX-License-Identifier: GPL-3.0-or-later

package dualboot

import (
	"fmt"
	"os"
	"path/filepath"
)

type BootStatus struct {
	BootDir         string       `json:"boot_dir"`
	Default         string       `json:"default"`
	Next            string       `json:"next"`
	ConfigSource    string       `json:"config_source"`
	ConfigError     string       `json:"config_error,omitempty"`
	SelectorPresent bool         `json:"selector_present"`
	LinuxAvailable  bool         `json:"linux_available"`
	LinuxError      string       `json:"linux_error,omitempty"`
	FesOSAvailable  bool         `json:"fesos_available"`
	FesOSError      string       `json:"fesos_error,omitempty"`
	BackupAvailable bool         `json:"backup_available,omitempty"`
	Trial           *TrialStatus `json:"trial,omitempty"`
}

type SelectResult struct {
	BootStatus
	Selected string `json:"selected"`
	Persist  bool   `json:"persist"`
}

func readBoundedRegularFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrPayloadUnavailable, path)
	}
	if info.Size() <= 0 || info.Size() > maxFITBytes {
		return nil, fmt.Errorf("%w: %s size %d outside (0, %d]", ErrPayloadUnavailable, path, info.Size(), maxFITBytes)
	}
	return os.ReadFile(path)
}

// Status inspects bootDir's dual-boot selector, FIT payloads, and FES/BOOT.CFG.
func Status(bootDir string) (BootStatus, error) {
	info, err := os.Stat(bootDir)
	if err != nil {
		return BootStatus{}, err
	}
	if !info.IsDir() {
		return BootStatus{}, fmt.Errorf("dualboot: %q is not a directory", bootDir)
	}
	cfg, src, cfgErr := ReadFile(bootDir)
	st := BootStatus{
		BootDir:      bootDir,
		Default:      cfg.Default,
		Next:         cfg.Next,
		ConfigSource: src,
	}
	if cfgErr != nil {
		st.ConfigError = cfgErr.Error()
	}
	if _, err := readBoundedRegularFile(filepath.Join(bootDir, "u-boot.itb")); err == nil {
		st.SelectorPresent = true
	}
	if linuxRaw, err := readBoundedRegularFile(filepath.Join(bootDir, "FES", "LINUX.ITB")); err != nil {
		st.LinuxError = err.Error()
	} else if err := ValidateLinuxFIT(linuxRaw); err != nil {
		st.LinuxError = err.Error()
	} else {
		st.LinuxAvailable = true
	}
	if fesosRaw, err := readBoundedRegularFile(filepath.Join(bootDir, "FES", "UPLOAD.BIN")); err != nil {
		st.FesOSError = err.Error()
	} else if _, err := ValidateFesOSFIT(fesosRaw); err != nil {
		st.FesOSError = err.Error()
	} else {
		st.FesOSAvailable = true
	}
	if bakRaw, err := readBoundedRegularFile(filepath.Join(bootDir, "FES", "UPLOAD.BAK")); err == nil {
		if _, err := ValidateFesOSFIT(bakRaw); err == nil {
			st.BackupAvailable = true
		}
	}
	if trialCfg, trialPresent, trialErr := ReadTrialFile(bootDir); trialPresent {
		ts := &TrialStatus{}
		if trialErr != nil {
			ts.Error = trialErr.Error()
		} else {
			ts.State = trialCfg.State
			ts.Attempts = trialCfg.Attempts
			ts.SHA256 = trialCfg.SHA256
		}
		st.Trial = ts
	}
	return st, nil
}

// Rollback restores a validated FES/UPLOAD.BAK onto FES/UPLOAD.BIN atomically
// and clears FES/TRIAL.CFG beneath bootDir.
func Rollback(bootDir string) (BootStatus, error) {
	info, err := os.Stat(bootDir)
	if err != nil {
		return BootStatus{}, err
	}
	if !info.IsDir() {
		return BootStatus{}, fmt.Errorf("dualboot: %q is not a directory", bootDir)
	}
	bakPath := filepath.Join(bootDir, "FES", "UPLOAD.BAK")
	bakRaw, err := readBoundedRegularFile(bakPath)
	if err != nil {
		return BootStatus{}, fmt.Errorf("%w: backup unavailable: %v", ErrPayloadUnavailable, err)
	}
	if _, err := ValidateFesOSFIT(bakRaw); err != nil {
		return BootStatus{}, fmt.Errorf("%w: backup FIT invalid: %v", ErrPayloadUnavailable, err)
	}
	fesDir := filepath.Join(bootDir, "FES")
	tmp, err := os.CreateTemp(fesDir, ".UPLOAD.BIN.tmp-*")
	if err != nil {
		return BootStatus{}, err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(bakRaw); err != nil {
		_ = tmp.Close()
		return BootStatus{}, err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return BootStatus{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return BootStatus{}, err
	}
	if err := tmp.Close(); err != nil {
		return BootStatus{}, err
	}
	if err := os.Rename(tmpName, filepath.Join(fesDir, "UPLOAD.BIN")); err != nil {
		return BootStatus{}, err
	}
	cleanup = false
	if _, err := RemoveTrialFile(bootDir); err != nil {
		return BootStatus{}, err
	}
	if dir, err := os.Open(fesDir); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return Status(bootDir)
}

// Select validates the requested OS payload on disk and atomically updates
// FES/BOOT.CFG in bootDir for either one-shot next boot or persistent default.
// Selecting FesOS also gives the card a boot seed, and is refused without one.
func Select(bootDir, target string, persist bool) (SelectResult, error) {
	if !ValidTarget(target) {
		return SelectResult{}, fmt.Errorf("%w: %q", ErrInvalidTarget, target)
	}
	st, err := Status(bootDir)
	if err != nil {
		return SelectResult{}, err
	}
	if target == OSFesOS && !st.FesOSAvailable {
		return SelectResult{}, fmt.Errorf("%w: tamago payload invalid or missing: %s", ErrPayloadUnavailable, st.FesOSError)
	}
	if target == OSLinux && !st.LinuxAvailable {
		return SelectResult{}, fmt.Errorf("%w: linux payload invalid or missing: %s", ErrPayloadUnavailable, st.LinuxError)
	}
	if target == OSFesOS {
		if _, err := EnsureBootSeed(bootDir); err != nil {
			return SelectResult{}, err
		}
	}
	cfg := Config{Default: st.Default, Next: st.Next}
	if persist {
		cfg.Default = target
		cfg.Next = ""
	} else {
		cfg.Next = target
	}
	if err := WriteFileAtomic(bootDir, cfg); err != nil {
		return SelectResult{}, err
	}
	updated, err := Status(bootDir)
	if err != nil {
		return SelectResult{}, err
	}
	return SelectResult{
		BootStatus: updated,
		Selected:   target,
		Persist:    persist,
	}, nil
}

// ClearNextIfTarget clears next=<target> at startup when FES/BOOT.CFG is
// present, valid, and matches target. Missing or corrupt configs are left
// untouched without error.
func ClearNextIfTarget(bootDir, target string) (bool, error) {
	if !ValidTarget(target) {
		return false, fmt.Errorf("%w: %q", ErrInvalidTarget, target)
	}
	info, err := os.Stat(bootDir)
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("dualboot: %q is not a directory", bootDir)
	}
	cfg, source, err := ReadFile(bootDir)
	if err != nil || source != "file" || cfg.Next != target {
		return false, nil
	}
	cfg.Next = ""
	if err := WriteFileAtomic(bootDir, cfg); err != nil {
		return false, err
	}
	return true, nil
}
