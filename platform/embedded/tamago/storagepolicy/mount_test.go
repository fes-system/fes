// SPDX-License-Identifier: GPL-3.0-or-later

package storagepolicy

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"testing"
	"testing/fstest"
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
