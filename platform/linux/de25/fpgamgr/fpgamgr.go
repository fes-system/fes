// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Package fpgamgr wraps Linux fpga_manager configfs/sysfs programming for DE25-Nano.
package fpgamgr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// ExpectedBoardModel matches /sys/firmware/devicetree/base/model on DE25-Nano.
	ExpectedBoardModel = "SoCFPGA Agilex5 Terasic DE25-Nano"
	// MaxFirmwareBytes caps staged RBF size (32 MiB), matching de25_fpga_manager.cpp.
	MaxFirmwareBytes = 32 * 1024 * 1024
	// DefaultOverlayName is the configfs overlay directory used for full bitstreams.
	DefaultOverlayName = "fes-runtime"
	// DefaultPersonaOverlayName is the configfs overlay directory used for initial personas.
	DefaultPersonaOverlayName = "fes-runtime-persona"
	// DefaultKernelRelease is the DE25 owner kernel directory checked under /lib/firmware.
	DefaultKernelRelease = "6.12.11-fes-de25-owner"

	leaseRetryInterval = 5 * time.Millisecond
)

var (
	// ErrBoardModel reports a mismatch against ExpectedBoardModel.
	ErrBoardModel = errors.New("fpgamgr: unexpected board model")
	// ErrInvalidArgument reports invalid filenames, overlay names, or RBF payloads.
	ErrInvalidArgument = errors.New("fpgamgr: invalid argument")
	// ErrFallbackOccupied reports a conflicting firmware file in /lib/firmware.
	ErrFallbackOccupied = errors.New("fpgamgr: default firmware fallback is occupied")
	// ErrOverlayStatus reports that configfs did not reach status "applied".
	ErrOverlayStatus = errors.New("fpgamgr: overlay did not reach applied status")
	// ErrManagerState reports that fpga_manager did not reach state "operating".
	ErrManagerState = errors.New("fpgamgr: fpga_manager did not reach operating state")
	// ErrSearchOverride reports failure to write or verify firmware_class.path.
	ErrSearchOverride = errors.New("fpgamgr: firmware search override write or verification failed")
)

// Paths configures the sysfs, configfs, firmware, lease, and device-tree paths.
type Paths struct {
	ConfigFS           string
	FirmwareDir        string
	DefaultFirmwareDir string
	StatePath          string
	SearchPath         string
	LeasePath          string
	ModelPath          string
	KernelRelease      string
}

// DefaultPaths returns the production Linux paths used on DE25-Nano.
func DefaultPaths() Paths {
	return Paths{
		ConfigFS:           "/sys/kernel/config",
		FirmwareDir:        "/run/fes-de25-firmware",
		DefaultFirmwareDir: "/lib/firmware",
		StatePath:          "/sys/class/fpga_manager/fpga0/state",
		SearchPath:         "/sys/module/firmware_class/parameters/path",
		LeasePath:          "/run/fes-de25-computer.lock",
		ModelPath:          "/sys/firmware/devicetree/base/model",
		KernelRelease:      DefaultKernelRelease,
	}
}

// Manager coordinates exclusive DE25 fpga_manager staging and overlay operations.
type Manager struct {
	mu          sync.Mutex
	paths       Paths
	leaseFD     int
	stagedPath  string
	writeSearch func(path string, payload []byte) error
}

// New constructs a Manager using paths (falling back to DefaultPaths for empty fields).
func New(paths Paths) *Manager {
	def := DefaultPaths()
	if paths.ConfigFS == "" {
		paths.ConfigFS = def.ConfigFS
	}
	if paths.FirmwareDir == "" {
		paths.FirmwareDir = def.FirmwareDir
	}
	if paths.DefaultFirmwareDir == "" {
		paths.DefaultFirmwareDir = def.DefaultFirmwareDir
	}
	if paths.StatePath == "" {
		paths.StatePath = def.StatePath
	}
	if paths.SearchPath == "" {
		paths.SearchPath = def.SearchPath
	}
	if paths.LeasePath == "" {
		paths.LeasePath = def.LeasePath
	}
	if paths.ModelPath == "" {
		paths.ModelPath = def.ModelPath
	}
	if paths.KernelRelease == "" {
		paths.KernelRelease = def.KernelRelease
	}
	return &Manager{
		paths:   paths,
		leaseFD: -1,
	}
}

// AcquireLease acquires an exclusive flock on LeasePath, polling until ctx expires.
func (m *Manager) AcquireLease(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.leaseFD >= 0 {
		return nil
	}
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrInvalidArgument)
	}
	if err := os.MkdirAll(filepath.Dir(m.paths.LeasePath), 0o700); err != nil {
		return fmt.Errorf("fpgamgr: create lease dir: %w", err)
	}
	fd, err := unix.Open(m.paths.LeasePath, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("fpgamgr: open lease %s: %w", m.paths.LeasePath, err)
	}
	for {
		err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			m.leaseFD = fd
			return nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
			_ = unix.Close(fd)
			return fmt.Errorf("fpgamgr: flock %s: %w", m.paths.LeasePath, err)
		}
		select {
		case <-ctx.Done():
			_ = unix.Close(fd)
			return ctx.Err()
		case <-time.After(leaseRetryInterval):
		}
	}
}

// ReleaseLease releases the held maintenance flock, if any.
func (m *Manager) ReleaseLease() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.releaseLeaseLocked()
}

func (m *Manager) releaseLeaseLocked() error {
	if m.leaseFD < 0 {
		return nil
	}
	fd := m.leaseFD
	m.leaseFD = -1
	unlockErr := unix.Flock(fd, unix.LOCK_UN)
	closeErr := unix.Close(fd)
	if unlockErr != nil {
		return fmt.Errorf("fpgamgr: unlock lease: %w", unlockErr)
	}
	if closeErr != nil {
		return fmt.Errorf("fpgamgr: close lease: %w", closeErr)
	}
	return nil
}

// Close releases any held lease. It never removes an active FPGA overlay.
func (m *Manager) Close() error {
	return m.ReleaseLease()
}

// State reads and trims the current fpga_manager state string.
func (m *Manager) State() (string, error) {
	data, err := os.ReadFile(m.paths.StatePath)
	if err != nil {
		return "", fmt.Errorf("fpgamgr: read state: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

// VerifyBoardModel checks that ModelPath matches ExpectedBoardModel.
func (m *Manager) VerifyBoardModel() error {
	data, err := os.ReadFile(m.paths.ModelPath)
	if err != nil {
		return fmt.Errorf("fpgamgr: read board model: %w", err)
	}
	got := strings.TrimRight(string(data), "\x00\n\r")
	if got != ExpectedBoardModel {
		return fmt.Errorf("%w: got %q, want %q", ErrBoardModel, got, ExpectedBoardModel)
	}
	return nil
}

func validateBaseName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("%w: invalid name %q", ErrInvalidArgument, name)
	}
	return nil
}

func (m *Manager) checkNoDefaultFallback(filename string) error {
	prefixes := []string{
		filepath.Join("updates", m.paths.KernelRelease),
		"updates",
		m.paths.KernelRelease,
		"",
	}
	for _, prefix := range prefixes {
		candidate := filepath.Join(m.paths.DefaultFirmwareDir, prefix, filename)
		_, err := os.Lstat(candidate)
		if err == nil {
			return fmt.Errorf("%w: %s", ErrFallbackOccupied, candidate)
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, unix.ENOTDIR) {
			return fmt.Errorf("%w: stat %s: %v", ErrFallbackOccupied, candidate, err)
		}
	}
	return nil
}

// StageFirmware atomically writes rbf to FirmwareDir/filename after ensuring
// no fallback copy exists in DefaultFirmwareDir.
func (m *Manager) StageFirmware(filename string, rbf []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateBaseName(filename); err != nil {
		return err
	}
	if len(rbf) == 0 || len(rbf) > MaxFirmwareBytes {
		return fmt.Errorf("%w: firmware size %d outside [1, %d]", ErrInvalidArgument, len(rbf), MaxFirmwareBytes)
	}
	if err := m.checkNoDefaultFallback(filename); err != nil {
		return err
	}
	if err := os.MkdirAll(m.paths.FirmwareDir, 0o700); err != nil {
		return fmt.Errorf("fpgamgr: create firmware dir: %w", err)
	}
	if err := os.Chmod(m.paths.FirmwareDir, 0o700); err != nil {
		return fmt.Errorf("fpgamgr: chmod firmware dir: %w", err)
	}
	tmp, err := os.CreateTemp(m.paths.FirmwareDir, ".stage-*")
	if err != nil {
		return fmt.Errorf("fpgamgr: create temp firmware: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(rbf); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fpgamgr: write temp firmware: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fpgamgr: chmod temp firmware: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("fpgamgr: close temp firmware: %w", err)
	}
	target := filepath.Join(m.paths.FirmwareDir, filename)
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("fpgamgr: rename firmware: %w", err)
	}
	m.stagedPath = target
	cleanup = false
	return nil
}

func writeSearchFile(path string, payload []byte) error {
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_TRUNC|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	n, writeErr := unix.Write(fd, payload)
	closeErr := unix.Close(fd)
	if writeErr != nil {
		return writeErr
	}
	if n != len(payload) {
		return fmt.Errorf("short write: %d of %d bytes", n, len(payload))
	}
	return closeErr
}

// setSearchPath mirrors LinuxDe25FpgaManager::Impl::SetSearch: clearing the
// firmware_class.path sysfs parameter requires a one-byte NUL write (a
// zero-length write invokes no setter), followed by readback verification.
func (m *Manager) setSearchPath(value string) error {
	payload := []byte(value)
	if value == "" {
		payload = []byte{0}
	}
	writer := m.writeSearch
	if writer == nil {
		writer = writeSearchFile
	}
	if err := writer(m.paths.SearchPath, payload); err != nil {
		return fmt.Errorf("%w: write %q: %v", ErrSearchOverride, value, err)
	}
	readback, err := os.ReadFile(m.paths.SearchPath)
	if err != nil {
		return fmt.Errorf("%w: readback: %v", ErrSearchOverride, err)
	}
	actual := string(readback)
	if actual != value && actual != value+"\n" {
		return fmt.Errorf("%w: readback %q, want %q", ErrSearchOverride, actual, value)
	}
	return nil
}

// ApplyOverlay sets the firmware search path, creates the configfs overlay
// directory, writes dtbo, checks that status is "applied" and fpga_manager
// state is "operating", and clears the firmware search path before returning.
func (m *Manager) ApplyOverlay(overlayName string, dtbo []byte) (retErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Configfs consumes the firmware synchronously. Release the staged copy
	// on every outcome, including an unsuccessful programming attempt.
	if m.stagedPath != "" {
		defer func() {
			err := os.Remove(m.stagedPath)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				retErr = errors.Join(retErr, err)
				return
			}
			m.stagedPath = ""
		}()
	}
	if err := validateBaseName(overlayName); err != nil {
		return err
	}
	if len(dtbo) == 0 {
		return fmt.Errorf("%w: empty overlay blob", ErrInvalidArgument)
	}
	if err := m.setSearchPath(m.paths.FirmwareDir); err != nil {
		return err
	}
	defer func() {
		if clearErr := m.setSearchPath(""); clearErr != nil && retErr == nil {
			retErr = clearErr
		}
	}()

	overlayDir := filepath.Join(m.paths.ConfigFS, "device-tree", "overlays", overlayName)
	if err := os.Mkdir(overlayDir, 0o700); err != nil {
		return fmt.Errorf("fpgamgr: mkdir overlay %s: %w", overlayDir, err)
	}
	if err := os.WriteFile(filepath.Join(overlayDir, "dtbo"), dtbo, 0o600); err != nil {
		return fmt.Errorf("fpgamgr: write overlay dtbo: %w", err)
	}
	statusBytes, err := os.ReadFile(filepath.Join(overlayDir, "status"))
	if err != nil {
		return fmt.Errorf("fpgamgr: read overlay status: %w", err)
	}
	status := strings.TrimSpace(string(statusBytes))
	if status != "applied" {
		return fmt.Errorf("%w: got %q", ErrOverlayStatus, status)
	}
	state, err := m.State()
	if err != nil {
		return err
	}
	if state != "operating" {
		return fmt.Errorf("%w: got %q", ErrManagerState, state)
	}
	return nil
}

// RemoveOverlay removes the named configfs overlay directory.
func (m *Manager) RemoveOverlay(overlayName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateBaseName(overlayName); err != nil {
		return err
	}
	overlayDir := filepath.Join(m.paths.ConfigFS, "device-tree", "overlays", overlayName)
	if err := os.Remove(overlayDir); err != nil {
		return fmt.Errorf("fpgamgr: remove overlay %s: %w", overlayDir, err)
	}
	return nil
}
