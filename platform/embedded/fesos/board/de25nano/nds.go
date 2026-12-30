//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"

	"github.com/fes-system/fes/platform/embedded/fesos/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

const ndsBase = uint64(0x20000000) + uint64(cg.FesDe25NdsLoaderPeripheralOffset)

// WithNDSBatch brackets a bounded DS loader (NDS1) MMIO burst over the
// fixed DE25 peripheral bridge aperture at 0x20010800.
func (FabricCPUTransport) WithNDSBatch(base uint64, use func(computer.IO) error) error {
	if base != ndsBase || use == nil {
		return errors.New("DE25: invalid DS loader aperture")
	}
	op, err := arm64map.WithStableMapping(func() (arm64map.Observation, error) {
		return arm64map.Verify(profileRAMStart, profileRAMSize, []arm64map.Range{{Base: base, Bytes: uint64(cg.FesDe25NdsLoaderSpan), Kind: arm64map.Device}})
	}, func() error {
		port := &ndsPort{active: true}
		defer func() { port.active = false }()
		return use(port)
	})
	return errors.Join(op, err)
}

type ndsPort struct{ active bool }

func (p *ndsPort) Read32(offset uint32) (uint32, error) {
	if !p.active || offset&3 != 0 || offset >= uint32(cg.FesDe25NdsLoaderSpan) {
		return 0, errors.New("DE25: invalid DS loader read")
	}
	return load32(uintptr(ndsBase) + uintptr(offset)), nil
}

func (p *ndsPort) Write32(offset, value uint32) error {
	if p.active && offset&3 == 0 {
		switch offset {
		case cg.FesDe25NdsLoaderCmdOffset,
			cg.FesDe25NdsLoaderCardBytesOffset,
			cg.FesDe25NdsLoaderMediaOffset,
			cg.FesDe25NdsLoaderCursorOffset,
			cg.FesDe25NdsLoaderDataOffset,
			cg.FesDe25NdsLoaderKeysOffset,
			cg.FesDe25NdsLoaderTouchOffset,
			cg.FesDe25NdsLoaderMicOffset,
			cg.FesDe25NdsLoaderRtcLowOffset,
			cg.FesDe25NdsLoaderRtcHighOffset:
			store32(uintptr(ndsBase)+uintptr(offset), value)
			return nil
		}
	}
	return errors.New("DE25: invalid DS loader write")
}
