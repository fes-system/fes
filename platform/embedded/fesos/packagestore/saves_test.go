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

	"github.com/fes-system/fes/platform/de25runtime/atapaged"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
)

type rwSaveFS struct {
	fstest.MapFS
	failReplace error
}

func (r *rwSaveFS) MkdirAll(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.MapFS[name] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
	return nil
}

func (r *rwSaveFS) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if r.failReplace != nil {
		return r.failReplace
	}
	r.MapFS[name] = &fstest.MapFile{Data: bytes.Clone(data), Mode: 0o644}
	return nil
}

func sumHex(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func TestDE25MediaFormatsAndMultiUnitRetention(t *testing.T) {
	body, request, _ := basic(t)
	floppy0 := bytes.Repeat([]byte{0x55}, 737280) // Atari ST 720 KiB floppy
	ataDisk := make([]byte, int(cg.FesDe25AtaPagedMinBytes))
	ataDisk[512] = 0x42
	ataDisk[len(ataDisk)-1] = 0x99

	request.Tape = TapeRequest{
		Path:   "GAMES/BOOT.ST",
		Format: AtariStFloppyFormat,
		SHA256: sumHex(floppy0),
		Size:   int64(len(floppy0)),
	}
	request.Disk = TapeRequest{
		Path:   "GAMES/HD0.IMG",
		Format: AtaDiskFormat,
		SHA256: sumHex(ataDisk),
		Size:   int64(len(ataDisk)),
	}

	files := fstest.MapFS{
		request.Path:      &fstest.MapFile{Data: body},
		request.Tape.Path: &fstest.MapFile{Data: floppy0},
		request.Disk.Path: &fstest.MapFile{Data: ataDisk},
	}
	l := lease()
	s, _ := open(t, files, l)
	if err := s.EnableCache(16 << 20); err != nil {
		t.Fatal(err)
	}

	sel, err := s.Retain(context.Background(), request)
	if err != nil {
		t.Fatalf("Retain failed: %v", err)
	}
	if sel.TapeFormat() != AtariStFloppyFormat || !bytes.Equal(sel.Tape(), floppy0) {
		t.Fatalf("unit 0 floppy mismatch")
	}
	if sel.DiskFormat() != AtaDiskFormat || sel.DiskRequest() != request.Disk || sel.Disk() != nil {
		t.Fatalf("ATA disk should be metadata-validated without reading full image into Selection")
	}

	// Verify OpenBaseImage demand-reads sector 1 and final byte under active lease.
	img, closer, err := s.OpenBaseImage(context.Background(), sel.DiskRequest())
	if err != nil {
		t.Fatalf("OpenBaseImage failed: %v", err)
	}
	buf := make([]byte, 512)
	if _, err := img.ReadAt(buf, 512); err != nil || buf[0] != 0x42 {
		t.Fatalf("ReadAt failed: err=%v buf[0]=0x%x", err, buf[0])
	}
	if closer.Close() != nil {
		t.Fatalf("close failed")
	}

	// Second retain hits cache with matching Disk metadata.
	sel2, err := s.Retain(context.Background(), request)
	if err != nil || sel2.DiskRequest() != request.Disk {
		t.Fatalf("cached Retain failed: %v", err)
	}
}

func TestSaveMediaWordsAndATADeltaStore(t *testing.T) {
	fsys := &rwSaveFS{MapFS: fstest.MapFS{}}
	l := lease()
	s, err := New(fsys, l)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	media := []byte{1, 2, 3, 4, 5, 6}
	if err := s.SaveMedia(ctx, "GAME_01", media); err != nil {
		t.Fatalf("SaveMedia failed: %v", err)
	}
	gotMedia, ok, err := s.LoadSavedMedia(ctx, "GAME_01", 1024)
	if err != nil || !ok || !bytes.Equal(gotMedia, media) {
		t.Fatalf("LoadSavedMedia mismatch: ok=%v err=%v", ok, err)
	}

	words := []uint16{0x1234, 0xabcd, 0x00ff}
	if err := s.SaveMachineWords(ctx, "PCXT-NVRAM", words); err != nil {
		t.Fatalf("SaveMachineWords failed: %v", err)
	}
	gotWords, ok, err := s.LoadMachineWords(ctx, "PCXT-NVRAM", 3)
	if err != nil || !ok || len(gotWords) != 3 || gotWords[0] != 0x1234 || gotWords[2] != 0x00ff {
		t.Fatalf("LoadMachineWords mismatch: ok=%v err=%v got=%v", ok, err, gotWords)
	}
	if _, ok, err := s.LoadSavedMedia(ctx, "ABSENT", 1024); err != nil || ok {
		t.Fatalf("expected (nil, false, nil) for absent save, got ok=%v err=%v", ok, err)
	}

	ds, err := s.OpenATADeltaStore(ctx, "PC386_HD0")
	if err != nil {
		t.Fatalf("OpenATADeltaStore failed: %v", err)
	}
	chunk := bytes.Repeat([]byte{0x7e}, 65536)
	if err := ds.SaveChunk(ctx, 2, chunk); err != nil {
		t.Fatalf("DeltaStore SaveChunk failed: %v", err)
	}
	gotChunk, ok, err := ds.LoadChunk(ctx, 2)
	if err != nil || !ok || !bytes.Equal(gotChunk, chunk) {
		t.Fatalf("DeltaStore LoadChunk mismatch: ok=%v err=%v", ok, err)
	}

	// Read-only refusal should leave store unretired.
	fsys.failReplace = block.ErrReadOnly
	if err := s.SaveMedia(ctx, "GAME_02", media); !errors.Is(err, block.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly, got %v", err)
	}
	if _, err := s.ActiveReceipt(); err != nil {
		t.Fatalf("read-only refusal should not retire store: %v", err)
	}

	// Bad save keys must be rejected.
	if err := s.SaveMedia(ctx, "../BAD", media); !errors.Is(err, ErrState) {
		t.Fatalf("expected ErrState for traversal key, got %v", err)
	}
}

func TestSetSavesRootAndLegacyFallback(t *testing.T) {
	legacyMedia := []byte{9, 8, 7}
	fsys := &rwSaveFS{MapFS: fstest.MapFS{
		SavesRoot + "/LEGACY.BIN": &fstest.MapFile{Data: legacyMedia},
		SavesRoot + "/WORDS.WDS":  &fstest.MapFile{Data: []byte{0x34, 0x12}},
	}}
	s, err := New(fsys, lease())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSavesRoot("../bad"); !errors.Is(err, ErrState) {
		t.Fatalf("expected ErrState on invalid saves root, got %v", err)
	}
	if err := s.SetSavesRoot(FESData3SavesRoot); err != nil {
		t.Fatalf("SetSavesRoot(FESData3SavesRoot): %v", err)
	}

	ctx := context.Background()
	// Reads fall back to legacy FES/SAVES when not yet migrated to FESDATA3.
	gotLegacy, ok, err := s.LoadSavedMedia(ctx, "LEGACY", 1024)
	if err != nil || !ok || !bytes.Equal(gotLegacy, legacyMedia) {
		t.Fatalf("fallback LoadSavedMedia = (%v, %t, %v)", gotLegacy, ok, err)
	}
	gotWords, ok, err := s.LoadMachineWords(ctx, "WORDS", 1)
	if err != nil || !ok || len(gotWords) != 1 || gotWords[0] != 0x1234 {
		t.Fatalf("fallback LoadMachineWords = (%v, %t, %v)", gotWords, ok, err)
	}

	// New writes go to fesdata3/saves and shadow legacy reads on future loads.
	migrated := []byte{1, 1, 2, 3}
	if err := s.SaveMedia(ctx, "LEGACY", migrated); err != nil {
		t.Fatalf("SaveMedia to FESData3SavesRoot: %v", err)
	}
	if _, exists := fsys.MapFS[FESData3SavesRoot+"/LEGACY.BIN"]; !exists {
		t.Fatal("expected write at fesdata3/saves/LEGACY.BIN")
	}
	gotNew, ok, err := s.LoadSavedMedia(ctx, "LEGACY", 1024)
	if err != nil || !ok || !bytes.Equal(gotNew, migrated) {
		t.Fatalf("post-write LoadSavedMedia = (%v, %t, %v)", gotNew, ok, err)
	}
	// Seed a legacy ATA delta store on FAT32 first, then switch saves root to FESDATA3.
	fatDS, err := New(fsys, lease())
	if err != nil {
		t.Fatal(err)
	}
	legacyATA, err := fatDS.OpenATADeltaStore(ctx, "PC386_A")
	if err != nil {
		t.Fatalf("legacy OpenATADeltaStore: %v", err)
	}
	legacyChunk := bytes.Repeat([]byte{0x19}, 65536)
	if err := legacyATA.SaveChunk(ctx, 1, legacyChunk); err != nil {
		t.Fatalf("legacy SaveChunk: %v", err)
	}
	legacyMeta := atapaged.CommittedState{Sectors: 2048, Cylinders: 2, Heads: 16, SectorsPerTrack: 63, BaseSHA256: "0123"}
	if err := legacyATA.SaveCommitted(ctx, legacyMeta); err != nil {
		t.Fatalf("legacy SaveCommitted: %v", err)
	}

	ds, err := s.OpenATADeltaStore(ctx, "PC386_A")
	if err != nil {
		t.Fatalf("OpenATADeltaStore on FESData3SavesRoot: %v", err)
	}
	gotMeta, ok, err := ds.LoadCommitted(ctx)
	if err != nil || !ok || gotMeta != legacyMeta {
		t.Fatalf("fallback LoadCommitted = (%+v, %t, %v), want %+v", gotMeta, ok, err, legacyMeta)
	}
	gotLegacyChunk, ok, err := ds.LoadChunk(ctx, 1)
	if err != nil || !ok || !bytes.Equal(gotLegacyChunk, legacyChunk) {
		t.Fatalf("fallback LoadChunk(1) = (len=%d, %t, %v)", len(gotLegacyChunk), ok, err)
	}

	newChunk := bytes.Repeat([]byte{0x22}, 65536)
	if err := ds.SaveChunk(ctx, 0, newChunk); err != nil {
		t.Fatalf("SaveChunk: %v", err)
	}
	if err := ds.SaveCommitted(ctx, legacyMeta); err != nil {
		t.Fatalf("SaveCommitted on primary: %v", err)
	}
	// Legacy chunk 1 remains readable via fallback after primary commit + chunk 0 write.
	if got0, ok0, err0 := ds.LoadChunk(ctx, 0); err0 != nil || !ok0 || !bytes.Equal(got0, newChunk) {
		t.Fatalf("primary LoadChunk(0) = (%t, %v)", ok0, err0)
	}
	if got1, ok1, err1 := ds.LoadChunk(ctx, 1); err1 != nil || !ok1 || !bytes.Equal(got1, legacyChunk) {
		t.Fatalf("preserved fallback LoadChunk(1) = (%t, %v)", ok1, err1)
	}
	foundDelta := false
	for path := range fsys.MapFS {
		if len(path) > len(FESData3SavesRoot+"/PC386_A") && path[:len(FESData3SavesRoot+"/PC386_A")] == FESData3SavesRoot+"/PC386_A" {
			foundDelta = true
			break
		}
	}
	if !foundDelta {
		t.Fatal("expected ATA delta chunks under fesdata3/saves/PC386_A")
	}
}

type toggleFailFS struct {
	fs.FS
	offline bool
	opens   int
}

func (t *toggleFailFS) Open(name string) (fs.File, error) {
	t.opens++
	if t.offline {
		return nil, errors.New("network paused")
	}
	return t.FS.Open(name)
}

func TestRetainWithPreloadedSizesAndDeferredBaseImage(t *testing.T) {
	body, request, _ := basic(t)
	ataDisk := make([]byte, int(cg.FesDe25AtaPagedMinBytes))
	ataDisk[512] = 0x5a
	ataDisk[1024] = 0xa5
	request.Disk = TapeRequest{
		Path:   "smb0/pc386/dos.img",
		Format: AtaDiskFormat,
		SHA256: sumHex(ataDisk),
		Size:   int64(len(ataDisk)),
	}
	backing := fstest.MapFS{
		request.Disk.Path: &fstest.MapFile{Data: ataDisk},
	}
	toggle := &toggleFailFS{FS: backing, offline: true}
	combined := &routeTestFS{pkgPath: request.Path, pkgData: body, smb: toggle}
	s, _ := open(t, combined, lease())

	ctx := context.Background()
	// Plain Retain fails while smb0 is unreachable.
	if _, err := s.Retain(ctx, request); err == nil {
		t.Fatal("expected Retain to fail when smb0 is offline")
	}
	// RetainWithPreloadedSizes succeeds without touching smb0.
	sel, err := s.RetainWithPreloadedSizes(ctx, request, nil, map[string]int64{request.Disk.Path: request.Disk.Size})
	if err != nil {
		t.Fatalf("RetainWithPreloadedSizes: %v", err)
	}
	if sel.DiskFormat() != AtaDiskFormat || sel.DiskRequest() != request.Disk {
		t.Fatalf("unexpected selection disk metadata: %+v", sel.DiskRequest())
	}
	// OpenDeferredBaseImage succeeds while smb0 is offline and holds openBasePaths.
	img, closer, err := s.OpenDeferredBaseImage(ctx, request.Disk)
	if err != nil {
		t.Fatalf("OpenDeferredBaseImage: %v", err)
	}
	// Bring smb0 back online and verify lazy open + ReadAt work.
	toggle.offline = false
	buf := make([]byte, 512)
	if n, err := img.ReadAt(buf, 512); err != nil || n != 512 || buf[0] != 0x5a {
		t.Fatalf("first lazy ReadAt = (%d, 0x%x, %v)", n, buf[0], err)
	}
	if err := closer.Close(); err != nil {
		t.Fatalf("closer.Close: %v", err)
	}
	// Closing a deferred handle before its first ReadAt releases openBasePaths cleanly.
	_, closer2, err := s.OpenDeferredBaseImage(ctx, request.Disk)
	if err != nil {
		t.Fatalf("second OpenDeferredBaseImage: %v", err)
	}
	if err := closer2.Close(); err != nil {
		t.Fatalf("closer2.Close: %v", err)
	}
	s.mu.Lock()
	openCount := s.openBasePaths[request.Disk.Path]
	s.mu.Unlock()
	if openCount != 0 {
		t.Fatalf("expected openBasePaths == 0 after close, got %d", openCount)
	}
	// Size mismatch on lazy open is rejected.
	badReq := request.Disk
	badReq.Size += 512
	badImg, badCloser, err := s.OpenDeferredBaseImage(ctx, badReq)
	if err != nil {
		t.Fatalf("OpenDeferredBaseImage(badReq): %v", err)
	}
	if _, err := badImg.ReadAt(buf, 0); err == nil {
		t.Fatal("expected size mismatch error on lazy ReadAt")
	}
	_ = badCloser.Close()
}

type routeTestFS struct {
	pkgPath string
	pkgData []byte
	smb     fs.FS
}

func (r *routeTestFS) Open(name string) (fs.File, error) {
	if name == r.pkgPath {
		return &preloadedFile{
			Reader: bytes.NewReader(r.pkgData),
			info:   preloadedFileInfo{name: name, size: int64(len(r.pkgData))},
		}, nil
	}
	return r.smb.Open(name)
}

func TestStageWriteAndRemoveDataFile(t *testing.T) {
	ctx := context.Background()
	srcPayload := bytes.Repeat([]byte{0x3c, 0x91}, 70<<10) // > 128 KiB chunk boundary
	mem := newWritableMemFS(1 << 20)
	mem.files["smb0/dc/track03.bin"] = &fstest.MapFile{Data: bytes.Clone(srcPayload), Mode: 0o644}
	s, err := New(mem, lease())
	if err != nil {
		t.Fatal(err)
	}
	dst := "fesdata3/cache/smb-dc/active/track03.bin"
	if err := s.StageDataFile(ctx, "smb0/dc/track03.bin", dst, int64(len(srcPayload))); err != nil {
		t.Fatalf("StageDataFile: %v", err)
	}
	if mem.files[dst] == nil || !bytes.Equal(mem.files[dst].Data, srcPayload) {
		t.Fatal("staged data mismatch")
	}
	// Wrong size fails without replacing destination.
	badDst := "fesdata3/cache/smb-dc/active/bad.bin"
	if err := s.StageDataFile(ctx, "smb0/dc/track03.bin", badDst, int64(len(srcPayload)+1)); err == nil {
		t.Fatal("expected StageDataFile size mismatch error")
	}
	// WriteDataFile & RemoveDataFile round-trip.
	manifest := "fesdata3/cache/smb-dc/active/manifest.json"
	if err := s.WriteDataFile(ctx, manifest, []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("WriteDataFile: %v", err)
	}
	if mem.files[manifest] == nil || string(mem.files[manifest].Data) != `{"ok":true}` {
		t.Fatalf("manifest mismatch: %+v", mem.files[manifest])
	}
	if err := s.RemoveDataFile(ctx, manifest); err != nil {
		t.Fatalf("RemoveDataFile: %v", err)
	}
	if _, exists := mem.files[manifest]; exists {
		t.Fatal("expected manifest removed")
	}
	if err := s.RemoveDataFile(ctx, manifest); err != nil {
		t.Fatalf("RemoveDataFile on missing file should ignore ErrNotExist, got %v", err)
	}
}
