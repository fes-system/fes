// SPDX-License-Identifier: GPL-3.0-or-later

package ext4_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
)

func findTool(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, candidate := range []string{"/usr/sbin/" + name, "/sbin/" + name} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func findMke2fs(t *testing.T) string {
	t.Helper()
	if p := findTool("mke2fs"); p != "" {
		return p
	}
	t.Skip("mke2fs not installed")
	return ""
}

func runE2fsck(t *testing.T, imgPath string) {
	t.Helper()
	e2fsck := findTool("e2fsck")
	if e2fsck == "" {
		return
	}
	out, err := exec.Command(e2fsck, "-fn", imgPath).CombinedOutput()
	if err != nil {
		t.Fatalf("e2fsck -fn %s failed: %v\n%s", imgPath, err, string(out))
	}
}

func makeExt4Image(t *testing.T, label string, sizeMB, blockSize int, srcDir string, extraArgs ...string) []byte {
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

	args := []string{"-t", "ext4", "-F", "-m", "0", "-L", label}
	if blockSize > 0 {
		args = append(args, "-b", fmt.Sprintf("%d", blockSize))
	}
	args = append(args, extraArgs...)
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

func writeRawPartFileAndCheck(t *testing.T, diskPath string, partStart uint64, partBytes int) {
	t.Helper()
	raw, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	start := int(partStart) * block.SectorSize
	partPath := filepath.Join(t.TempDir(), "p3-check.ext4")
	if err := os.WriteFile(partPath, raw[start:start+partBytes], 0o600); err != nil {
		t.Fatal(err)
	}
	runE2fsck(t, partPath)
}

func TestExt4ReadOnlyGuardsAndDirtyJournalWritable(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "existing.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	p3Raw := makeExt4Image(t, "FESDATA3", 16, 4096, src)
	p2Raw := makeExt4Image(t, "OTHER", 8, 1024, "")
	disk, diskPath, p3Start := buildMBRDiskWithExt4(t, p2Raw, p3Raw)

	roVol, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatalf("MountPartitionByLabel read-only: %v", err)
	}
	if roVol.Writable() {
		t.Fatal("expected Writable() == false on default mount")
	}

	for name, opErr := range map[string]error{
		"CreateFile":  roVol.CreateFile(ctx, "new.txt", []byte("x")),
		"WriteFile":   roVol.WriteFile("existing.txt", []byte("x")),
		"ReplaceFile": roVol.ReplaceFile(ctx, "existing.txt", []byte("x")),
		"RemoveFile":  roVol.RemoveFile(ctx, "existing.txt"),
		"Remove":      roVol.Remove("existing.txt"),
		"Mkdir":       roVol.Mkdir(ctx, "dir"),
		"MkdirAll":    roVol.MkdirAll(ctx, "a/b"),
		"RemoveDir":   roVol.RemoveDir(ctx, "lost+found"),
		"Rename":      roVol.Rename(ctx, "existing.txt", "renamed.txt"),
	} {
		if !errors.Is(opErr, block.ErrReadOnly) {
			t.Fatalf("%s on read-only mount = %v, want block.ErrReadOnly", name, opErr)
		}
	}
	if _, err := roVol.Create("new.txt"); !errors.Is(err, block.ErrReadOnly) {
		t.Fatalf("Create on read-only mount = %v, want block.ErrReadOnly", err)
	}
	if _, err := roVol.OpenFile("existing.txt", os.O_RDWR, 0); !errors.Is(err, block.ErrReadOnly) {
		t.Fatalf("OpenFile O_RDWR on read-only mount = %v, want block.ErrReadOnly", err)
	}
	if err := roVol.Flush(); err != nil {
		t.Fatalf("Flush on read-only mount = %v", err)
	}
	if err := roVol.Sync(); err != nil {
		t.Fatalf("Sync on read-only mount = %v", err)
	}

	// Dirty journal (INCOMPAT_RECOVER = 0x0004) must fail closed in writable mode even with AllowDirtyJournal.
	raw, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	sbOff := int(p3Start)*block.SectorSize + 1024
	origSB := append([]byte(nil), raw[sbOff:sbOff+1024]...)
	incompat := binary.LittleEndian.Uint32(origSB[0x60:0x64])
	binary.LittleEndian.PutUint32(raw[sbOff+0x60:sbOff+0x64], incompat|0x0004)
	if err := os.WriteFile(diskPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{Writable: true, AllowDirtyJournal: true}); !errors.Is(err, ext4.ErrNeedsRecovery) {
		t.Fatalf("dirty journal writable err = %v, want ErrNeedsRecovery", err)
	}

	// Unsupported RO_COMPAT bit (BIGALLOC = 0x0200, QUOTA = 0x0100, READONLY = 0x1000) must reject in writable mode.
	copy(raw[sbOff:sbOff+1024], origSB)
	roCompat := binary.LittleEndian.Uint32(origSB[0x64:0x68])
	for _, bit := range []uint32{0x0200, 0x0100, 0x1000, 0x0010} {
		copy(raw[sbOff:sbOff+1024], origSB)
		binary.LittleEndian.PutUint32(raw[sbOff+0x64:sbOff+0x68], roCompat|bit)
		if err := os.WriteFile(diskPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{}); err != nil {
			t.Fatalf("read-only mount should tolerate ro_compat %#x: %v", bit, err)
		}
		if _, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{Writable: true}); !errors.Is(err, ext4.ErrUnsupportedFeature) {
			t.Fatalf("writable mount ro_compat %#x err = %v, want ErrUnsupportedFeature", bit, err)
		}
	}

	// Corrupt superblock checksum in writable mode must fail closed.
	copy(raw[sbOff:sbOff+1024], origSB)
	raw[sbOff+0x3FC] ^= 0xFF
	if err := os.WriteFile(diskPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{Writable: true}); !errors.Is(err, ext4.ErrCorrupt) {
		t.Fatalf("corrupt sb checksum writable err = %v, want ErrCorrupt", err)
	}
}

func TestExt4WriteOperationsAndE2fsck(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		sizeMB    int
		blockSize int
		extraArgs []string
	}{
		{name: "4K-DE25-default", sizeMB: 32, blockSize: 4096},
		{name: "4K-no-orphan", sizeMB: 16, blockSize: 4096, extraArgs: []string{"-O", "^orphan_file"}},
		{name: "1K-csum-64bit", sizeMB: 8, blockSize: 1024},
		{name: "4K-no-csum", sizeMB: 16, blockSize: 4096, extraArgs: []string{"-O", "^metadata_csum"}},
		{name: "1K-32bit-no-csum", sizeMB: 8, blockSize: 1024, extraArgs: []string{"-O", "^64bit,^metadata_csum"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := t.TempDir()
			if err := os.MkdirAll(filepath.Join(src, "pre"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "pre/seed.txt"), []byte("seed-content-1234567890"), 0o644); err != nil {
				t.Fatal(err)
			}
			p3Raw := makeExt4Image(t, "FESDATA3", tc.sizeMB, tc.blockSize, src, tc.extraArgs...)
			p2Raw := makeExt4Image(t, "OTHER", 4, 1024, "")
			disk, diskPath, p3Start := buildMBRDiskWithExt4(t, p2Raw, p3Raw)

			vol, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{Writable: true})
			if err != nil {
				t.Fatalf("MountPartitionByLabel writable: %v", err)
			}
			if !vol.Writable() {
				t.Fatal("expected Writable() == true")
			}
			fixedNow := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
			vol.SetClock(func() time.Time { return fixedNow })

			// Mkdir / MkdirAll and error checks.
			if err := vol.MkdirAll(ctx, "a/b/c"); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			if err := vol.Mkdir(ctx, "a/b/c"); !errors.Is(err, fs.ErrExist) {
				t.Fatalf("duplicate Mkdir err = %v, want fs.ErrExist", err)
			}
			if err := vol.MkdirAll(ctx, "a/b/c"); err != nil {
				t.Fatalf("idempotent MkdirAll: %v", err)
			}

			// CreateFile / ReplaceFile / WriteFile.
			payload1 := bytes.Repeat([]byte("EXT4-PAYLOAD-"), 600) // spans multiple blocks
			if err := vol.CreateFile(ctx, "a/b/c/data.bin", payload1); err != nil {
				t.Fatalf("CreateFile: %v", err)
			}
			if err := vol.CreateFile(ctx, "a/b/c/data.bin", []byte("dup")); !errors.Is(err, fs.ErrExist) {
				t.Fatalf("duplicate CreateFile err = %v, want fs.ErrExist", err)
			}
			if err := vol.MkdirAll(ctx, "a/b/c/data.bin/sub"); !errors.Is(err, fs.ErrExist) {
				t.Fatalf("MkdirAll through regular file err = %v, want fs.ErrExist", err)
			}

			// ReplaceFile: shrink then grow.
			if err := vol.ReplaceFile(ctx, "a/b/c/data.bin", []byte("short")); err != nil {
				t.Fatalf("ReplaceFile shrink: %v", err)
			}
			payload2 := bytes.Repeat([]byte("GROWN-"), 1500)
			if err := vol.ReplaceFile(ctx, "a/b/c/data.bin", payload2); err != nil {
				t.Fatalf("ReplaceFile grow: %v", err)
			}
			if err := vol.ReplaceFile(ctx, "a/b/c/new_via_replace.txt", []byte("created-by-replace")); err != nil {
				t.Fatalf("ReplaceFile create: %v", err)
			}

			// WriteFile: create, overwrite, and shrink.
			if err := vol.WriteFile("pre/seed.txt", []byte("overwritten-seed")); err != nil {
				t.Fatalf("WriteFile overwrite: %v", err)
			}
			if err := vol.WriteFile("a/written.txt", []byte("written-new")); err != nil {
				t.Fatalf("WriteFile create: %v", err)
			}

			// OpenFile / Create / Write / WriteAt / Seek / Truncate / Read / ReadAt / Sync / Close.
			f, err := vol.Create("a/b/stream.bin")
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if _, err := f.Write([]byte("0123456789")); err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt([]byte("ABCDEF"), 2050); err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(2054); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			gotStream, err := io.ReadAll(f)
			if err != nil {
				t.Fatal(err)
			}
			if len(gotStream) != 2054 || string(gotStream[:10]) != "0123456789" || string(gotStream[2050:2054]) != "ABCD" {
				t.Fatalf("unexpected stream content len=%d head=%q tail=%q", len(gotStream), gotStream[:10], gotStream[2050:])
			}
			if err := f.Sync(); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}

			// O_APPEND and O_EXCL checks.
			if _, err := vol.OpenFile("a/b/stream.bin", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644); !errors.Is(err, fs.ErrExist) {
				t.Fatalf("O_EXCL err = %v, want fs.ErrExist", err)
			}
			af, err := vol.OpenFile("a/b/stream.bin", os.O_RDWR|os.O_APPEND, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := af.Write([]byte("-TAIL")); err != nil {
				t.Fatal(err)
			}
			_ = af.Close()

			// Rename within dir, across dirs (file & dir), and target overwrite.
			if err := vol.Rename(ctx, "a/written.txt", "a/written-renamed.txt"); err != nil {
				t.Fatalf("Rename same dir: %v", err)
			}
			if err := vol.Rename(ctx, "a/written-renamed.txt", "a/b/c/moved.txt"); err != nil {
				t.Fatalf("Rename across dir: %v", err)
			}
			if err := vol.CreateFile(ctx, "a/b/c/victim.txt", []byte("old")); err != nil {
				t.Fatal(err)
			}
			if err := vol.Rename(ctx, "a/b/c/moved.txt", "a/b/c/victim.txt"); err != nil {
				t.Fatalf("Rename overwrite file: %v", err)
			}
			// Moving directory into its own subtree must fail.
			if err := vol.Rename(ctx, "a/b", "a/b/c/loop"); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("Rename dir into self err = %v, want fs.ErrInvalid", err)
			}
			// Move directory across parents.
			if err := vol.MkdirAll(ctx, "dest/empty_target"); err != nil {
				t.Fatal(err)
			}
			if err := vol.Rename(ctx, "a/b/c", "dest/empty_target"); err != nil {
				t.Fatalf("Rename dir over empty dir: %v", err)
			}
			if err := vol.Rename(ctx, "dest", "dest_moved"); err != nil {
				t.Fatalf("Rename non-empty dir: %v", err)
			}

			// Remove / RemoveDir / RemoveFile checks.
			if err := vol.RemoveDir(ctx, "dest_moved"); !errors.Is(err, ext4.ErrNotEmpty) {
				t.Fatalf("RemoveDir non-empty err = %v, want ErrNotEmpty", err)
			}
			if err := vol.RemoveFile(ctx, "dest_moved/empty_target/victim.txt"); err != nil {
				t.Fatalf("RemoveFile: %v", err)
			}
			if err := vol.Remove("a/b/stream.bin"); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			if err := vol.Mkdir(ctx, "rmdir_ok"); err != nil {
				t.Fatal(err)
			}
			if err := vol.RemoveDir(ctx, "rmdir_ok"); err != nil {
				t.Fatalf("RemoveDir empty: %v", err)
			}
			if err := vol.Flush(); err != nil {
				t.Fatalf("Flush: %v", err)
			}

			// Verify e2fsck -fn passes with zero errors!
			writeRawPartFileAndCheck(t, diskPath, p3Start, len(p3Raw))

			// Remount read-only and verify persisted state.
			ro, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{})
			if err != nil {
				t.Fatalf("remount read-only: %v", err)
			}
			if got, err := ro.ReadFile("dest_moved/empty_target/data.bin"); err != nil || !bytes.Equal(got, payload2) {
				t.Fatalf("remount data.bin mismatch: err=%v len=%d", err, len(got))
			}
			if got, err := ro.ReadFile("pre/seed.txt"); err != nil || string(got) != "overwritten-seed" {
				t.Fatalf("remount seed.txt = %q err=%v", string(got), err)
			}
			if info, err := ro.Stat("pre/seed.txt"); err != nil || !info.ModTime().Equal(fixedNow) {
				t.Fatalf("remount mtime = %v err=%v, want %v", info, err, fixedNow)
			}
			if _, err := ro.Stat("a/b/stream.bin"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("removed stream.bin still exists: %v", err)
			}
		})
	}
}

func TestExt4MultiBlockDirAndHTreeMutation(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	htreeDir := filepath.Join(src, "htree")
	if err := os.MkdirAll(htreeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 320; i++ {
		if err := os.WriteFile(filepath.Join(htreeDir, fmt.Sprintf("entry-long-name-%04d.bin", i)), []byte("v0"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mke2fs := findMke2fs(t)
	imgPath := filepath.Join(t.TempDir(), "htree.ext4")
	f, err := os.OpenFile(imgPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(16 << 20); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if out, err := exec.Command(mke2fs, "-t", "ext4", "-F", "-m", "0", "-b", "4096", "-L", "FESDATA3", "-d", src, imgPath).CombinedOutput(); err != nil {
		t.Fatalf("mke2fs failed: %v\n%s", err, string(out))
	}
	if e2fsck := findTool("e2fsck"); e2fsck != "" {
		// Force real EXT4_INDEX_FL HTree directory layout on disk before mutation.
		if out, err := exec.Command(e2fsck, "-fyD", imgPath).CombinedOutput(); err != nil {
			t.Fatalf("e2fsck -fyD failed: %v\n%s", err, string(out))
		}
	}

	p3Raw, err := os.ReadFile(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	p2Raw := makeExt4Image(t, "OTHER", 4, 1024, "")
	disk, diskPath, p3Start := buildMBRDiskWithExt4(t, p2Raw, p3Raw)

	vol, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{Writable: true})
	if err != nil {
		t.Fatalf("MountPartitionByLabel writable: %v", err)
	}

	// Mutate existing HTree directory: add enough entries to allocate a new dir block, remove, rename.
	for i := 0; i < 60; i++ {
		name := fmt.Sprintf("htree/added-entry-with-long-name-%03d.dat", i)
		if err := vol.CreateFile(ctx, name, []byte(fmt.Sprintf("new-%d", i))); err != nil {
			t.Fatalf("CreateFile %s: %v", name, err)
		}
	}
	for i := 0; i < 40; i++ {
		if err := vol.RemoveFile(ctx, fmt.Sprintf("htree/entry-long-name-%04d.bin", i)); err != nil {
			t.Fatalf("RemoveFile %d: %v", i, err)
		}
	}
	if err := vol.Rename(ctx, "htree/entry-long-name-0100.bin", "htree/renamed-item.bin"); err != nil {
		t.Fatalf("Rename in HTree dir: %v", err)
	}
	if err := vol.Flush(); err != nil {
		t.Fatal(err)
	}

	writeRawPartFileAndCheck(t, diskPath, p3Start, len(p3Raw))

	ro, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := ro.ReadDir("htree")
	if err != nil {
		t.Fatal(err)
	}
	// 320 + 60 - 40 = 340 entries.
	if len(entries) != 340 {
		t.Fatalf("htree entry count = %d, want 340", len(entries))
	}
	if got, err := ro.ReadFile("htree/added-entry-with-long-name-059.dat"); err != nil || string(got) != "new-59" {
		t.Fatalf("added entry read = %q err=%v", string(got), err)
	}
	if got, err := ro.ReadFile("htree/renamed-item.bin"); err != nil || string(got) != "v0" {
		t.Fatalf("renamed entry read = %q err=%v", string(got), err)
	}
}

func TestExt4ExtentTreeGrowthAndShrink(t *testing.T) {
	p3Raw := makeExt4Image(t, "FESDATA3", 8, 1024, "")
	p2Raw := makeExt4Image(t, "OTHER", 4, 1024, "")
	disk, diskPath, p3Start := buildMBRDiskWithExt4(t, p2Raw, p3Raw)

	vol, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}

	// Interleave writes across two files 1 KiB at a time so each file gets ~100
	// non-contiguous extents, forcing extent tree growth from depth 0 -> depth 1 -> depth 2
	// (1K blocks hold eh_max = 84 entries per extent block).
	fa, err := vol.Create("frag_a.bin")
	if err != nil {
		t.Fatal(err)
	}
	fb, err := vol.Create("frag_b.bin")
	if err != nil {
		t.Fatal(err)
	}
	const chunks = 100
	expectedA := make([]byte, 0, chunks*1024)
	for i := 0; i < chunks; i++ {
		blkA := bytes.Repeat([]byte{byte('A' + (i % 26))}, 1024)
		blkB := bytes.Repeat([]byte{byte('a' + (i % 26))}, 1024)
		if _, err := fa.Write(blkA); err != nil {
			t.Fatalf("fa.Write(%d): %v", i, err)
		}
		if _, err := fb.Write(blkB); err != nil {
			t.Fatalf("fb.Write(%d): %v", i, err)
		}
		expectedA = append(expectedA, blkA...)
	}
	_ = fb.Close()

	// Verify full readback and multi-extent collection before shrink.
	gotA, err := vol.ReadFile("frag_a.bin")
	if err != nil || !bytes.Equal(gotA, expectedA) {
		t.Fatalf("frag_a readback mismatch: err=%v len=%d", err, len(gotA))
	}
	exts, err := vol.Extents("frag_a.bin")
	if err != nil || len(exts) < 90 {
		t.Fatalf("expected >= 90 fragmented extents, got %d (err=%v)", len(exts), err)
	}

	// Shrink frag_a.bin down to 1500 bytes (2 blocks, collapsing extent tree back to depth 0).
	if err := fa.Truncate(1500); err != nil {
		t.Fatalf("Truncate shrink: %v", err)
	}
	_ = fa.Close()

	writeRawPartFileAndCheck(t, diskPath, p3Start, len(p3Raw))

	ro, err := ext4.MountPartitionByLabel(disk, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatal(err)
	}
	gotShrunk, err := ro.ReadFile("frag_a.bin")
	if err != nil || !bytes.Equal(gotShrunk, expectedA[:1500]) {
		t.Fatalf("shrunk frag_a mismatch: err=%v len=%d", err, len(gotShrunk))
	}
}

func TestExt4MultiGroupAndFullDiskENOSPC(t *testing.T) {
	ctx := context.Background()
	// 12 MiB with 1K blocks creates 2 block groups (group 1 has INODE_UNINIT).
	p3Raw := makeExt4Image(t, "FESDATA3", 12, 1024, "")
	imgPath := filepath.Join(t.TempDir(), "raw-enospc.ext4")
	if err := os.WriteFile(imgPath, p3Raw, 0o600); err != nil {
		t.Fatal(err)
	}
	dev, err := block.OpenFile(imgPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })

	vol, err := ext4.Mount(dev, ext4.Options{Writable: true})
	if err != nil {
		t.Fatalf("ext4.Mount writable: %v", err)
	}

	// Create symlink directly on image via mke2fs? Test basic file & dir writes across groups + ENOSPC.
	seedData := []byte("keep-intact-on-enospc")
	if err := vol.CreateFile(ctx, "keep.txt", seedData); err != nil {
		t.Fatal(err)
	}

	// Allocate 512 KiB chunks until disk is nearly full.
	chunk := bytes.Repeat([]byte("Z"), 512<<10)
	var written []string
	for i := 0; i < 32; i++ {
		name := fmt.Sprintf("fill-%02d.bin", i)
		err := vol.CreateFile(ctx, name, chunk)
		if errors.Is(err, ext4.ErrNoSpace) {
			break
		}
		if err != nil {
			t.Fatalf("CreateFile(%s): %v", name, err)
		}
		written = append(written, name)
	}
	if len(written) == 0 {
		t.Fatal("expected to write some chunks before ENOSPC")
	}

	// ReplaceFile on keep.txt with huge payload must fail with ErrNoSpace and leave keep.txt intact.
	huge := bytes.Repeat([]byte("H"), 16<<20)
	if err := vol.ReplaceFile(ctx, "keep.txt", huge); !errors.Is(err, ext4.ErrNoSpace) {
		t.Fatalf("ReplaceFile huge err = %v, want ErrNoSpace", err)
	}
	if got, err := vol.ReadFile("keep.txt"); err != nil || !bytes.Equal(got, seedData) {
		t.Fatalf("keep.txt corrupted after failed ReplaceFile: %q err=%v", string(got), err)
	}

	// Free one large file and verify space is immediately reusable across groups.
	if err := vol.RemoveFile(ctx, written[0]); err != nil {
		t.Fatal(err)
	}
	if err := vol.CreateFile(ctx, "reclaimed.bin", bytes.Repeat([]byte("R"), 256<<10)); err != nil {
		t.Fatalf("CreateFile after reclaim: %v", err)
	}
	if err := vol.Flush(); err != nil {
		t.Fatal(err)
	}
	runE2fsck(t, imgPath)
}

func TestExt4SymlinkUnlinkAndRename(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "target.txt"), []byte("target-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.txt", filepath.Join(src, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(strings.Repeat("a/", 40)+"target.txt", filepath.Join(src, "slowlink.txt")); err != nil {
		t.Fatal(err)
	}
	p3Raw := makeExt4Image(t, "FESDATA3", 8, 4096, src)
	imgPath := filepath.Join(t.TempDir(), "sym.ext4")
	if err := os.WriteFile(imgPath, p3Raw, 0o600); err != nil {
		t.Fatal(err)
	}
	dev, err := block.OpenFile(imgPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })

	vol, err := ext4.Mount(dev, ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := vol.Rename(ctx, "link.txt", "renamed_link.txt"); err != nil {
		t.Fatalf("Rename symlink: %v", err)
	}
	if err := vol.RemoveFile(ctx, "renamed_link.txt"); err != nil {
		t.Fatalf("RemoveFile symlink: %v", err)
	}
	if err := vol.RemoveFile(ctx, "slowlink.txt"); err != nil {
		t.Fatalf("RemoveFile slow symlink: %v", err)
	}
	if got, err := vol.ReadFile("target.txt"); err != nil || string(got) != "target-bytes" {
		t.Fatalf("target.txt altered: %q err=%v", string(got), err)
	}
	if err := vol.Flush(); err != nil {
		t.Fatal(err)
	}
	runE2fsck(t, imgPath)
}

func TestExt4OpenHandleRejectsRecycledInode(t *testing.T) {
	ctx := context.Background()
	p3Raw := makeExt4Image(t, "FESDATA3", 8, 4096, "")
	imgPath := filepath.Join(t.TempDir(), "recycle.ext4")
	if err := os.WriteFile(imgPath, p3Raw, 0o600); err != nil {
		t.Fatal(err)
	}
	dev, err := block.OpenFile(imgPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })

	vol, err := ext4.Mount(dev, ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}

	fa, err := vol.Create("a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fa.Write([]byte("aaa")); err != nil {
		t.Fatal(err)
	}
	roA, err := vol.Open("a")
	if err != nil {
		t.Fatal(err)
	}

	if err := vol.RemoveFile(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	// Stale handle before inode is reused must fail.
	if _, err := fa.WriteAt([]byte("X"), 0); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("stale WriteAt before reuse err = %v, want fs.ErrClosed", err)
	}

	// Create a new file that recycles the freed inode slot.
	if err := vol.CreateFile(ctx, "b", []byte("bbb")); err != nil {
		t.Fatal(err)
	}
	if _, err := fa.WriteAt([]byte("X"), 0); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("stale WriteAt after reuse err = %v, want fs.ErrClosed", err)
	}
	if _, err := fa.Write([]byte("Y")); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("stale Write after reuse err = %v, want fs.ErrClosed", err)
	}
	if err := fa.Truncate(1); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("stale Truncate after reuse err = %v, want fs.ErrClosed", err)
	}
	if _, err := fa.Read(make([]byte, 1)); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("stale Read after reuse err = %v, want fs.ErrClosed", err)
	}
	if _, err := roA.Read(make([]byte, 1)); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("stale regFile Read after reuse err = %v, want fs.ErrClosed", err)
	}
	_ = fa.Close()
	_ = roA.Close()

	gotB, err := vol.ReadFile("b")
	if err != nil || string(gotB) != "bbb" {
		t.Fatalf("b corrupted by stale handle: %q err=%v", string(gotB), err)
	}
	runE2fsck(t, imgPath)
}

func TestExt4UnwrittenExtentWriteAndE2fsck(t *testing.T) {
	ctx := context.Background()
	debugfs := findTool("debugfs")
	if debugfs == "" {
		t.Skip("debugfs not installed")
	}

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "prealloc.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p3Raw := makeExt4Image(t, "FESDATA3", 8, 4096, src)
	imgPath := filepath.Join(t.TempDir(), "unwritten.ext4")
	if err := os.WriteFile(imgPath, p3Raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Preallocate a 4-block (16384-byte) file with an unwritten extent via debugfs fallocate.
	if out, err := exec.Command(debugfs, "-w", "-R", "fallocate prealloc.bin 0 3", imgPath).CombinedOutput(); err != nil {
		t.Skipf("debugfs fallocate unsupported: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(debugfs, "-w", "-R", "set_inode_field prealloc.bin size 16384", imgPath).CombinedOutput(); err != nil {
		t.Fatalf("debugfs set_inode_field failed: %v\n%s", err, string(out))
	}
	runE2fsck(t, imgPath)

	dev, err := block.OpenFile(imgPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })

	vol, err := ext4.Mount(dev, ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	f, err := vol.OpenFile("prealloc.bin", os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	// Write 1 byte in block 0 and 3 bytes in block 2 to split unwritten extents.
	if _, err := f.WriteAt([]byte("X"), 0); err != nil {
		t.Fatalf("WriteAt block 0: %v", err)
	}
	if _, err := f.WriteAt([]byte("Z99"), 2*4096+10); err != nil {
		t.Fatalf("WriteAt block 2: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := vol.ReadFile("prealloc.bin")
	if err != nil || len(got) != 16384 {
		t.Fatalf("ReadFile len=%d err=%v", len(got), err)
	}
	if got[0] != 'X' || got[1] != 0 || string(got[2*4096+10:2*4096+13]) != "Z99" {
		t.Fatalf("unexpected prealloc bytes after WriteAt")
	}
	if err := vol.Flush(); err != nil {
		t.Fatal(err)
	}
	runE2fsck(t, imgPath)

	// Also verify shrinking and removing the split unwritten file leaves zero leaked blocks.
	if err := vol.RemoveFile(ctx, "prealloc.bin"); err != nil {
		t.Fatal(err)
	}
	runE2fsck(t, imgPath)
}

// TestExt4FreedInodesKeepInodeTableBlockSane frees more than half of the
// inodes in each inode-table block and keeps the rest. e2fsck treats a block
// whose freed inodes carry EXTENTS_FL without a valid extent header as insane
// and reports (and with -y clears) the surviving inodes as garbage.
func TestExt4FreedInodesKeepInodeTableBlockSane(t *testing.T) {
	ctx := context.Background()
	e2fsck := findTool("e2fsck")
	if e2fsck == "" {
		t.Skip("e2fsck not installed")
	}
	cases := []struct {
		name      string
		sizeMB    int
		blockSize int
		populated bool
	}{
		{name: "1K-empty", sizeMB: 8, blockSize: 1024},
		{name: "1K-populated", sizeMB: 8, blockSize: 1024, populated: true},
		{name: "4K-empty", sizeMB: 16, blockSize: 4096},
		{name: "4K-populated", sizeMB: 16, blockSize: 4096, populated: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := ""
			if tc.populated {
				src = t.TempDir()
				for i := 0; i < 20; i++ {
					if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("pre-%02d.txt", i)), []byte(fmt.Sprintf("pre-%d", i)), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			imgPath := filepath.Join(t.TempDir(), "freed.ext4")
			if err := os.WriteFile(imgPath, makeExt4Image(t, "FESDATA3", tc.sizeMB, tc.blockSize, src), 0o600); err != nil {
				t.Fatal(err)
			}
			dev, err := block.OpenFile(imgPath, true)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = dev.Close() })
			vol, err := ext4.Mount(dev, ext4.Options{Writable: true})
			if err != nil {
				t.Fatal(err)
			}

			// 64 files span several inode-table blocks (16 inodes per 4 KiB
			// block, 4 per 1 KiB block at 256-byte inodes). Keep every fourth
			// file and a nested directory so 3/4 of each block is freed.
			const n = 64
			payload := func(i int) []byte { return bytes.Repeat([]byte(fmt.Sprintf("file-%02d|", i)), 300+i*37) }
			if err := vol.MkdirAll(ctx, "scratch/keep/nested"); err != nil {
				t.Fatal(err)
			}
			if err := vol.CreateFile(ctx, "scratch/keep/nested/kept.bin", payload(99)); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < n; i++ {
				if err := vol.CreateFile(ctx, fmt.Sprintf("scratch/f%02d.bin", i), payload(i)); err != nil {
					t.Fatalf("CreateFile %d: %v", i, err)
				}
			}
			for i := 0; i < n; i++ {
				if i%4 == 0 {
					continue
				}
				if err := vol.RemoveFile(ctx, fmt.Sprintf("scratch/f%02d.bin", i)); err != nil {
					t.Fatalf("RemoveFile %d: %v", i, err)
				}
			}
			for i := 0; i < 6; i++ {
				dir := fmt.Sprintf("scratch/d%d", i)
				if err := vol.MkdirAll(ctx, dir); err != nil {
					t.Fatal(err)
				}
				if err := vol.RemoveDir(ctx, dir); err != nil {
					t.Fatalf("RemoveDir %s: %v", dir, err)
				}
			}
			if err := vol.Flush(); err != nil {
				t.Fatal(err)
			}

			out, err := exec.Command(e2fsck, "-fn", imgPath).CombinedOutput()
			if err != nil {
				t.Fatalf("e2fsck -fn after freeing most of each inode-table block: %v\n%s", err, out)
			}

			for i := 0; i < n; i += 4 {
				got, err := vol.ReadFile(fmt.Sprintf("scratch/f%02d.bin", i))
				if err != nil || !bytes.Equal(got, payload(i)) {
					t.Fatalf("surviving f%02d.bin len=%d err=%v", i, len(got), err)
				}
			}
			if got, err := vol.ReadFile("scratch/keep/nested/kept.bin"); err != nil || !bytes.Equal(got, payload(99)) {
				t.Fatalf("surviving nested kept.bin len=%d err=%v", len(got), err)
			}

			// A fresh read-only mount sees the same surviving and removed files.
			ro, err := ext4.Mount(dev, ext4.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < n; i++ {
				_, err := ro.ReadFile(fmt.Sprintf("scratch/f%02d.bin", i))
				if i%4 == 0 && err != nil {
					t.Fatalf("remount f%02d.bin: %v", i, err)
				}
				if i%4 != 0 && !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("removed f%02d.bin after remount err = %v, want fs.ErrNotExist", i, err)
				}
			}
		})
	}
}

// TestExt4ReadHandleFollowsTruncateByAnotherHandle opens a reader, truncates
// the file through a writer and lets a new file take the freed blocks. The
// reader must see the truncated file, never the new file's bytes.
func TestExt4ReadHandleFollowsTruncateByAnotherHandle(t *testing.T) {
	ctx := context.Background()
	imgPath := filepath.Join(t.TempDir(), "reader.ext4")
	if err := os.WriteFile(imgPath, makeExt4Image(t, "FESDATA3", 8, 4096, ""), 0o600); err != nil {
		t.Fatal(err)
	}
	dev, err := block.OpenFile(imgPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })
	vol, err := ext4.Mount(dev, ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}

	if err := vol.CreateFile(ctx, "a", bytes.Repeat([]byte("A"), 3*4096)); err != nil {
		t.Fatal(err)
	}
	reader, err := vol.Open("a")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	writer, err := vol.OpenFile("a", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Truncate(0); err != nil {
		t.Fatal(err)
	}
	_ = writer.Close()
	if err := vol.CreateFile(ctx, "b", bytes.Repeat([]byte("B"), 3*4096)); err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 4096)
	ra := reader.(io.ReaderAt)
	if n, err := ra.ReadAt(buf, 0); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt after truncate n=%d err=%v (data %q), want 0, io.EOF", n, err, buf[:min(n, 8)])
	}
	if n, err := reader.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("Read after truncate n=%d err=%v (data %q), want 0, io.EOF", n, err, buf[:min(n, 8)])
	}
	if end, err := reader.(io.Seeker).Seek(0, io.SeekEnd); err != nil || end != 0 {
		t.Fatalf("Seek end after truncate = %d err=%v, want 0", end, err)
	}
	if info, err := reader.Stat(); err != nil || info.Size() != 0 {
		t.Fatalf("Stat after truncate size=%v err=%v, want 0", info, err)
	}
	runE2fsck(t, imgPath)
}

// A paged hard disk reads its image one sector at a time from a writable
// volume. FesOS has 256 MiB, so a sector must not cost large buffers.
func TestExt4SectorReadsAllocateLittle(t *testing.T) {
	const sectors = 2000
	imgPath := filepath.Join(t.TempDir(), "sectors.ext4")
	if err := os.WriteFile(imgPath, makeExt4Image(t, "FESDATA3", 8, 4096, ""), 0o600); err != nil {
		t.Fatal(err)
	}
	dev, err := block.OpenFile(imgPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })
	vol, err := ext4.Mount(dev, ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	image := make([]byte, sectors*block.SectorSize)
	for i := range image {
		image[i] = byte(i / block.SectorSize * 7)
	}
	if err := vol.CreateFile(context.Background(), "disk.hdf", image); err != nil {
		t.Fatal(err)
	}
	f, err := vol.Open("disk.hdf")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	sector := make([]byte, block.SectorSize)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := range sectors {
		off := i * block.SectorSize
		if _, err := f.(io.ReaderAt).ReadAt(sector, int64(off)); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(sector, image[off:off+block.SectorSize]) {
			t.Fatalf("sector %d differs", i)
		}
	}
	runtime.ReadMemStats(&after)
	if each := (after.TotalAlloc - before.TotalAlloc) / sectors; each > 16<<10 {
		t.Fatalf("each 512-byte read allocates %d bytes", each)
	} else {
		t.Logf("each 512-byte read allocates %d bytes", each)
	}
}
