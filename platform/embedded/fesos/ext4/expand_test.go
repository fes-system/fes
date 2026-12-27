// SPDX-License-Identifier: GPL-3.0-or-later

package ext4_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
	"github.com/fes-system/fes/sources/software/ext4part"
	"golang.org/x/sys/unix"
)

func copySparseRegion(t *testing.T, src *os.File, srcOff, length int64, dst *os.File, dstOff int64) {
	t.Helper()
	buf := make([]byte, 1<<20)
	fd := int(src.Fd())
	cur := int64(0)
	for cur < length {
		dataOff, err := unix.Seek(fd, srcOff+cur, unix.SEEK_DATA)
		if err != nil {
			if errors.Is(err, unix.ENXIO) {
				return
			}
			t.Fatalf("SEEK_DATA: %v", err)
		}
		if dataOff >= srcOff+length {
			return
		}
		holeOff, err := unix.Seek(fd, dataOff, unix.SEEK_HOLE)
		if err != nil {
			t.Fatalf("SEEK_HOLE: %v", err)
		}
		if holeOff > srcOff+length {
			holeOff = srcOff + length
		}
		pos := dataOff
		for pos < holeOff {
			n := int64(len(buf))
			if holeOff-pos < n {
				n = holeOff - pos
			}
			readN, rerr := src.ReadAt(buf[:n], pos)
			if readN > 0 {
				if _, werr := dst.WriteAt(buf[:readN], dstOff+(pos-srcOff)); werr != nil {
					t.Fatal(werr)
				}
				pos += int64(readN)
			}
			if rerr != nil && !errors.Is(rerr, io.EOF) {
				t.Fatal(rerr)
			}
			if readN == 0 {
				break
			}
		}
		cur = holeOff - srcOff
	}
}

func buildSparseMBRDisk(t *testing.T, p3SizeBytes int64, totalDiskBytes int64, p3Raw []byte, p3Path string) (*block.File, string, uint64, uint64) {
	t.Helper()
	diskPath := filepath.Join(t.TempDir(), "expand-disk.img")
	f, err := os.OpenFile(diskPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(totalDiskBytes); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}

	p1Start := uint32(2048)
	p1Count := uint32(4096)
	p2Start := p1Start + p1Count
	p2Count := uint32(4096)
	p3Start := uint32(p2Start + p2Count)
	p3Sectors := uint64(p3SizeBytes) / block.SectorSize

	var mbr [512]byte
	mbr[446+4] = 0x0C
	binary.LittleEndian.PutUint32(mbr[446+8:446+12], p1Start)
	binary.LittleEndian.PutUint32(mbr[446+12:446+16], p1Count)
	mbr[462+4] = 0x83
	binary.LittleEndian.PutUint32(mbr[462+8:462+12], p2Start)
	binary.LittleEndian.PutUint32(mbr[462+12:462+16], p2Count)
	if p3SizeBytes > 0 {
		mbr[478+4] = 0x83
		binary.LittleEndian.PutUint32(mbr[478+8:478+12], p3Start)
		binary.LittleEndian.PutUint32(mbr[478+12:478+16], uint32(p3Sectors))
	}
	binary.LittleEndian.PutUint16(mbr[510:512], 0xAA55)

	if _, err := f.WriteAt(mbr[:], 0); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if len(p3Raw) > 0 {
		if _, err := f.WriteAt(p3Raw, int64(p3Start)*block.SectorSize); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	} else if p3Path != "" {
		src, err := os.Open(p3Path)
		if err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		copySparseRegion(t, src, 0, p3SizeBytes, f, int64(p3Start)*block.SectorSize)
		_ = src.Close()
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	bf, err := block.OpenFile(diskPath, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bf.Close() })
	return bf, diskPath, uint64(p3Start), p3Sectors
}

func makeSparseMke2fsFile(t *testing.T, label string, sizeBytes int64, blockSize int, srcDir string, extraArgs ...string) string {
	t.Helper()
	mke2fs := findMke2fs(t)
	imgPath := filepath.Join(t.TempDir(), label+".ext4")
	f, err := os.OpenFile(imgPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(sizeBytes); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	args := []string{"-t", "ext4", "-F", "-m", "0", "-L", label}
	if blockSize > 0 {
		args = append(args, "-b", func() string {
			switch blockSize {
			case 1024:
				return "1024"
			case 4096:
				return "4096"
			default:
				t.Fatalf("unexpected block size %d", blockSize)
				return ""
			}
		}())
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
	return imgPath
}

func verifyPartitionE2fsck(t *testing.T, diskPath string, startLBA, sectorCount uint64) {
	t.Helper()
	e2fsck := findTool("e2fsck")
	if e2fsck == "" {
		t.Skip("e2fsck not installed")
	}
	partPath := filepath.Join(t.TempDir(), "verify-p3.ext4")
	src, err := os.Open(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	totalBytes := int64(sectorCount) * block.SectorSize
	if err := dst.Truncate(totalBytes); err != nil {
		t.Fatal(err)
	}
	copySparseRegion(t, src, int64(startLBA)*block.SectorSize, totalBytes, dst, 0)
	_ = dst.Sync()
	out, err := exec.Command(e2fsck, "-fn", partPath).CombinedOutput()
	if err != nil {
		t.Fatalf("e2fsck -fn failed: %v\n%s", err, string(out))
	}
}

func TestExpandPartitionByLabelStandardAnd8GiBTo64GiB(t *testing.T) {
	src := t.TempDir()
	seedData := bytes.Repeat([]byte("FES-EXISTING-DATA-"), 4096)
	if err := os.WriteFile(filepath.Join(src, "existing.bin"), seedData, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		p3Bytes   int64
		diskBytes int64
		blockSize int
		extraArgs []string
	}{
		{name: "64M-to-256M-4K", p3Bytes: 64 << 20, diskBytes: 256 << 20, blockSize: 4096},
		{name: "8G-to-64G-4K", p3Bytes: 8 << 30, diskBytes: 64 << 30, blockSize: 4096},
		{name: "64M-to-512M-no-resize-inode-MetaBG", p3Bytes: 64 << 20, diskBytes: 512 << 20, blockSize: 4096, extraArgs: []string{"-O", "^resize_inode"}},
		{name: "16M-to-64G-RetireResizeInode-MetaBG", p3Bytes: 16 << 20, diskBytes: 64 << 30, blockSize: 4096},
		{name: "16M-to-128M-1K", p3Bytes: 16 << 20, diskBytes: 128 << 20, blockSize: 1024},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p3Path := makeSparseMke2fsFile(t, "FESDATA3", tc.p3Bytes, tc.blockSize, src, tc.extraArgs...)
			bf, diskPath, p3Start, _ := buildSparseMBRDisk(t, tc.p3Bytes, tc.diskBytes, nil, p3Path)

			vol, plan, err := ext4.ExpandPartitionByLabel(bf, "FESDATA3")
			if err != nil {
				t.Fatalf("ExpandPartitionByLabel: %v", err)
			}
			if plan.Action != ext4part.ActionExpand {
				t.Fatalf("got action %q, want expand", plan.Action)
			}
			stats := vol.StatFS()
			if stats.TotalBytes <= uint64(tc.p3Bytes) || stats.FreeBytes == 0 {
				t.Fatalf("unexpected stats after expand: %+v", stats)
			}

			// Existing file must remain intact.
			gotSeed, err := vol.ReadFile("existing.bin")
			if err != nil || !bytes.Equal(gotSeed, seedData) {
				t.Fatalf("existing file mismatch after expand: err=%v len=%d", err, len(gotSeed))
			}

			// New file write + flush after expand must succeed and survive remount + e2fsck.
			ctx := context.Background()
			newData := bytes.Repeat([]byte("POST-EXPAND-WRITE-"), 2048)
			if err := vol.CreateFile(ctx, "post_expand.bin", newData); err != nil {
				t.Fatalf("CreateFile after expand: %v", err)
			}
			if err := vol.Flush(); err != nil {
				t.Fatalf("Flush after expand: %v", err)
			}

			ro, err := ext4.MountPartitionByLabel(bf, "FESDATA3", ext4.Options{})
			if err != nil {
				t.Fatalf("remount after expand: %v", err)
			}
			gotNew, err := ro.ReadFile("post_expand.bin")
			if err != nil || !bytes.Equal(gotNew, newData) {
				t.Fatalf("post-expand readback failed: err=%v len=%d", err, len(gotNew))
			}

			// Verify partition passes e2fsck -fn!
			verifyPartitionE2fsck(t, diskPath, p3Start, plan.TargetSectors)
		})
	}
}

func TestExpandPartitionByLabelCreateFromScratch(t *testing.T) {
	const diskBytes = int64(512) << 20
	bf, diskPath, _, _ := buildSparseMBRDisk(t, 0, diskBytes, nil, "")

	vol, plan, err := ext4.ExpandPartitionByLabel(bf, "FESDATA3")
	if err != nil {
		t.Fatalf("ExpandPartitionByLabel(create): %v", err)
	}
	if plan.Action != ext4part.ActionCreate || plan.PartitionIndex != 3 {
		t.Fatalf("got plan %+v, want create in slot 3", plan)
	}
	ctx := context.Background()
	if err := vol.MkdirAll(ctx, "core-library/test"); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	payload := []byte("created-on-tamago")
	if err := vol.CreateFile(ctx, "core-library/test/hello.txt", payload); err != nil {
		t.Fatalf("CreateFile: %v", err)
	}
	if err := vol.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	verifyPartitionE2fsck(t, diskPath, plan.StartLBA, plan.TargetSectors)

	// Calling again when full must return ErrNothingToExpand.
	if _, _, err := ext4.ExpandPartitionByLabel(bf, "FESDATA3"); !errors.Is(err, ext4.ErrNothingToExpand) {
		t.Fatalf("second expand got %v, want ErrNothingToExpand", err)
	}
}

func TestExpandPartitionByLabelRefusesDirtyJournalBeforeMBRWrite(t *testing.T) {
	p3Raw := makeExt4Image(t, "FESDATA3", 16, 4096, "")
	// Mark INCOMPAT_RECOVER (0x0004) in p3 superblock.
	incompat := binary.LittleEndian.Uint32(p3Raw[1024+0x60 : 1024+0x64])
	binary.LittleEndian.PutUint32(p3Raw[1024+0x60:1024+0x64], incompat|0x0004)

	bf, _, _, _ := buildSparseMBRDisk(t, 16<<20, 256<<20, p3Raw, "")
	var mbrBefore [512]byte
	if err := bf.ReadSectors(0, mbrBefore[:]); err != nil {
		t.Fatal(err)
	}

	_, _, err := ext4.ExpandPartitionByLabel(bf, "FESDATA3")
	if !errors.Is(err, ext4.ErrNeedsRecovery) {
		t.Fatalf("got err=%v, want ErrNeedsRecovery", err)
	}
	var mbrAfter [512]byte
	if err := bf.ReadSectors(0, mbrAfter[:]); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mbrBefore[:], mbrAfter[:]) {
		t.Fatal("dirty journal refusal still mutated MBR")
	}
}

func TestExpandPartitionRetryAfterIncompleteMBRGrow(t *testing.T) {
	p3Raw := makeExt4Image(t, "FESDATA3", 64, 4096, "")
	bf, diskPath, p3Start, _ := buildSparseMBRDisk(t, 64<<20, 256<<20, p3Raw, "")

	// Simulate an interrupted expansion whose MBR slot 3 already grew to 256 MiB
	// while the ext4 superblock inside p3 remained at 64 MiB.
	mbr := make([]byte, 512)
	if err := bf.ReadSectors(0, mbr); err != nil {
		t.Fatal(err)
	}
	fullSectors := uint64((256<<20)/512) - p3Start
	binary.LittleEndian.PutUint32(mbr[478+12:478+16], uint32(fullSectors))
	if err := bf.WriteSectors(0, mbr); err != nil {
		t.Fatal(err)
	}

	vol, plan, err := ext4.ExpandPartitionByLabel(bf, "FESDATA3")
	if err != nil {
		t.Fatalf("ExpandPartitionByLabel retry failed: %v", err)
	}
	if plan.Action != ext4part.ActionExpand || plan.TargetSectors != fullSectors {
		t.Fatalf("unexpected retry plan: %+v", plan)
	}
	if err := vol.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	verifyPartitionE2fsck(t, diskPath, p3Start, plan.TargetSectors)
}

func TestCreatePartitionByLabel(t *testing.T) {
	t.Run("creates partition and preserves p1/p2", func(t *testing.T) {
		const diskBytes = int64(512) << 20
		bf, diskPath, _, _ := buildSparseMBRDisk(t, 0, diskBytes, nil, "")

		// Seed p1 and p2 sectors so we can verify they are untouched.
		p1Seed := bytes.Repeat([]byte("P1"), 256)
		p2Seed := bytes.Repeat([]byte("P2"), 256)
		if err := bf.WriteSectors(2048, p1Seed); err != nil {
			t.Fatal(err)
		}
		if err := bf.WriteSectors(2048+4096, p2Seed); err != nil {
			t.Fatal(err)
		}
		var mbrBefore [512]byte
		if err := bf.ReadSectors(0, mbrBefore[:]); err != nil {
			t.Fatal(err)
		}

		vol, plan, err := ext4.CreatePartitionByLabel(bf, "FESDATA3")
		if err != nil {
			t.Fatalf("CreatePartitionByLabel: %v", err)
		}
		if plan.Action != ext4part.ActionCreate || plan.PartitionIndex != 3 {
			t.Fatalf("got plan %+v, want create in slot 3", plan)
		}
		ctx := context.Background()
		if err := vol.CreateFile(ctx, "hello.txt", []byte("first-boot")); err != nil {
			t.Fatalf("CreateFile: %v", err)
		}
		if err := vol.Flush(); err != nil {
			t.Fatalf("Flush: %v", err)
		}
		verifyPartitionE2fsck(t, diskPath, plan.StartLBA, plan.TargetSectors)

		var mbrAfter [512]byte
		if err := bf.ReadSectors(0, mbrAfter[:]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(mbrBefore[:478], mbrAfter[:478]) || !bytes.Equal(mbrBefore[494:], mbrAfter[494:]) {
			t.Fatal("CreatePartitionByLabel modified MBR bytes outside slot 3")
		}
		p1After := make([]byte, 512)
		p2After := make([]byte, 512)
		if err := bf.ReadSectors(2048, p1After); err != nil {
			t.Fatal(err)
		}
		if err := bf.ReadSectors(2048+4096, p2After); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(p1Seed, p1After) || !bytes.Equal(p2Seed, p2After) {
			t.Fatal("CreatePartitionByLabel modified p1 or p2 contents")
		}

		// Calling again must return ErrNothingToExpand without mutating MBR.
		if _, _, err := ext4.CreatePartitionByLabel(bf, "FESDATA3"); !errors.Is(err, ext4.ErrNothingToExpand) {
			t.Fatalf("second create got %v, want ErrNothingToExpand", err)
		}
		var mbrSecond [512]byte
		if err := bf.ReadSectors(0, mbrSecond[:]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(mbrAfter[:], mbrSecond[:]) {
			t.Fatal("second CreatePartitionByLabel call mutated MBR")
		}
	})

	t.Run("refuses to resize existing smaller partition", func(t *testing.T) {
		p3Raw := makeExt4Image(t, "FESDATA3", 64, 4096, "")
		bf, _, _, _ := buildSparseMBRDisk(t, 64<<20, 256<<20, p3Raw, "")
		var mbrBefore [512]byte
		if err := bf.ReadSectors(0, mbrBefore[:]); err != nil {
			t.Fatal(err)
		}

		if _, _, err := ext4.CreatePartitionByLabel(bf, "FESDATA3"); !errors.Is(err, ext4.ErrNothingToExpand) {
			t.Fatalf("got err=%v, want ErrNothingToExpand", err)
		}
		var mbrAfter [512]byte
		if err := bf.ReadSectors(0, mbrAfter[:]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(mbrBefore[:], mbrAfter[:]) {
			t.Fatal("CreatePartitionByLabel mutated MBR when existing p3 was smaller than disk")
		}
	})

	t.Run("returns ErrNothingToExpand when no trailing free space", func(t *testing.T) {
		// p1 ends at sector 6144, p2 ends at sector 10240 (5 MiB total disk).
		const diskBytes = int64(10240) * block.SectorSize
		bf, _, _, _ := buildSparseMBRDisk(t, 0, diskBytes, nil, "")
		var mbrBefore [512]byte
		if err := bf.ReadSectors(0, mbrBefore[:]); err != nil {
			t.Fatal(err)
		}

		if _, _, err := ext4.CreatePartitionByLabel(bf, "FESDATA3"); !errors.Is(err, ext4.ErrNothingToExpand) {
			t.Fatalf("got err=%v, want ErrNothingToExpand", err)
		}
		var mbrAfter [512]byte
		if err := bf.ReadSectors(0, mbrAfter[:]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(mbrBefore[:], mbrAfter[:]) {
			t.Fatal("CreatePartitionByLabel mutated MBR when disk had no trailing space")
		}
	})
}
