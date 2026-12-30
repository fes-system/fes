//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"

	"github.com/fes-system/fes/platform/embedded/fesos/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

const model3Base = uint64(0x20000000) + uint64(cg.FesDe25Model3LoaderPeripheralOffset)

// WithModel3Batch brackets a bounded m3_hps_loader_bridge (M3H1) MMIO burst
// over the fixed DE25 CPU HDMI aperture at 0x20010440.
func (FabricCPUTransport) WithModel3Batch(base uint64, use func(computer.IO) error) error {
	if base != model3Base || base != profileFabricControlBase+0x40 || profileFabricControlBytes < 0x80 || use == nil {
		return errors.New("DE25: invalid Model 3 aperture")
	}
	op, err := arm64map.WithStableMapping(func() (arm64map.Observation, error) {
		return arm64map.Verify(profileRAMStart, profileRAMSize, []arm64map.Range{{Base: base, Bytes: uint64(cg.FesDe25Model3LoaderSpan), Kind: arm64map.Device}})
	}, func() error {
		port := &model3Port{active: true}
		defer func() { port.active = false }()
		return use(port)
	})
	return errors.Join(op, err)
}

type model3Port struct{ active bool }

func (p *model3Port) Read32(offset uint32) (uint32, error) {
	if !p.active || offset&3 != 0 {
		return 0, errors.New("DE25: invalid Model 3 read")
	}
	switch offset {
	case 0x00, 0x04, 0x08, 0x0c, 0x10:
		return load32(uintptr(model3Base) + uintptr(offset)), nil
	}
	return 0, errors.New("DE25: invalid Model 3 read")
}

func (p *model3Port) Write32(offset, value uint32) error {
	if p.active && offset&3 == 0 {
		switch offset {
		case 0x04, 0x08, 0x0c:
			store32(uintptr(model3Base)+uintptr(offset), value)
			return nil
		}
	}
	return errors.New("DE25: invalid Model 3 write")
}
