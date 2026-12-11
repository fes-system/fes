// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"reflect"
	"testing"
)

func TestDecodeMIDRAndCoreModels(t *testing.T) {
	// Cortex-A76: implementer=0x41, part=0xD0B
	a76 := uint64(0x413fd0b1)
	imp, part := DecodeMIDR(a76)
	if imp != ARMImplementer || part != PartCortexA76 || !IsCortexA76(a76) || IsCortexA55(a76) || IsCortexA53(a76) {
		t.Fatalf("unexpected decode for Cortex-A76 %#x: imp=%#x part=%#x", a76, imp, part)
	}
	// Cortex-A55: implementer=0x41, part=0xD05
	a55 := uint64(0x412fd050)
	if !IsCortexA55(a55) || IsCortexA76(a55) || IsCortexA53(a55) {
		t.Fatalf("unexpected decode for Cortex-A55 %#x", a55)
	}
	// Cortex-A53: implementer=0x41, part=0xD03
	a53 := uint64(0x410fd034)
	if !IsCortexA53(a53) || IsCortexA76(a53) || IsCortexA55(a53) {
		t.Fatalf("unexpected decode for Cortex-A53 %#x", a53)
	}
	// Non-ARM implementer with A76 part must not match Cortex-A76.
	if IsCortexA76(0x510fd0b0) {
		t.Fatal("matched non-ARM implementer as Cortex-A76")
	}
}

func TestDE25NanoTargetsExcludesPrimaryAndPrioritizesA76(t *testing.T) {
	if got, want := DE25NanoTargets(0x81000000), []uint64{0x300, 0x200, 0x100}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DE25NanoTargets(cpu0)=%#x, want %#x", got, want)
	}
	if got, want := DE25NanoTargets(0x81000200), []uint64{0x300, 0x100, 0x000}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DE25NanoTargets(cpu2)=%#x, want %#x", got, want)
	}
}

func TestQEMUVirtTargets(t *testing.T) {
	if got := QEMUVirtTargets(0, 1); len(got) != 0 {
		t.Fatalf("QEMUVirtTargets(0, 1)=%#x, want empty", got)
	}
	if got, want := QEMUVirtTargets(0x80000000, 4), []uint64{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("QEMUVirtTargets(0, 4)=%#x, want %#x", got, want)
	}
	if got, want := QEMUVirtTargets(0x80000002, 8), []uint64{0, 1, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("QEMUVirtTargets(2, 8)=%#x, want %#x", got, want)
	}
}
