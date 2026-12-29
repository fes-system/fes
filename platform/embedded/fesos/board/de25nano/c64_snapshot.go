// SPDX-License-Identifier: GPL-3.0-or-later
package de25nano

import g "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"

// The three header words address unit zero. The only other requests in
// this mapping are consecutive, zero-argument snapshot data reads.
type c64SnapshotChunk struct {
	offset, words uint32
}

func (s *c64SnapshotChunk) admit(writes, value uint32) bool {
	op, idx, arg := (value>>24)&0x7f, (value>>16)&0xff, value&0xffff
	if writes > g.FesComputerMediaChunkLengthWord {
		return op == g.FesComputerOpcodeMediaSnapshotData && idx == writes-3 && idx < s.words && arg == 0
	}
	if op != g.FesComputerOpcodeMediaSnapshotChunk || idx != writes {
		return false
	}
	switch writes {
	case g.FesComputerMediaChunkOffsetLoWord:
		if arg%g.FesComputerMediaChunkMaxBytes != 0 {
			return false
		}
		s.offset = arg
	case g.FesComputerMediaChunkOffsetHiWord:
		offset := s.offset | arg<<16
		if offset >= g.FesComputerC64DiskBytes {
			return false
		}
		s.offset = offset
	case g.FesComputerMediaChunkLengthWord:
		if arg != min(g.FesComputerMediaChunkMaxBytes, g.FesComputerC64DiskBytes-s.offset) {
			return false
		}
		s.words = arg / 2
	}
	return true
}

func (s *c64SnapshotChunk) complete(writes uint32) bool {
	return s.words != 0 && writes == 3+s.words
}
