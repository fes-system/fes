// SPDX-License-Identifier: GPL-3.0-or-later

package ext4_test

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
)

func testCRC32CRaw(crc uint32, p []byte) uint32 {
	return ^crc32.Update(^crc, crc32.MakeTable(crc32.Castagnoli), p)
}

func TestExt4CheckCleanAndCorrupt(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "hello.txt"), []byte("hello ext4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2 := makeExt4Image(t, "P2", 4, 4096, t.TempDir())
	img := makeExt4Image(t, "FESDATA3", 16, 4096, src)
	disk, _, partStart := buildMBRDiskWithExt4(t, p2, img)
	defer disk.Close()

	vol, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := vol.Check(context.Background())
	if err != nil {
		t.Fatalf("Check clean: %v", err)
	}
	if !rep.Clean || !rep.RootInodeOK || !rep.SuperblockCsumOK || rep.GroupDescCsumErrors != 0 {
		t.Fatalf("expected clean ext4 report, got %+v", rep)
	}

	// Corrupt group 0 descriptor checksum byte on disk.
	// With 4096-byte blocks, GDT starts at block 1 (offset 4096).
	gdOff := uint64(4096)
	secLBA := partStart + gdOff/512
	var sec [512]byte
	if err := disk.ReadSectors(secLBA, sec[:]); err != nil {
		t.Fatal(err)
	}
	sec[0x1E] ^= 0xff
	if err := disk.WriteSectors(secLBA, sec[:]); err != nil {
		t.Fatal(err)
	}
	badRep, err := vol.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if badRep.Clean || badRep.GroupDescCsumErrors == 0 {
		t.Fatalf("expected group desc checksum error, got %+v", badRep)
	}

	// Restore descriptor checksum byte and set EXT4_ERROR_FS in superblock with valid CRC32C.
	sec[0x1E] ^= 0xff
	if err := disk.WriteSectors(secLBA, sec[:]); err != nil {
		t.Fatal(err)
	}
	sbLBA := partStart + 1024/512
	sb := make([]byte, 1024)
	if err := disk.ReadSectors(sbLBA, sb); err != nil {
		t.Fatal(err)
	}
	sState := binary.LittleEndian.Uint16(sb[0x3A:0x3C]) | 0x0002 // EXT4_ERROR_FS
	binary.LittleEndian.PutUint16(sb[0x3A:0x3C], sState)
	if rep.MetadataCsumEnabled {
		binary.LittleEndian.PutUint32(sb[0x3FC:0x400], testCRC32CRaw(^uint32(0), sb[:0x3FC]))
	}
	if err := disk.WriteSectors(sbLBA, sb); err != nil {
		t.Fatal(err)
	}
	errRep, err := vol.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if errRep.Clean || !errRep.HasErrorsFlag {
		t.Fatalf("expected HasErrorsFlag=true, got %+v", errRep)
	}
}
