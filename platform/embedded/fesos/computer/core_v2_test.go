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
