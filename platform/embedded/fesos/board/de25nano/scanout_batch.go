//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/board/arm64map"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
)

const scanoutBase = uint64(0x20000000) + uint64(cg.FesDe25ScanoutPeripheralOffset)

// WithScanoutBatch guards one snapshot or one submission. The caller cannot
// retain the port across polls, and each transaction checks the mapping
// before and after touching the fixed scanout register bank.
func (FabricCPUTransport) WithScanoutBatch(base uint64, use func(scanout.SessionScanoutIO) error) error {
	if base != scanoutBase || use == nil {
		return errors.New("DE25: invalid scanout aperture")
	}
	op, err := arm64map.WithStableMapping(func() (arm64map.Observation, error) {
		return arm64map.Verify(profileRAMStart, profileRAMSize, []arm64map.Range{{Base: base, Bytes: uint64(cg.FesDe25ScanoutSpan), Kind: arm64map.Device}})
	}, func() error {
		port := &scanoutPort{active: true}
		defer func() { port.active = false }()
		return use(port)
	})
	return errors.Join(op, err)
}

type scanoutPort struct{ active bool }

func (p *scanoutPort) Read32(offset uint32) (uint32, error) {
	if !p.active || offset&3 != 0 || offset < cg.FesDe25ScanoutSnapshotSerialOffset || offset >= cg.FesDe25ScanoutSpan {
		return 0, errors.New("DE25: invalid scanout snapshot read")
	}
	return load32(uintptr(scanoutBase) + uintptr(offset)), nil
}

func (p *scanoutPort) Write32(offset, value uint32) error {
	if p.active && offset&3 == 0 {
		switch offset {
		case cg.FesDe25ScanoutCommandOffset:
			if value != cg.FesDe25ScanoutCommandSnapshot && value != cg.FesDe25ScanoutCommandSubmit {
				return errors.New("DE25: invalid scanout command")
			}
		case cg.FesDe25ScanoutGrantLoOffset, cg.FesDe25ScanoutGrantHiOffset, cg.FesDe25ScanoutGrantSpanOffset, cg.FesDe25ScanoutGenerationLoOffset, cg.FesDe25ScanoutGenerationHiOffset, cg.FesDe25ScanoutSequenceOffset, cg.FesDe25ScanoutSlotOffset:
		default:
			return errors.New("DE25: invalid scanout register")
		}
		store32(uintptr(scanoutBase)+uintptr(offset), value)
		return nil
	}
	return errors.New("DE25: invalid scanout write")
}
