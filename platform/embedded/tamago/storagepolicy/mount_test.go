// SPDX-License-Identifier: GPL-3.0-or-later

package storagepolicy

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
)

func TestVolumeAttachReadOnlyMountAndRemount(t *testing.T) {
	ctx := context.Background()
	card := newSyntheticFATCard(0x78, 131072, 2048, 66600, 0x0c, false)
	prep, err := MountAppliance(ctx, card, AppliancePolicy{AllowAdditionalPartitions: true})
	if err != nil {
		t.Fatalf("prep MountAppliance: %v", err)
	}
	if err := prep.MkdirAll(ctx, "FES"); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"u-boot.itb":     []byte("selector"),
		"FES/UPLOAD.BIN": []byte("tamago"),
	} {
		if err := prep.CreateFile(ctx, name, data); err != nil {
			t.Fatal(err)
		}
	}
	vol, err := MountAppliance(ctx, card, DualBootAppliancePolicy())
	if err != nil {
		t.Fatalf("MountAppliance: %v", err)
	}

	subFS := fstest.MapFS{
		"core-library/selections.json": &fstest.MapFile{Data: []byte(`{"version":1,"selections":[]}`)},
		"roms/nes/game.nes":            &fstest.MapFile{Data: []byte("NES-ROM-DATA")},
	}
	if err := vol.AttachReadOnlyMount("FESDATA3", subFS); err == nil {
		t.Fatal("expected uppercase mount prefix to be rejected")
	}
	if err := vol.AttachReadOnlyMount("fesdata3", subFS); err != nil {
		t.Fatalf("AttachReadOnlyMount: %v", err)
	}
	if err := vol.AttachReadOnlyMount("fesdata3", subFS); err == nil {
		t.Fatal("expected duplicate mount prefix to be rejected")
	}

	got, err := fs.ReadFile(vol, "fesdata3/roms/nes/game.nes")
	if err != nil || string(got) != "NES-ROM-DATA" {
		t.Fatalf("ReadFile secondary mount = %q err=%v", string(got), err)
	}
	f, err := vol.Open("fesdata3/roms/nes/game.nes")
	if err != nil {
		t.Fatalf("Open secondary mount: %v", err)
	}
	ra, ok := f.(io.ReaderAt)
	if !ok {
		t.Fatal("expected io.ReaderAt passthrough from secondary mount")
	}
	buf := make([]byte, 4)
	if n, err := ra.ReadAt(buf, 4); err != nil || n != 4 || string(buf) != "ROM-" {
		t.Fatalf("ReadAt = %q n=%d err=%v", string(buf), n, err)
	}
	_ = f.Close()

	// Root ReadDir includes synthetic fesdata3 entry.
	rootEntries, err := vol.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir root: %v", err)
	}
	foundMount := false
	for _, entry := range rootEntries {
		if entry.Name() == "fesdata3" && entry.IsDir() {
			foundMount = true
			break
		}
	}
	if !foundMount {
		t.Fatalf("expected fesdata3 in root ReadDir, got %+v", rootEntries)
	}
	info, err := vol.Stat("fesdata3")
	if err != nil || !info.IsDir() || info.Name() != "fesdata3" {
		t.Fatalf("Stat(fesdata3) = %+v err=%v", info, err)
	}

	// All write paths into attached read-only mount fail closed with ErrWriteProtected.
	for name, op := range map[string]error{
		"CreateFile":  vol.CreateFile(ctx, "fesdata3/new.txt", []byte("x")),
		"WriteFile":   vol.WriteFile("fesdata3/roms/nes/game.nes", []byte("x")),
		"ReplaceFile": vol.ReplaceFile(ctx, "FESDATA3/core-library/selections.json", []byte("{}")),
		"RemoveFile":  vol.RemoveFile(ctx, "fesdata3/roms/nes/game.nes"),
		"Mkdir":       vol.Mkdir(ctx, "fesdata3/newdir"),
		"RenameOut":   vol.Rename(ctx, "fesdata3/roms/nes/game.nes", "FES/game.nes"),
	} {
		if !errors.Is(op, ErrWriteProtected) {
			t.Fatalf("%s on read-only mount returned err=%v, want ErrWriteProtected", name, op)
		}
	}

	// FAT32 root remains writable outside protected paths/prefixes.
	if err := vol.CreateFile(ctx, "FES/PREFS.JSON", []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("CreateFile on FAT32 failed: %v", err)
	}

	// Remount preserves attached read-only mounts.
	remounted, err := vol.Remount(ctx)
	if err != nil {
		t.Fatalf("Remount: %v", err)
	}
	gotAfter, err := fs.ReadFile(remounted, "fesdata3/core-library/selections.json")
	if err != nil || string(gotAfter) != `{"version":1,"selections":[]}` {
		t.Fatalf("ReadFile after Remount = %q err=%v", string(gotAfter), err)
	}
}

func findStorageTool(name string) string {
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

func TestVolumeAttachWritableExt4MountAndRemount(t *testing.T) {
	mke2fs := findStorageTool("mke2fs")
	if mke2fs == "" {
		t.Skip("mke2fs not installed")
	}

	ctx := context.Background()
	const (
		totalSectors = 131072
		fatStart     = 2048
		fatCount     = 66600
		p3Start      = uint64(70000)
		p3SizeBytes  = 16 << 20
		p3Count      = uint64(p3SizeBytes / block.SectorSize)
	)
	card := newSyntheticFATCard(0x79, totalSectors, fatStart, fatCount, 0x0c, false)

	// Format a real DE25-style ext4 partition image and place it into MBR partition 3.
	ext4Src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ext4Src, "core-library"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ext4Src, "core-library", "selections.json"), []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p3Path := filepath.Join(t.TempDir(), "p3.ext4")
	f, err := os.OpenFile(p3Path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(p3SizeBytes); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if out, err := exec.Command(mke2fs, "-t", "ext4", "-F", "-m", "0", "-b", "4096", "-L", "FESDATA3", "-d", ext4Src, p3Path).CombinedOutput(); err != nil {
		t.Fatalf("mke2fs failed: %v\n%s", err, string(out))
	}
	p3Raw, err := os.ReadFile(p3Path)
	if err != nil {
		t.Fatal(err)
	}

	mbr := card.data[0]
	row3 := mbr[446+32 : 462+32]
	row3[4] = 0x83
	binary.LittleEndian.PutUint32(row3[8:], uint32(p3Start))
	binary.LittleEndian.PutUint32(row3[12:], uint32(p3Count))
	card.data[0] = mbr
	if err := card.WriteSectors(p3Start, p3Raw); err != nil {
		t.Fatal(err)
	}

	prep, err := MountAppliance(ctx, card, AppliancePolicy{AllowAdditionalPartitions: true})
	if err != nil {
		t.Fatalf("prep MountAppliance: %v", err)
	}
	if err := prep.MkdirAll(ctx, "FES"); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"u-boot.itb":     []byte("selector"),
		"FES/UPLOAD.BIN": []byte("tamago"),
	} {
		if err := prep.CreateFile(ctx, name, data); err != nil {
			t.Fatal(err)
		}
	}

	vol, err := MountAppliance(ctx, card, DualBootAppliancePolicy())
	if err != nil {
		t.Fatalf("MountAppliance: %v", err)
	}

	// Read-only ext4 volume must be rejected by AttachWritableMount.
	roExt4, err := ext4.MountPartitionByLabel(card, "FESDATA3", ext4.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := vol.AttachWritableMount("fesdata3", roExt4); !errors.Is(err, block.ErrReadOnly) {
		t.Fatalf("AttachWritableMount(read-only ext4) = %v, want block.ErrReadOnly", err)
	}

	rwExt4, err := ext4.MountPartitionByLabel(card, "FESDATA3", ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := vol.AttachWritableMount("fesdata3", rwExt4); err != nil {
		t.Fatalf("AttachWritableMount: %v", err)
	}
	if err := vol.AttachReadOnlyMount("fesdata3", roExt4); err == nil {
		t.Fatal("expected duplicate mount prefix to fail")
	}
	fixedNow := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	vol.SetClock(func() time.Time { return fixedNow })

	// Writes inside fesdata3/... route to ext4.
	if err := vol.MkdirAll(ctx, "fesdata3/saves/nes"); err != nil {
		t.Fatalf("MkdirAll on writable ext4 mount: %v", err)
	}
	if err := vol.CreateFile(ctx, "fesdata3/saves/nes/slot1.sav", []byte("SRAM-V1")); err != nil {
		t.Fatalf("CreateFile on writable ext4 mount: %v", err)
	}
	if err := vol.ReplaceFile(ctx, "fesdata3/core-library/selections.json", []byte(`{"version":1,"updated":true}`)); err != nil {
		t.Fatalf("ReplaceFile on writable ext4 mount: %v", err)
	}
	if err := vol.WriteFile("fesdata3/saves/nes/notes.txt", []byte("note-v1")); err != nil {
		t.Fatalf("WriteFile on writable ext4 mount: %v", err)
	}
	if err := vol.Rename(ctx, "fesdata3/saves/nes/notes.txt", "fesdata3/saves/notes-moved.txt"); err != nil {
		t.Fatalf("Rename within writable ext4 mount: %v", err)
	}
	if err := vol.Mkdir(ctx, "fesdata3/tempdir"); err != nil {
		t.Fatal(err)
	}
	if err := vol.RemoveDir(ctx, "fesdata3/tempdir"); err != nil {
		t.Fatalf("RemoveDir on writable ext4 mount: %v", err)
	}
	if err := vol.CreateFile(ctx, "fesdata3/saves/drop.bin", []byte("drop")); err != nil {
		t.Fatal(err)
	}
	if err := vol.RemoveFile(ctx, "fesdata3/saves/drop.bin"); err != nil {
		t.Fatalf("RemoveFile on writable ext4 mount: %v", err)
	}

	// Guards: cannot overwrite/delete mount root, wrong-case prefix, or cross-FS rename.
	for label, opErr := range map[string]error{
		"RemoveDir root":    vol.RemoveDir(ctx, "fesdata3"),
		"CreateFile root":   vol.CreateFile(ctx, "fesdata3", []byte("x")),
		"Mkdir root":        vol.Mkdir(ctx, "fesdata3"),
		"Upper CreateFile":  vol.CreateFile(ctx, "FESDATA3/leak.txt", []byte("x")),
		"Upper MkdirAll":    vol.MkdirAll(ctx, "FESDATA3/leak"),
		"Upper ReplaceFile": vol.ReplaceFile(ctx, "FESDATA3/core-library/selections.json", []byte("{}")),
	} {
		if !errors.Is(opErr, ErrWriteProtected) {
			t.Fatalf("%s returned %v, want ErrWriteProtected", label, opErr)
		}
	}
	if err := vol.Rename(ctx, "fesdata3/saves/notes-moved.txt", "FES/notes.txt"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("cross-FS rename returned %v, want fs.ErrInvalid", err)
	}
	// Streaming write & FreeBytes queries on writable ext4 mount and FAT32 root.
	if freeExt4, ok := vol.FreeBytes(ctx, "fesdata3/saves/stream.bin"); !ok || freeExt4 == 0 {
		t.Fatalf("FreeBytes(ext4) = %d, %t; want non-zero true", freeExt4, ok)
	}
	if freeFAT, ok := vol.FreeBytes(ctx, "FES/stream.bin"); !ok || freeFAT == 0 {
		t.Fatalf("FreeBytes(FAT) = %d, %t; want non-zero true", freeFAT, ok)
	}
	if _, err := vol.OpenWriteStream(ctx, "fogcast/blocked.bin"); !errors.Is(err, ErrWriteProtected) {
		t.Fatalf("OpenWriteStream(fogcast) = %v, want ErrWriteProtected", err)
	}
	if _, err := vol.OpenWriteStream(ctx, "FES/fat-unsupported.bin"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("OpenWriteStream(FAT) = %v, want errors.ErrUnsupported", err)
	}
	sw, err := vol.OpenWriteStream(ctx, "fesdata3/saves/stream.bin")
	if err != nil {
		t.Fatalf("OpenWriteStream(ext4): %v", err)
	}
	partA := make([]byte, 64<<10)
	partB := make([]byte, 32<<10)
	for i := range partA {
		partA[i] = byte(i ^ 0x5a)
	}
	for i := range partB {
		partB[i] = byte(i ^ 0xa5)
	}
	if n, err := sw.Write(partA); err != nil || n != len(partA) {
		t.Fatalf("stream Write(partA) = (%d, %v)", n, err)
	}
	if n, err := sw.Write(partB); err != nil || n != len(partB) {
		t.Fatalf("stream Write(partB) = (%d, %v)", n, err)
	}
	if err := sw.Sync(); err != nil {
		t.Fatalf("stream Sync: %v", err)
	}
	if err := sw.Close(); err != nil {
		t.Fatalf("stream Close: %v", err)
	}
	gotStream, err := fs.ReadFile(vol, "fesdata3/saves/stream.bin")
	if err != nil || len(gotStream) != len(partA)+len(partB) {
		t.Fatalf("ReadFile stream.bin = len %d err=%v", len(gotStream), err)
	}
	if err := vol.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// Remount preserves writable mount and reads updated ext4 state.
	remounted, err := vol.Remount(ctx)
	if err != nil {
		t.Fatalf("Remount: %v", err)
	}
	gotSel, err := fs.ReadFile(remounted, "fesdata3/core-library/selections.json")
	if err != nil || string(gotSel) != `{"version":1,"updated":true}` {
		t.Fatalf("ReadFile after Remount = %q err=%v", string(gotSel), err)
	}
	if err := remounted.WriteFile("fesdata3/saves/notes-moved.txt", []byte("after-remount")); err != nil {
		t.Fatalf("WriteFile after Remount failed: %v", err)
	}
	if gotNote, err := fs.ReadFile(remounted, "fesdata3/saves/notes-moved.txt"); err != nil || string(gotNote) != "after-remount" {
		t.Fatalf("notes-moved.txt = %q err=%v", string(gotNote), err)
	}

	// Verify FAT32 root did NOT receive leaked FESDATA3 directory, and e2fsck -fn passes.
	if _, err := fs.Stat(vol.Volume, "FESDATA3"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected no FESDATA3 on FAT32 root, got err=%v", err)
	}
	if e2fsck := findStorageTool("e2fsck"); e2fsck != "" {
		outRaw := make([]byte, p3SizeBytes)
		if err := card.ReadSectors(p3Start, outRaw); err != nil {
			t.Fatal(err)
		}
		checkPath := filepath.Join(t.TempDir(), "p3-after.ext4")
		if err := os.WriteFile(checkPath, outRaw, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(e2fsck, "-fn", checkPath).CombinedOutput(); err != nil {
			t.Fatalf("e2fsck -fn failed: %v\n%s", err, string(out))
		}
	}
}

func TestRefreshMBRAndReplaceWritableMount(t *testing.T) {
	mke2fs := findStorageTool("mke2fs")
	if mke2fs == "" {
		t.Skip("mke2fs not installed")
	}
	ctx := context.Background()
	const (
		totalSectors = 160000
		fatStart     = 2048
		fatCount     = 66600
		p3Start      = uint64(70000)
		p3Count      = uint64(32768) // 16 MiB initially, leaving trailing space
	)
	card := newSyntheticFATCard(0x7a, totalSectors, fatStart, fatCount, 0x0c, false)

	p3Path := filepath.Join(t.TempDir(), "p3.ext4")
	f, err := os.OpenFile(p3Path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(int64(p3Count) * block.SectorSize); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if out, err := exec.Command(mke2fs, "-t", "ext4", "-F", "-m", "0", "-b", "4096", "-L", "FESDATA3", p3Path).CombinedOutput(); err != nil {
		t.Fatalf("mke2fs: %v\n%s", err, string(out))
	}
	p3Raw, err := os.ReadFile(p3Path)
	if err != nil {
		t.Fatal(err)
	}
	mbr := card.data[0]
	row3 := mbr[446+32 : 462+32]
	row3[4] = 0x83
	binary.LittleEndian.PutUint32(row3[8:], uint32(p3Start))
	binary.LittleEndian.PutUint32(row3[12:], uint32(p3Count))
	card.data[0] = mbr
	if err := card.WriteSectors(p3Start, p3Raw); err != nil {
		t.Fatal(err)
	}

	vol, err := MountAppliance(ctx, card, AppliancePolicy{AllowAdditionalPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	rwExt4, err := ext4.MountPartitionByLabel(card, "FESDATA3", ext4.Options{Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := vol.AttachWritableMount("fesdata3", rwExt4); err != nil {
		t.Fatal(err)
	}

	// Simulate MBR p3 expansion and verify Check fails until RefreshMBR is called.
	binary.LittleEndian.PutUint32(mbr[478+12:478+16], uint32(p3Count)+16384)
	card.data[0] = mbr
	if err := vol.Check(ctx); err == nil {
		t.Fatal("expected Check to fail before RefreshMBR")
	}
	if err := vol.RefreshMBR(ctx); err != nil {
		t.Fatalf("RefreshMBR: %v", err)
	}
	if err := vol.Check(ctx); err != nil {
		t.Fatalf("Check after RefreshMBR: %v", err)
	}
	if err := vol.ReplaceWritableMount("fesdata3", rwExt4); err != nil {
		t.Fatalf("ReplaceWritableMount: %v", err)
	}
}
