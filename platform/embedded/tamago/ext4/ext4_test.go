// SPDX-License-Identifier: GPL-3.0-or-later

package ext4_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
)

func findMke2fs(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("mke2fs"); err == nil {
		return p
	}
	for _, candidate := range []string{"/usr/sbin/mke2fs", "/sbin/mke2fs"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	t.Skip("mke2fs not installed")
	return ""
}

func makeExt4Image(t *testing.T, label string, sizeMB, blockSize int, srcDir string) []byte {
	t.Helper()
	mke2fs := findMke2fs(t)
	imgPath := filepath.Join(t.TempDir(), label+".ext4")
	f, err := os.OpenFile(imgPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(int64(sizeMB) << 20); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	args := []string{"-t", "ext4", "-F", "-m", "0", "-L", label, "-O", "^orphan_file"}
	if blockSize > 0 {
		args = append(args, "-b", fmt.Sprintf("%d", blockSize))
	}
	if srcDir != "" {
		args = append(args, "-d", srcDir)
	}
	args = append(args, imgPath)
	out, err := exec.Command(mke2fs, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("mke2fs %v failed: %v\n%s", args, err, string(out))
	}
	data, err := os.ReadFile(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func buildMBRDiskWithExt4(t *testing.T, p2Raw, p3Raw []byte) (*block.File, string, uint64) {
	t.Helper()
	p1Start := uint32(2048)
	p1Count := uint32(2048)
	p2Start := p1Start + p1Count
	p2Count := uint32(len(p2Raw) / block.SectorSize)
	p3Start := p2Start + p2Count
	p3Count := uint32(len(p3Raw) / block.SectorSize)
	totalSectors := uint64(p3Start + p3Count)

	diskPath := filepath.Join(t.TempDir(), "dualboot-disk.img")
	f, err := os.OpenFile(diskPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(int64(totalSectors) * block.SectorSize); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}

	var mbr [512]byte
	// Partition 1: FAT32 LBA (0x0C)
	mbr[446+4] = 0x0C
	binary.LittleEndian.PutUint32(mbr[446+8:446+12], p1Start)
	binary.LittleEndian.PutUint32(mbr[446+12:446+16], p1Count)
	// Partition 2: Linux ext4 (0x83)
	mbr[462+4] = 0x83
	binary.LittleEndian.PutUint32(mbr[462+8:462+12], p2Start)
	binary.LittleEndian.PutUint32(mbr[462+12:462+16], p2Count)
	// Partition 3: Linux ext4 FESDATA3 (0x83)
	mbr[478+4] = 0x83
	binary.LittleEndian.PutUint32(mbr[478+8:478+12], p3Start)
	binary.LittleEndian.PutUint32(mbr[478+12:478+16], p3Count)
	binary.LittleEndian.PutUint16(mbr[510:512], 0xAA55)

	if _, err := f.WriteAt(mbr[:], 0); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if _, err := f.WriteAt(p2Raw, int64(p2Start)*block.SectorSize); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if _, err := f.WriteAt(p3Raw, int64(p3Start)*block.SectorSize); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	bf, err := block.OpenFile(diskPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bf.Close() })
	return bf, diskPath, uint64(p3Start)
}

func TestExt4MountPartitionByLabelAndTestFS(t *testing.T) {
	src := t.TempDir()
	mustWrite := func(rel string, data []byte) {
		t.Helper()
		full := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("empty.txt", nil)
	mustWrite("core-library/selections.json", []byte(`{"version":1,"selections":[]}`))
	largePayload := bytes.Repeat([]byte("FESDATA3-EXT4-BLOCK-"), 70000) // ~1.4 MiB multi-extent
	mustWrite("roms/nes/large.nes", largePayload)
	// Trigger dir_index / HTree multi-block directory (>160 entries).
	for i := 0; i < 180; i++ {
		mustWrite(fmt.Sprintf("htree/entry-%03d.bin", i), []byte(fmt.Sprintf("item-%03d", i)))
	}

	p2Dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(p2Dir, "etc-issue"), []byte("linux-rootfs"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2Raw := makeExt4Image(t, "ROOTFS", 8, 1024, p2Dir)
	p3Raw := makeExt4Image(t, "FESDATA3", 16, 4096, src)

	disk, _, p3Start := buildMBRDiskWithExt4(t, p2Raw, p3Raw)

	part, err := ext4.FindPartitionByLabel(disk, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatalf("FindPartitionByLabel: %v", err)
	}
	if part.Index != 3 || part.StartLBA != p3Start || part.Info.Label != "FESDATA3" {
		t.Fatalf("unexpected partition: %+v (want index=3 start=%d)", part, p3Start)
	}

	vol, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatalf("MountPartitionByLabel: %v", err)
	}
	if vol.Info().Label != "FESDATA3" || (vol.Info().BlockSize != 1024 && vol.Info().BlockSize != 4096) {
		t.Fatalf("unexpected volume info: %+v", vol.Info())
	}

	// Run stdlib fstest.TestFS across the real mke2fs-populated filesystem (skipping lost+found chmod differences? Wait: TestFS tests open/read/readdir/seek/stat).
	if err := fstest.TestFS(vol, "empty.txt", "core-library/selections.json", "roms/nes/large.nes", "htree/entry-179.bin"); err != nil {
		t.Fatalf("fstest.TestFS failed: %v", err)
	}

	// Verify ReadAt + Seek on multi-extent file and concurrent reads under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(off int64) {
			defer wg.Done()
			f, err := vol.Open("roms/nes/large.nes")
			if err != nil {
				t.Errorf("Open: %v", err)
				return
			}
			defer f.Close()
			ra := f.(io.ReaderAt)
			buf := make([]byte, 8192)
			n, err := ra.ReadAt(buf, off)
			if err != nil || n != len(buf) {
				t.Errorf("ReadAt(%d): n=%d err=%v", off, n, err)
				return
			}
			if !bytes.Equal(buf, largePayload[off:off+int64(n)]) {
				t.Errorf("ReadAt(%d) content mismatch", off)
			}
			rs := f.(io.Seeker)
			pos, err := rs.Seek(-4096, io.SeekEnd)
			if err != nil || pos != int64(len(largePayload))-4096 {
				t.Errorf("Seek end: pos=%d err=%v", pos, err)
				return
			}
			tail, err := io.ReadAll(f)
			if err != nil || !bytes.Equal(tail, largePayload[len(largePayload)-4096:]) {
				t.Errorf("tail mismatch: len=%d err=%v", len(tail), err)
			}
		}(int64(g*12345 + 777))
	}
	wg.Wait()

	// Verify Extents returns exact full-disk LBAs matching file bytes.
	extents, err := vol.Extents("roms/nes/large.nes")
	if err != nil {
		t.Fatalf("Extents: %v", err)
	}
	if len(extents) == 0 {
		t.Fatal("expected non-empty extents")
	}
	var rawCollected []byte
	for _, ex := range extents {
		if ex.StartLBA < p3Start {
			t.Fatalf("extent LBA %d before partition start %d", ex.StartLBA, p3Start)
		}
		buf := make([]byte, ex.SectorCount*block.SectorSize)
		if err := disk.ReadSectors(ex.StartLBA, buf); err != nil {
			t.Fatalf("ReadSectors(%d): %v", ex.StartLBA, err)
		}
		rawCollected = append(rawCollected, buf...)
	}
	if !bytes.Equal(rawCollected[:len(largePayload)], largePayload) {
		t.Fatal("raw disk sectors from Extents did not match file payload")
	}
}

func TestExt4SymlinksDirtyJournalAndGuards(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "dir/sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "dir/target.bin"), []byte("ok-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Fast inline relative symlink.
	if err := os.Symlink("../target.bin", filepath.Join(src, "dir/sub/link.bin")); err != nil {
		t.Fatal(err)
	}
	// Escaping symlink should be rejected.
	if err := os.Symlink("../../../etc/passwd", filepath.Join(src, "dir/escape")); err != nil {
		t.Fatal(err)
	}
	// Slow block-backed symlink (>60 bytes) resolving back through nested ../ segments.
	var longTarget bytes.Buffer
	for i := 0; i < 32; i++ {
		if err := os.MkdirAll(filepath.Join(src, "dir", "sub", "pad"), 0o755); err != nil {
			t.Fatal(err)
		}
		longTarget.WriteString("pad/../")
	}
	if err := os.Symlink(longTarget.String()+"../target.bin", filepath.Join(src, "dir/sub/slow.bin")); err != nil {
		t.Fatal(err)
	}

	p3Raw := makeExt4Image(t, "FESDATA3", 8, 1024, src)
	p2Raw := makeExt4Image(t, "OTHER", 8, 1024, "")
	disk, diskPath, p3Start := buildMBRDiskWithExt4(t, p2Raw, p3Raw)

	vol, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatalf("MountPartitionByLabel: %v", err)
	}
	got, err := fs.ReadFile(vol, "dir/sub/link.bin")
	if err != nil || string(got) != "ok-payload" {
		t.Fatalf("symlink ReadFile = %q err=%v", string(got), err)
	}
	gotSlow, err := fs.ReadFile(vol, "dir/sub/slow.bin")
	if err != nil || string(gotSlow) != "ok-payload" {
		t.Fatalf("slow symlink ReadFile = %q err=%v", string(gotSlow), err)
	}
	if _, err := vol.Open("dir/escape"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("escaping symlink err = %v, want fs.ErrInvalid", err)
	}
	if _, err := ext4.MountPartitionByLabel(disk, "MISSING", ext4.Options{}); !errors.Is(err, ext4.ErrPartitionNotFound) {
		t.Fatalf("missing label err = %v, want ErrPartitionNotFound", err)
	}

	// Set INCOMPAT_RECOVER (0x0004) in superblock on p3 -> must fail closed unless AllowDirtyJournal.
	raw, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	sbOff := int(p3Start)*block.SectorSize + 1024
	incompat := binary.LittleEndian.Uint32(raw[sbOff+0x60 : sbOff+0x64])
	binary.LittleEndian.PutUint32(raw[sbOff+0x60:sbOff+0x64], incompat|0x0004)
	if err := os.WriteFile(diskPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{}); !errors.Is(err, ext4.ErrNeedsRecovery) {
		t.Fatalf("dirty journal err = %v, want ErrNeedsRecovery", err)
	}
	if _, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{AllowDirtyJournal: true}); err != nil {
		t.Fatalf("AllowDirtyJournal failed: %v", err)
	}

	// Set unsupported incompat bit (ENCRYPT = 0x10000) -> ErrUnsupportedFeature.
	binary.LittleEndian.PutUint32(raw[sbOff+0x60:sbOff+0x64], incompat|0x10000)
	if err := os.WriteFile(diskPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{AllowDirtyJournal: true}); !errors.Is(err, ext4.ErrUnsupportedFeature) {
		t.Fatalf("unsupported incompat err = %v, want ErrUnsupportedFeature", err)
	}
}
