// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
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

func TestStoreReadDataDirHashAndFingerprint(t *testing.T) {
	ctx := context.Background()
	tape := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	wantTapeSum := sha256.Sum256(tape)
	ataDisk := make([]byte, MinAtaDiskBytes)
	copy(ataDisk[:16], "ATA-DISK-HEADER!")
	ataDisk[len(ataDisk)-1] = 0x5a

	files := fstest.MapFS{
		"fesdata3/games/zx81/3D_Maze.p":    &fstest.MapFile{Data: tape},
		"fesdata3/games/zx81/subdir/a.bin": &fstest.MapFile{Data: []byte("nested")},
		"fesdata3/disk-images/freedos.img": &fstest.MapFile{Data: ataDisk},
	}
	l := lease()
	store, err := New(files, l)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	entries, err := store.ReadDataDir(ctx, "fesdata3/games/zx81")
	if err != nil {
		t.Fatalf("ReadDataDir: %v", err)
	}
	if len(entries) != 2 || entries[0].Name() != "3D_Maze.p" || entries[1].Name() != "subdir" || !entries[1].IsDir() {
		t.Fatalf("unexpected ReadDataDir entries: %+v", entries)
	}
	if _, err := store.ReadDataDir(ctx, "../bad"); !errors.Is(err, ErrState) {
		t.Fatalf("ReadDataDir invalid path = %v, want ErrState", err)
	}

	gotHash, gotSize, err := store.HashDataFile(ctx, "fesdata3/games/zx81/3D_Maze.p", 1024)
	if err != nil || gotSize != int64(len(tape)) || gotHash != hex.EncodeToString(wantTapeSum[:]) {
		t.Fatalf("HashDataFile = (%q, %d, %v)", gotHash, gotSize, err)
	}
	if _, _, err := store.HashDataFile(ctx, "fesdata3/games/zx81/3D_Maze.p", 4); !errors.Is(err, ErrState) {
		t.Fatalf("HashDataFile over cap = %v, want ErrState", err)
	}

	fp1, size1, err := store.FingerprintDataFile(ctx, "fesdata3/disk-images/freedos.img", 64<<10)
	if err != nil || size1 != MinAtaDiskBytes || len(fp1) != 64 {
		t.Fatalf("FingerprintDataFile = (%q, %d, %v)", fp1, size1, err)
	}
	// Modifying bytes past the prefix changes full hash, while header + prefix keep fingerprint deterministic.
	fp2, size2, err := store.FingerprintDataFile(ctx, "fesdata3/disk-images/freedos.img", 64<<10)
	if err != nil || size2 != size1 || fp2 != fp1 {
		t.Fatalf("FingerprintDataFile not deterministic: %q vs %q err=%v", fp1, fp2, err)
	}
	// Changing a byte in the prefix changes the fingerprint.
	ataCopy := bytes.Clone(ataDisk)
	ataCopy[0] ^= 0xff
	files["fesdata3/disk-images/freedos.img"] = &fstest.MapFile{Data: ataCopy}
	fp3, _, err := store.FingerprintDataFile(ctx, "fesdata3/disk-images/freedos.img", 64<<10)
	if err != nil || fp3 == fp1 {
		t.Fatalf("expected changed prefix byte to alter fingerprint: %q vs %q err=%v", fp3, fp1, err)
	}

	l.mu.Lock()
	l.r.Generation++
	l.mu.Unlock()
	if _, err := store.ReadDataDir(ctx, "fesdata3/games/zx81"); !errors.Is(err, ErrRetired) {
		t.Fatalf("ReadDataDir after lease change = %v, want ErrRetired", err)
	}
}
