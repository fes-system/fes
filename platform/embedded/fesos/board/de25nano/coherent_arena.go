//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later

package de25nano

import (
	"errors"
	"fmt"

	"github.com/fes-system/fes/platform/de25runtime/coherentarena"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/board/arm64map"
	ec "github.com/fes-system/fes/platform/embedded/fesos/embeddedcontrol/generated"
)

const coherentArenaControlBase = uint64(0x20000000) + uint64(cg.FesDe25CoherentArenaPeripheralOffset)

type coherentArenaMMIO struct {
	base uint64
}

func (m coherentArenaMMIO) Read32(off uint32) uint32 {
	if off >= cg.FesDe25CoherentArenaControlSpan || off%4 != 0 {
		return 0
	}
	return load32(uintptr(m.base + uint64(off)))
}

func (m coherentArenaMMIO) Write32(off uint32, value uint32) {
	if off >= cg.FesDe25CoherentArenaControlSpan || off%4 != 0 {
		return
	}
	store32(uintptr(m.base+uint64(off)), value)
}

// OpenCoherentArena validates the LWH2F 0x10800 device mapping and the backing
// Normal-WB ISH RAM range before granting the Tier B coherent arena controller.
func OpenCoherentArena(base uintptr, bytes uint64, generation uint64) (*coherentarena.Arena, error) {
	if base == 0 || bytes == 0 || generation == 0 {
		return nil, errors.New("de25nano: coherent arena requires nonzero base, bytes, and generation")
	}
	if _, err := arm64map.Verify(profileRAMStart, profileRAMSize, []arm64map.Range{
		{Base: coherentArenaControlBase, Bytes: uint64(cg.FesDe25CoherentArenaControlSpan), Kind: arm64map.Device},
		{Base: uint64(base), Bytes: bytes, Kind: arm64map.WriteBack},
	}); err != nil {
		return nil, fmt.Errorf("de25nano: coherent arena MMU verification failed: %w", err)
	}
	return coherentarena.Open(coherentArenaMMIO{base: coherentArenaControlBase}, coherentarena.GrantConfig{
		Base:       uint64(base),
		Span:       bytes,
		Generation: generation,
	})
}

// GrantCoherentArenaSTE invokes EL3 FesEmbeddedBridgeCoherentArena to install
// (span > 0) or revoke (span == 0) SMMUv3 STE[14] for the coherent arena range.
func GrantCoherentArenaSTE(pa uint64, span uint64, owner uint64, generation uint64) error {
	if owner == 0 || generation == 0 {
		return errors.New("de25nano: coherent arena STE[14] requires nonzero owner and generation")
	}
	op := (pa << 32) | ((span >> 12) << 16) | uint64(ec.FesEmbeddedBridgeCoherentArena)
	var smc FabricCPUTransport
	res, err := smc.Invoke([7]uint64{
		uint64(ec.FesEmbeddedBridgeCall),
		op,
		owner,
		uint64(ec.FesEmbeddedBridgeCookie),
		generation,
		0,
		0,
	})
	if err != nil {
		return err
	}
	if res[0] != 0 || (res[1]>>32) != uint64(ec.FesEmbeddedBridgeCoherentTag) {
		return fmt.Errorf("de25nano: EL3 coherent arena STE[14] rejected (status=%d tag=%#x)", res[0], res[1]>>32)
	}
	return nil
}
