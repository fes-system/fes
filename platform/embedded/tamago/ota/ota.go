// SPDX-License-Identifier: GPL-3.0-or-later

// Package ota implements crash-safe A/B update staging, activation, trial-boot
// selection, and automatic rollback over FAT32 volumes such as storagepolicy.Volume.
package ota

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/fat"
)

const minFreeHeadroomBytes = 64 << 10

// FileSystem is the minimal durable FAT interface needed by Manager. It exposes
// opened files so OTA can enforce read limits before allocating file contents.
// *fat.Volume and *storagepolicy.Volume both satisfy it directly.
type FileSystem interface {
	Open(name string) (fs.File, error)
	CreateFile(ctx context.Context, name string, data []byte) error
	ReplaceFile(ctx context.Context, name string, data []byte) error
	RemoveFile(ctx context.Context, name string) error
	MkdirAll(ctx context.Context, name string) error
}

// StatFSProvider optionally reports free space so Stage can fail before mutating storage.
type StatFSProvider interface {
	StatFS(ctx context.Context) (fat.FSStats, error)
}

// Flusher optionally flushes durable state writes to the backing media.
type Flusher interface {
	Flush() error
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(dst []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(dst) > 4096 {
		dst = dst[:4096]
	}
	return r.r.Read(dst)
}

// readBoundedFile checks the directory entry size before allocating its data
// buffer, then reads only that many bytes and rejects a stream longer than the
// reported size. FAT's general ReadFile limit is intentionally larger than the
// metadata and image limits enforced by OTA.
func readBoundedFile(ctx context.Context, filesystem FileSystem, name string, max int) ([]byte, error) {
	if ctx == nil || filesystem == nil || max < 0 {
		return nil, fmt.Errorf("ota: invalid bounded read inputs")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := filesystem.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() || info.Size() < 0 {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrCorruptState, name)
	}
	if info.Size() > int64(max) {
		return nil, fmt.Errorf("%w: %s size %d exceeds limit %d", ErrCorruptState, name, info.Size(), max)
	}
	data := make([]byte, int(info.Size()))
	reader := contextReader{ctx: ctx, r: f}
	if _, err := io.ReadFull(reader, data); err != nil {
		return nil, err
	}
	var extra [1]byte
	n, err := io.ReadFull(reader, extra[:])
	if n != 0 {
		return nil, fmt.Errorf("%w: %s exceeds reported size %d", ErrCorruptState, name, info.Size())
	}
	if err != io.EOF {
		return nil, err
	}
	return data, nil
}

// SignatureVerifier validates candidate payload digests before disk mutation.
type SignatureVerifier func(manifest SlotManifest, digest [32]byte, signature []byte) error

// Config parameterizes an A/B OTA Manager.
type Config struct {
	RootDir                   string
	Board                     string
	InitialSlot               Slot
	MaxImageBytes             int
	MaxTries                  int
	EnforceRollbackProtection bool
	VerifySignature           SignatureVerifier
	Now                       func() time.Time
}

func (c Config) normalized() (Config, error) {
	root, err := validateRootDir(c.RootDir)
	if err != nil {
		return c, err
	}
	c.RootDir = root
	if c.InitialSlot == "" {
		c.InitialSlot = SlotA
	}
	if !c.InitialSlot.Valid() {
		return c, fmt.Errorf("ota: invalid initial slot %q", c.InitialSlot)
	}
	if c.MaxImageBytes == 0 {
		c.MaxImageBytes = DefaultMaxImageBytes
	}
	if c.MaxImageBytes < 512 {
		return c, fmt.Errorf("ota: invalid MaxImageBytes %d", c.MaxImageBytes)
	}
	if c.MaxTries == 0 {
		c.MaxTries = DefaultMaxTries
	}
	if c.MaxTries < 1 || c.MaxTries > MaxAllowedTries {
		return c, fmt.Errorf("ota: MaxTries %d outside [1, %d]", c.MaxTries, MaxAllowedTries)
	}
	return c, nil
}

// StageRequest supplies a candidate payload to SeedActiveSlot or Stage.
type StageRequest struct {
	Version        string
	Target         string
	Payload        []byte
	ExpectedSHA256 string
	RollbackEpoch  uint64
	Signature      []byte
}

// BootDecision describes the boot slot selected by SelectBoot on startup.
type BootDecision struct {
	Slot                      Slot
	IsTrial                   bool
	TriesRemaining            int
	RolledBack                bool
	RecoveredInterruptedStage bool
	Reason                    string
	Manifest                  *SlotManifest
}

// Manager coordinates crash-safe A/B slot transitions over a FileSystem.
type Manager struct {
	mu    sync.Mutex
	fs    FileSystem
	cfg   Config
	state State
}

// Open reads and validates <root>/STATE.JSN if present, or initializes clean in-memory state.
func Open(ctx context.Context, filesystem FileSystem, cfg Config) (*Manager, error) {
	if ctx == nil || filesystem == nil {
		return nil, fmt.Errorf("ota: context and filesystem required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	norm, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	m := &Manager{fs: filesystem, cfg: norm}
	raw, err := readBoundedFile(ctx, filesystem, statePath(norm.RootDir), maxStateBytes)
	if errors.Is(err, fs.ErrNotExist) {
		m.state = State{
			Format:     FormatVersion,
			Generation: 1,
			ActiveSlot: norm.InitialSlot,
			Phase:      PhaseIdle,
			LastEvent:  fmt.Sprintf("initialized on slot %s", norm.InitialSlot),
		}
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := decodeStrictJSON(raw, maxStateBytes, &st); err != nil {
		return nil, err
	}
	if err := st.Validate(); err != nil {
		return nil, err
	}
	m.state = st
	return m, nil
}

// Status returns a deep copy of the current A/B state.
func (m *Manager) Status() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Clone()
}

// SeedActiveSlot installs an initial confirmed payload into the currently active slot
// when that slot has no metadata record yet.
func (m *Manager) SeedActiveSlot(ctx context.Context, req StageRequest) (SlotRecord, error) {
	if ctx == nil {
		return SlotRecord{}, fmt.Errorf("ota: context required")
	}
	if err := ctx.Err(); err != nil {
		return SlotRecord{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Phase != PhaseIdle {
		return SlotRecord{}, fmt.Errorf("%w: SeedActiveSlot requires idle phase, got %s", ErrInvalidPhase, m.state.Phase)
	}
	slot := m.state.ActiveSlot
	if m.state.Record(slot) != nil {
		return SlotRecord{}, fmt.Errorf("%w: active slot %s already seeded", ErrInvalidPhase, slot)
	}
	manifest, _, err := m.validateRequestLocked(ctx, slot, req, false)
	if err != nil {
		return SlotRecord{}, err
	}
	if err := m.ensureDirsLocked(ctx); err != nil {
		return SlotRecord{}, err
	}
	if err := m.writeAndVerifySlotLocked(ctx, slot, req.Payload, manifest); err != nil {
		return SlotRecord{}, err
	}
	nowUnix := manifest.StagedAtUnix
	rec := SlotRecord{
		Version:         manifest.Version,
		Target:          manifest.Target,
		Size:            manifest.Size,
		SHA256:          manifest.SHA256,
		RollbackEpoch:   manifest.RollbackEpoch,
		StagedAtUnix:    manifest.StagedAtUnix,
		ConfirmedAtUnix: nowUnix,
		Healthy:         true,
	}
	next := m.state.Clone()
	next.Generation++
	next.setRecord(slot, &rec)
	next.LastEvent = fmt.Sprintf("seeded active slot %s (%s)", slot, rec.Version)
	next.LastError = ""
	if err := m.persistStateLocked(ctx, next); err != nil {
		return SlotRecord{}, err
	}
	return rec, nil
}
