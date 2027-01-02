// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/sources/software/protocol"
)

type writableMemFS struct {
	mu       sync.Mutex
	files    fstest.MapFS
	modSeq   int64
	freeByte uint64
}

func newWritableMemFS(free uint64) *writableMemFS {
	return &writableMemFS{
		files:    fstest.MapFS{},
		freeByte: free,
	}
}

func (m *writableMemFS) Open(name string) (fs.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.files.Open(name)
}

func (m *writableMemFS) Stat(name string) (fs.FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return fs.Stat(m.files, name)
}

func (m *writableMemFS) ReadDir(name string) ([]fs.DirEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return fs.ReadDir(m.files, name)
}

func (m *writableMemFS) MkdirAll(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[name]; !ok {
		m.files[name] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
	}
	return nil
}

func (m *writableMemFS) ReplaceFile(_ context.Context, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.modSeq++
	m.files[name] = &fstest.MapFile{
		Data:    bytes.Clone(data),
		Mode:    0o644,
		ModTime: time.Unix(1700000000+m.modSeq, 0),
	}
	return nil
}

func (m *writableMemFS) RemoveFile(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[name]; !ok {
		return fs.ErrNotExist
	}
	delete(m.files, name)
	return nil
}

func (m *writableMemFS) RemoveDir(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := name + "/"
	for k := range m.files {
		if strings.HasPrefix(k, prefix) {
			return errors.New("dir not empty")
		}
	}
	delete(m.files, name)
	return nil
}

func (m *writableMemFS) Rename(_ context.Context, oldName, newName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.files[oldName]
	if !ok {
		return fs.ErrNotExist
	}
	m.files[newName] = f
	delete(m.files, oldName)
	return nil
}

type memStreamFile struct {
	fs   *writableMemFS
	name string
	buf  bytes.Buffer
}

func (f *memStreamFile) Write(p []byte) (int, error) {
	return f.buf.Write(p)
}

func (f *memStreamFile) WriteAt(p []byte, off int64) (int, error) {
	data := f.buf.Bytes()
	if int(off)+len(p) > len(data) {
		grow := make([]byte, int(off)+len(p))
		copy(grow, data)
		data = grow
	} else {
		data = bytes.Clone(data)
	}
	copy(data[off:], p)
	f.buf.Reset()
	f.buf.Write(data)
	return len(p), nil
}

func (f *memStreamFile) Sync() error { return nil }

func (f *memStreamFile) Close() error {
	return f.fs.ReplaceFile(context.Background(), f.name, f.buf.Bytes())
}

func (m *writableMemFS) OpenWriteStream(_ context.Context, name string) (storagepolicy.StreamWriteFile, error) {
	return &memStreamFile{fs: m, name: name}, nil
}

func (m *writableMemFS) FreeBytes(_ context.Context, _ string) (uint64, bool) {
	return m.freeByte, true
}

func TestCanonicalMediaDataGoldenVectors(t *testing.T) {
	repoVectors := []string{
		"../../../../sources/mister-packages/testdata/media-data-v1/atari-st.json",
		"../../../../sources/mister-packages/testdata/media-data-v1/atari-st-geometry.json",
		"../../../../sources/mister-packages/testdata/media-data-v1/c64-disk.json",
		"../../../../sources/mister-packages/testdata/media-data-v1/pcxt-floppy.json",
		"../../../../sources/mister-packages/testdata/media-data-v1/save-memory.json",
	}
	for _, rel := range repoVectors {
		rawJSON, err := os.ReadFile(filepath.FromSlash(rel))
		if err != nil {
			t.Fatalf("read golden vector %s: %v", rel, err)
		}
		var vec struct {
			CoreID        string `json:"core_id"`
			GameID        string `json:"game_id"`
			BaseMediaID   string `json:"base_media_id"`
			Unit          uint8  `json:"unit"`
			LayoutID      string `json:"layout_id"`
			LayoutMinor   uint16 `json:"layout_minor"`
			PayloadSize   int    `json:"payload_size"`
			PayloadSHA256 string `json:"payload_sha256"`
			HeaderHex     string `json:"header_hex"`
			ChecksumHex   string `json:"checksum_hex"`
			RecordSize    int    `json:"record_size"`
			Revision      string `json:"revision"`
			Namespace     string `json:"namespace"`
		}
		if err := json.Unmarshal(rawJSON, &vec); err != nil {
			t.Fatalf("decode %s: %v", rel, err)
		}
		id := protocol.MediaRecordIdentity{
			CoreID:      vec.CoreID,
			GameID:      vec.GameID,
			BaseMediaID: vec.BaseMediaID,
			Unit:        vec.Unit,
		}
		if gotNS := MediaDataNamespace(id); gotNS != vec.Namespace {
			t.Fatalf("%s: namespace = %s want %s", rel, gotNS, vec.Namespace)
		}
		payload := make([]byte, vec.PayloadSize)
		for off := range payload {
			payload[off] = byte(off*17 + (off >> 9))
		}
		if got := sha256Hex(payload); got != vec.PayloadSHA256 {
			t.Fatalf("%s: payload sha = %s want %s", rel, got, vec.PayloadSHA256)
		}
		encoded, err := EncodeMediaDataRecord(id, vec.LayoutID, payload)
		if err != nil {
			t.Fatalf("%s: EncodeMediaDataRecord: %v", rel, err)
		}
		if len(encoded) != vec.RecordSize {
			t.Fatalf("%s: record size = %d want %d", rel, len(encoded), vec.RecordSize)
		}
		headerLen := len(vec.HeaderHex) / 2
		if gotHdr := hex.EncodeToString(encoded[:headerLen]); gotHdr != vec.HeaderHex {
			t.Fatalf("%s: header = %s want %s", rel, gotHdr, vec.HeaderHex)
		}
		if gotSum := hex.EncodeToString(encoded[len(encoded)-32:]); gotSum != vec.ChecksumHex {
			t.Fatalf("%s: checksum = %s want %s", rel, gotSum, vec.ChecksumHex)
		}
		if gotRev := sha256Hex(encoded); gotRev != vec.Revision {
			t.Fatalf("%s: revision = %s want %s", rel, gotRev, vec.Revision)
		}
		decoded, err := DecodeMediaDataRecord(encoded, id)
		if err != nil {
			t.Fatalf("%s: DecodeMediaDataRecord: %v", rel, err)
		}
		if decoded.LayoutID != vec.LayoutID || decoded.Minor != vec.LayoutMinor ||
			decoded.Revision != vec.Revision || !bytes.Equal(decoded.Payload, payload) {
			t.Fatalf("%s: decoded mismatch", rel)
		}
		// Single bit flip in checksum fails with ErrCorruptData.
		corrupt := bytes.Clone(encoded)
		corrupt[len(corrupt)-1] ^= 1
		if _, err := DecodeMediaDataRecord(corrupt, id); !errors.Is(err, ErrCorruptData) {
			t.Fatalf("%s: corrupt decode = %v want ErrCorruptData", rel, err)
		}
		// Wrong identity fails with ErrIncompatibleData.
		other := id
		other.GameID = "other-game"
		if _, err := DecodeMediaDataRecord(encoded, other); !errors.Is(err, ErrIncompatibleData) {
			t.Fatalf("%s: mismatch identity = %v want ErrIncompatibleData", rel, err)
		}
	}
}

func TestCanonicalCoreDataAndGameSettingsCAS(t *testing.T) {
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

	// Pong absent defaults + no directory created.
	pong, err := store.ReadCoreData(ctx, "fes.pong")
	if err != nil || pong.Revision != "absent" || pong.PaddleSpeed != protocol.PaddleNormal || pong.BestRally != 0 {
		t.Fatalf("ReadCoreData absent = %+v err=%v", pong, err)
	}
	if _, err := fsys.Stat(FESData3CoreDataRoot + "/" + CoreDataNamespace("fes.pong")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("ReadCoreData created directory on absent record")
	}

	// Create + update with CAS.
	pongSaved, err := store.WriteCoreData(ctx, "fes.pong", "absent", protocol.PaddleFast, 7)
	if err != nil || pongSaved.PaddleSpeed != protocol.PaddleFast || pongSaved.BestRally != 7 || len(pongSaved.Revision) != 64 {
		t.Fatalf("WriteCoreData create = %+v err=%v", pongSaved, err)
	}
	if _, err := store.WriteCoreData(ctx, "fes.pong", "absent", protocol.PaddleSlow, 7); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale WriteCoreData = %v want ErrStaleRevision", err)
	}
	pong2, err := store.WriteCoreData(ctx, "fes.pong", pongSaved.Revision, protocol.PaddleSlow, 9)
	if err != nil || pong2.PaddleSpeed != protocol.PaddleSlow || pong2.BestRally != 9 {
		t.Fatalf("WriteCoreData update = %+v err=%v", pong2, err)
	}

	// PC386 + PCXT game records.
	pc386Rec, err := store.ReadGameCoreData(ctx, "fes.pc386", "doom", pc386MachineLayout)
	if err != nil || pc386Rec.Revision != "absent" || !ValidPc386MachineWords(pc386Rec.Words) {
		t.Fatalf("ReadGameCoreData pc386 = %+v err=%v", pc386Rec, err)
	}
	updWords, err := ApplyPc386SettingsWords(pc386Rec.Words, protocol.MachineSettings{
		Preset: 1, Frequency: 40, CodeProfile: 1, Turbo: 1, SBBase: 544, SBIRQ: 5, SBDMA: 1, Gameport: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	pc386Saved, err := store.WriteGameCoreData(ctx, "fes.pc386", "doom", pc386MachineLayout, "absent", updWords)
	if err != nil || len(pc386Saved.Revision) != 64 {
		t.Fatalf("WriteGameCoreData pc386 = %+v err=%v", pc386Saved, err)
	}
	got386, err := store.ReadGameCoreData(ctx, "fes.pc386", "doom", pc386MachineLayout)
	if err != nil || got386.Revision != pc386Saved.Revision || SettingsFromPc386Words(got386.Words).SBBase != 544 || SettingsFromPc386Words(got386.Words).Gameport != 2 {
		t.Fatalf("ReadGameCoreData saved = %+v err=%v", got386, err)
	}

	// Corrupt record fails closed.
	recPath := FESData3CoreDataRoot + "/games/" + GameDataNamespace("fes.pc386", "doom") + "/record.bin"
	_ = fsys.ReplaceFile(ctx, recPath, []byte("bad"))
	if _, err := store.ReadGameCoreData(ctx, "fes.pc386", "doom", pc386MachineLayout); !errors.Is(err, ErrCorruptData) {
		t.Fatalf("corrupt ReadGameCoreData = %v want ErrCorruptData", err)
	}
}

func TestMediaRecordLifecycleInspectSaveExportDiscardAndDiskImages(t *testing.T) {
	ctx := context.Background()
	fsys := newWritableMemFS(64 << 20)
	lease := &uploadTestLease{r: sdcontrol.Receipt{Owner: 12, Generation: 1, Active: true, Prepared: true}}
	store, err := New(fsys, lease)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SetLibraryDataRoots(FESData3CoreDataRoot, FESData3MediaDataRoot, FESData3StagedDiskImagesRoot)

	base := bytes.Repeat([]byte{0x11}, 368640)
	baseSHA := sha256Hex(base)
	id := protocol.MediaRecordIdentity{
		CoreID:      "fes.pc386",
		GameID:      "dos-game",
		BaseMediaID: baseSHA,
		Unit:        protocol.PcFloppyRecordUnit,
	}

	rec0, err := store.InspectMediaRecord(ctx, id)
	if err != nil || rec0.State != protocol.MediaRecordAbsent || rec0.Revision != "absent" {
		t.Fatalf("Inspect absent = %+v err=%v", rec0, err)
	}

	// Save unmodified then modified.
	rev1, err := store.SaveMediaRecord(ctx, id, LayoutPc386Floppy, "absent", base)
	if err != nil || len(rev1) != 64 {
		t.Fatalf("SaveMediaRecord unmodified: rev=%q err=%v", rev1, err)
	}
	rec1, err := store.InspectMediaRecord(ctx, id)
	if err != nil || rec1.State != protocol.MediaRecordPresent || rec1.Revision != rev1 || rec1.Changed {
		t.Fatalf("Inspect unmodified = %+v err=%v", rec1, err)
	}

	modified := bytes.Clone(base)
	modified[1024] ^= 0xff
	rev2, err := store.SaveMediaRecord(ctx, id, LayoutPc386Floppy, rev1, modified)
	if err != nil || rev2 == rev1 {
		t.Fatalf("SaveMediaRecord modified = (%q, %v)", rev2, err)
	}
	rec2, err := store.InspectMediaRecord(ctx, id)
	if err != nil || rec2.State != protocol.MediaRecordPresent || !rec2.Changed {
		t.Fatalf("Inspect modified = %+v err=%v", rec2, err)
	}

	exported, err := store.ExportMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: id, ExpectedRevision: rev2})
	if err != nil || !bytes.Equal(exported, modified) {
		t.Fatalf("ExportMediaRecord mismatch len=%d err=%v", len(exported), err)
	}
	if _, err := store.ExportMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: id, ExpectedRevision: rev1}); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale export = %v want ErrStaleRevision", err)
	}

	if _, err := store.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: id, ExpectedRevision: rev1}); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale discard = %v want ErrStaleRevision", err)
	}
	discarded, err := store.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: id, ExpectedRevision: rev2})
	if err != nil || discarded.State != protocol.MediaRecordAbsent || discarded.Revision != "absent" {
		t.Fatalf("DiscardMediaRecord = %+v err=%v", discarded, err)
	}

	// Corrupt record still reports SHA256 so it can be discarded.
	recFile := FESData3MediaDataRoot + "/" + MediaDataNamespace(id) + "/record.bin"
	_ = fsys.MkdirAll(ctx, FESData3MediaDataRoot+"/"+MediaDataNamespace(id))
	_ = fsys.ReplaceFile(ctx, recFile, []byte("bad"))
	corruptRec, err := store.InspectMediaRecord(ctx, id)
	if err != nil || corruptRec.State != protocol.MediaRecordCorrupt || corruptRec.Revision != sha256Hex([]byte("bad")) || corruptRec.Bytes != 3 {
		t.Fatalf("Inspect corrupt = %+v err=%v", corruptRec, err)
	}
	if _, err := store.ExportMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: id, ExpectedRevision: corruptRec.Revision}); !errors.Is(err, ErrCorruptData) {
		t.Fatalf("Export corrupt = %v want ErrCorruptData", err)
	}
	if afterDiscard, err := store.DiscardMediaRecord(ctx, protocol.MediaRecordDiscard{MediaRecordIdentity: id, ExpectedRevision: corruptRec.Revision}); err != nil || afterDiscard.State != protocol.MediaRecordAbsent {
		t.Fatalf("Discard corrupt = %+v err=%v", afterDiscard, err)
	}

	// Staged disk images: stage 5 images -> keeps 4 MRU, checks digest & space.
	var stagedHashes []string
	for i := 0; i < 5; i++ {
		img := bytes.Repeat([]byte{byte(i + 1)}, 1<<20)
		h := sha256Hex(img)
		stagedHashes = append(stagedHashes, h)
		st, err := store.StageDiskImage(ctx, h, int64(len(img)), bytes.NewReader(img))
		if err != nil || !st.Staged || st.Size != int64(len(img)) {
			t.Fatalf("StageDiskImage %d = %+v err=%v", i, st, err)
		}
	}
	if stOld, err := store.ProbeDiskImage(ctx, stagedHashes[0]); err != nil || stOld.Staged {
		t.Fatalf("expected oldest image to be evicted, got %+v err=%v", stOld, err)
	}
	if stNew, err := store.ProbeDiskImage(ctx, stagedHashes[4]); err != nil || !stNew.Staged {
		t.Fatalf("expected newest image staged, got %+v err=%v", stNew, err)
	}
	// Wrong digest rejected cleanly.
	if _, err := store.StageDiskImage(ctx, strings.Repeat("f", 64), 1<<20, bytes.NewReader(bytes.Repeat([]byte{9}, 1<<20))); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("StageDiskImage bad digest = %v want ErrDigestMismatch", err)
	}
	// Interrupted upload leaves no .img.
	if _, err := store.StageDiskImage(ctx, stagedHashes[0], 1<<20, io.LimitReader(bytes.NewReader(bytes.Repeat([]byte{1}, 1024)), 1024)); !errors.Is(err, ErrTransferFailed) {
		t.Fatalf("StageDiskImage short read = %v want ErrTransferFailed", err)
	}
	// No space refusal.
	fsys.freeByte = 1 << 20
	if _, err := store.StageDiskImage(ctx, stagedHashes[0], 1<<20, bytes.NewReader(bytes.Repeat([]byte{1}, 1<<20))); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("StageDiskImage ErrNoSpace = %v want ErrNoSpace", err)
	}
}

func TestOpenBaseImageProtectedFromEvictionAndOverwrite(t *testing.T) {
	ctx := context.Background()
	fsys := newWritableMemFS(4 << 30)
	lease := &uploadTestLease{r: sdcontrol.Receipt{Owner: 12, Generation: 1, Active: true, Prepared: true}}
	store, err := New(fsys, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLibraryDataRoots(FESData3CoreDataRoot, FESData3MediaDataRoot, FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	mountedImg := bytes.Repeat([]byte{0x44}, 1<<20)
	mountedSHA := sha256Hex(mountedImg)
	if _, err := store.StageDiskImage(ctx, mountedSHA, int64(len(mountedImg)), bytes.NewReader(mountedImg)); err != nil {
		t.Fatalf("StageDiskImage(mounted) = %v", err)
	}
	_, closer, err := store.OpenBaseImage(ctx, TapeRequest{
		Path:   store.DiskImagePath(mountedSHA),
		Format: AtaDiskFormat,
		SHA256: mountedSHA,
		Size:   int64(len(mountedImg)),
	})
	if err != nil {
		t.Fatalf("OpenBaseImage = %v", err)
	}
	if _, err := store.StageDiskImage(ctx, mountedSHA, int64(len(mountedImg)), bytes.NewReader(mountedImg)); !errors.Is(err, ErrBusy) {
		t.Fatalf("StageDiskImage(open mounted SHA) = %v, want ErrBusy", err)
	}
	if err := store.RemoveStagedDiskImage(ctx, mountedSHA); !errors.Is(err, ErrBusy) {
		t.Fatalf("RemoveStagedDiskImage(open mounted SHA) = %v, want ErrBusy", err)
	}
	for i := 0; i < 6; i++ {
		other := bytes.Repeat([]byte{byte(0x80 + i)}, 1<<20)
		otherSHA := sha256Hex(other)
		if _, err := store.StageDiskImage(ctx, otherSHA, int64(len(other)), bytes.NewReader(other)); err != nil {
			t.Fatalf("StageDiskImage(other %d) = %v", i, err)
		}
	}
	if probe, err := store.ProbeDiskImage(ctx, mountedSHA); err != nil || !probe.Staged {
		t.Fatalf("expected open base image to survive eviction, probe=%+v err=%v", probe, err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.RemoveStagedDiskImage(ctx, mountedSHA); err != nil {
		t.Fatalf("RemoveStagedDiskImage after Close = %v", err)
	}
}

type failOnSecondObserveLease struct {
	*uploadTestLease
	failNextOpen bool
	callsOnOpen  int
}

func (l *failOnSecondObserveLease) LastReceipt() (sdcontrol.Receipt, bool) {
	if l.failNextOpen {
		l.callsOnOpen++
		if l.callsOnOpen >= 2 {
			return sdcontrol.Receipt{}, false
		}
	}
	return l.uploadTestLease.LastReceipt()
}

func TestOpenBaseImageObserveFailureReleasesPathWithoutDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	fsys := newWritableMemFS(4 << 30)
	lease := &failOnSecondObserveLease{
		uploadTestLease: &uploadTestLease{r: sdcontrol.Receipt{Owner: 15, Generation: 1, Active: true, Prepared: true}},
	}
	store, err := New(fsys, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLibraryDataRoots(FESData3CoreDataRoot, FESData3MediaDataRoot, FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	mountedImg := bytes.Repeat([]byte{0x52}, 1<<20)
	mountedSHA := sha256Hex(mountedImg)
	if _, err := store.StageDiskImage(ctx, mountedSHA, int64(len(mountedImg)), bytes.NewReader(mountedImg)); err != nil {
		t.Fatalf("StageDiskImage = %v", err)
	}

	// Arm lease failure for the post-open observe() inside OpenBaseImage (while s.mu is held).
	lease.failNextOpen = true
	lease.callsOnOpen = 0
	done := make(chan error, 1)
	go func() {
		_, _, openErr := store.OpenBaseImage(ctx, TapeRequest{
			Path:   store.DiskImagePath(mountedSHA),
			Format: AtaDiskFormat,
			SHA256: mountedSHA,
			Size:   int64(len(mountedImg)),
		})
		done <- openErr
	}()
	select {
	case openErr := <-done:
		if openErr == nil {
			t.Fatalf("expected OpenBaseImage observe failure, got nil")
		}
	case <-ctx.Done():
		t.Fatalf("OpenBaseImage deadlocked on post-open observe failure")
	}
	if store.isOpenBasePathLocked(store.DiskImagePath(mountedSHA)) {
		t.Fatalf("expected openBasePaths entry to be released on observe failure cleanup")
	}
}
