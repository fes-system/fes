//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later

package de25nano

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	stdimage "image"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/board/arm64map"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	ec "github.com/fes-system/fes/platform/embedded/fesos/embeddedcontrol/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
)

const (
	prShellControlBase = uint64(0x20000000) + uint64(cg.FesDe25PrControlPeripheralOffset)
	prShellBridgeBase  = uint64(0x20000000) + uint64(cg.FesDe25ComputerPeripheralOffset)
	prShellWindowBase  = uint64(0x20000000) + uint64(cg.FesDe25HpsWindowPeripheralOffset)
	prShellScanoutBase = uint64(0x20000000) + uint64(cg.FesDe25ScanoutPeripheralOffset)

	prShellSlotStride          = 4 << 20
	prShellFrameWidth          = 1280
	prShellFrameHeight         = 720
	prShellFrameBytes          = prShellFrameWidth * prShellFrameHeight * 4
	prShellPc386GuestRamOffset = uint64(0x04000000)
	prShellPc386GuestRamBytes  = uint64(32 << 20)
	prShellPc386VramOffset     = uint64(0x00800000)
	prShellPc386VramBytes      = uint64(256 << 10)
	prShellPc386MpuCtlOffset   = uint64(cg.FesPc386Mpu401WindowOffset)
	prShellPc386MpuCtlBytes    = uint64(cg.FesPc386Mpu401ControlBytes)
	prShellPc386NetCtlOffset    = uint64(cg.FesPc386NetWindowOffset)
	prShellPc386NetCtlBytes     = uint64(cg.FesPc386NetControlBytes)
	prShellPc386SerialCtlOffset = uint64(cg.FesPc386SerialWindowOffset)
	prShellPc386SerialCtlBytes  = uint64(cg.FesPc386SerialControlBytes)
	prShellZeroChunkBytes      = uint64(4 << 20)
	prShellDefaultWinBase      = uint64(0xa0000000)
	prShellDefaultWinSpan      = uint64(256 << 20)

	prShellSMCFPGAStart          = uint64(0xc2000001)
	prShellSMCFPGAWrite          = uint64(0x42000002)
	prShellSMCFPGACompletedWrite = uint64(0xc2000003)
	prShellSMCFPGAIsDone         = uint64(0xc2000004)
	prShellPartialConfigArg      = uint64(1)
	prShellSMCStatusOK           = uint64(0)
	prShellSMCStatusBusy         = uint64(1)

	prShellMaxPersonaBytes = 0x7ff000
	prShellWriteChunkBytes = 0x80000
	prShellMaxConfigSlots  = 4
)

type prShellMMIO struct {
	base uint64
}

func (m prShellMMIO) Read32(offset uint32) (uint32, error) {
	addr := m.base + uint64(offset)
	return arm64map.WithStableMapping(
		func() (arm64map.Observation, error) { return deviceMapping(addr) },
		func() uint32 { return load32(uintptr(addr)) },
	)
}

func (m prShellMMIO) Write32(offset, value uint32) error {
	addr := m.base + uint64(offset)
	_, err := arm64map.WithStableMapping(
		func() (arm64map.Observation, error) { return deviceMapping(addr) },
		func() struct{} { store32(uintptr(addr), value); return struct{}{} },
	)
	return err
}

// WithFirmwareBatch holds the mapper lock and validates the whole fixed PR
// mailbox before and after a bounded burst. Only data commands are permitted.
func (m prShellMMIO) WithFirmwareBatch(send func(prshell.BridgeMMIO) error) error {
	if m.base != prShellBridgeBase || send == nil {
		return errors.New("DE25: invalid PR firmware batch")
	}
	return arm64map.WithDeviceMapping(profileRAMStart, profileRAMSize, m.base, 12, func() error {
		port := &prFirmwarePort{active: true}
		defer func() { port.active = false }()
		return send(port)
	})
}

type prFirmwarePort struct {
	active bool
	writes int
}

func (p *prFirmwarePort) Read32(off uint32) (uint32, error) {
	if !p.active || (off != 0 && off != 4 && off != 8) {
		return 0, errors.New("DE25: invalid PR firmware batch read")
	}
	return load32(uintptr(prShellBridgeBase) + uintptr(off)), nil
}
func (p *prFirmwarePort) Write32(off, value uint32) error {
	if !p.active || off != 0 || p.writes >= 256 || (value>>24)&0x7f != cg.FesFirmwareUploadOpcodeData {
		return errors.New("DE25: invalid PR firmware batch write")
	}
	p.writes++
	store32(uintptr(prShellBridgeBase), value)
	return nil
}

// WithMenuAudioBatch holds the mapper lock across offsets 0x00..0x0f for a
// bounded 48 kHz stereo MENU audio FIFO burst.
func (m prShellMMIO) WithMenuAudioBatch(send func(prshell.BridgeMMIO) error) error {
	if m.base != prShellBridgeBase || send == nil {
		return errors.New("DE25: invalid PR menu audio batch")
	}
	return arm64map.WithDeviceMapping(profileRAMStart, profileRAMSize, m.base, 16, func() error {
		port := &prMenuAudioPort{active: true}
		defer func() { port.active = false }()
		return send(port)
	})
}

type prMenuAudioPort struct {
	active  bool
	cleared bool
	writes  int
}

func (p *prMenuAudioPort) Read32(off uint32) (uint32, error) {
	if !p.active || off != 0x0c {
		return 0, errors.New("DE25: invalid PR menu audio batch read")
	}
	return load32(uintptr(prShellBridgeBase) + uintptr(off)), nil
}

func (p *prMenuAudioPort) Write32(off, value uint32) error {
	if !p.active {
		return errors.New("DE25: invalid PR menu audio batch write")
	}
	if off == 0x08 && value == 0x01 && !p.cleared {
		p.cleared = true
		store32(uintptr(prShellBridgeBase)+0x08, 0x01)
		return nil
	}
	if off == 0x0c && p.writes < 2048 {
		p.writes++
		store32(uintptr(prShellBridgeBase)+0x0c, value)
		return nil
	}
	return errors.New("DE25: invalid PR menu audio batch write")
}

// WithAudioCaptureBatch holds the mapper lock across offsets 0x00..0x2f for a
// bounded non-blocking drain of the 48 kHz stereo audio capture FIFO (0x4143).
func (m prShellMMIO) WithAudioCaptureBatch(send func(prshell.BridgeMMIO) error) error {
	if m.base != prShellBridgeBase || send == nil {
		return errors.New("DE25: invalid PR audio capture batch")
	}
	return arm64map.WithDeviceMapping(profileRAMStart, profileRAMSize, m.base, 48, func() error {
		port := &prAudioCapturePort{active: true}
		defer func() { port.active = false }()
		return send(port)
	})
}

type prAudioCapturePort struct {
	active  bool
	csrRead int
	popRead int
	clears  int
}

func (p *prAudioCapturePort) Read32(off uint32) (uint32, error) {
	if !p.active {
		return 0, errors.New("DE25: invalid PR audio capture batch read")
	}
	if off == 0x28 && p.csrRead < 2 {
		p.csrRead++
		return load32(uintptr(prShellBridgeBase) + 0x28), nil
	}
	if off == 0x2c && p.popRead < 2048 {
		p.popRead++
		return load32(uintptr(prShellBridgeBase) + 0x2c), nil
	}
	return 0, errors.New("DE25: invalid PR audio capture batch read")
}

func (p *prAudioCapturePort) Write32(off, value uint32) error {
	if !p.active || off != 0x28 || value != 0x01 || p.clears >= 2 {
		return errors.New("DE25: invalid PR audio capture batch write")
	}
	p.clears++
	store32(uintptr(prShellBridgeBase)+0x28, 0x01)
	return nil
}

// PRShellScanoutBackend owns the persistent 720p60 fes_de25_scanout endpoint
// over the pinned dual-slot uncached arena at 0x95000000.
type PRShellScanoutBackend struct {
	mu         sync.Mutex
	arena      []byte
	sess       *scanout.SessionScanout
	generation uint64
	converter  scanout.RGBABandConverter
}

// NewPRShellScanoutBackend constructs a scanout backend bound to fes_de25_scanout.
func NewPRShellScanoutBackend(converter scanout.RGBABandConverter) *PRShellScanoutBackend {
	return &PRShellScanoutBackend{converter: converter}
}

// Start verifies the scanout arena, binds fes_de25_scanout, and publishes slot 0.
func (b *PRShellScanoutBackend) Start(ctx context.Context, buildWords [4]uint32) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sess != nil {
		return errors.New("de25-pr-shell: scanout already started")
	}
	base, arena, err := MenuArenaBytes()
	if err != nil {
		return err
	}
	clear(arena[:prShellSlotStride+prShellFrameBytes])
	memoryBarrier()
	b.generation++
	fmt.Printf("FES_NATIVE_PR_SHELL_SCANOUT step=open gen=%d\n", b.generation)
	sess, err := scanout.OpenSessionScanout(scanout.SessionScanoutConfig{
		IO:          prShellMMIO{base: prShellScanoutBase},
		BuildID:     buildWords,
		GrantBase:   base,
		GrantSpan:   uint32(len(arena)),
		Generation:  b.generation,
		OrderStores: memoryBarrier,
		Now:         time.Now,
		Yield:       func() { time.Sleep(200 * time.Microsecond) },
		Timeout:     2 * time.Second,
		MaxPolls:    200000,
		Output:      &scanout.HDMIOutput,
	})
	if err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_SCANOUT_ERR step=open err=%v\n", err)
		return err
	}
	if _, err := sess.Publish(ctx, sess.BackSlot()); err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_SCANOUT_ERR step=publish err=%v\n", err)
		_ = sess.Stop(context.Background())
		return err
	}
	fmt.Printf("FES_NATIVE_PR_SHELL_SCANOUT step=published gen=%d\n", b.generation)
	b.arena = arena
	b.sess = sess
	return nil
}

// PollScanout snapshots the active fes_de25_scanout counters.
func (b *PRShellScanoutBackend) PollScanout(ctx context.Context) (scanout.SessionScanoutInfo, error) {
	b.mu.Lock()
	sess := b.sess
	b.mu.Unlock()
	if sess == nil {
		return scanout.SessionScanoutInfo{}, scanout.ErrReaderRetired
	}
	return sess.Poll(ctx)
}

// PublishSlot promotes slot (0 or 1) to the active scanout display plane.
func (b *PRShellScanoutBackend) PublishSlot(ctx context.Context, slot uint8) (scanout.SessionScanoutInfo, error) {
	b.mu.Lock()
	sess := b.sess
	b.mu.Unlock()
	if sess == nil {
		return scanout.SessionScanoutInfo{}, scanout.ErrReaderRetired
	}
	memoryBarrier()
	return sess.Publish(ctx, slot)
}

// BackSlot returns the inactive scanout slot index for CPU-HDMI rendering.
func (b *PRShellScanoutBackend) BackSlot() (uint8, error) {
	b.mu.Lock()
	sess := b.sess
	b.mu.Unlock()
	if sess == nil {
		return 0, scanout.ErrReaderRetired
	}
	return sess.BackSlot(), nil
}

// CpuHdmiScanoutArena exposes the persistent dual-slot scanout arena and
// ordering barrier while the PR shell scanout session is live.
func (b *PRShellScanoutBackend) CpuHdmiScanoutArena() ([]byte, func(), bool) {
	b.mu.Lock()
	sess := b.sess
	arena := b.arena
	b.mu.Unlock()
	if sess == nil || len(arena) < int(cg.FesDe25ScanoutAllocationBytes) {
		return nil, nil, false
	}
	return arena[:cg.FesDe25ScanoutAllocationBytes], memoryBarrier, true
}

// PresentRGBA renders a 1280x720 RGBA frame into the inactive XRGB8888 slot
// and flips scanout synchronously while the PR shell idle persona is active.
func (b *PRShellScanoutBackend) PresentRGBA(ctx context.Context, frame *stdimage.RGBA) error {
	if frame == nil || frame.Bounds().Dx() != prShellFrameWidth || frame.Bounds().Dy() != prShellFrameHeight {
		return errors.New("de25-pr-shell: 1280x720 RGBA frame required")
	}
	b.mu.Lock()
	sess := b.sess
	arena := b.arena
	conv := b.converter
	b.mu.Unlock()
	if sess == nil || len(arena) < prShellSlotStride+prShellFrameBytes {
		return scanout.ErrReaderRetired
	}
	slot := sess.BackSlot()
	off := int(slot) * prShellSlotStride
	dst := arena[off : off+prShellFrameBytes]
	if err := writeRGBAToXRGB(dst, frame, conv); err != nil {
		return err
	}
	memoryBarrier()
	_, err := sess.Publish(ctx, slot)
	return err
}

// Revoke stops fes_de25_scanout and waits for hardware drain completion.
func (b *PRShellScanoutBackend) Revoke(ctx context.Context) error {
	b.mu.Lock()
	sess := b.sess
	b.sess = nil
	b.arena = nil
	b.mu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.Stop(ctx)
}

func writeRGBAToXRGB(dst []byte, frame *stdimage.RGBA, conv scanout.RGBABandConverter) error {
	if len(dst) != prShellFrameBytes {
		return errors.New("de25-pr-shell: invalid XRGB slot length")
	}
	if conv != nil {
		b := frame.Bounds()
		err := conv.ConvertRGBAToXRGB(
			uintptr(unsafe.Pointer(&frame.Pix[frame.PixOffset(b.Min.X, b.Min.Y)])),
			frame.Stride,
			uintptr(unsafe.Pointer(&dst[0])),
			prShellFrameWidth*4,
			prShellFrameWidth,
			prShellFrameHeight,
		)
		runtime.KeepAlive(frame.Pix)
		runtime.KeepAlive(dst)
		return err
	}
	bounds := frame.Bounds()
	for y := 0; y < prShellFrameHeight; y++ {
		srcRow := frame.Pix[frame.PixOffset(bounds.Min.X, bounds.Min.Y+y) : frame.PixOffset(bounds.Min.X, bounds.Min.Y+y)+prShellFrameWidth*4]
		dstRow := dst[y*prShellFrameWidth*4 : (y+1)*prShellFrameWidth*4]
		for x := 0; x < prShellFrameWidth; x++ {
			si := x * 4
			dstRow[si+0] = srcRow[si+2]
			dstRow[si+1] = srcRow[si+1]
			dstRow[si+2] = srcRow[si+0]
			dstRow[si+3] = 0xff
		}
	}
	return nil
}

// PRShellHPSWindowBackend owns the bounded 256 MiB HPS DDR window behind
// fes_pr_bridge.win_ctrl (0x20010400).
type PRShellHPSWindowBackend struct {
	mu         sync.Mutex
	base       uint64
	span       uint64
	generation uint64
	win        *hpswindow.Window
}

// NewPRShellHPSWindowBackend constructs an HPS window backend for PR personas.
func NewPRShellHPSWindowBackend(base, span uint64) *PRShellHPSWindowBackend {
	if base == 0 {
		base = prShellDefaultWinBase
	}
	if span == 0 {
		span = prShellDefaultWinSpan
	}
	return &PRShellHPSWindowBackend{base: base, span: span}
}

// IsOpen reports whether the bounded HPS window grant is active.
func (b *PRShellHPSWindowBackend) IsOpen() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.win != nil && b.win.Ready()
}

// Open maps (once) and grants the bounded uncached HPS DDR window.
func (b *PRShellHPSWindowBackend) Open(_ context.Context, _ [4]uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.win != nil && b.win.Ready() {
		return nil
	}
	b.generation++
	win, err := OpenHPSWindowAt(prShellWindowBase, HPSWindowConfig{
		Base:       b.base,
		Span:       b.span,
		Generation: b.generation,
	})
	if err != nil {
		return err
	}
	b.win = win
	return nil
}

// ZeroPc386GuestMemory scrubs pc386/486sx guest RAM (32 MiB at 0x04000000),
// VRAM (256 KiB at 0x00800000), and the MPU-401 control page (4 KiB at 0x02500000)
// inside the HPS DDR window, matching Linux.
func (b *PRShellHPSWindowBackend) ZeroPc386GuestMemory(ctx context.Context) error {
	b.mu.Lock()
	win := b.win
	span := b.span
	b.mu.Unlock()
	if win == nil {
		return errors.New("de25-pr-shell: HPS window is not open")
	}
	if span < prShellPc386GuestRamOffset+prShellPc386GuestRamBytes {
		return fmt.Errorf("de25-pr-shell: HPS window span %#x smaller than %#x", span, prShellPc386GuestRamOffset+prShellPc386GuestRamBytes)
	}
	regions := []struct {
		offset uint64
		bytes  uint64
	}{
		{prShellPc386GuestRamOffset, prShellPc386GuestRamBytes},
		{prShellPc386VramOffset, prShellPc386VramBytes},
		{prShellPc386MpuCtlOffset, prShellPc386MpuCtlBytes},
		{prShellPc386NetCtlOffset, prShellPc386NetCtlBytes},
		{prShellPc386SerialCtlOffset, prShellPc386SerialCtlBytes},
	}
	for _, r := range regions {
		for at := uint64(0); at < r.bytes; at += prShellZeroChunkBytes {
			if ctx != nil {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			chunk := prShellZeroChunkBytes
			if r.bytes-at < chunk {
				chunk = r.bytes - at
			}
			if err := win.ZeroGuestMemory(r.offset+at, chunk); err != nil {
				return err
			}
			runtime.Gosched()
		}
	}
	return nil
}

// CpuHdmiCaptureSlice returns a slice covering the raw-capture ring inside the
// currently open bounded HPS DDR window.
func (b *PRShellHPSWindowBackend) CpuHdmiCaptureSlice(offset, length uint64) ([]byte, error) {
	b.mu.Lock()
	win := b.win
	b.mu.Unlock()
	if win == nil || !win.Ready() {
		return nil, errors.New("de25-pr-shell: HPS window is not open")
	}
	return win.GrantSlice(offset, length)
}

// PagedAtaWindow returns the current grant for the persona's ATA server. The
// session stops that server before it revokes or replaces the grant.
func (b *PRShellHPSWindowBackend) PagedAtaWindow() (*hpswindow.Window, error) {
	b.mu.Lock()
	win := b.win
	b.mu.Unlock()
	if win == nil || !win.Ready() {
		return nil, errors.New("de25-pr-shell: HPS window is not open")
	}
	if err := win.Check(); err != nil {
		return nil, err
	}
	return win, nil
}

// ReleaseAfterQuiesce revokes the bounded HPS window after persona stop/quiesce.
func (b *PRShellHPSWindowBackend) ReleaseAfterQuiesce(ctx context.Context) error {
	b.mu.Lock()
	win := b.win
	b.win = nil
	b.mu.Unlock()
	if win == nil {
		return nil
	}
	return win.ReleaseAfterQuiesce(ctx)
}

// PRShellStaticOps supplies the nativefabric-owned static shell load and
// closure operations so full-FPGA configuration stays inside ProgramService.
type PRShellStaticOps struct {
	ProgramStatic func(ctx context.Context, shell []byte, buildWords [4]uint32) (owner, generation uint64, err error)
	ReleaseStatic func(ctx context.Context) error
}

// PRShellFPGABackend performs static PR shell loading, EL3 PREPARE_PR +
// PARTIAL_CONFIG persona streaming, and static configuration release.
type PRShellFPGABackend struct {
	mu           sync.Mutex
	ops          PRShellStaticOps
	owner        uint64
	generation   uint64
	staticLoaded bool
	staticShell  []byte
}

// NewPRShellFPGABackend constructs a PRShellFPGABackend from nativefabric hooks.
func NewPRShellFPGABackend(ops PRShellStaticOps) (*PRShellFPGABackend, error) {
	if ops.ProgramStatic == nil || ops.ReleaseStatic == nil {
		return nil, errors.New("de25-pr-shell: static shell callbacks required")
	}
	return &PRShellFPGABackend{ops: ops}, nil
}

// ProgramStaticShell programs shell.core.rbf as ROLE_PR_SHELL and records the
// owning bridge (owner, generation) required for subsequent PREPARE_PR SMCs.
func (b *PRShellFPGABackend) ProgramStaticShell(ctx context.Context, shell []byte, buildWords [4]uint32) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.staticLoaded {
		return errors.New("de25-pr-shell: static shell already loaded")
	}
	owner, generation, err := b.ops.ProgramStatic(ctx, shell, buildWords)
	if err != nil {
		return err
	}
	if owner == 0 || generation == 0 {
		return errors.New("de25-pr-shell: static shell returned invalid bridge ownership")
	}
	b.owner = owner
	b.generation = generation
	b.staticShell = bytes.Clone(shell)
	b.staticLoaded = true
	return nil
}

// ProgramPersona stages persona.Payload into uncached configuration DDR,
// requests EL3 PREPARE_PR (STE[10] RO grant), and streams PARTIAL_CONFIG chunks.
func (b *PRShellFPGABackend) ProgramPersona(ctx context.Context, persona prshell.Persona) error {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	owner, generation, loaded := b.owner, b.generation, b.staticLoaded
	b.mu.Unlock()
	if !loaded || owner == 0 || generation == 0 {
		return errors.New("de25-pr-shell: static shell is not active")
	}
	n := len(persona.Payload)
	if n < 64 || n > prShellMaxPersonaBytes || n%4 != 0 {
		return fmt.Errorf("de25-pr-shell: invalid persona bitstream size %d", n)
	}
	addr, err := StagePRPersona(persona.Payload)
	if err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA_ERR step=stage id=%s err=%v\n", persona.ID, err)
		return fmt.Errorf("de25-pr-shell: stage persona %q: %w", persona.ID, err)
	}
	memoryBarrier()

	fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA step=prepare id=%s bytes=%d\n", persona.ID, n)
	var smc FabricCPUTransport
	prepRes, err := smc.Invoke([7]uint64{
		uint64(ec.FesEmbeddedBridgeCall),
		(uint64(n) << 32) | uint64(ec.FesEmbeddedBridgePreparePr),
		owner,
		uint64(ec.FesEmbeddedBridgeCookie),
		generation,
		0,
		0,
	})
	if err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA_ERR step=prepare id=%s err=%v\n", persona.ID, err)
		return fmt.Errorf("de25-pr-shell: PREPARE_PR invoke failed: %w", err)
	}
	if prepRes[0] != 0 || (prepRes[1]>>32) != uint64(ec.FesEmbeddedBridgePrTag) {
		fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA_ERR step=prepare id=%s status=%d tag=%#x\n", persona.ID, prepRes[0], prepRes[1]>>32)
		return fmt.Errorf("de25-pr-shell: PREPARE_PR rejected (status=%d tag=%#x)", prepRes[0], prepRes[1]>>32)
	}

	fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA step=start_smc id=%s\n", persona.ID)
	if err := startPartialConfigSMC(ctx, smc); err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA_ERR step=start_smc id=%s err=%v\n", persona.ID, err)
		return fmt.Errorf("de25-pr-shell: persona %q start: %w", persona.ID, err)
	}
	fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA step=stream_smc id=%s addr=%#x\n", persona.ID, addr)
	if err := streamPartialConfigSMC(ctx, smc, addr, uint64(n)); err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA_ERR step=stream_smc id=%s err=%v\n", persona.ID, err)
		return fmt.Errorf("de25-pr-shell: persona %q stream: %w", persona.ID, err)
	}
	fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA step=isdone_smc id=%s\n", persona.ID)
	if err := waitPartialConfigDoneSMC(ctx, smc); err != nil {
		fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA_ERR step=isdone_smc id=%s err=%v\n", persona.ID, err)
		return fmt.Errorf("de25-pr-shell: persona %q isdone: %w", persona.ID, err)
	}
	fmt.Printf("FES_NATIVE_PR_SHELL_PERSONA step=done id=%s\n", persona.ID)
	return nil
}

// ReleaseConfiguration restores the retained static shell bytes, closes bridges, and rearms config.
func (b *PRShellFPGABackend) ReleaseConfiguration(ctx context.Context) error {
	b.mu.Lock()
	shell := b.staticShell
	b.staticShell = nil
	b.staticLoaded = false
	b.owner = 0
	b.generation = 0
	b.mu.Unlock()
	var restoreErr error
	if len(shell) > 0 {
		restoreErr = RestorePRStaticShell(shell)
	}
	return errors.Join(restoreErr, b.ops.ReleaseStatic(ctx))
}

func startPartialConfigSMC(ctx context.Context, smc FabricCPUTransport) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := smc.Invoke([7]uint64{prShellSMCFPGAStart, prShellPartialConfigArg, 0, 0, 0, 0, 0})
		if err != nil {
			return err
		}
		switch res[0] {
		case prShellSMCStatusOK:
			return nil
		case prShellSMCStatusBusy:
			if !time.Now().Before(deadline) {
				return errors.New("FPGA_CONFIG_START busy timeout")
			}
			runtime.Gosched()
		default:
			return fmt.Errorf("FPGA_CONFIG_START failed with status %d", res[0])
		}
	}
}

func streamPartialConfigSMC(ctx context.Context, smc FabricCPUTransport, baseAddr, totalBytes uint64) error {
	deadline := time.Now().Add(10 * time.Second)
	var offset uint64
	inFlight := 0
	full := false
	for offset < totalBytes || inFlight > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !time.Now().Before(deadline) {
			return errors.New("FPGA_CONFIG_WRITE transfer timeout")
		}
		if offset < totalBytes && !full && inFlight < prShellMaxConfigSlots {
			chunk := totalBytes - offset
			if chunk > prShellWriteChunkBytes {
				chunk = prShellWriteChunkBytes
			}
			res, err := smc.Invoke([7]uint64{prShellSMCFPGAWrite, baseAddr + offset, chunk, 0, 0, 0, 0})
			if err != nil {
				return err
			}
			switch res[0] {
			case prShellSMCStatusOK:
				offset += chunk
				inFlight++
				continue
			case prShellSMCStatusBusy:
				offset += chunk
				inFlight++
				full = true
			default:
				return fmt.Errorf("FPGA_CONFIG_WRITE rejected at offset %#x (status=%d)", offset, res[0])
			}
		}

		res, err := smc.Invoke([7]uint64{prShellSMCFPGACompletedWrite, 0, 0, 0, 0, 0, 0})
		if err != nil {
			return err
		}
		switch res[0] {
		case prShellSMCStatusOK:
			completed := 0
			for i := 1; i <= 3; i++ {
				if res[i] != 0 {
					completed++
				}
			}
			if completed > 0 {
				inFlight -= completed
				if inFlight < 0 {
					inFlight = 0
				}
				full = false
			} else if offset == totalBytes {
				inFlight = 0
				full = false
			} else {
				runtime.Gosched()
			}
		case prShellSMCStatusBusy:
			runtime.Gosched()
		default:
			return fmt.Errorf("FPGA_CONFIG_COMPLETED_WRITE failed with status %d", res[0])
		}
	}
	return nil
}

func waitPartialConfigDoneSMC(ctx context.Context, smc FabricCPUTransport) error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		res, err := smc.Invoke([7]uint64{prShellSMCFPGAIsDone, 0, 0, 0, 0, 0, 0})
		if err != nil {
			return err
		}
		switch res[0] {
		case prShellSMCStatusOK:
			return nil
		case prShellSMCStatusBusy:
			if !time.Now().Before(deadline) {
				return errors.New("FPGA_CONFIG_ISDONE busy timeout")
			}
			runtime.Gosched()
		default:
			return fmt.Errorf("FPGA_CONFIG_ISDONE failed status=%d detail=%#x", res[0], res[1])
		}
	}
}

// NewPRShellSession constructs a persistent HDMI+PR shell Session wired to the
// physical DE25 MMIO peripherals, HPS window, scanout arena, and EL3 SMCs.
func NewPRShellSession(ops PRShellStaticOps, winBase, winSpan uint64, converter scanout.RGBABandConverter, wallClock func() time.Time) (*prshell.Session, *PRShellScanoutBackend, error) {
	fpga, err := NewPRShellFPGABackend(ops)
	if err != nil {
		return nil, nil, err
	}
	prCtrl, err := prshell.NewController(prshell.ControllerConfig{
		IO:                prShellMMIO{base: prShellControlBase},
		AllowCorePersonas: true,
		Now:               time.Now,
		Yield:             runtime.Gosched,
	})
	if err != nil {
		return nil, nil, err
	}
	gp, err := prshell.NewBridgeGP(prshell.BridgeGPConfig{
		IO:    prShellMMIO{base: prShellBridgeBase},
		Now:   time.Now,
		Yield: runtime.Gosched,
	})
	if err != nil {
		return nil, nil, err
	}
	sc := NewPRShellScanoutBackend(converter)
	win := NewPRShellHPSWindowBackend(winBase, winSpan)
	sess, err := prshell.NewSession(prshell.SessionConfig{
		FPGA:      fpga,
		PRControl: prCtrl,
		Scanout:   sc,
		HPSWindow: win,
		GP:        gp,
		WallClock: wallClock,
	})
	if err != nil {
		return nil, nil, err
	}
	return sess, sc, nil
}
