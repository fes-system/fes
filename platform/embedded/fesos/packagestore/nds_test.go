// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
)

func TestNDSSmallCardStagingAndBackupPersistence(t *testing.T) {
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

	// Stage a 4 KiB BIOS-sized image (smaller than 1 MiB disk floor).
	bios := bytes.Repeat([]byte{0x42}, 4096)
	sum := sha256.Sum256(bios)
	sha := hex.EncodeToString(sum[:])
	st, err := store.StageDiskImage(ctx, sha, int64(len(bios)), bytes.NewReader(bios))
	if err != nil || !st.Staged || st.Size != 4096 {
		t.Fatalf("StageDiskImage(4K) = (%+v, %v)", st, err)
	}
	probe, err := store.ProbeDiskImage(ctx, sha)
	if err != nil || !probe.Staged || probe.Size != 4096 {
		t.Fatalf("ProbeDiskImage(4K) = (%+v, %v)", probe, err)
	}

	// Missing backup returns (nil, nil).
	got, err := store.LoadNDSBackup(ctx, "mkds", sha, 512)
	if err != nil || got != nil {
		t.Fatalf("LoadNDSBackup(missing) = (%v, %v)", got, err)
	}

	// Round-trip save/load.
	save := bytes.Repeat([]byte{0xAB}, 512)
	if err := store.SaveNDSBackup(ctx, "mkds", sha, save); err != nil {
		t.Fatalf("SaveNDSBackup: %v", err)
	}
	got, err = store.LoadNDSBackup(ctx, "mkds", sha, 512)
	if err != nil || !bytes.Equal(got, save) {
		t.Fatalf("LoadNDSBackup mismatch: err=%v len=%d", err, len(got))
	}

	// Capacity mismatch returns ErrCorruptData.
	if _, err := store.LoadNDSBackup(ctx, "mkds", sha, 8192); !errors.Is(err, ErrCorruptData) {
		t.Fatalf("LoadNDSBackup(wrong cap) = %v want ErrCorruptData", err)
	}
}
