// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/model3loader"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
)

func TestModel3PersistenceAndOpenStagedDiskImage(t *testing.T) {
	ctx := context.Background()
	fsys := newWritableMemFS(64 << 20)
	lease := &uploadTestLease{r: sdcontrol.Receipt{Owner: 11, Generation: 2, Active: true, Prepared: true}}
	store, err := New(fsys, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLibraryDataRoots(FESData3CoreDataRoot, FESData3MediaDataRoot, FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}

	// Absent persistence returns (nil, nil).
	if p, err := store.LoadModel3Persistence(ctx, "vf3"); err != nil || p != nil {
		t.Fatalf("absent persistence = (%v, %v), want (nil, nil)", p, err)
	}

	// Save & reload Backup RAM + EEPROM.
	want := &model3loader.Persistence{HasBackupRAM: true, HasEEPROM: true}
	want.BackupRAM[0] = 0x42
	want.BackupRAM[len(want.BackupRAM)-1] = 0x99
	want.EEPROM[0] = 0x1122
	want.EEPROM[63] = 0xEEFF
	if err := store.SaveModel3Persistence(ctx, "vf3", want); err != nil {
		t.Fatalf("SaveModel3Persistence: %v", err)
	}
	got, err := store.LoadModel3Persistence(ctx, "vf3")
	if err != nil || got == nil || !got.HasBackupRAM || !got.HasEEPROM {
		t.Fatalf("LoadModel3Persistence = (%v, %v)", got != nil, err)
	}
	if got.BackupRAM != want.BackupRAM || got.EEPROM != want.EEPROM {
		t.Fatal("Model 3 persistence round-trip mismatch")
	}

	// Stage image and verify OpenStagedDiskImage retains it against removal while open.
	img := bytes.Repeat([]byte{0xAB}, 4096)
	sum := sha256.Sum256(img)
	sha := hex.EncodeToString(sum[:])
	if _, err := store.StageDiskImage(ctx, sha, int64(len(img)), bytes.NewReader(img)); err != nil {
		t.Fatalf("StageDiskImage: %v", err)
	}
	ra, sz, closer, err := store.OpenStagedDiskImage(ctx, sha)
	if err != nil || sz != int64(len(img)) {
		t.Fatalf("OpenStagedDiskImage = (%d, %v)", sz, err)
	}
	if err := store.RemoveStagedDiskImage(ctx, sha); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy removing open staged image, got %v", err)
	}
	buf := make([]byte, 16)
	if _, err := ra.ReadAt(buf, 100); err != nil || !bytes.Equal(buf, img[100:116]) {
		t.Fatalf("ReadAt mismatch: err=%v", err)
	}
	if err := closer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := store.RemoveStagedDiskImage(ctx, sha); err != nil {
		t.Fatalf("RemoveStagedDiskImage after Close: %v", err)
	}
}
