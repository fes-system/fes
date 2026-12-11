// SPDX-License-Identifier: GPL-3.0-or-later

package de25nano

import (
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/i2c"
)

func TestReleaseI2CResetSelectsOnlyRequestedController(t *testing.T) {
	const initial = uint32(0xffffffff)
	expectedBases := []uint64{
		i2c.Agilex5I2C0Base,
		i2c.Agilex5I2C1Base,
		i2c.Agilex5I2C2Base,
		i2c.Agilex5I2C3Base,
		i2c.Agilex5I2C4Base,
	}

	for index := range agilex5I2CCount {
		base, irq, mask, ok := i2cControllerSpec(index)
		if !ok || base != expectedBases[index] || irq != 135+uint32(index) || mask != uint32(1)<<(8+index) {
			t.Fatalf("i2cControllerSpec(%d) = (%#x, %d, %#x, %v)", index, base, irq, mask, ok)
		}
		addr := agilex5RSTMGRBase + agilex5PER1MODRSTOffset
		var reads, writes int
		var writtenAddr uintptr
		var writtenValue uint32
		if !releaseI2CReset(index, func(got uintptr) uint32 {
			reads++
			if got != addr {
				t.Fatalf("read addr=%#x, want %#x", got, addr)
			}
			return initial
		}, func(got uintptr, value uint32) {
			writes++
			writtenAddr, writtenValue = got, value
		}) {
			t.Fatalf("releaseI2CReset(%d) returned false", index)
		}
		if reads != 1 || writes != 1 {
			t.Fatalf("reads=%d writes=%d, want 1 and 1", reads, writes)
		}
		if writtenAddr != addr || writtenValue != initial&^mask {
			t.Fatalf("write=(%#x, %#x), want (%#x, %#x)", writtenAddr, writtenValue, addr, initial&^mask)
		}
	}
}

func TestReleaseI2CResetRejectsInvalidInputsWithoutMMIO(t *testing.T) {
	for _, index := range []int{-1, 5, 99} {
		if _, _, _, ok := i2cControllerSpec(index); ok {
			t.Fatalf("i2cControllerSpec(%d) succeeded unexpectedly", index)
		}
		if releaseI2CReset(index, func(uintptr) uint32 {
			t.Fatal("unexpected MMIO read")
			return 0
		}, func(uintptr, uint32) {
			t.Fatal("unexpected MMIO write")
		}) {
			t.Fatalf("releaseI2CReset(%d) succeeded unexpectedly", index)
		}
	}
	if releaseI2CReset(0, nil, func(uintptr, uint32) {}) || releaseI2CReset(0, func(uintptr) uint32 { return 0 }, nil) {
		t.Fatal("nil MMIO callbacks accepted")
	}
}

func TestAuthorizeHDMII2C(t *testing.T) {
	badCases := []struct {
		name         string
		enabled      bool
		owner        string
		profileBus   int
		fpgaExcluded bool
		requestedBus int
	}{
		{name: "disabled", enabled: false, owner: "hps-i2c", profileBus: 0, fpgaExcluded: true, requestedBus: 0},
		{name: "empty-owner", enabled: true, owner: "", profileBus: 0, fpgaExcluded: true, requestedBus: 0},
		{name: "fpga-owner", enabled: true, owner: "fpga-i2c", profileBus: 0, fpgaExcluded: true, requestedBus: 0},
		{name: "fpga-not-excluded", enabled: true, owner: "hps-i2c", profileBus: 0, fpgaExcluded: false, requestedBus: 0},
		{name: "bus-mismatch-low", enabled: true, owner: "hps-i2c", profileBus: 2, fpgaExcluded: true, requestedBus: 0},
		{name: "bus-mismatch-high", enabled: true, owner: "hps-i2c", profileBus: 2, fpgaExcluded: true, requestedBus: 3},
		{name: "bus-negative", enabled: true, owner: "hps-i2c", profileBus: -1, fpgaExcluded: true, requestedBus: -1},
		{name: "bus-out-of-range", enabled: true, owner: "hps-i2c", profileBus: 5, fpgaExcluded: true, requestedBus: 5},
	}
	for _, tc := range badCases {
		err := authorizeHDMII2C(tc.enabled, tc.owner, tc.profileBus, tc.fpgaExcluded, tc.requestedBus)
		if !errors.Is(err, i2c.ErrInvalidConfig) {
			t.Fatalf("%s: err=%v, want %v", tc.name, err, i2c.ErrInvalidConfig)
		}
	}
	for bus := range agilex5I2CCount {
		if err := authorizeHDMII2C(true, "hps-i2c", bus, true, bus); err != nil {
			t.Fatalf("routed bus %d rejected: %v", bus, err)
		}
	}
}
