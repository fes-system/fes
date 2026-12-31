//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"

	"github.com/fes-system/fes/platform/embedded/fesos/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
)

const sst1Base = uint64(0x20000000) + sst1.PeripheralOffset

func (FabricCPUTransport) WithSST1Batch(use func(computer.IO) error) error {
	if use == nil {
		return sst1.ErrSession
	}
	op, err := arm64map.WithStableMapping(func() (arm64map.Observation, error) {
		return arm64map.Verify(profileRAMStart, profileRAMSize, []arm64map.Range{{Base: sst1Base, Bytes: sst1.Span, Kind: arm64map.Device}})
	}, func() error {
		port := &sst1Port{active: true}
		defer func() { port.active = false }()
		return use(port)
	})
	return errors.Join(op, err)
}

type sst1Port struct{ active bool }

func (p *sst1Port) Read32(offset uint32) (uint32, error) {
	if !p.active || offset&3 != 0 {
		return 0, errors.New("DE25: invalid SST-1 read")
	}
	switch offset {
	case 0x00, 0x04, 0x08, 0x0c, 0x10, 0x14, 0x18, 0x1c:
		return load32(uintptr(sst1Base) + uintptr(offset)), nil
	}
	return 0, errors.New("DE25: invalid SST-1 read")
}

func (p *sst1Port) Write32(offset, value uint32) error {
	if p.active && offset&3 == 0 {
		switch offset {
		case 0x08, 0x0c, 0x10, 0x14:
			store32(uintptr(sst1Base)+uintptr(offset), value)
			return nil
		}
	}
	return errors.New("DE25: invalid SST-1 write")
}
