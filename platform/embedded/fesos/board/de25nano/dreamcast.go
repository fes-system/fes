//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"

	"github.com/fes-system/fes/platform/embedded/fesos/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
)

const dreamcastBase = 0x20010440

// WithDreamcastBatch brackets a bounded boot/readback burst or a GD-ROM
// poll batch. Poll may fetch a track sector over SD. As for ReadPhysical32,
// check the mapping at both ends without holding a mapping lock across SD.
func (FabricCPUTransport) WithDreamcastBatch(base uint64, use func(computer.IO) error) error {
	if base != dreamcastBase || base != profileFabricControlBase+0x40 || profileFabricControlBytes < 0x80 || use == nil {
		return errors.New("DE25: invalid Dreamcast aperture")
	}
	op, err := arm64map.WithStableMapping(func() (arm64map.Observation, error) {
		return arm64map.Verify(profileRAMStart, profileRAMSize, []arm64map.Range{{Base: base, Bytes: 64, Kind: arm64map.Device}})
	}, func() error {
		port := &dreamcastPort{active: true}
		defer func() { port.active = false }()
		return use(port)
	})
	return errors.Join(op, err)
}

type dreamcastPort struct{ active bool }

func (p *dreamcastPort) Read32(offset uint32) (uint32, error) {
	if !p.active || offset&3 != 0 || offset > 0x28 {
		return 0, errors.New("DE25: invalid Dreamcast read")
	}
	return load32(dreamcastBase + uintptr(offset)), nil
}

func (p *dreamcastPort) Write32(offset, value uint32) error {
	if p.active {
		switch offset {
		case 0x10, 0x14, 0x18, 0x20, 0x24, 0x34, 0x38, 0x3c:
			store32(dreamcastBase+uintptr(offset), value)
			return nil
		}
	}
	return errors.New("DE25: invalid Dreamcast write")
}
