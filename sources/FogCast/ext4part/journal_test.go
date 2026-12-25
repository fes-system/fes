package ext4part

import (
	"bytes"
	"encoding/binary"
	"os/exec"
	"strings"
	"testing"
)

// A card that was used before may hold anything where the journal goes, even
// blocks of an older journal with matching sequence numbers.
func TestFormatExt4LeavesNothingToReplay(t *testing.T) {
	for _, size := range []int64{64 << 20, 200 << 20, 1 << 30, 6 << 30} {
		dev := openSparseDevice(t, size)
		length := journalBlocks(uint64(size) / uint64(ext4BlockSize))
		old := make([]byte, 1<<20)
		for off := 0; off < len(old); off += int(ext4BlockSize) {
			binary.BigEndian.PutUint32(old[off:], jbd2Magic)
			binary.BigEndian.PutUint32(old[off+4:], uint32(1+off/int(ext4BlockSize)%2)) // descriptor, commit
			binary.BigEndian.PutUint32(old[off+8:], 1)
		}
		for off := int64(0); off < 80<<20 && off < size; off += int64(len(old)) {
			if _, err := dev.f.WriteAt(old, off); err != nil {
				t.Fatal(err)
			}
		}
		if err := FormatExt4(dev, FormatOptions{}); err != nil {
			t.Fatal(err)
		}
		sb := make([]byte, 1024)
		if err := dev.ReadSectors(2, sb); err != nil {
			t.Fatal(err)
		}
		if binary.LittleEndian.Uint32(sb[0x5C:])&ext4CompatJournal == 0 || binary.LittleEndian.Uint32(sb[0x60:])&0x4 != 0 {
			t.Fatalf("size %d: want a journal that needs no recovery", size)
		}
		start := uint64(binary.LittleEndian.Uint32(sb[0x10C+0x14:]))
		journal := make([]byte, length*uint64(ext4BlockSize))
		if err := dev.ReadSectors(start*uint64(ext4BlockSize)/SectorSize, journal); err != nil {
			t.Fatal(err)
		}
		head := journal[:ext4BlockSize]
		if binary.BigEndian.Uint32(head) != jbd2Magic || binary.BigEndian.Uint32(head[0x10:]) != uint32(length) || binary.BigEndian.Uint32(head[0x1C:]) != 0 {
			t.Fatalf("size %d: journal superblock is not clean: % x", size, head[:0x44])
		}
		if len(bytes.Trim(journal[ext4BlockSize:], "\x00")) != 0 {
			t.Fatalf("size %d: old card contents are left in the journal", size)
		}
		runE2fsck(t, dev.f.Name())
		if dumpe2fs, err := exec.LookPath("dumpe2fs"); err == nil {
			out, err := exec.Command(dumpe2fs, "-h", dev.f.Name()).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "has_journal") {
				t.Fatalf("size %d: dumpe2fs: %v\n%s", size, err, out)
			}
		}
	}
}

func TestJournalSizeStaysWithinTheFirstStart(t *testing.T) {
	for _, tc := range []struct{ blocks, want uint64 }{
		{2047, 0}, {2048, 1024}, {32768, 4096}, {256 * 1024, 8192}, {512 * 1024, 16384}, {64 << 18, 16384}, {2 << 28, 16384},
	} {
		if got := journalBlocks(tc.blocks); got != tc.want {
			t.Errorf("journalBlocks(%d) = %d, want %d", tc.blocks, got, tc.want)
		}
	}
}
