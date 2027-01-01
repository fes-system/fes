// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
)

type sessionDisplayEndpoint interface {
	ReadSessionDisplayInfo(context.Context) (computer.SessionDisplayInfo, error)
	ConfigureSessionDisplay(context.Context) error
	EnableSessionDisplay(context.Context) error
	SubmitSessionDisplay(context.Context, uint8, uint32) error
	QuiesceSessionDisplay(context.Context) (computer.SessionDisplayInfo, error)
	SetSessionDisplayPresenterSuppressed(context.Context, bool) error
	SetSessionDisplayScanoutCrop(context.Context, bool) error
}

var (
	_ sessionDisplayEndpoint = (*computer.Computer)(nil)
	_ sessionDisplayEndpoint = (*mistershell.Display)(nil)
)

type computerMap struct {
	Format           int    `json:"format"`
	Scope            string `json:"scope"`
	PackageID        string `json:"package_id"`
	BuildID          string `json:"build_id"`
	ControlMapSHA256 string `json:"control_map_sha256"`
	HandoffSHA256    string `json:"handoff_sha256"`
	CPUBase          uint64 `json:"cpu_base"`
	Span             uint32 `json:"span"`
	Minor            uint16 `json:"abi_minor"`
	Capabilities     uint32 `json:"capabilities"`
	HPSMaster        bool   `json:"hps_master"`
	EndpointSHA256   string `json:"endpoint_sha256"`
	WrapperSHA256    string `json:"wrapper_sha256"`
}

func (v *HPSContextVerifier) checkedComputerMap(control, raw []byte) (computerMap, error) {
	if v == nil {
		return computerMap{}, errors.New("native fabric: compiled computer verifier missing")
	}
	return checkedComputerMapFor(v.context, control, raw)
}

func checkedComputerMapFor(source HPSBootContext, control, raw []byte) (computerMap, error) {
	m, err := checkedControlMapFor(source, control)
	if err != nil {
		return computerMap{}, err
	}
	if len(raw) == 0 || len(raw) > 4096 {
		return computerMap{}, errors.New("native fabric: bounded compiled computer map required")
	}
	var c computerMap
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return c, errors.New("native fabric: trailing computer map")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return c, err
	}
	canonical, err := json.Marshal(fields)
	controlSHA := sha256.Sum256(control)
	if err != nil || len(fields) != 13 || !bytes.Equal(raw, append(canonical, '\n')) ||
		c.Format != 1 || c.Scope != "sealed-cold-computer-control-v1" || c.PackageID != source.PackageID || c.BuildID != source.BuildID ||
		c.ControlMapSHA256 != hex.EncodeToString(controlSHA[:]) || c.HandoffSHA256 != m.HandoffSHA256 ||
		c.CPUBase != m.ArchitecturalLWBase+m.BridgeBase+uint64(cg.FesDe25ComputerPeripheralOffset) || c.Span != cg.FesDe25ComputerSpan ||
		c.Minor != 0 || c.Capabilities != cg.FesComputerCapabilityVideoFixed720p60|cg.FesComputerCapabilityKeyboardHid|cg.FesComputerCapabilityMediaZx81Tape ||
		c.HPSMaster || !nonzeroDigest(c.EndpointSHA256) || !nonzeroDigest(c.WrapperSHA256) {
		return computerMap{}, errors.New("native fabric: computer map differs from compiled sealed source")
	}
	return c, nil
}

// computerIO is valid only for its exact open ownership generation. Every CSR
// access is bracketed by fresh secure snapshots. Closing retires it before the
// bridge mutation and waits for an in-flight ordered access to finish.
type computerIO struct {
	mu                  sync.Mutex
	cpu                 CPUTransport
	bridges             *FirmwareBridges
	want                BridgeSnapshot
	base                uint64
	retired             bool
	standardCore        bool
	standardScanout     bool
	dataMask            uint32
	misterShell         bool
	coreV2              bool
	c64MACGeneration    uint64
	c64GrantPending     bool
	closing             bool
	clock               func() time.Time
	lastTiming          computer.AccessTiming
	romBatch            spectrumROMBatchPlatform
	mediaBatch          heldMediaBatchPlatform
	liveMediaBatch      liveMediaBatchPlatform
	coreV2MediaBatch    coreV2MediaBatchPlatform
	inputBatch          inputBatchPlatform
	sessionDisplayBatch sessionDisplayBatchPlatform
	misterShellBatch    misterShellBatchPlatform
}

// The board can batch the fixed, already-held held mailbox aperture.
type spectrumROMBatchPlatform interface {
	WithSpectrumROMBatch(uint64, func(computer.IO) error) error
}

type heldMediaBatchPlatform interface {
	WithHeldMediaBatch(uint64, func(computer.IO) error) error
}

type liveMediaBatchPlatform interface {
	WithLiveMediaBatch(uint64, func(computer.IO) error) error
}

type c64SnapshotBatchPlatform interface {
	WithC64SnapshotBatch(uint64, func(computer.IO) error) error
}

type mediaInfoBatchPlatform interface {
	WithMediaInfoBatch(uint64, func(computer.IO) error) error
}

type coreV2MediaBatchPlatform interface {
	WithCoreV2MediaBatch(uint64, func(computer.IO) error) error
}

type inputBatchPlatform interface {
	WithInputBatch(uint64, func(computer.IO) error) error
}

type sessionDisplayBatchPlatform interface {
	WithSessionDisplayBatch(uint64, func(computer.IO) error) error
}

type misterShellBatchPlatform interface {
	WithMisterShellBatch(uint64, func(computer.IO) error) error
}

func (c *computerIO) liveMisterFileIO() bool {
	active, retired := c.scopedState()
	return active && !retired && c.misterShell && c.misterShellBatch != nil
}

func (c *computerIO) WithMisterShellBatch(send func(computer.IO) error) error {
	if c.misterShellBatch == nil {
		return send(c)
	}
	return c.withDataBatch(send, c.misterShellBatch.WithMisterShellBatch)
}

func (c *computerIO) WithInputBatch(send func(computer.IO) error) error {
	if c.inputBatch == nil {
		return send(c)
	}
	return c.withDataBatch(send, c.inputBatch.WithInputBatch)
}

func (c *computerIO) WithSessionDisplayBatch(send func(computer.IO) error) error {
	if c.sessionDisplayBatch == nil {
		return send(c)
	}
	return c.withDataBatch(send, c.sessionDisplayBatch.WithSessionDisplayBatch)
}

func (c *computerIO) WithC64SnapshotBatch(read func(computer.IO) error) error {
	batch, ok := c.liveMediaBatch.(c64SnapshotBatchPlatform)
	if !ok {
		return read(c)
	}
	return c.withDataBatch(read, batch.WithC64SnapshotBatch)
}

func (c *computerIO) WithMediaInfoBatch(send func(computer.IO) error) error {
	batch, ok := c.liveMediaBatch.(mediaInfoBatchPlatform)
	if !ok {
		return send(c)
	}
	return c.withDataBatch(send, batch.WithMediaInfoBatch)
}

func (c *computerIO) WithMediaChunkBatch(send func(computer.IO) error) error {
	if c.coreV2 {
		if c.coreV2MediaBatch == nil {
			return send(c)
		}
		return c.withBatch(false, send, c.coreV2MediaBatch.WithCoreV2MediaBatch)
	}
	if c.mediaBatch == nil {
		return send(c)
	}
	return c.withBatch(false, send, c.mediaBatch.WithHeldMediaBatch)
}

func (c *computerIO) WithLiveMediaChunkBatch(send func(computer.IO) error) error {
	if c.coreV2 {
		if c.coreV2MediaBatch == nil {
			return send(c)
		}
		return c.withDataBatch(send, c.coreV2MediaBatch.WithCoreV2MediaBatch)
	}
	if c.liveMediaBatch == nil {
		return errors.New("native fabric: live C64 media batch unavailable")
	}
	return c.withDataBatch(send, c.liveMediaBatch.WithLiveMediaBatch)
}

func (c *computerIO) WithFirmwareDataBatch(send func(computer.IO) error) error {
	if c.romBatch == nil {
		return send(c)
	}
	return c.withBatch(false, send, c.romBatch.WithSpectrumROMBatch)
}

func (c *computerIO) withDataBatch(send func(computer.IO) error, run func(uint64, func(computer.IO) error) error) error {
	return c.withBatch(true, send, run)
}

func (c *computerIO) withBatch(allowLive bool, send func(computer.IO) error, run func(uint64, func(computer.IO) error) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.retired || c.closing || c.c64MACGeneration != 0 && !allowLive {
		return errors.New("native fabric: held mailbox aperture closing or retired")
	}
	if err := c.observeAperture(); err != nil {
		c.retired = true
		return err
	}
	sendErr := run(c.base, send)
	err := c.observeAperture()
	if sendErr != nil || err != nil {
		c.retired = true
	}
	return errors.Join(sendErr, err)
}

// InitialTapePlatform is a trusted optional CPU-platform service. Its supplier
// owns the fixed publication lease and secure execution; no address comes from
// package data. It must implement the complete initial-tape engine contract.
// Absence keeps the ordinary model path; a selected service never falls back.
type InitialTapePlatform interface {
	LoadInitialTape(context.Context, BridgeSnapshot, computer.InitialTapeRequest) (computer.InitialTapeReceipt, error)
}

func (c *computerIO) loadInitialTape(ctx context.Context, request computer.InitialTapeRequest) (computer.InitialTapeReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero computer.InitialTapeReceipt
	platform, ok := c.cpu.(InitialTapePlatform)
	if !ok || c.retired || c.closing {
		return zero, errors.New("native fabric: initial tape platform unavailable or retired")
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	before, err := c.bridges.ObserveBridges()
	if err != nil || before != c.want {
		c.retired = true
		return zero, errors.Join(errors.New("native fabric: initial tape lost control-only ownership"), err)
	}
	receipt, err := platform.LoadInitialTape(ctx, c.want, request)
	if err != nil {
		c.retired = true
		return zero, err
	}
	if err = ctx.Err(); err != nil {
		c.retired = true
		return zero, err
	}
	after, err := c.bridges.ObserveBridges()
	if err != nil || after != c.want {
		c.retired = true
		return zero, errors.Join(errors.New("native fabric: initial tape ownership changed during transfer"), err)
	}
	return receipt, nil
}

func (c *computerIO) LastAccessTiming() computer.AccessTiming {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastTiming
}

func (c *computerIO) access(offset uint32, write bool, value uint32) (uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	valid := offset == cg.FesDe25ComputerIdOffset || offset == cg.FesDe25ComputerVersionOffset || offset == cg.FesDe25ComputerStatusOffset ||
		offset == cg.FesDe25ComputerGpoOffset || offset == cg.FesDe25ComputerGpiOffset || offset == cg.FesDe25ComputerFaultOffset ||
		(!c.standardCore && (offset == cg.FesDe25ComputerFetchCountOffset || offset == cg.FesDe25ComputerFetchAddressOffset))
	writeAllowed := offset == cg.FesDe25ComputerGpoOffset
	if c.misterShell {
		valid = offset&3 == 0 && offset <= cg.FesMisterShellAudioCapPopOffset
		writeAllowed = offset == cg.FesMisterShellControlOffset || offset == cg.FesMisterShellGpoOffset ||
			offset == cg.FesMisterShellDisplayOffset || offset == cg.FesMisterShellFaultOffset ||
			offset == cg.FesMisterShellFileDataOffset || offset == cg.FesMisterShellFileCommitOffset ||
			offset == cg.FesMisterShellAudioCapCsrOffset
	}
	if c.retired || !valid || (write && !writeAllowed) {
		return 0, errors.New("native fabric: computer aperture retired or access outside contract")
	}
	if c.closing {
		if c.misterShell {
			if write && (offset != cg.FesMisterShellControlOffset || value != 0) {
				c.retired = true
				return 0, errors.New("native fabric: only quiesce is permitted during MiSTer shell closure")
			}
		} else if write && value & ^cg.FesComputerRequestMask != cg.FesComputerOpcodeExecution<<24 {
			c.retired = true
			return 0, errors.New("native fabric: only Hold is permitted during computer closure")
		}
	}
	now := c.clock
	if now == nil {
		now = time.Now
	}
	c.lastTiming = computer.AccessTiming{Offset: offset, Write: write}
	start := now()
	liveWord := c64LiveMailboxWord(value)
	if c.coreV2 {
		liveWord = coreV2LiveMailboxWord(value)
	}
	if c.c64MACGeneration != 0 && (c.closing || write && !liveWord) {
		return 0, errors.New("native C64: operation requires the contained computer aperture")
	}
	err := c.observeAperture()
	beforeEnd := now()
	c.lastTiming.Before = beforeEnd.Sub(start)
	if err != nil {
		c.retired = true
		return 0, err
	}
	var result uint32
	if write {
		err = c.cpu.WritePhysical32(c.base+uint64(offset), value)
	} else {
		result, err = c.cpu.ReadPhysical32(c.base + uint64(offset))
	}
	registerEnd := now()
	c.lastTiming.Register = registerEnd.Sub(beforeEnd)
	if err != nil {
		c.retired = true
		return 0, err
	}
	err = c.observeAperture()
	c.lastTiming.After = now().Sub(registerEnd)
	if err != nil {
		c.retired = true
		return 0, err
	}
	c.lastTiming.Completed = true
	return result, nil
}
func (c *computerIO) Read32(offset uint32) (uint32, error) { return c.access(offset, false, 0) }
func (c *computerIO) Write32(offset, value uint32) error {
	_, err := c.access(offset, true, value)
	return err
}
func (c *computerIO) retire() { c.mu.Lock(); c.retired = true; c.mu.Unlock() }
func (c *computerIO) beginClose() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.c64GrantPending || c.c64MACGeneration != 0 {
		return false
	}
	c.closing = true
	return true
}

type ComputerObservation struct {
	Source    HPSBootObservation
	After     BridgeSnapshot
	CPUBase   uint64
	MapSHA256 [32]byte
	// This is GP command acceptance, not independent proof of CPU execution or
	// complete stop. The board still needs its execution observation endpoint.
	HoldAcknowledged bool
}

// ComputerSession owns one native control-only scope. It grants no data-path
// release or BootHandoffVerifier. Close must be called
// on success and failure; retaining Control after Close confers no MMIO access.
type ComputerSession struct {
	mu        sync.Mutex
	control   *computer.Computer
	coreV2    *computer.CoreV2
	mister    *mistershell.Driver
	dreamcast *dreamcastSession
	port      *computerIO
	v         *HPSContextVerifier
	source    HPSBootObservation
	mapSHA    [32]byte
	closed    bool
}

func (s *ComputerSession) Computer() *computer.Computer { return s.control }

func (s *ComputerSession) CoreV2() *computer.CoreV2 { return s.coreV2 }

func (s *ComputerSession) MisterShell() *mistershell.Driver { return s.mister }

func (s *ComputerSession) SessionDisplay() sessionDisplayEndpoint {
	if s == nil {
		return nil
	}
	if s.coreV2 != nil && s.coreV2.Capabilities()&cg.FesCoreCapabilityVideoOverlay != 0 {
		return s.coreV2
	}
	if s.control != nil {
		return s.control
	}
	if s.mister != nil {
		return s.mister.Display()
	}
	return nil
}

// These standard boards echo MENU_CONTROL(1) and use bit 1 for crop.
// Select by the admitted package, before issuing any display command.
func echoesScanoutMode(coreID string) bool {
	return coreID == "fes.zx81" || coreID == "fes.pcxt-dos"
}

// OpenComputer uses a source-derived compiled map and the actual owned bridge
// hooks after the supplied compiled-source transfer has completed. Each transfer
// permits one opening; subsequent openings also require a successful prior
// return and a newly completed rearm. Other cold profiles reject this mode.
func (v *HPSContextVerifier) OpenComputer(ctx context.Context, control, raw []byte, transfer *ConfigurationTransfer, limits computer.Limits) (_ *ComputerSession, err error) {
	var m computerMap
	if transfer != nil && transfer.binding != nil && transfer.binding.program != nil {
		p := transfer.binding.program
		if p.loader == nil || p.loader.boot != v || p.role == programRoleMenu || !bytes.Equal(control, p.controlRaw) || !bytes.Equal(raw, p.computerRaw) {
			return nil, errors.New("native fabric: computer differs from selected program")
		}
		m = p.computer
	} else {
		m, err = v.checkedComputerMap(control, raw)
		if err != nil {
			return nil, err
		}
	}
	cpu, ok := v.cpu.(CPUTransport)
	if !ok {
		return nil, errors.New("native fabric: computer requires the owned physical CPU transport")
	}
	if ctx == nil || limits.Now == nil || limits.Yield == nil || limits.Timeout <= 0 || limits.MaxPolls == 0 {
		return nil, errors.New("native fabric: bounded computer context and limits required")
	}
	v.computerMu.Lock()
	if transfer == nil || !transfer.done || transfer.err != nil || transfer.region != nil || transfer.phase != "complete" ||
		len(transfer.source) == 0 || len(transfer.pending) != 0 || transfer.offset != len(transfer.source) ||
		transfer.accepted != len(transfer.source) || transfer.binding == nil || transfer.binding.verifier != v {
		v.computerMu.Unlock()
		return nil, errors.New("native fabric: completed compiled-source transfer required for computer opening")
	}
	binding := *transfer.binding
	menu := binding.menuReturn
	fromMenu := binding.program != nil && (binding.program.role == programRoleComputer || binding.program.role.isUploadShell()) && binding.program.loader.menu != nil &&
		menu != nil && menu.self == menu && menu.verifier == v && v.menuSession == menu &&
		menu.closed && menu.closeErr == nil && menu.nextAttempted && menu.returned.Frames > 0 &&
		((menu.storageResumed && menu.returned.After.Generation <= math.MaxUint64-3 && binding.source.Bridges.Generation == menu.returned.After.Generation+3) ||
			(menu.storage.Receipt().Shared && binding.source.Bridges.Generation == menu.returned.After.Generation))
	if binding.source.Bridges.Generation <= v.computerGeneration ||
		(v.computerGeneration == 0 && binding.rearm && !fromMenu) || (v.computerGeneration != 0 && (!v.computerClosed || !binding.rearm)) {
		v.computerMu.Unlock()
		return nil, errors.New("native fabric: computer configuration consumed or prior return incomplete")
	}
	v.computerGeneration, v.computerClosed = binding.source.Bridges.Generation, false
	v.computerReturn, v.computerReturnDelta, v.computerSDResumed = BridgeSnapshot{}, 0, false
	v.computerMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := v.Verify(v.Identity())
	if err != nil {
		return nil, err
	}
	held := v.coldSource(source)
	if binding.rearm {
		held = v.reconfigurationSource(source)
	}
	standardCore := binding.program != nil && binding.program.standardCore
	standardScanout := standardCore && binding.program.standardScanout
	isMisterShell := binding.program != nil && binding.program.misterShell
	isCoreV2 := binding.program != nil && binding.program.coreV2
	maxDelta := uint64(2)
	if standardScanout {
		maxDelta = 3
	}
	if !held || source != binding.source || source.Bridges.Generation > math.MaxUint64-maxDelta {
		return nil, errors.New("native fabric: computer requires the completed transfer's unchanged closed ownership")
	}
	b := &FirmwareBridges{cpu: cpu}
	opened, err := b.OpenBridges(BridgeOpenRequest{Before: source.Bridges, Mask: source.Bridges.Capabilities.ControlMask})
	if err != nil {
		return nil, err
	} // Uncertain open is not replayed or guessed closed.
	want := source.Bridges
	want.Generation++
	want.ResetMask &^= want.Capabilities.ControlMask
	want.NeverEnabled = false
	if opened != want {
		return nil, errors.New("native fabric: computer control opening changed unexpected ownership or paths")
	}
	s := &ComputerSession{v: v, source: source, mapSHA: sha256.Sum256(raw), port: &computerIO{cpu: cpu, bridges: b, want: want, base: m.CPUBase, standardCore: standardCore, standardScanout: standardScanout, misterShell: isMisterShell, coreV2: isCoreV2}}
	if binding.program != nil && binding.program.dreamcast {
		if s.dreamcast, err = identifyDreamcast(s.port, m.BuildID); err != nil {
			_, cleanup := s.Close(ctx)
			return nil, errors.Join(err, cleanup)
		}
	}
	if standardScanout {
		dataMask := scanoutDataBridgeResetBit
		if binding.program != nil && binding.program.coherentArena {
			dataMask |= coherentArenaBridgeResetBit
		}
		dataOpened, dataErr := b.OpenBridges(BridgeOpenRequest{Before: want, Mask: dataMask})
		if dataErr != nil {
			_, cleanup := s.Close(ctx)
			return nil, errors.Join(dataErr, cleanup)
		}
		wantData := want
		wantData.Generation++
		wantData.ResetMask &^= dataMask
		wantData.MastersContained = false
		if dataOpened != wantData {
			_, cleanup := s.Close(ctx)
			return nil, errors.Join(errors.New("native fabric: standard core data opening changed unexpected ownership or paths"), cleanup)
		}
		want = wantData
		s.port.want = want
		s.port.dataMask = dataMask
	}
	if s.dreamcast != nil {
		return s, nil
	}
	s.port.inputBatch, _ = cpu.(inputBatchPlatform)
	s.port.sessionDisplayBatch, _ = cpu.(sessionDisplayBatchPlatform)
	s.port.misterShellBatch, _ = cpu.(misterShellBatchPlatform)
	wantID := computer.Identity{
		Minor: m.Minor, Capabilities: m.Capabilities,
		EchoScanoutMode: standardScanout && echoesScanoutMode(binding.program.identity.CoreID),
	}
	build, err := hex.DecodeString(m.BuildID)
	if err != nil || len(build) != 16 {
		return nil, errors.New("native fabric: computer build encoding invalid")
	}
	copy(wantID.Build[:], build)
	spectrum := binding.program != nil && !isMisterShell && (binding.program.role.isUploadShell() || binding.program.standardCore)
	if spectrum {
		s.port.romBatch, _ = cpu.(spectrumROMBatchPlatform)
		s.port.mediaBatch, _ = cpu.(heldMediaBatchPlatform)
		if binding.program.identity.ProgrammingProfile == c64Profile || binding.program.standardCore {
			s.port.liveMediaBatch, _ = cpu.(liveMediaBatchPlatform)
		}
	}
	if isMisterShell {
		s.mister, err = mistershell.Open(ctx, s.port, limits, m.Minor)
	} else if isCoreV2 {
		s.port.coreV2MediaBatch, _ = cpu.(coreV2MediaBatchPlatform)
		var buildV2 [16]byte
		copy(buildV2[:], build)
		s.coreV2, err = computer.OpenCoreV2(ctx, s.port, limits, computer.CoreV2Identity{
			Minor:        m.Minor,
			Capabilities: runtimeadmission.DE25CoreV2Capabilities(binding.program.descriptor),
			Build:        buildV2,
		})
	} else if _, secure := cpu.(InitialTapePlatform); secure && !spectrum {
		s.control, err = computer.OpenWithInitialTape(ctx, s.port, limits, wantID, s.port.loadInitialTape)
	} else {
		s.control, err = computer.Open(ctx, s.port, limits, wantID)
	}
	if err != nil {
		_, cleanup := s.Close(ctx)
		return nil, errors.Join(err, cleanup)
	}
	return s, nil
}

// Close asks a still-usable driver to hold once, retires the aperture, then
// atomically recloses only its expected control scope. A retired driver emits
// no fallback GPO write. The closure proves HPS containment separately from
// whether the core acknowledged Hold. Unknown closure is never retried.
func (s *ComputerSession) Close(ctx context.Context) (out ComputerObservation, err error) {
	if s == nil {
		return out, errors.New("native fabric: computer session missing")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return out, errors.New("native fabric: computer session already closed")
	}
	s.closed = true
	if s.dreamcast != nil {
		err = s.dreamcast.stop(ctx)
		out.HoldAcknowledged = err == nil
	}
	if !s.port.beginClose() {
		return out, errors.New("native C64: refusing Hold or bridge closure with an outstanding MAC grant")
	}
	if s.control != nil {
		err = s.control.Hold(ctx)
		out.HoldAcknowledged = err == nil
	} else if s.coreV2 != nil {
		err = s.coreV2.Hold(ctx)
		out.HoldAcknowledged = err == nil
	} else if s.mister != nil {
		err = s.mister.Quiesce(ctx)
		out.HoldAcknowledged = err == nil
	}
	s.port.retire()
	before := s.port.want
	dataOpened := before.ResetMask&scanoutDataBridgeResetBit == 0
	closed, closeErr := s.port.bridges.CloseBridges(BridgeCloseRequest{Before: before, PreserveDataContainment: !dataOpened})
	if closeErr != nil {
		return out, errors.Join(err, closeErr)
	}
	want := before
	want.Generation++
	want.ResetMask = want.Capabilities.Mask
	want.MastersContained = true
	wantDrain := uint32(0)
	if dataOpened {
		wantDrain = before.Capabilities.HardwareDrainMask &^ before.ResetMask
		if wantDrain == 0 {
			wantDrain = scanoutDataBridgeResetBit
		}
	}
	if closed.After != want || !closed.ProducersQuiescent || closed.DataRemainedContained != !dataOpened || closed.FabricAcknowledged || closed.HardwareDrainedMask != wantDrain {
		return out, errors.Join(err, errors.New("native fabric: computer closure lacks owned containment"))
	}
	after, verifyErr := s.v.Verify(s.v.Identity())
	if verifyErr != nil || after.Digest != s.source.Digest || after.Bridges != want {
		return out, errors.Join(err, verifyErr, errors.New("native fabric: computer closure lost trusted source"))
	}
	if dataOpened {
		s.v.readerMemoryMu.Lock()
		if s.v.readerMemoryRegion != nil && len(s.v.menuExpected) == len(s.v.readerMemoryRegion.Bytes) {
			copy(s.v.menuExpected, s.v.readerMemoryRegion.Bytes)
		}
		s.v.readerMemoryMu.Unlock()
	}
	out.Source = s.source
	out.After = want
	out.CPUBase = s.port.base
	out.MapSHA256 = s.mapSHA
	if err == nil && out.HoldAcknowledged {
		s.v.computerMu.Lock()
		if s.v.computerGeneration == s.source.Bridges.Generation {
			s.v.computerClosed = true
			s.v.computerReturn = want
			s.v.computerReturnDelta = want.Generation - s.source.Bridges.Generation
		}
		s.v.computerMu.Unlock()
	}
	return out, err
}

// ResumeStorageAfterReturn consumes this verifier's successful owned computer
// return before reopening storage. No public observation can manufacture that
// return, and an uncertain query/grant is never retried. The SD service still
// independently validates its secure producer-stop/closure record.
func (v *HPSContextVerifier) ResumeStorageAfterReturn(store *packagestore.Store) error {
	if v == nil || store == nil {
		return errors.New("native fabric: owned computer return and store required")
	}
	v.computerMu.Lock()
	delta := v.computerReturnDelta
	if delta == 0 {
		delta = 2
	}
	if !v.computerClosed || v.computerSDResumed || (delta != 2 && delta != 3) ||
		v.computerGeneration > math.MaxUint64-delta ||
		v.computerReturn.Generation != v.computerGeneration+delta {
		v.computerMu.Unlock()
		return errors.New("native fabric: successful computer return unavailable or already consumed for SD")
	}
	returned := v.computerReturn
	v.computerSDResumed = true
	v.computerMu.Unlock()
	observed, err := v.Verify(v.Identity())
	if err != nil {
		return err
	}
	if observed.Bridges != returned || !v.reconfigurationSource(observed) {
		return errors.New("native fabric: live closure changed before SD ownership transfer")
	}
	return store.ResumeAfterReturn(returned.Owner, returned.Generation)
}

// ResumeStorageAfterPRShellReturn consumes this verifier's closed static
// PR shell return before reopening non-shared SD storage.
func (v *HPSContextVerifier) ResumeStorageAfterPRShellReturn(store *packagestore.Store) error {
	if v == nil || store == nil {
		return errors.New("native fabric: owned PR shell return and store required")
	}
	v.computerMu.Lock()
	if !v.prShellClosed || v.prShellSDResumed || v.prShellGeneration > math.MaxUint64-3 ||
		v.prShellReturn.Generation != v.prShellGeneration+3 {
		v.computerMu.Unlock()
		return errors.New("native fabric: successful PR shell return unavailable or already consumed for SD")
	}
	returned := v.prShellReturn
	v.prShellSDResumed = true
	v.computerMu.Unlock()
	observed, err := v.Verify(v.Identity())
	if err != nil {
		return err
	}
	if observed.Bridges != returned || !v.reconfigurationSource(observed) {
		return errors.New("native fabric: live PR shell closure changed before SD ownership transfer")
	}
	return store.ResumeAfterReturn(returned.Owner, returned.Generation)
}
