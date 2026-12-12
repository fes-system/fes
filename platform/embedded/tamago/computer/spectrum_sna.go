// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/fes-system/fes/sources/software/corepackage"
)

// SpectrumSnapshotMachine is the machine class encoded in a ZXRS restore stream.
type SpectrumSnapshotMachine uint8

const (
	SpectrumMachine48K SpectrumSnapshotMachine = iota
	SpectrumMachine128K
	SpectrumMachinePlus3
)

const (
	spectrumSnapshotStreamVersion = 1
	spectrumSnapshotHeaderBytes   = 8
	spectrumSnapshotMaxInputBytes = 1 << 18
	spectrumSnapshotBankBytes     = 16 << 10
	spectrumSnapshot48Size        = 27 + 3*spectrumSnapshotBankBytes
	spectrumSnapshot128SizeA      = 27 + 3*spectrumSnapshotBankBytes + 4 + 5*spectrumSnapshotBankBytes
	spectrumSnapshot128SizeB      = 27 + 3*spectrumSnapshotBankBytes + 4 + 6*spectrumSnapshotBankBytes

	spectrumSnapshotIfaceID      = "fes.media.spectrum-snapshot"
	spectrumSnapshot128IfaceID   = "fes.media.spectrum-snapshot-128"
	spectrumSnapshotPlus3IfaceID = "fes.media.spectrum-snapshot-plus3"
)

var spectrumSnapshotMagic = [4]byte{'Z', 'X', 'R', 'S'}

type spectrumSnapshotState struct {
	machine            SpectrumSnapshotMachine
	a, f, b, c         uint8
	d, e, h, l         uint8
	a2, f2, b2, c2     uint8
	d2, e2, h2, l2     uint8
	ix, iy, sp, pc     uint16
	i, r, im           uint8
	iff1, iff2         bool
	border             uint8
	port7FFD, port1FFD uint8
	banks              map[int]*[spectrumSnapshotBankBytes]byte
}

// ConvertSpectrumSNA validates a .sna snapshot (48K or 128K) or an already
// encoded ZXRS v1 restore stream and returns its machine class and ZXRS bytes.
func ConvertSpectrumSNA(data []byte) (SpectrumSnapshotMachine, []byte, error) {
	if len(data) >= spectrumSnapshotHeaderBytes && bytes.HasPrefix(data, spectrumSnapshotMagic[:]) {
		if data[4] != spectrumSnapshotStreamVersion ||
			data[5] > byte(SpectrumMachinePlus3) ||
			data[6] != 0 || data[7] != 0 ||
			len(data) == spectrumSnapshotHeaderBytes {
			return 0, nil, fmt.Errorf("%w: invalid ZXRS restore stream header", ErrArgument)
		}
		return SpectrumSnapshotMachine(data[5]), bytes.Clone(data), nil
	}
	if len(data) != spectrumSnapshot48Size &&
		len(data) != spectrumSnapshot128SizeA &&
		len(data) != spectrumSnapshot128SizeB {
		return 0, nil, fmt.Errorf("%w: invalid .sna snapshot size %d", ErrArgument, len(data))
	}
	if len(data) > spectrumSnapshotMaxInputBytes {
		return 0, nil, fmt.Errorf("%w: oversized .sna snapshot %d", ErrArgument, len(data))
	}
	snap, err := parseSpectrumSNA(data)
	if err != nil {
		return 0, nil, err
	}
	return snap.machine, encodeSpectrumZXRS(snap), nil
}

// SpectrumSnapshotMachineSupported reports whether descriptor supports executing
// a restore stream targeting machine.
func SpectrumSnapshotMachineSupported(descriptor corepackage.Descriptor, machine SpectrumSnapshotMachine) bool {
	hasInterface := func(id string, major uint16) bool {
		for _, ifc := range descriptor.Interfaces {
			if ifc.ID == id && ifc.Major == int64(major) {
				return true
			}
		}
		return false
	}
	if !hasInterface("fes.media.spectrum-tape", 2) {
		return false
	}
	hasSnap := func(id string) bool {
		for _, ifc := range descriptor.Interfaces {
			if ifc.ID == id && ifc.Major == 1 && ifc.Minor == 0 {
				return true
			}
		}
		return false
	}
	switch machine {
	case SpectrumMachine48K:
		return hasSnap(spectrumSnapshotIfaceID)
	case SpectrumMachine128K:
		return hasSnap(spectrumSnapshotIfaceID) && hasSnap(spectrumSnapshot128IfaceID)
	case SpectrumMachinePlus3:
		return hasSnap(spectrumSnapshotIfaceID) && hasSnap(spectrumSnapshot128IfaceID) && hasSnap(spectrumSnapshotPlus3IfaceID)
	default:
		return false
	}
}

func parseSpectrumSNA(data []byte) (*spectrumSnapshotState, error) {
	h := data[:27]
	le16 := binary.LittleEndian.Uint16
	s := &spectrumSnapshotState{
		i: h[0], l2: h[1], h2: h[2], e2: h[3], d2: h[4], c2: h[5], b2: h[6], f2: h[7], a2: h[8],
		l: h[9], h: h[10], e: h[11], d: h[12], c: h[13], b: h[14],
		iy: le16(h[15:]), ix: le16(h[17:]), r: h[20], f: h[21], a: h[22], sp: le16(h[23:]),
		im: h[25], border: h[26] & 7,
		banks: map[int]*[spectrumSnapshotBankBytes]byte{},
	}
	s.iff2 = h[19]&4 != 0
	s.iff1 = s.iff2
	if s.im > 2 {
		return nil, errors.New(".sna interrupt mode is not 0, 1 or 2")
	}
	ram := data[27:spectrumSnapshot48Size]
	if len(data) == spectrumSnapshot48Size {
		s.machine = SpectrumMachine48K
		for idx, bank := range []int{5, 2, 0} {
			s.banks[bank] = new([spectrumSnapshotBankBytes]byte)
			copy(s.banks[bank][:], ram[idx*spectrumSnapshotBankBytes:])
		}
		if s.sp < 0x4000 || s.sp == 0xffff {
			return nil, errors.New(".sna stack pointer does not address RAM")
		}
		bankFor := func(addr uint16) byte {
			b := []int{-1, 5, 2, 0}[addr>>14]
			return s.banks[b][addr&0x3fff]
		}
		lo := bankFor(s.sp)
		hi := bankFor(s.sp + 1)
		s.pc = uint16(lo) | uint16(hi)<<8
		s.sp += 2
		return s, nil
	}

	tail := data[spectrumSnapshot48Size:]
	s.machine = SpectrumMachine128K
	s.pc = le16(tail)
	s.port7FFD = tail[2]
	if tail[3] != 0 {
		return nil, errors.New(".sna has the TR-DOS ROM paged in; TR-DOS is not supported")
	}
	paged := int(s.port7FFD & 7)
	for idx, bank := range []int{5, 2, paged} {
		page := ram[idx*spectrumSnapshotBankBytes : (idx+1)*spectrumSnapshotBankBytes]
		if prev := s.banks[bank]; prev != nil {
			if !bytes.Equal(prev[:], page) {
				return nil, fmt.Errorf(".sna duplicate RAM bank %d differs", bank)
			}
			continue
		}
		s.banks[bank] = new([spectrumSnapshotBankBytes]byte)
		copy(s.banks[bank][:], page)
	}
	rest := tail[4:]
	for bank := 0; bank < 8; bank++ {
		if bank == 5 || bank == 2 || bank == paged {
			continue
		}
		if len(rest) < spectrumSnapshotBankBytes {
			return nil, errors.New(".sna is missing a RAM bank")
		}
		s.banks[bank] = new([spectrumSnapshotBankBytes]byte)
		copy(s.banks[bank][:], rest[:spectrumSnapshotBankBytes])
		rest = rest[spectrumSnapshotBankBytes:]
	}
	if len(rest) != 0 {
		return nil, errors.New(".sna size does not match its paging")
	}
	return s, nil
}

func encodeSpectrumZXRS(s *spectrumSnapshotState) []byte {
	p7ffd, p1ffd := s.port7FFD, s.port1FFD&0x07
	switch s.machine {
	case SpectrumMachine48K:
		p7ffd, p1ffd = 0x30, 0x04
	case SpectrumMachine128K:
		p1ffd = (p7ffd >> 2) & 0x04
	}
	out := make([]byte, 0, spectrumSnapshotHeaderBytes+3*3*spectrumSnapshotBankBytes+128)
	out = append(out, spectrumSnapshotMagic[:]...)
	out = append(out, spectrumSnapshotStreamVersion, byte(s.machine), 0, 0)
	op := func(b ...uint8) { out = append(out, b...) }
	out16 := func(port uint16, v uint8) {
		op(0x01, uint8(port), uint8(port>>8), 0x3e, v, 0xed, 0x79)
	}
	fill := func(addr uint16, bank *[spectrumSnapshotBankBytes]byte) {
		op(0x21, uint8(addr), uint8(addr>>8))
		for _, v := range bank[:] {
			op(0x36, v, 0x23)
		}
	}

	op(0xf3) // DI
	if s.machine == SpectrumMachine48K {
		fill(0x4000, s.banks[5])
		fill(0x8000, s.banks[2])
		fill(0xc000, s.banks[0])
	} else {
		for bank := 0; bank < 8; bank++ {
			out16(0x7ffd, uint8(bank))
			fill(0xc000, s.banks[bank])
		}
	}
	op(0x3e, s.border&7, 0xd3, 0xfe)
	out16(0x1ffd, p1ffd)
	out16(0x7ffd, p7ffd)
	op(0x01, s.c2, s.b2, 0x11, s.e2, s.d2, 0x21, s.l2, s.h2, 0xd9)
	op(0xf1, s.f2, s.a2, 0x08)
	op(0x01, s.c, s.b, 0x11, s.e, s.d, 0x21, s.l, s.h)
	op(0xdd, 0x21, uint8(s.ix), uint8(s.ix>>8), 0xfd, 0x21, uint8(s.iy), uint8(s.iy>>8))
	op(0x3e, s.i, 0xed, 0x47)
	op(0xed, []uint8{0x46, 0x56, 0x5e}[s.im])
	after := uint8(3)
	if s.iff1 {
		after = 4
	}
	r := s.r&0x80 | (s.r-after)&0x7f
	op(0x3e, r, 0xed, 0x4f)
	op(0xf1, s.f, s.a)
	op(0x31, uint8(s.sp), uint8(s.sp>>8))
	if s.iff1 {
		op(0xfb)
	}
	op(0xc3, uint8(s.pc), uint8(s.pc>>8))
	return out
}
