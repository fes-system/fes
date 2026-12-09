// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestStoreReadDataFileAndStatDataFile(t *testing.T) {
	ctx := context.Background()
	imgBytes := make([]byte, MinAtaDiskBytes)
	copy(imgBytes[len(imgBytes)-8:], "89ABCDEF")
	imgDigest := sha256.Sum256(imgBytes)

	files := fstest.MapFS{
		"fesdata3/core-library/selections.json": &fstest.MapFile{Data: []byte(`{"version":1,"selections":[]}`)},
		"fesdata3/disks/dos.vhd":                &fstest.MapFile{Data: imgBytes},
	}
	l := lease()
	store, err := New(files, l)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	raw, err := store.ReadDataFile(ctx, "fesdata3/core-library/selections.json", 64<<10)
	if err != nil || string(raw) != `{"version":1,"selections":[]}` {
		t.Fatalf("ReadDataFile = %q err=%v", string(raw), err)
	}
	if _, err := store.ReadDataFile(ctx, "fesdata3/core-library/selections.json", 8); !errors.Is(err, ErrState) {
		t.Fatalf("ReadDataFile over maxBytes = %v, want ErrState", err)
	}
	info, err := store.StatDataFile(ctx, "fesdata3/disks/dos.vhd")
	if err != nil || info.Size() != int64(len(imgBytes)) {
		t.Fatalf("StatDataFile = %v err=%v", info, err)
	}
	if _, err := store.StatDataFile(ctx, "fesdata3/missing.bin"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing StatDataFile = %v, want fs.ErrNotExist", err)
	}

	// OpenBaseImage also works over fesdata3/* paths under active lease.
	baseImg, closer, err := store.OpenBaseImage(ctx, TapeRequest{
		Path:   "fesdata3/disks/dos.vhd",
		Size:   int64(len(imgBytes)),
		SHA256: hex.EncodeToString(imgDigest[:]),
		Format: AtaDiskFormat,
	})
	if err != nil {
		t.Fatalf("OpenBaseImage over fesdata3: %v", err)
	}
	buf := make([]byte, 8)
	if n, err := baseImg.ReadAt(buf, int64(len(imgBytes)-8)); err != nil || n != 8 || string(buf) != "89ABCDEF" {
		t.Fatalf("OpenBaseImage ReadAt = %q n=%d err=%v", string(buf), n, err)
	}
	_ = closer.Close()

	// Lease transition retires subsequent ReadDataFile calls.
	l.mu.Lock()
	l.r.Generation++
	l.mu.Unlock()
	if _, err := store.ReadDataFile(ctx, "fesdata3/core-library/selections.json", 64<<10); !errors.Is(err, ErrRetired) {
		t.Fatalf("ReadDataFile after lease change = %v, want ErrRetired", err)
	}
}
