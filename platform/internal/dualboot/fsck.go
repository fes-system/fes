// SPDX-License-Identifier: GPL-3.0-or-later

package dualboot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	FSCheckReqRelPath  = "FES/FSCK.REQ"
	FSCheckLogRelPath  = "FES/FSCK.LOG"
	FSCheckReqMaxBytes = 256
	FSCheckLogMaxBytes = 8192
	FSCheckTargetFAT   = "fat"
	FSCheckTargetAll   = "all"
)

// ErrInvalidFSCheckReq indicates malformed or inconsistent FES/FSCK.REQ contents.
var ErrInvalidFSCheckReq = errors.New("dualboot: invalid fsck request")

// FSCheckRequest describes a one-shot offline storage repair scheduled in FES/FSCK.REQ.
type FSCheckRequest struct {
	Target string `json:"target"`
	Return string `json:"return"`
}

// FSCheckStatus summarizes pending FES/FSCK.REQ and the last FES/FSCK.LOG.
type FSCheckStatus struct {
	BootDir       string `json:"boot_dir"`
	Pending       bool   `json:"pending"`
	PendingTarget string `json:"pending_target,omitempty"`
	PendingReturn string `json:"pending_return,omitempty"`
	PendingError  string `json:"pending_error,omitempty"`
	HasLastLog    bool   `json:"has_last_log"`
	LastLog       string `json:"last_log,omitempty"`
}

// FSCheckScheduleResult reports the written request and updated dual-boot config.
type FSCheckScheduleResult struct {
	BootDir string `json:"boot_dir"`
	Target  string `json:"target"`
	Return  string `json:"return"`
	Default string `json:"default"`
	Next    string `json:"next"`
}

// ValidFSCheckTarget reports whether target is a supported offline repair scope.
func ValidFSCheckTarget(target string) bool {
	return target == FSCheckTargetFAT || target == FSCheckTargetAll
}

// ParseFSCheckRequest decodes FES/FSCK.REQ bytes using strict format=1 validation.
func ParseFSCheckRequest(raw []byte) (FSCheckRequest, error) {
	if len(raw) == 0 || len(raw) > FSCheckReqMaxBytes {
		return FSCheckRequest{}, fmt.Errorf("%w: length %d outside [1, %d]", ErrInvalidFSCheckReq, len(raw), FSCheckReqMaxBytes)
	}
	for i, b := range raw {
		if (b < 0x20 && b != '\t' && b != '\r' && b != '\n') || b >= 0x7f {
			return FSCheckRequest{}, fmt.Errorf("%w: non-ASCII byte at offset %d", ErrInvalidFSCheckReq, i)
		}
	}
	var req FSCheckRequest
	seen := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			return FSCheckRequest{}, fmt.Errorf("%w: malformed line %q", ErrInvalidFSCheckReq, trimmed)
		}
		key := strings.TrimSpace(trimmed[:eq])
		val := strings.TrimSpace(trimmed[eq+1:])
		if seen[key] {
			return FSCheckRequest{}, fmt.Errorf("%w: duplicate key %q", ErrInvalidFSCheckReq, key)
		}
		seen[key] = true
		switch key {
		case "format":
			if val != "1" {
				return FSCheckRequest{}, fmt.Errorf("%w: unsupported format %q", ErrInvalidFSCheckReq, val)
			}
		case "target":
			if !ValidFSCheckTarget(val) {
				return FSCheckRequest{}, fmt.Errorf("%w: invalid target %q", ErrInvalidFSCheckReq, val)
			}
			req.Target = val
		case "return":
			if !ValidTarget(val) {
				return FSCheckRequest{}, fmt.Errorf("%w: invalid return target %q", ErrInvalidFSCheckReq, val)
			}
			req.Return = val
		default:
			return FSCheckRequest{}, fmt.Errorf("%w: unknown key %q", ErrInvalidFSCheckReq, key)
		}
	}
	if !seen["format"] || !seen["target"] || !seen["return"] {
		return FSCheckRequest{}, fmt.Errorf("%w: missing required format, target, or return key", ErrInvalidFSCheckReq)
	}
	return req, nil
}

// EncodeFSCheckRequest renders canonical FES/FSCK.REQ text.
func EncodeFSCheckRequest(req FSCheckRequest) ([]byte, error) {
	if !ValidFSCheckTarget(req.Target) {
		return nil, fmt.Errorf("%w: invalid target %q", ErrInvalidFSCheckReq, req.Target)
	}
	if !ValidTarget(req.Return) {
		return nil, fmt.Errorf("%w: invalid return target %q", ErrInvalidFSCheckReq, req.Return)
	}
	encoded := fmt.Sprintf("format=1\ntarget=%s\nreturn=%s\n", req.Target, req.Return)
	if len(encoded) > FSCheckReqMaxBytes {
		return nil, fmt.Errorf("%w: encoded request exceeds %d bytes", ErrInvalidFSCheckReq, FSCheckReqMaxBytes)
	}
	return []byte(encoded), nil
}

func checkNoSymlinkFESDir(bootDir string) (string, error) {
	fesDir := filepath.Join(bootDir, "FES")
	info, err := os.Lstat(fesDir)
	if err != nil {
		return fesDir, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fesDir, fmt.Errorf("%w: %s/FES is not a regular directory", ErrInvalidFSCheckReq, bootDir)
	}
	return fesDir, nil
}

// ReadFSCheckRequestFile reads FES/FSCK.REQ beneath bootDir if present.
func ReadFSCheckRequestFile(bootDir string) (FSCheckRequest, bool, error) {
	fesDir, err := checkNoSymlinkFESDir(bootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FSCheckRequest{}, false, nil
		}
		return FSCheckRequest{}, true, err
	}
	reqPath := filepath.Join(fesDir, "FSCK.REQ")
	info, err := os.Lstat(reqPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FSCheckRequest{}, false, nil
		}
		return FSCheckRequest{}, true, err
	}
	if !info.Mode().IsRegular() {
		return FSCheckRequest{}, true, fmt.Errorf("%w: %s is not a regular file", ErrInvalidFSCheckReq, FSCheckReqRelPath)
	}
	if info.Size() <= 0 || info.Size() > FSCheckReqMaxBytes {
		return FSCheckRequest{}, true, fmt.Errorf("%w: size %d outside [1, %d]", ErrInvalidFSCheckReq, info.Size(), FSCheckReqMaxBytes)
	}
	raw, err := os.ReadFile(reqPath)
	if err != nil {
		return FSCheckRequest{}, true, err
	}
	req, err := ParseFSCheckRequest(raw)
	if err != nil {
		return FSCheckRequest{}, true, err
	}
	return req, true, nil
}

// WriteFSCheckRequestFile writes canonical FES/FSCK.REQ atomically beneath bootDir.
func WriteFSCheckRequestFile(bootDir string, req FSCheckRequest) error {
	raw, err := EncodeFSCheckRequest(req)
	if err != nil {
		return err
	}
	fesDir := filepath.Join(bootDir, "FES")
	if err := os.MkdirAll(fesDir, 0o755); err != nil {
		return err
	}
	fesDir, err = checkNoSymlinkFESDir(bootDir)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(fesDir, ".FSCK.REQ.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	finalPath := filepath.Join(fesDir, "FSCK.REQ")
	if err := os.Rename(tmpName, finalPath); err != nil {
		return err
	}
	cleanup = false
	if dir, err := os.Open(fesDir); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

// ClearFSCheckRequestFile removes FES/FSCK.REQ beneath bootDir if present.
func ClearFSCheckRequestFile(bootDir string) (bool, error) {
	fesDir, err := checkNoSymlinkFESDir(bootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	reqPath := filepath.Join(fesDir, "FSCK.REQ")
	err = os.Remove(reqPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if dir, err := os.Open(fesDir); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return true, nil
}

// ReadFSCheckLogFile reads up to FSCheckLogMaxBytes from FES/FSCK.LOG beneath bootDir.
func ReadFSCheckLogFile(bootDir string) (string, bool, error) {
	fesDir, err := checkNoSymlinkFESDir(bootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", true, err
	}
	logPath := filepath.Join(fesDir, "FSCK.LOG")
	info, err := os.Lstat(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", true, err
	}
	if !info.Mode().IsRegular() {
		return "", true, fmt.Errorf("%s is not a regular file", FSCheckLogRelPath)
	}
	f, err := os.Open(logPath)
	if err != nil {
		return "", true, err
	}
	defer f.Close()
	buf := make([]byte, FSCheckLogMaxBytes)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return "", true, err
	}
	return string(buf[:n]), true, nil
}

// ReadFSCheckStatus inspects pending FES/FSCK.REQ and last FES/FSCK.LOG beneath bootDir.
func ReadFSCheckStatus(bootDir string) (FSCheckStatus, error) {
	info, err := os.Stat(bootDir)
	if err != nil {
		return FSCheckStatus{}, err
	}
	if !info.IsDir() {
		return FSCheckStatus{}, fmt.Errorf("dualboot: %q is not a directory", bootDir)
	}
	st := FSCheckStatus{BootDir: bootDir}
	req, present, reqErr := ReadFSCheckRequestFile(bootDir)
	if present {
		st.Pending = true
		if reqErr != nil {
			st.PendingError = reqErr.Error()
		} else {
			st.PendingTarget = req.Target
			st.PendingReturn = req.Return
		}
	}
	logText, hasLog, logErr := ReadFSCheckLogFile(bootDir)
	if logErr != nil {
		return st, logErr
	}
	st.HasLastLog = hasLog
	st.LastLog = logText
	return st, nil
}

// ScheduleFSCheck validates that FesOS is bootable, writes FES/FSCK.REQ, and
// sets one-shot next=fesos in FES/BOOT.CFG so the repair runs before services start.
func ScheduleFSCheck(bootDir, target, returnOS string) (FSCheckScheduleResult, error) {
	if !ValidFSCheckTarget(target) {
		return FSCheckScheduleResult{}, fmt.Errorf("%w: invalid target %q", ErrInvalidFSCheckReq, target)
	}
	if !ValidTarget(returnOS) {
		return FSCheckScheduleResult{}, fmt.Errorf("%w: invalid return target %q", ErrInvalidFSCheckReq, returnOS)
	}
	fesosRaw, err := readBoundedRegularFile(filepath.Join(bootDir, "FES", "UPLOAD.BIN"))
	if err != nil {
		return FSCheckScheduleResult{}, fmt.Errorf("%w: fesos payload unavailable: %v", ErrPayloadUnavailable, err)
	}
	if _, err := ValidateFesOSFIT(fesosRaw); err != nil {
		return FSCheckScheduleResult{}, fmt.Errorf("%w: fesos payload invalid: %v", ErrPayloadUnavailable, err)
	}
	if err := WriteFSCheckRequestFile(bootDir, FSCheckRequest{Target: target, Return: returnOS}); err != nil {
		return FSCheckScheduleResult{}, err
	}
	sel, err := Select(bootDir, OSFesOS, false)
	if err != nil {
		_, _ = ClearFSCheckRequestFile(bootDir)
		return FSCheckScheduleResult{}, err
	}
	return FSCheckScheduleResult{
		BootDir: bootDir,
		Target:  target,
		Return:  returnOS,
		Default: sel.Default,
		Next:    sel.Next,
	}, nil
}
