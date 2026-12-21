// SPDX-License-Identifier: GPL-3.0-or-later

package gic

import "testing"

func TestAlignedStackTop(t *testing.T) {
	tests := []struct {
		name string
		base uint64
		size uint64
		want uint64
	}{
		{name: "aligned buffer", base: 0x80001000, size: 4096, want: 0x80002000},
		{name: "unaligned end", base: 0x80001000, size: 4099, want: 0x80002000},
		{name: "unaligned base and size", base: 0x80001008, size: 520, want: 0x80001210},
		{name: "exact min boundary", base: 0x80001000, size: arm64IRQStackMinBytes, want: 0x80001200},
		{name: "min rounded down below min", base: 0x80001001, size: arm64IRQStackMinBytes, want: 0},
		{name: "too small", base: 0x80001000, size: arm64IRQStackMinBytes - 1, want: 0},
		{name: "zero base", base: 0, size: 4096, want: 0},
		{name: "uint64 overflow", base: ^uint64(0) - 255, size: 512, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := alignedStackTop(tc.base, tc.size); got != tc.want {
				t.Fatalf("alignedStackTop(%#x, %#x) = %#x, want %#x", tc.base, tc.size, got, tc.want)
			}
		})
	}
}

func TestPatchARM64IRQVectors(t *testing.T) {
	const (
		vbar      = uint64(0x80000000)
		oldIRQ    = uint64(0x84001000)
		oldSync   = uint64(0x84002000)
		oldSError = uint64(0x84003000)
		newIRQ    = uint64(0x84123450)
	)

	makeTable := func() map[uint64]uint32 {
		mem := make(map[uint64]uint32)
		setSlot := func(off uint64, pc uint64) {
			mem[vbar+off] = arm64VecLoadX18
			mem[vbar+off+4] = arm64VecBrX18
			mem[vbar+off+8] = uint32(pc)
			mem[vbar+off+12] = uint32(pc >> 32)
		}
		for _, base := range []uint64{0x000, 0x200} {
			setSlot(base+0x000, oldSync)
			setSlot(base+0x080, oldIRQ)
			setSlot(base+0x100, oldIRQ)
			setSlot(base+0x180, oldSError)
		}
		return mem
	}

	t.Run("patches all four IRQ/FIQ slots and preserves sync and SError", func(t *testing.T) {
		mem := makeTable()
		read32 := func(addr uint64) uint32 { return mem[addr] }
		write64 := func(addr, val uint64) {
			mem[addr] = uint32(val)
			mem[addr+4] = uint32(val >> 32)
		}

		if got := patchARM64IRQVectors(vbar, newIRQ, read32, write64); got != len(arm64IRQVectorOffsets) {
			t.Fatalf("patchARM64IRQVectors() = %d, want %d", got, len(arm64IRQVectorOffsets))
		}
		read64 := func(off uint64) uint64 {
			return uint64(mem[vbar+off+8]) | uint64(mem[vbar+off+12])<<32
		}
		for _, off := range arm64IRQVectorOffsets {
			if got := read64(off); got != newIRQ {
				t.Fatalf("slot %#x handler = %#x, want %#x", off, got, newIRQ)
			}
		}
		for _, off := range []uint64{0x000, 0x200} {
			if got := read64(off); got != oldSync {
				t.Fatalf("sync slot %#x modified to %#x, want %#x", off, got, oldSync)
			}
		}
		for _, off := range []uint64{0x180, 0x380} {
			if got := read64(off); got != oldSError {
				t.Fatalf("SError slot %#x modified to %#x, want %#x", off, got, oldSError)
			}
		}
	})

	t.Run("rejects invalid arguments and leaves memory untouched", func(t *testing.T) {
		mem := makeTable()
		writes := 0
		read32 := func(addr uint64) uint32 { return mem[addr] }
		write64 := func(addr, val uint64) {
			writes++
			mem[addr] = uint32(val)
			mem[addr+4] = uint32(val >> 32)
		}

		if got := patchARM64IRQVectors(0, newIRQ, read32, write64); got != 0 {
			t.Fatalf("vbar=0 returned %d, want 0", got)
		}
		if got := patchARM64IRQVectors(vbar+0x400, newIRQ, read32, write64); got != 0 {
			t.Fatalf("unaligned vbar returned %d, want 0", got)
		}
		if got := patchARM64IRQVectors(vbar, 0, read32, write64); got != 0 {
			t.Fatalf("handlerPC=0 returned %d, want 0", got)
		}
		if got := patchARM64IRQVectors(vbar, newIRQ, nil, write64); got != 0 {
			t.Fatalf("nil read32 returned %d, want 0", got)
		}
		if got := patchARM64IRQVectors(vbar, newIRQ, read32, nil); got != 0 {
			t.Fatalf("nil write64 returned %d, want 0", got)
		}

		// Corrupt one trampoline instruction; verify atomic rejection with zero writes.
		mem[vbar+0x300+4] = 0xd503201f // nop
		if got := patchARM64IRQVectors(vbar, newIRQ, read32, write64); got != 0 {
			t.Fatalf("mismatched trampoline returned %d, want 0", got)
		}
		if writes != 0 {
			t.Fatalf("expected 0 writes on rejection, got %d", writes)
		}
		read64 := func(off uint64) uint64 {
			return uint64(mem[vbar+off+8]) | uint64(mem[vbar+off+12])<<32
		}
		for _, off := range arm64IRQVectorOffsets {
			if got := read64(off); got != oldIRQ {
				t.Fatalf("slot %#x changed to %#x despite rejection", off, got)
			}
		}
	})
}
