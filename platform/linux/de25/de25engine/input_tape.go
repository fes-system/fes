// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	zx81KeyboardMatrixMax = (uint64(1) << 40) - 1
	zx81CaptureDirPrefix  = "fogcast-zx81-tape-"
	zx81CaptureFilename   = "program.p"
	maxMouseButtons       = 3
	maxNDSTouchX          = 1279
	maxNDSTouchY          = 719
)

func isLowerHexLen(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (e *Engine) checkRuntimeInstanceLocked(instance, phase string) *ErrorPayload {
	if !isLowerHexLen(instance, 32) {
		return &ErrorPayload{Code: "invalid_request", Message: "invalid runtime_instance", Phase: phase}
	}
	if e.InstanceID() != instance {
		return &ErrorPayload{Code: "stale_revision", Message: "runtime instance mismatch", Phase: phase}
	}
	return nil
}

// SetKeyboard forwards a 40-bit computer keyboard matrix snapshot (ADR 0019 Stage 2b M9).
func (e *Engine) SetKeyboard(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkRuntimeInstanceLocked(req.RuntimeInstance, "input"); err != nil {
		return e.snapshotLocked(err)
	}
	if req.PackageID != "" && !isLowerHexLen(req.PackageID, 64) {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid package_id", Phase: "input"})
	}
	if req.Matrix == nil || *req.Matrix > zx81KeyboardMatrixMax {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "keyboard matrix must be a 40-bit integer", Phase: "input"})
	}
	if e.state != "running_development" || e.activePackage == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "FES computer is not active", Phase: "input"})
	}
	if req.PackageID != "" && e.activePackage.PackageID != req.PackageID {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "package mismatch", Phase: "input"})
	}
	if req.ExpectedGeneration != 0 && req.ExpectedGeneration != e.generation {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "generation mismatch", Phase: "input"})
	}
	if e.cfg.ComputerInput == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "FES computer is not active", Phase: "input"})
	}
	if err := e.cfg.ComputerInput.SetKeyboardMatrix(ctx, *req.Matrix); err != nil {
		return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: fmt.Sprintf("set keyboard: %v", err), Phase: "input"})
	}
	return e.snapshotLocked(nil)
}

// SendMouseRelative forwards a relative mouse movement and button report (ADR 0019 Stage 2b M9).
func (e *Engine) SendMouseRelative(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !isLowerHexLen(req.PackageID, 64) || req.DX == nil || req.DY == nil ||
		*req.DX < -32768 || *req.DX > 32767 || *req.DY < -32768 || *req.DY > 32767 || req.Buttons > maxMouseButtons {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid relative mouse report", Phase: "input"})
	}
	if e.state != "running_development" || e.activePackage == nil || e.cfg.ComputerInput == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "FES computer is not active", Phase: "input"})
	}
	if e.activePackage.PackageID != req.PackageID || (req.ExpectedGeneration != 0 && req.ExpectedGeneration != e.generation) {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "mouse binding mismatch", Phase: "input"})
	}
	if err := e.cfg.ComputerInput.SendMouseRelative(ctx, int16(*req.DX), int16(*req.DY), uint8(req.Buttons)); err != nil {
		return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: fmt.Sprintf("send mouse relative: %v", err), Phase: "input"})
	}
	return e.snapshotLocked(nil)
}

// SetNDSTouch forwards a DS stylus coordinate and contact report (ADR 0019 Stage 2b M9).
func (e *Engine) SetNDSTouch(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.checkRuntimeInstanceLocked(req.RuntimeInstance, "input"); err != nil {
		return e.snapshotLocked(err)
	}
	if !isLowerHexLen(req.PackageID, 64) || req.X == nil || req.Y == nil || req.Down == nil ||
		*req.X < 0 || *req.X > maxNDSTouchX || *req.Y < 0 || *req.Y > maxNDSTouchY {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid DS stylus report", Phase: "input"})
	}
	if e.state != "running_development" || e.activePackage == nil || e.cfg.NDSTouch == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "DS stylus is inactive", Phase: "input"})
	}
	if e.activePackage.PackageID != req.PackageID || (req.ExpectedGeneration != 0 && req.ExpectedGeneration != e.generation) {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "stylus binding mismatch", Phase: "input"})
	}
	if err := e.cfg.NDSTouch.SetTouch(ctx, uint16(*req.X), uint16(*req.Y), *req.Down); err != nil {
		return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: fmt.Sprintf("set nds touch: %v", err), Phase: "input"})
	}
	return e.snapshotLocked(nil)
}

func validateZX81CaptureDir(rawPath string) (string, error) {
	if len(rawPath) == 0 || len(rawPath) > 4095 || strings.ContainsRune(rawPath, 0) || !strings.HasPrefix(rawPath, "/") {
		return "", errors.New("invalid path length or embedded NUL")
	}
	slash := strings.LastIndexByte(rawPath, '/')
	if slash < 0 || rawPath[slash+1:] != zx81CaptureFilename {
		return "", errors.New("invalid filename")
	}
	parent := rawPath[:slash]
	base := filepath.Base(parent)
	if !strings.HasPrefix(base, zx81CaptureDirPrefix) {
		return "", errors.New("invalid directory prefix")
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", fmt.Errorf("realpath failed: %w", err)
	}
	if resolved != parent {
		return "", errors.New("directory path is not canonical")
	}
	return parent, nil
}

func writeZX81CaptureFile(parent string, data []byte) *ErrorPayload {
	dirFD, err := unix.Open(parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return &ErrorPayload{Code: "save_failed", Message: "cannot open ZX81 tape capture directory", Phase: "media_data"}
	}
	defer unix.Close(dirFD)

	var st unix.Stat_t
	if err := unix.Fstat(dirFD, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR ||
		st.Uid != uint32(os.Geteuid()) || st.Mode&0o777 != 0o700 {
		return &ErrorPayload{Code: "invalid_request", Message: "unsafe ZX81 tape capture directory", Phase: "request"}
	}
	fd, err := unix.Openat(dirFD, zx81CaptureFilename, unix.O_CREAT|unix.O_WRONLY|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return &ErrorPayload{Code: "save_failed", Message: "cannot create ZX81 tape capture", Phase: "media_data"}
	}
	var writeErr error
	for at := 0; at < len(data); {
		n, werr := unix.Write(fd, data[at:])
		if werr != nil {
			if errors.Is(werr, unix.EINTR) {
				continue
			}
			writeErr = werr
			break
		}
		at += n
	}
	if closeErr := unix.Close(fd); writeErr == nil && closeErr != nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = unix.Unlinkat(dirFD, zx81CaptureFilename, 0)
		return &ErrorPayload{Code: "save_failed", Message: fmt.Sprintf("write ZX81 tape capture: %v", writeErr), Phase: "media_data"}
	}
	return nil
}

// CaptureZX81Tape captures the active ZX81 tape save bytes and writes them
// exclusively to a verified fogcast-zx81-tape-*/program.p destination (ADR 0019 Stage 2b M9).
func (e *Engine) CaptureZX81Tape(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !isLowerHexLen(req.ExpectedPackageID, 64) {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid ZX81 tape capture binding", Phase: "request"})
	}
	if e.state != "running_development" || e.activePackage == nil || e.cfg.ZX81Tape == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "ZX81 tape save is inactive", Phase: "request"})
	}
	if e.activePackage.PackageID != req.ExpectedPackageID || (req.ExpectedGeneration != 0 && req.ExpectedGeneration != e.generation) {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "ZX81 tape capture binding mismatch", Phase: "request"})
	}
	parent, err := validateZX81CaptureDir(req.Path)
	if err != nil {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: fmt.Sprintf("invalid ZX81 tape capture destination: %v", err), Phase: "request"})
	}
	data, capErr := e.cfg.ZX81Tape.CaptureZX81Tape(ctx)
	if capErr != nil {
		return e.snapshotLocked(&ErrorPayload{Code: "save_failed", Message: fmt.Sprintf("capture ZX81 tape: %v", capErr), Phase: "media_data"})
	}
	if pErr := writeZX81CaptureFile(parent, data); pErr != nil {
		return e.snapshotLocked(pErr)
	}
	return e.snapshotLocked(nil)
}

// AcknowledgeZX81Tape acknowledges a captured ZX81 tape save (ADR 0019 Stage 2b M9).
func (e *Engine) AcknowledgeZX81Tape(ctx context.Context, req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !isLowerHexLen(req.ExpectedPackageID, 64) {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid ZX81 tape acknowledge binding", Phase: "request"})
	}
	if e.state != "running_development" || e.activePackage == nil || e.cfg.ZX81Tape == nil {
		return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "ZX81 tape save is inactive", Phase: "request"})
	}
	if e.activePackage.PackageID != req.ExpectedPackageID || (req.ExpectedGeneration != 0 && req.ExpectedGeneration != e.generation) {
		return e.snapshotLocked(&ErrorPayload{Code: "stale_revision", Message: "ZX81 tape acknowledge binding mismatch", Phase: "request"})
	}
	if err := e.cfg.ZX81Tape.AcknowledgeZX81Tape(ctx); err != nil {
		return e.snapshotLocked(&ErrorPayload{Code: "save_failed", Message: fmt.Sprintf("acknowledge ZX81 tape: %v", err), Phase: "media_data"})
	}
	return e.snapshotLocked(nil)
}
