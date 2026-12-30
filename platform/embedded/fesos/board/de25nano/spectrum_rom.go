//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"

	"github.com/fes-system/fes/platform/embedded/fesos/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// This address is part of the selected Nano shell. The package may neither
// move the aperture nor choose device access outside the four mailbox CSRs.
const spectrumROMBase = 0x20010300

func (FabricCPUTransport) WithSpectrumROMBatch(base uint64, send func(computer.IO) error) error {
	return withMailboxDataBatch(base, g.FesFirmwareUploadOpcodeData, send)
}

func (FabricCPUTransport) WithHeldMediaBatch(base uint64, send func(computer.IO) error) error {
	return withMailboxDataBatch(base, g.FesComputerOpcodeMediaData, send)
}

// WithLiveMediaBatch exposes only the fixed chunk and data opcodes to the
// already-owned running C64 session. The caller brackets each batch with its
// secure bridge observations; the MMIO aperture and write bound are identical.
func (FabricCPUTransport) WithLiveMediaBatch(base uint64, send func(computer.IO) error) error {
	return withMailboxDataBatch(base, g.FesComputerOpcodeMediaData, send)
}

// WithC64SnapshotBatch reads one frozen D64 chunk on unit zero. This
// mapping cannot change the freeze state, acknowledge a save or load media.
func (FabricCPUTransport) WithC64SnapshotBatch(base uint64, read func(computer.IO) error) error {
	return withMailboxDataBatch(base, g.FesComputerOpcodeMediaSnapshotData, read)
}

// WithMediaInfoBatch permits the six read-only queries for one fes.computer
// media unit. Eject and the subsequent state check use the ordinary mailbox.
func (FabricCPUTransport) WithMediaInfoBatch(base uint64, send func(computer.IO) error) error {
	return withOpcodeBatch(base, maxMediaInfoBatchWrites, "media info", func(opcode uint32) bool {
		return opcode == g.FesComputerOpcodeMediaInfo
	}, send)
}

// WithCoreV2MediaBatch exposes only the fixed fes.core 2.0 chunk and data
// opcodes to the already-owned session under the caller's bridge observations.
func (FabricCPUTransport) WithCoreV2MediaBatch(base uint64, send func(computer.IO) error) error {
	return withMailboxDataBatch(base, g.FesCoreOpcodeMediaData, send)
}

// WithInputBatch brackets one keyboard/controller/mouse input flush in a single
// device-mapping check and permits writes only to FES input opcodes.
func (FabricCPUTransport) WithInputBatch(base uint64, send func(computer.IO) error) error {
	return withOpcodeBatch(base, maxInputBatchWrites, "input", func(opcode uint32) bool {
		switch opcode {
		case g.FesComputerOpcodeKeyboardHid, g.FesComputerOpcodeKeyboardEvent,
			g.FesComputerOpcodeKeyboardStatus, g.FesComputerOpcodeControllerButtons,
			g.FesComputerOpcodeMouseRelative:
			return true
		default:
			return false
		}
	}, send)
}

// WithSessionDisplayBatch brackets one SessionDisplay control/info sequence in
// a single device-mapping check and permits writes only to Menu opcodes.
func (FabricCPUTransport) WithSessionDisplayBatch(base uint64, send func(computer.IO) error) error {
	return withOpcodeBatch(base, maxSessionDisplayBatchWrites, "session display", func(opcode uint32) bool {
		switch opcode {
		case g.FesComputerOpcodeMenuInfo, g.FesComputerOpcodeMenuConfigure,
			g.FesComputerOpcodeMenuControl:
			return true
		default:
			return false
		}
	}, send)
}

// WithMisterShellBatch brackets one fes.mister-shell GP SPI or display
// sequence in a single device-mapping check, bounding reads and writes to the
// documented MiSTer shell register offsets.
func (FabricCPUTransport) WithMisterShellBatch(base uint64, send func(computer.IO) error) error {
	if base != spectrumROMBase || send == nil {
		return errors.New("DE25: mister-shell batch differs from the fixed aperture")
	}
	return arm64map.WithDeviceMapping(profileRAMStart, profileRAMSize, spectrumROMBase,
		uint64(g.FesMisterShellSpan), func() error {
			port := misterShellBatchPort{active: true}
			defer func() { port.active = false }()
			return send(&port)
		})
}

type misterShellBatchPort struct {
	active bool
}

func (p *misterShellBatchPort) Read32(offset uint32) (uint32, error) {
	if !p.active || offset&3 != 0 || offset > g.FesMisterShellAudioCapPopOffset {
		return 0, errors.New("DE25: read outside the mister-shell batch")
	}
	return load32(spectrumROMBase + uintptr(offset)), nil
}

func (p *misterShellBatchPort) Write32(offset, value uint32) error {
	if !p.active {
		return errors.New("DE25: write outside the mister-shell batch")
	}
	switch offset {
	case g.FesMisterShellControlOffset, g.FesMisterShellGpoOffset,
		g.FesMisterShellDisplayOffset, g.FesMisterShellFaultOffset,
		g.FesMisterShellFileDataOffset, g.FesMisterShellFileCommitOffset,
		g.FesMisterShellAudioCapCsrOffset:
		store32(spectrumROMBase+uintptr(offset), value)
		return nil
	default:
		return errors.New("DE25: write outside the mister-shell batch")
	}
}

const (
	maxMediaInfoBatchWrites      = 6
	maxInputBatchWrites          = 12
	maxSessionDisplayBatchWrites = 24
)

func withOpcodeBatch(base uint64, maxWrites uint32, name string, allowOpcode func(uint32) bool, send func(computer.IO) error) error {
	if base != spectrumROMBase || send == nil {
		return errors.New("DE25: " + name + " batch differs from the fixed mailbox")
	}
	return arm64map.WithDeviceMapping(profileRAMStart, profileRAMSize, spectrumROMBase,
		uint64(g.FesDe25ComputerSpan), func() error {
			port := opcodeBatchPort{active: true, maxWrites: maxWrites, name: name, allowOpcode: allowOpcode}
			defer func() { port.active = false }()
			return send(&port)
		})
}

type opcodeBatchPort struct {
	active      bool
	writes      uint32
	maxWrites   uint32
	name        string
	allowOpcode func(uint32) bool
}

func (p *opcodeBatchPort) Read32(offset uint32) (uint32, error) {
	if p.active {
		switch offset {
		case g.FesDe25ComputerStatusOffset, g.FesDe25ComputerGpoOffset,
			g.FesDe25ComputerGpiOffset, g.FesDe25ComputerFaultOffset:
			return load32(spectrumROMBase + uintptr(offset)), nil
		}
	}
	return 0, errors.New("DE25: read outside the " + p.name + " mailbox batch")
}

func (p *opcodeBatchPort) Write32(offset, value uint32) error {
	if !p.active || offset != g.FesDe25ComputerGpoOffset || p.writes >= p.maxWrites {
		return errors.New("DE25: write outside the " + p.name + " mailbox batch")
	}
	opcode := (value >> 24) & 0x7f
	if !p.allowOpcode(opcode) {
		return errors.New("DE25: opcode rejected in " + p.name + " batch")
	}
	p.writes++
	store32(spectrumROMBase+uintptr(offset), value)
	return nil
}

func withMailboxDataBatch(base uint64, opcode uint32, send func(computer.IO) error) error {
	if base != spectrumROMBase || send == nil {
		return errors.New("DE25: held mailbox data batch differs from the fixed mailbox")
	}
	return arm64map.WithDeviceMapping(profileRAMStart, profileRAMSize, spectrumROMBase,
		uint64(g.FesDe25ComputerSpan), func() error {
			port := spectrumROMPort{active: true, opcode: opcode}
			defer func() { port.active = false }()
			if err := send(&port); err != nil {
				return err
			}
			if opcode == g.FesComputerOpcodeMediaSnapshotData && !port.snapshot.complete(port.writes) {
				return errors.New("DE25: incomplete C64 snapshot chunk")
			}
			if (opcode == g.FesComputerOpcodeMediaData || opcode == g.FesCoreOpcodeMediaData) && (port.mediaWords == 0 || port.writes != 3+port.mediaWords) {
				return errors.New("DE25: held media scope did not complete its chunk")
			}
			return nil
		})
}

type spectrumROMPort struct {
	active     bool
	writes     uint32
	opcode     uint32
	mediaWords uint32
	chunkBase  uint32
	snapshot   c64SnapshotChunk
}

func (p *spectrumROMPort) Read32(offset uint32) (uint32, error) {
	if p.active {
		switch offset {
		case g.FesDe25ComputerStatusOffset, g.FesDe25ComputerGpoOffset,
			g.FesDe25ComputerGpiOffset, g.FesDe25ComputerFaultOffset:
			return load32(spectrumROMBase + uintptr(offset)), nil
		}
	}
	return 0, errors.New("DE25: read outside the held mailbox data batch")
}

func (p *spectrumROMPort) Write32(offset, value uint32) error {
	if !p.active || offset != g.FesDe25ComputerGpoOffset || !p.admitWrite(value) {
		return errors.New("DE25: write outside the held mailbox data batch")
	}
	p.writes++
	store32(spectrumROMBase+uintptr(offset), value)
	return nil
}

func (p *spectrumROMPort) admitWrite(value uint32) bool {
	opcode, index := (value>>24)&0x7f, (value>>16)&0xff
	var chunkOp uint32
	switch p.opcode {
	case g.FesComputerOpcodeMediaSnapshotData:
		return p.snapshot.admit(p.writes, value)
	case g.FesComputerOpcodeMediaData:
		chunkOp = g.FesComputerOpcodeMediaChunk
	case g.FesCoreOpcodeMediaData:
		chunkOp = g.FesCoreOpcodeMediaChunk
	default:
		return opcode == p.opcode && p.writes < computer.C64DataBatchWords
	}
	if p.writes > g.FesComputerMediaChunkLengthWord {
		return opcode == p.opcode && index == p.writes-3 && index < p.mediaWords
	}
	if opcode != chunkOp {
		return false
	}
	if p.writes == 0 {
		switch p.opcode {
		case g.FesCoreOpcodeMediaData:
			if index%g.FesCoreMediaHeaderStride != 0 || index/g.FesCoreMediaHeaderStride >= g.FesCoreMediaUnitCount {
				return false
			}
			p.chunkBase = index
		case g.FesComputerOpcodeMediaData:
			if index%g.FesComputerMediaHeaderStride != 0 || index/g.FesComputerMediaHeaderStride >= g.FesComputerMediaUnitCount {
				return false
			}
			p.chunkBase = index
		default:
			if index != 0 {
				return false
			}
		}
	}
	if index != p.chunkBase+p.writes {
		return false
	}
	if p.writes == g.FesComputerMediaChunkLengthWord {
		length := value & 0xffff
		if length == 0 || length > g.FesComputerMediaChunkMaxBytes {
			return false
		}
		p.mediaWords = (length + 1) / 2
	}
	return true
}
