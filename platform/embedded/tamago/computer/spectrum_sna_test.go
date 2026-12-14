// SPDX-License-Identifier: GPL-3.0-or-later
package computer

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func makeTestSNA48() []byte {
	buf := make([]byte, spectrumSnapshot48Size)
	// Header: I=0x3f, SP=0x5ffe (points into bank 5 RAM), Border=2, IFF2=0x04, IM=1
	buf[0] = 0x3f
	buf[19] = 0x04
	buf[20] = 0x55 // R
	buf[21] = 0x44 // F
	buf[22] = 0xaa // A
	binary.LittleEndian.PutUint16(buf[23:25], 0x5ffe)
	buf[25] = 1 // IM 1
	buf[26] = 2 // Border 2
	// Put return PC = 0x8123 at 0x5ffe..0x5fff (bank 5 offset 0x1ffe)
	binary.LittleEndian.PutUint16(buf[27+0x1ffe:27+0x2000], 0x8123)
	// Marker byte in bank 0 (at offset 27+2*16KiB)
	buf[27+2*spectrumSnapshotBankBytes] = 0x7e
	return buf
}

func makeTestSNA128(paged byte) []byte {
	buf := make([]byte, spectrumSnapshot128SizeA)
	buf[0] = 0x3f
	buf[19] = 0x04
	binary.LittleEndian.PutUint16(buf[23:25], 0x8000)
	buf[25] = 1
	tail := buf[spectrumSnapshot48Size:]
	binary.LittleEndian.PutUint16(tail[0:2], 0x9000) // PC
	tail[2] = paged & 7
	tail[3] = 0 // TR-DOS off
	return buf
}

func TestConvertSpectrumSNAAndMachineSupport(t *testing.T) {
	sna48 := makeTestSNA48()
	machine, zxrs, err := ConvertSpectrumSNA(sna48)
	if err != nil {
		t.Fatalf("ConvertSpectrumSNA(48K) failed: %v", err)
	}
	if machine != SpectrumMachine48K {
		t.Fatalf("machine = %d, want 48K (%d)", machine, SpectrumMachine48K)
	}
	if len(zxrs) < spectrumSnapshotHeaderBytes || !bytes.Equal(zxrs[:4], spectrumSnapshotMagic[:]) || zxrs[4] != spectrumSnapshotStreamVersion || zxrs[5] != byte(SpectrumMachine48K) {
		t.Fatalf("unexpected ZXRS 48K header: %x", zxrs[:min(16, len(zxrs))])
	}
	// Idempotent pass-through on already converted ZXRS stream.
	machine2, zxrs2, err := ConvertSpectrumSNA(zxrs)
	if err != nil || machine2 != machine || !bytes.Equal(zxrs2, zxrs) {
		t.Fatalf("ZXRS pass-through failed: machine=%d err=%v eq=%v", machine2, err, bytes.Equal(zxrs2, zxrs))
	}

	sna128 := makeTestSNA128(3)
	machine128, zxrs128, err := ConvertSpectrumSNA(sna128)
	if err != nil {
		t.Fatalf("ConvertSpectrumSNA(128K) failed: %v", err)
	}
	if machine128 != SpectrumMachine128K || zxrs128[5] != byte(SpectrumMachine128K) {
		t.Fatalf("unexpected 128K conversion result: machine=%d hdr=%x", machine128, zxrs128[:8])
	}

	// Reject TR-DOS 128K SNA and invalid 48K SP.
	trdos := makeTestSNA128(3)
	trdos[spectrumSnapshot48Size+3] = 1
	if _, _, err := ConvertSpectrumSNA(trdos); err == nil {
		t.Fatalf("expected TR-DOS 128K .sna rejection")
	}
	badSP := makeTestSNA48()
	binary.LittleEndian.PutUint16(badSP[23:25], 0x2000)
	if _, _, err := ConvertSpectrumSNA(badSP); err == nil {
		t.Fatalf("expected ROM-stack 48K .sna rejection")
	}
	if _, _, err := ConvertSpectrumSNA([]byte("not-a-sna")); err == nil {
		t.Fatalf("expected invalid size .sna rejection")
	}

	desc48 := corepackage.Descriptor{
		Interfaces: []corepackage.Interface{
			{ID: "fes.media.spectrum-tape", Major: 2, Minor: 0},
			{ID: spectrumSnapshotIfaceID, Major: 1, Minor: 0},
		},
	}
	desc128 := corepackage.Descriptor{
		Interfaces: []corepackage.Interface{
			{ID: "fes.media.spectrum-tape", Major: 2, Minor: 0},
			{ID: spectrumSnapshotIfaceID, Major: 1, Minor: 0},
			{ID: spectrumSnapshot128IfaceID, Major: 1, Minor: 0},
		},
	}
	if !SpectrumSnapshotMachineSupported(desc48, SpectrumMachine48K) || SpectrumSnapshotMachineSupported(desc48, SpectrumMachine128K) {
		t.Fatalf("unexpected machine support on 48K descriptor")
	}
	if !SpectrumSnapshotMachineSupported(desc128, SpectrumMachine48K) || !SpectrumSnapshotMachineSupported(desc128, SpectrumMachine128K) || SpectrumSnapshotMachineSupported(desc128, SpectrumMachinePlus3) {
		t.Fatalf("unexpected machine support on 128K descriptor")
	}
}
