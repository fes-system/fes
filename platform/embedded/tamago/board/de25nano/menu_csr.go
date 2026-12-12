//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"errors"
	"math"

	"github.com/fes-system/fes/platform/embedded/tamago/board/arm64map"
)

// WithMenuCSRBatch brackets a sequence of 32-bit CSR register accesses within
// one 256-byte Device-mapping verification so batched menu operations avoid
// repeating arm64map.Inspect per word.
func (FabricCPUTransport) WithMenuCSRBatch(base uint64, access func(read func(uint32) (uint32, error), write func(uint32, uint32) error) error) error {
	if base == 0 || base%4 != 0 || base > math.MaxUint64-256 || uint64(uintptr(base)) != base || access == nil {
		return errors.New("DE25: invalid menu CSR batch configuration")
	}
	return arm64map.WithDeviceMapping(profileRAMStart, profileRAMSize, base, 256, func() error {
		active := true
		defer func() { active = false }()
		read := func(offset uint32) (uint32, error) {
			if !active || offset >= 256 || offset&3 != 0 {
				return 0, errors.New("DE25: menu CSR batch read outside 256-byte aperture")
			}
			return load32(uintptr(base + uint64(offset))), nil
		}
		write := func(offset, value uint32) error {
			if !active || offset >= 256 || offset&3 != 0 {
				return errors.New("DE25: menu CSR batch write outside 256-byte aperture")
			}
			store32(uintptr(base+uint64(offset)), value)
			return nil
		}
		return access(read, write)
	})
}

var _ menuCSRBatcher = FabricCPUTransport{}
