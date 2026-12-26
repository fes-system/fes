// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"context"
	"encoding/hex"
	"hash/crc32"
	"testing"
	"time"

	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

type fakeCoreV2IO struct {
	caps      uint64
	build     [16]byte
	gpo, gpi  uint32
	execReset bool
	units     [8]struct {
		present     bool
		romLoadOnly bool
		hotSwap     bool
		writable    bool
		min, max    uint32
		state       uint16
		epoch       uint16
		beginWords  []uint16
		chunkWords  []uint16
		active      bool
		total       uint32
		wantCRC     uint32
		data        []byte
		chunkLen    uint32
		chunkRecv   uint32
		ordinal     uint32
	}
}

func (f *fakeCoreV2IO) Read32(offset uint32) (uint32, error) {
	switch offset {
	case g.FesDe25ComputerIdOffset:
		return g.FesDe25ComputerIdentity, nil
	case g.FesDe25ComputerVersionOffset:
		return g.FesDe25ComputerVersion, nil
	case g.FesDe25ComputerStatusOffset:
		return g.FesDe25ComputerStatusReady, nil
	case g.FesDe25ComputerGpoOffset:
		return f.gpo, nil
	case g.FesDe25ComputerGpiOffset:
		return f.gpi, nil
	case g.FesDe25ComputerFaultOffset:
		return 0, nil
	default:
		return 0, nil
	}
}

func (f *fakeCoreV2IO) Write32(offset, word uint32) error {
	if offset != g.FesDe25ComputerGpoOffset {
		return nil
	}
	f.gpo = word
	ack := uint32(0)
	if word&g.FesCoreRequestMask != 0 {
		ack = g.FesCoreAckMask
	}
	op := (word >> 24) & 0x7f
	idx := (word >> 16) & 0xff
	arg := uint16(word)
	var resp uint16
	var errCode uint16
	switch op {
	case g.FesCoreOpcodeIdentity:
		switch {
		case idx == 0:
			resp = uint16(g.FesCoreIdentityMagic0)
		case idx == 1:
			resp = uint16(g.FesCoreIdentityMagic1)
		case idx == 2:
			resp = uint16(g.FesCoreTransportMajor)
		case idx == 3:
			resp = uint16(g.FesCoreTransportMinor)
		case idx == 4:
			resp = uint16(g.FesCoreAbiTag)
		case idx == 5:
			resp = uint16(g.FesCoreAbiMajor)
		case idx == 6:
			resp = uint16(g.FesCoreAbiMinor)
		case idx == 7:
			resp = 4
		case idx >= 8 && idx < 16:
			off := (idx - 8) * 2
			resp = uint16(f.build[off]) | uint16(f.build[off+1])<<8
		case idx >= 16 && idx < 20:
			resp = uint16((f.caps >> ((idx - 16) * 16)) & 0xffff)
		default:
			errCode = uint16(g.FesCoreErrorInvalidIndex)
		}
	case g.FesCoreOpcodeVideoInfo:
		vals := [8]uint16{320, 240, 4, 3, 0, 60000, 0, 1}
		resp = vals[idx]
	case g.FesCoreOpcodeExecution:
		f.execReset = arg == 0
	case g.FesCoreOpcodeGamepadButtons:
		// accepted
	case g.FesCoreOpcodeMediaInfo:
		u := &f.units[idx/8]
		field := idx % 8
		var flags uint16
		if u.romLoadOnly {
			flags |= uint16(g.FesCoreMediaFlagRomLoadOnlyMask)
		}
		if u.hotSwap {
			flags |= uint16(g.FesCoreMediaFlagHotSwapMask)
		}
		if u.writable {
			flags |= uint16(g.FesCoreMediaFlagWritableMask)
		}
		vals := [8]uint16{uint16(u.min), uint16(u.min >> 16), uint16(u.max), uint16(u.max >> 16), 512, u.state, flags, u.epoch}
		resp = vals[field]
	case g.FesCoreOpcodeMediaBegin:
		u := &f.units[idx/4]
		if u.romLoadOnly && !f.execReset {
			errCode = uint16(g.FesCoreErrorInvalidState)
			break
		}
		u.beginWords = append(u.beginWords, arg)
		if len(u.beginWords) == 4 {
			u.total = uint32(u.beginWords[0]) | uint32(u.beginWords[1])<<16
			u.wantCRC = uint32(u.beginWords[2]) | uint32(u.beginWords[3])<<16
			u.beginWords = nil
			u.active = true
			u.state = uint16(g.FesCoreMediaStateLoading)
			u.data = nil
		}
	case g.FesCoreOpcodeMediaChunk:
		u := &f.units[idx/4]
		u.chunkWords = append(u.chunkWords, arg)
		if len(u.chunkWords) == 3 {
			u.chunkLen = uint32(u.chunkWords[2])
			u.chunkRecv = 0
			u.ordinal = 0
			u.chunkWords = nil
		}
	case g.FesCoreOpcodeMediaData:
		for i := range f.units {
			u := &f.units[i]
			if !u.active || u.chunkLen == 0 {
				continue
			}
			rem := u.chunkLen - u.chunkRecv
			u.data = append(u.data, byte(arg))
			u.chunkRecv++
			if rem > 1 {
				u.data = append(u.data, byte(arg>>8))
				u.chunkRecv++
			}
			if u.chunkRecv == u.chunkLen {
				u.chunkLen = 0
			}
			break
		}
	case g.FesCoreOpcodeMediaCommit:
		u := &f.units[idx]
		if crc32.ChecksumIEEE(u.data) != u.wantCRC {
			errCode = uint16(g.FesCoreErrorInvalidArgument)
			u.state = uint16(g.FesCoreMediaStateEmpty)
		} else {
			u.state = uint16(g.FesCoreMediaStateReady)
			u.epoch++
		}
		u.active = false
	case g.FesCoreOpcodeMediaEject:
		u := &f.units[idx]
		if u.romLoadOnly && !f.execReset {
			errCode = uint16(g.FesCoreErrorInvalidState)
			break
		}
		u.state = uint16(g.FesCoreMediaStateEmpty)
		u.data = nil
		u.epoch++
	}
	f.gpi = g.FesCoreSignature | ack
	if errCode != 0 {
		f.gpi |= g.FesCoreErrorMask | uint32(errCode)
	} else {
		f.gpi |= uint32(resp)
	}
	return nil
}

func TestOpenCoreV2AndCartridgePlusRemovable(t *testing.T) {
	raw, _ := hex.DecodeString("0123456789abcdef0011223344556677")
	var build [16]byte
	copy(build[:], raw)
	caps := g.FesCoreCapabilityVideoScanout | g.FesCoreCapabilityInputGamepad |
		g.FesCoreCapabilityStorageRomLoad | g.FesCoreCapabilityStorageRemovable
	io := &fakeCoreV2IO{
		caps:      caps,
		build:     build,
		execReset: true,
		gpi:       g.FesCoreSignature,
	}
	io.units[0] = struct {
		present     bool
		romLoadOnly bool
		hotSwap     bool
		writable    bool
		min, max    uint32
		state       uint16
		epoch       uint16
		beginWords  []uint16
		chunkWords  []uint16
		active      bool
		total       uint32
		wantCRC     uint32
		data        []byte
		chunkLen    uint32
		chunkRecv   uint32
		ordinal     uint32
	}{present: true, romLoadOnly: true, min: 4, max: 64, state: uint16(g.FesCoreMediaStateEmpty)}
	io.units[1] = struct {
		present     bool
		romLoadOnly bool
		hotSwap     bool
		writable    bool
		min, max    uint32
		state       uint16
		epoch       uint16
		beginWords  []uint16
		chunkWords  []uint16
		active      bool
		total       uint32
		wantCRC     uint32
		data        []byte
		chunkLen    uint32
		chunkRecv   uint32
		ordinal     uint32
	}{present: true, hotSwap: true, writable: true, min: 4, max: 64, state: uint16(g.FesCoreMediaStateEmpty)}
	now := time.Unix(1000, 0)
	limits := Limits{Timeout: time.Second, MaxPolls: 16, Now: func() time.Time { now = now.Add(time.Microsecond); return now }, Yield: func() {}}
	v, err := OpenCoreV2(context.Background(), io, limits, CoreV2Identity{Minor: 0, Capabilities: caps, Build: build})
	if err != nil {
		t.Fatalf("OpenCoreV2: %v", err)
	}
	if v.Capabilities() != caps || v.VideoInfo().Width != 320 || v.VideoInfo().Height != 240 || !v.VideoInfo().Ready {
		t.Fatalf("unexpected identity/video: caps=%#x video=%+v", v.Capabilities(), v.VideoInfo())
	}
	if err := v.InsertMedia(context.Background(), 0, []byte("CART12"), time.Time{}); err != nil {
		t.Fatalf("insert cartridge unit 0 while held: %v", err)
	}
	if err := v.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := v.GamepadButtons(context.Background(), 0, 0x0190); err != nil {
		t.Fatalf("GamepadButtons: %v", err)
	}
	if err := v.InsertMedia(context.Background(), 0, []byte("CART99"), time.Time{}); !IsInvalidState(err) {
		t.Fatalf("live insert cartridge unit 0 expected InvalidState, got: %v", err)
	}
	if err := v.EjectMedia(context.Background(), 0); !IsInvalidState(err) {
		t.Fatalf("live eject cartridge unit 0 expected InvalidState, got: %v", err)
	}
	if err := v.InsertMedia(context.Background(), 1, []byte("DISKA"), time.Time{}); err != nil {
		t.Fatalf("hot-swap disk unit 1 while running: %v", err)
	}
	if err := v.EjectMedia(context.Background(), 1); err != nil {
		t.Fatalf("eject disk unit 1 while running: %v", err)
	}
	if err := v.Hold(context.Background()); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	if err := v.EjectMedia(context.Background(), 0); err != nil {
		t.Fatalf("eject cartridge unit 0 while held: %v", err)
	}
	info0, err := v.MediaInfo(context.Background(), 0)
	if err != nil || uint32(info0.State) != g.FesCoreMediaStateEmpty {
		t.Fatalf("unit 0 after eject: %+v err=%v", info0, err)
	}
}

type batchedCoreV2IO struct {
	*fakeCoreV2IO
	heldBatches int
	liveBatches int
}

func (b *batchedCoreV2IO) WithMediaChunkBatch(send func(IO) error) error {
	b.heldBatches++
	return send(b.fakeCoreV2IO)
}

func (b *batchedCoreV2IO) WithLiveMediaChunkBatch(send func(IO) error) error {
	b.liveBatches++
	return send(b.fakeCoreV2IO)
}

func TestCoreV2InsertMediaUsesChunkBatchers(t *testing.T) {
	raw, _ := hex.DecodeString("0123456789abcdef0011223344556677")
	var build [16]byte
	copy(build[:], raw)
	caps := g.FesCoreCapabilityVideoScanout | g.FesCoreCapabilityStorageRomLoad | g.FesCoreCapabilityStorageRemovable
	base := &fakeCoreV2IO{caps: caps, build: build, execReset: true, gpi: g.FesCoreSignature}
	base.units[0].present = true
	base.units[0].romLoadOnly = true
	base.units[0].min, base.units[0].max = 4, 1024
	base.units[0].state = uint16(g.FesCoreMediaStateEmpty)
	base.units[1].present = true
	base.units[1].hotSwap = true
	base.units[1].min, base.units[1].max = 4, 1024
	base.units[1].state = uint16(g.FesCoreMediaStateEmpty)
	io := &batchedCoreV2IO{fakeCoreV2IO: base}
	now := time.Unix(2000, 0)
	limits := Limits{Timeout: time.Second, MaxPolls: 16, Now: func() time.Time { now = now.Add(time.Microsecond); return now }, Yield: func() {}}
	v, err := OpenCoreV2(context.Background(), io, limits, CoreV2Identity{Minor: 0, Capabilities: caps, Build: build})
	if err != nil {
		t.Fatalf("OpenCoreV2: %v", err)
	}
	if err := v.InsertMedia(context.Background(), 0, make([]byte, 64), time.Time{}); err != nil {
		t.Fatalf("held insert unit 0: %v", err)
	}
	if io.heldBatches != 1 || io.liveBatches != 0 {
		t.Fatalf("expected 1 held batch and 0 live batches, got held=%d live=%d", io.heldBatches, io.liveBatches)
	}
	if err := v.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := v.InsertMedia(context.Background(), 1, make([]byte, 768), time.Time{}); err != nil {
		t.Fatalf("live insert unit 1: %v", err)
	}
	if io.heldBatches != 1 || io.liveBatches != 2 {
		t.Fatalf("expected 1 held batch and 2 live batches, got held=%d live=%d", io.heldBatches, io.liveBatches)
	}
	if err := v.Hold(context.Background()); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	if err := v.InsertMedia(context.Background(), 0, make([]byte, 16), time.Time{}); err != nil {
		t.Fatalf("re-held insert unit 0: %v", err)
	}
	if io.heldBatches != 2 || io.liveBatches != 2 {
		t.Fatalf("expected 2 held batches and 2 live batches after Hold, got held=%d live=%d", io.heldBatches, io.liveBatches)
	}
}

type fakeCoreV2AllIO struct {
	caps            uint64
	build           [16]byte
	gpo, gpi        uint32
	execReset       bool
	kbdMode         uint16
	analog          [16]uint16
	keypad          [4]uint16
	kbdRows         [9]uint16
	kbdEvents       int
	lastKbdUsage    uint32
	lastKbdPress    uint16
	ptrRelCount     int
	lastPtrRelIdx   uint32
	ptrAbsX         [2]uint16
	ptrAbsY         [2]uint16
	lastPtrAbsBtn   uint16
	ptrAbsCommits   int
	overlayState    uint16
	overlayCfg      bool
	snapBytes       []byte
	snapFlags       uint16
	snapEpoch       uint16
	snapOffset      uint32
	snapLen         uint32
	snapSaved       int
	snapResumed     int
	blockState      uint16
	blockCommitLast uint16
	blockDirty0     uint16
	persistWords    []uint16
	persistTag      uint16
	wallClock       [4]uint16
}

func (f *fakeCoreV2AllIO) Read32(offset uint32) (uint32, error) {
	switch offset {
	case g.FesDe25ComputerIdOffset:
		return g.FesDe25ComputerIdentity, nil
	case g.FesDe25ComputerVersionOffset:
		return g.FesDe25ComputerVersion, nil
	case g.FesDe25ComputerStatusOffset:
		return g.FesDe25ComputerStatusReady, nil
	case g.FesDe25ComputerGpoOffset:
		return f.gpo, nil
	case g.FesDe25ComputerGpiOffset:
		return f.gpi, nil
	default:
		return 0, nil
	}
}

func (f *fakeCoreV2AllIO) Write32(offset, word uint32) error {
	if offset != g.FesDe25ComputerGpoOffset {
		return nil
	}
	f.gpo = word
	ack := uint32(0)
	if word&g.FesCoreRequestMask != 0 {
		ack = g.FesCoreAckMask
	}
	op := (word >> 24) & 0x7f
	idx := (word >> 16) & 0xff
	arg := uint16(word)
	var resp, errCode uint16
	switch op {
	case g.FesCoreOpcodeIdentity:
		switch {
		case idx == 0:
			resp = uint16(g.FesCoreIdentityMagic0)
		case idx == 1:
			resp = uint16(g.FesCoreIdentityMagic1)
		case idx == 2:
			resp = uint16(g.FesCoreTransportMajor)
		case idx == 3:
			resp = uint16(g.FesCoreTransportMinor)
		case idx == 4:
			resp = uint16(g.FesCoreAbiTag)
		case idx == 5:
			resp = uint16(g.FesCoreAbiMajor)
		case idx == 6:
			resp = uint16(g.FesCoreAbiMinor)
		case idx == 7:
			resp = 4
		case idx >= 8 && idx < 16:
			off := (idx - 8) * 2
			resp = uint16(f.build[off]) | uint16(f.build[off+1])<<8
		case idx >= 16 && idx < 20:
			resp = uint16((f.caps >> ((idx - 16) * 16)) & 0xffff)
		default:
			errCode = uint16(g.FesCoreErrorInvalidIndex)
		}
	case g.FesCoreOpcodeVideoInfo:
		vals := [8]uint16{640, 480, 4, 3, 0, 60000, 0, 1}
		resp = vals[idx]
	case g.FesCoreOpcodeExecution:
		f.execReset = arg == 0
	case g.FesCoreOpcodeGamepadButtons:
	case g.FesCoreOpcodeGamepadAnalog:
		f.analog[idx] = arg
	case g.FesCoreOpcodeKeypadState:
		f.keypad[idx] = arg
	case g.FesCoreOpcodeKeyboardHid:
		f.kbdRows[idx] = arg
	case g.FesCoreOpcodeKeyboardEvent:
		f.kbdEvents++
		f.lastKbdUsage = idx
		f.lastKbdPress = arg
		resp = uint16(g.FesCoreKeyboardStatusAcceptedMask)
	case g.FesCoreOpcodeKeyboardStatus:
		if idx == g.FesCoreKeyboardStatusModeIndex {
			resp = f.kbdMode
		}
	case g.FesCoreOpcodePointerRelative:
		f.ptrRelCount++
		f.lastPtrRelIdx = idx
	case g.FesCoreOpcodePointerAbsolute:
		port, field := idx/4, idx%4
		switch field {
		case 0:
			f.ptrAbsX[port] = arg
		case 1:
			f.ptrAbsY[port] = arg
		case 2:
			f.lastPtrAbsBtn = arg
			f.ptrAbsCommits++
		default:
			errCode = uint16(g.FesCoreErrorInvalidIndex)
		}
	case g.FesCoreOpcodeOverlayInfo:
		fb := uint32(1280 * 720 * 4)
		sb := uint32(4 << 20)
		vals := [14]uint16{1280, 720, 5120, uint16(fb), uint16(fb >> 16), uint16(sb), uint16(sb >> 16), 1, 2, f.overlayState, 0, 0, 0, 0}
		if int(idx) < len(vals) {
			resp = vals[idx]
		}
	case g.FesCoreOpcodeOverlayConfigure:
		f.overlayCfg = true
		f.overlayState |= sessionDisplayStateConfigured
	case g.FesCoreOpcodeOverlayControl:
		switch arg {
		case sessionDisplayControlEnable:
			f.overlayState = (f.overlayState &^ sessionDisplayStateQuiesced) | sessionDisplayStateEnabled
		case sessionDisplayControlQuiesce:
			f.overlayState = (f.overlayState &^ sessionDisplayStateEnabled) | sessionDisplayStateQuiesced
		}
	case g.FesCoreOpcodeMediaInfo:
		if idx/8 == 1 {
			vals := [8]uint16{4, 0, 1024, 0, 512, uint16(g.FesCoreMediaStateReady), uint16(g.FesCoreMediaFlagHotSwapMask | g.FesCoreMediaFlagWritableMask), f.snapEpoch}
			resp = vals[idx%8]
		}
	case g.FesCoreOpcodeMediaSnapshotInfo:
		if idx/8 == 1 {
			sz := uint32(len(f.snapBytes))
			vals := [8]uint16{f.snapFlags, 1, 1, 0, uint16(sz), uint16(sz >> 16), 512, f.snapEpoch}
			resp = vals[idx%8]
		}
	case g.FesCoreOpcodeMediaSnapshotControl:
		switch uint32(arg) {
		case g.FesCoreMediaSnapshotFreeze:
			f.snapFlags |= uint16(g.FesComputerMediaSnapshotFrozenMask)
		case g.FesCoreMediaSnapshotResume:
			f.snapFlags &^= uint16(g.FesComputerMediaSnapshotFrozenMask)
			f.snapResumed++
		case g.FesCoreMediaSnapshotSaved:
			f.snapFlags &^= uint16(g.FesComputerMediaSnapshotDirtyMask)
			f.snapSaved++
		}
	case g.FesCoreOpcodeMediaSnapshotChunk:
		switch idx % 4 {
		case 0:
			f.snapOffset = uint32(arg)
		case 1:
			f.snapOffset |= uint32(arg) << 16
		case 2:
			f.snapLen = uint32(arg)
		}
	case g.FesCoreOpcodeMediaSnapshotData:
		off := int(f.snapOffset) + int(idx)*2
		if f.snapLen-idx*2 == 1 {
			resp = uint16(f.snapBytes[off])
		} else {
			resp = uint16(f.snapBytes[off]) | uint16(f.snapBytes[off+1])<<8
		}
	case g.FesCoreOpcodeBlockInfo:
		vals := [8]uint16{2048, 0, 0, 1, 128, f.blockState, 0, 1}
		resp = vals[idx%8]
	case g.FesCoreOpcodeBlockCommit:
	case g.FesCoreOpcodeBlockControl:
		f.blockCommitLast = arg
		if uint32(arg) == g.FesCoreBlockControlCommit {
			f.blockState = uint16(g.FesCoreMediaStateReady)
		}
	case g.FesCoreOpcodeBlockDirty:
		if idx == 0 {
			resp = f.blockDirty0
		}
	case g.FesCoreOpcodePersistInfo:
		vals := [4]uint16{uint16(len(f.persistWords)), f.persistTag, 1, 0}
		resp = vals[idx]
	case g.FesCoreOpcodePersistControl:
	case g.FesCoreOpcodePersistRead:
		resp = f.persistWords[idx]
	case g.FesCoreOpcodePersistWrite:
		f.persistWords[idx] = arg
	case g.FesCoreOpcodeWallClock:
		f.wallClock[idx] = arg
	}
	f.gpi = g.FesCoreSignature | ack
	if errCode != 0 {
		f.gpi |= g.FesCoreErrorMask | uint32(errCode)
	} else {
		f.gpi |= uint32(resp)
	}
	return nil
}

func TestCoreV2AllPrimitives(t *testing.T) {
	ctx := context.Background()
	var build [16]byte
	build[0] = 0x55
	caps := g.FesCoreCapabilityVideoScanout | g.FesCoreCapabilityVideoOverlay |
		g.FesCoreCapabilityInputGamepad | g.FesCoreCapabilityInputKeypad |
		g.FesCoreCapabilityInputKeyboard | g.FesCoreCapabilityInputPointer |
		g.FesCoreCapabilityStorageRemovable | g.FesCoreCapabilityStorageBlock |
		g.FesCoreCapabilityPersistState | g.FesCoreCapabilityRtcWallClock
	snap := make([]byte, 515)
	for i := range snap {
		snap[i] = byte(i*13 + 7)
	}
	io := &fakeCoreV2AllIO{
		caps:         caps,
		build:        build,
		gpi:          g.FesCoreSignature,
		execReset:    true,
		kbdMode:      3,
		overlayState: sessionDisplayStateQuiesced,
		snapBytes:    snap,
		snapFlags:    uint16(g.FesComputerMediaSnapshotReadyMask | g.FesComputerMediaSnapshotDirtyMask),
		snapEpoch:    9,
		blockState:   uint16(g.FesCoreMediaStateEmpty),
		blockDirty0:  0x0009,
		persistWords: []uint16{0x1234, 0x5678},
		persistTag:   0x9abc,
	}
	now := time.Unix(3000, 0)
	limits := Limits{Timeout: time.Second, MaxPolls: 32, Now: func() time.Time { now = now.Add(time.Microsecond); return now }, Yield: func() {}}
	v, err := OpenCoreV2(ctx, io, limits, CoreV2Identity{Minor: 0, Capabilities: caps, Build: build})
	if err != nil {
		t.Fatalf("OpenCoreV2: %v", err)
	}
	if v.KeyboardUsesEvents() {
		t.Fatal("expected mode 3 to prefer HID rows over events")
	}
	if err := v.SetWallClock(ctx, time.Date(2026, time.December, 26, 5, 30, 0, 0, time.UTC)); err != nil {
		t.Fatalf("SetWallClock: %v", err)
	}
	if io.wallClock[0] != 2026 {
		t.Fatalf("wall clock year = %d, want 2026", io.wallClock[0])
	}
	layout, ok := v.PersistLayout()
	if !ok || layout.WordCount != 2 || layout.Tag != 0x9abc {
		t.Fatalf("unexpected PersistLayout: %+v ok=%v", layout, ok)
	}
	if err := v.RestorePersist(ctx, []uint16{0xaaaa, 0xbbbb}); err != nil {
		t.Fatalf("RestorePersist: %v", err)
	}
	if io.persistWords[0] != 0xaaaa || io.persistWords[1] != 0xbbbb {
		t.Fatalf("persist words not written: %v", io.persistWords)
	}
	if err := v.Run(ctx); err != nil {
		t.Fatalf("Run: %v", err)
	}
	gotWords, err := v.CapturePersist(ctx)
	if err != nil || len(gotWords) != 2 || gotWords[1] != 0xbbbb {
		t.Fatalf("CapturePersist: %v err=%v", gotWords, err)
	}
	if err := v.ResumePersist(ctx); err != nil {
		t.Fatalf("ResumePersist: %v", err)
	}
	wantAnalog := int16(-2048)
	if err := v.GamepadAnalog(ctx, 2, 1, wantAnalog); err != nil || io.analog[9] != uint16(wantAnalog) {
		t.Fatalf("GamepadAnalog err=%v got=%#x", err, io.analog[9])
	}
	if err := v.KeypadState(ctx, 3, 0x0f0f); err != nil || io.keypad[3] != 0x0f0f {
		t.Fatalf("KeypadState err=%v got=%#x", err, io.keypad[3])
	}
	var rows [9]uint16
	rows[0] = 0x0010
	if err := v.Keyboard(ctx, rows); err != nil || io.kbdRows[0] != 0x0010 {
		t.Fatalf("Keyboard HID err=%v got=%#x", err, io.kbdRows[0])
	}
	if err := v.PointerRelative(ctx, 1, -5, 12, 3); err != nil || io.ptrRelCount != 1 || io.lastPtrRelIdx != ((1<<g.FesCorePointerPortShift)|3) {
		t.Fatalf("PointerRelative err=%v count=%d idx=%#x", err, io.ptrRelCount, io.lastPtrRelIdx)
	}
	if err := v.PointerAbsolute(ctx, 1, 800, 600, 5); err != nil || io.ptrAbsX[1] != 800 || io.ptrAbsY[1] != 600 || io.lastPtrAbsBtn != 5 || io.ptrAbsCommits != 1 {
		t.Fatalf("PointerAbsolute err=%v", err)
	}
	if err := v.ConfigureSessionDisplay(ctx); err != nil || !io.overlayCfg {
		t.Fatalf("ConfigureSessionDisplay err=%v", err)
	}
	if err := v.EnableSessionDisplay(ctx); err != nil {
		t.Fatalf("EnableSessionDisplay err=%v", err)
	}
	if _, err := v.QuiesceSessionDisplay(ctx); err != nil {
		t.Fatalf("QuiesceSessionDisplay err=%v", err)
	}
	gotSnap, dirty, err := v.CaptureWritableMedia(ctx, 1)
	if err != nil || !dirty || string(gotSnap) != string(snap) {
		t.Fatalf("CaptureWritableMedia dirty=%v len=%d err=%v", dirty, len(gotSnap), err)
	}
	if err := v.MarkMediaSaved(ctx, 1); err != nil || io.snapSaved != 1 {
		t.Fatalf("MarkMediaSaved err=%v saved=%d", err, io.snapSaved)
	}
	if err := v.ResumeMedia(ctx, 1); err != nil || io.snapResumed != 1 {
		t.Fatalf("ResumeMedia err=%v resumed=%d", err, io.snapResumed)
	}
	bi, err := v.BlockInfo(ctx, 0)
	if err != nil || bi.ChunkSectors != 128 {
		t.Fatalf("BlockInfo %+v err=%v", bi, err)
	}
	if err := v.CommitBlock(ctx, 0, 4096, 16, 16, 16, 0x11223344, 0, time.Time{}); err != nil || io.blockState != uint16(g.FesCoreMediaStateReady) {
		t.Fatalf("CommitBlock err=%v state=%d", err, io.blockState)
	}
	dirtyChunks, err := v.ReadBlockDirty(ctx, 0)
	if err != nil || len(dirtyChunks) != 2 || dirtyChunks[0] != 0 || dirtyChunks[1] != 3 {
		t.Fatalf("ReadBlockDirty %v err=%v", dirtyChunks, err)
	}
	// Mode 2 (event queue only).
	io.kbdMode = 2
	ve, err := OpenCoreV2(ctx, io, limits, CoreV2Identity{Minor: 0, Capabilities: caps, Build: build})
	if err != nil || !ve.KeyboardUsesEvents() {
		t.Fatalf("OpenCoreV2 mode 2 err=%v usesEvents=%v", err, ve != nil && ve.KeyboardUsesEvents())
	}
	if err := ve.Run(ctx); err != nil {
		t.Fatalf("ve.Run: %v", err)
	}
	if err := ve.KeyboardEvents(ctx, rows); err != nil {
		t.Fatalf("ve.KeyboardEvents: %v", err)
	}
	pending, err := ve.ServiceKeyboard(ctx)
	if err != nil || pending || io.kbdEvents != 1 || io.lastKbdUsage != 4 || io.lastKbdPress != 1 {
		t.Fatalf("ServiceKeyboard pending=%v events=%d usage=%d press=%d err=%v", pending, io.kbdEvents, io.lastKbdUsage, io.lastKbdPress, err)
	}
}
