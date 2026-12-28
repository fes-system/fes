// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import (
	"testing"

	g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

func TestC64SnapshotChunkScope(t *testing.T) {
	const header = g.FesComputerOpcodeMediaSnapshotChunk << 24
	const data = g.FesComputerOpcodeMediaSnapshotData << 24
	for offset := uint32(0); offset < g.FesComputerC64DiskBytes; offset += 512 {
		var s c64SnapshotChunk
		length := min(uint32(512), g.FesComputerC64DiskBytes-offset)
		for i, arg := range []uint32{offset & 0xffff, offset >> 16, length} {
			if !s.admit(uint32(i), header|uint32(i)<<16|arg) {
				t.Fatalf("rejected header %d at %d", i, offset)
			}
		}
		for i := uint32(0); i < length/2; i++ {
			if s.complete(3+i) || !s.admit(3+i, data|i<<16) {
				t.Fatalf("early end at %d + %d", offset, i*2)
			}
		}
		n := 3 + length/2
		if !s.complete(n) || s.admit(n, data) || s.admit(n, header) {
			t.Fatalf("batch not bounded at %d", offset)
		}
	}
}

func TestC64SnapshotRejectsOtherUnitsWritesAndMalformedChunks(t *testing.T) {
	const h = g.FesComputerOpcodeMediaSnapshotChunk << 24
	const hi = h | 1<<16
	const length = h | 2<<16
	const data = g.FesComputerOpcodeMediaSnapshotData << 24
	for _, words := range [][]uint32{
		{h | 3<<16}, {hi}, {h | 1}, {h, hi | 3}, {h | 0xac00, hi | 2}, {h, h}, {h, hi, length}, {h, hi, length | 513},
		{h, hi, length | 256}, {h | 0xaa00, hi | 2, length | 512}, {h, hi, length | 512, data | 1},
		{h, hi, length | 512, data | 1<<16}, {h, hi, length | 512, data, data},
		{h, hi, length | 512, g.FesComputerOpcodeMediaData << 24},
		{h, hi, length | 512, g.FesComputerOpcodeMediaSnapshotControl << 24},
		{g.FesComputerOpcodeMediaChunk << 24},
	} {
		var s c64SnapshotChunk
		for i, word := range words {
			if got, want := s.admit(uint32(i), word), i < len(words)-1; got != want {
				t.Fatalf("request %d in %x admitted=%v, want %v", i, words, got, want)
			}
		}
		if s.complete(uint32(len(words))) {
			t.Fatalf("bad batch %x complete", words)
		}
	}
}
