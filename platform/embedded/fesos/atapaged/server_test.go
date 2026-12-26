// SPDX-License-Identifier: GPL-3.0-or-later
package atapaged

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

type memDeltaFile struct {
	name string
	data []byte
	dir  bool
}

func (f memDeltaFile) Name() string       { return f.name }
func (f memDeltaFile) Size() int64        { return int64(len(f.data)) }
func (f memDeltaFile) Mode() fs.FileMode  { if f.dir { return fs.ModeDir | 0o755 }; return 0o644 }
func (f memDeltaFile) ModTime() time.Time { return time.Time{} }
func (f memDeltaFile) IsDir() bool        { return f.dir }
func (f memDeltaFile) Sys() any           { return nil }

type memDeltaOpenFile struct {
	*bytes.Reader
	info memDeltaFile
}

func (f *memDeltaOpenFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *memDeltaOpenFile) Close() error               { return nil }

type memDeltaVolume struct {
	mu      sync.Mutex
	dirs    map[string]bool
	files   map[string][]byte
	failSave bool
}

func newMemDeltaVolume() *memDeltaVolume {
	return &memDeltaVolume{
		dirs:  map[string]bool{},
		files: map[string][]byte{},
	}
}

func (v *memDeltaVolume) Open(name string) (fs.File, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	data, ok := v.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	clone := bytes.Clone(data)
	return &memDeltaOpenFile{
		Reader: bytes.NewReader(clone),
		info:   memDeltaFile{name: name, data: clone},
	}, nil
}

func (v *memDeltaVolume) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.failSave {
		return errors.New("injected store write failure")
	}
	v.files[name] = bytes.Clone(data)
	return nil
}

func (v *memDeltaVolume) MkdirAll(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.dirs[name] = true
	return nil
}

type syncedRegion struct {
	mu       sync.Mutex
	buf      []byte
	barriers int
}

func newSyncedRegion() *syncedRegion {
	return &syncedRegion{buf: make([]byte, generated.FesDe25AtaPagedWindowBytes)}
}

func (r *syncedRegion) Read64(offset uint32) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return binary.LittleEndian.Uint64(r.buf[offset : offset+8])
}

func (r *syncedRegion) Write64(offset uint32, value uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	binary.LittleEndian.PutUint64(r.buf[offset:offset+8], value)
}

func (r *syncedRegion) ReadBlock(offset uint32, dst []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	copy(dst, r.buf[offset:offset+uint32(len(dst))])
}

func (r *syncedRegion) WriteBlock(offset uint32, src []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	copy(r.buf[offset:offset+uint32(len(src))], src)
}

func (r *syncedRegion) Barrier() {
	r.mu.Lock()
	r.barriers++
	r.mu.Unlock()
}

func makeTestBaseImage(sectors uint32) []byte {
	img := make([]byte, int(sectors)*SectorBytes)
	for s := uint32(0); s < sectors; s++ {
		off := int(s) * SectorBytes
		binary.LittleEndian.PutUint32(img[off:], s^0xa5a50000)
		img[off+SectorBytes-1] = byte(s)
	}
	return img
}

func issueRequest(seq uint32, op uint32, lba uint64) uint64 {
	return uint64(seq) | (uint64(op&1) << 32) | (lba << 36)
}

func TestServerReadWriteEvictionAndPersistence(t *testing.T) {
	sectors := uint32(generated.FesDe25AtaPagedMinSectors + 512) // 2560 sectors = 20 chunks
	baseBytes := makeTestBaseImage(sectors)
	vol := newMemDeltaVolume()
	store, err := NewFATDeltaStore(vol, "FES/SAVES/PCXT_DISK")
	if err != nil {
		t.Fatalf("NewFATDeltaStore failed: %v", err)
	}

	region := make([]byte, generated.FesDe25AtaPagedWindowBytes)
	srv, err := Open(region, nil, BytesBaseImage{Data: baseBytes}, sectors, store)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	// Verify initialized magic & cleared control words.
	gotMagic := binary.LittleEndian.Uint64(region[generated.FesDe25AtaPagedMagicOffset : generated.FesDe25AtaPagedMagicOffset+8])
	wantMagic := (uint64(generated.FesDe25AtaPagedMagic) << 32) | uint64(generated.FesDe25AtaPagedVersion)
	if gotMagic != wantMagic {
		t.Fatalf("magic mismatch: got 0x%x want 0x%x", gotMagic, wantMagic)
	}

	// Idle poll returns handled=false.
	handled, err := srv.ServiceOnce(context.Background())
	if err != nil || handled {
		t.Fatalf("expected idle ServiceOnce (false, nil), got (%v, %v)", handled, err)
	}

	// 1. Read sector 5 from base image.
	binary.LittleEndian.PutUint64(region[generated.FesDe25AtaPagedRequestOffset:], issueRequest(1, generated.FesDe25AtaPagedOpRead, 5))
	handled, err = srv.ServiceOnce(context.Background())
	if err != nil || !handled {
		t.Fatalf("read sector 5 failed: handled=%v err=%v", handled, err)
	}
	resp := binary.LittleEndian.Uint64(region[generated.FesDe25AtaPagedResponseOffset:])
	if uint32(resp) != 1 || uint32(resp>>32) != generated.FesDe25AtaPagedStatusOk {
		t.Fatalf("unexpected read response 0x%x", resp)
	}
	gotWord := binary.LittleEndian.Uint32(region[generated.FesDe25AtaPagedDataOffset:])
	if gotWord != uint32(5^0xa5a50000) {
		t.Fatalf("read payload mismatch: got 0x%x want 0x%x", gotWord, uint32(5^0xa5a50000))
	}

	// 2. Out-of-range LBA returns StatusOutOfRange without breaking server.
	binary.LittleEndian.PutUint64(region[generated.FesDe25AtaPagedRequestOffset:], issueRequest(2, generated.FesDe25AtaPagedOpRead, uint64(sectors)))
	handled, err = srv.ServiceOnce(context.Background())
	if err != nil || !handled {
		t.Fatalf("out-of-range ServiceOnce failed: handled=%v err=%v", handled, err)
	}
	resp = binary.LittleEndian.Uint64(region[generated.FesDe25AtaPagedResponseOffset:])
	if uint32(resp) != 2 || uint32(resp>>32) != generated.FesDe25AtaPagedStatusOutOfRange {
		t.Fatalf("expected StatusOutOfRange, got 0x%x", resp)
	}

	// 3. Write 18 distinct chunks (exceeding MaxResidentDirtyChunks=16) to force eviction flush.
	seq := uint32(3)
	for chunk := uint32(0); chunk < MaxResidentDirtyChunks+2; chunk++ {
		lba := chunk*uint32(ChunkSectors) + 1
		payload := make([]byte, SectorBytes)
		binary.LittleEndian.PutUint32(payload, 0xfeed0000+chunk)
		copy(region[generated.FesDe25AtaPagedDataOffset:], payload)
		binary.LittleEndian.PutUint64(region[generated.FesDe25AtaPagedRequestOffset:], issueRequest(seq, generated.FesDe25AtaPagedOpWrite, uint64(lba)))
		handled, err = srv.ServiceOnce(context.Background())
		if err != nil || !handled {
			t.Fatalf("write chunk %d failed: %v", chunk, err)
		}
		seq++
	}
	if srv.DirtyCount() > MaxResidentDirtyChunks {
		t.Fatalf("dirty count %d exceeded MaxResidentDirtyChunks %d", srv.DirtyCount(), MaxResidentDirtyChunks)
	}

	// Commit and verify all modified sectors read back cleanly even through a fresh server instance!
	commit := CommittedState{Sectors: sectors, Cylinders: 10, Heads: 16, SectorsPerTrack: 16, CRC: 0x12345678}
	if err := srv.CommitPublished(context.Background(), commit); err != nil {
		t.Fatalf("CommitPublished failed: %v", err)
	}
	if srv.DirtyCount() != 0 {
		t.Fatalf("expected 0 dirty chunks after commit, got %d", srv.DirtyCount())
	}

	gotCommit, ok, err := store.LoadCommitted(context.Background())
	if err != nil || !ok || gotCommit != commit {
		t.Fatalf("LoadCommitted mismatch: ok=%v err=%v got=%+v", ok, err, gotCommit)
	}

	region2 := make([]byte, generated.FesDe25AtaPagedWindowBytes)
	srv2, err := Open(region2, nil, BytesBaseImage{Data: baseBytes}, sectors, store)
	if err != nil {
		t.Fatalf("Open srv2 failed: %v", err)
	}
	for chunk := uint32(0); chunk < MaxResidentDirtyChunks+2; chunk++ {
		lba := chunk*uint32(ChunkSectors) + 1
		binary.LittleEndian.PutUint64(region2[generated.FesDe25AtaPagedRequestOffset:], issueRequest(chunk+1, generated.FesDe25AtaPagedOpRead, uint64(lba)))
		if _, err := srv2.ServiceOnce(context.Background()); err != nil {
			t.Fatalf("srv2 read chunk %d failed: %v", chunk, err)
		}
		got := binary.LittleEndian.Uint32(region2[generated.FesDe25AtaPagedDataOffset:])
		if got != 0xfeed0000+chunk {
			t.Fatalf("reopened chunk %d LBA %d mismatch: got 0x%x want 0x%x", chunk, lba, got, 0xfeed0000+chunk)
		}
	}
}

func TestServerStartStopConcurrent(t *testing.T) {
	sectors := generated.FesDe25AtaPagedMinSectors
	baseBytes := makeTestBaseImage(sectors)
	reg := newSyncedRegion()
	srv, err := OpenRegion(reg, BytesBaseImage{Data: baseBytes}, sectors, nil)
	if err != nil {
		t.Fatalf("OpenRegion failed: %v", err)
	}

	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	for i := uint32(1); i <= 5; i++ {
		lba := uint64(i * 10)
		reg.Write64(generated.FesDe25AtaPagedRequestOffset, issueRequest(i, generated.FesDe25AtaPagedOpRead, lba))
		deadline := time.Now().Add(time.Second)
		for {
			resp := reg.Read64(generated.FesDe25AtaPagedResponseOffset)
			if uint32(resp) == i {
				if uint32(resp>>32) != generated.FesDe25AtaPagedStatusOk {
					t.Fatalf("request %d bad status: 0x%x", i, resp)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for async ATA response seq=%d", i)
			}
			time.Sleep(time.Millisecond)
		}
		var sec [SectorBytes]byte
		reg.ReadBlock(generated.FesDe25AtaPagedDataOffset, sec[:])
		if got := binary.LittleEndian.Uint32(sec[:]); got != uint32(lba)^0xa5a50000 {
			t.Fatalf("async read mismatch: got 0x%x want 0x%x", got, uint32(lba)^0xa5a50000)
		}
	}

	if err := srv.Stop(context.Background()); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if err := srv.CheckError(); err != nil {
		t.Fatalf("unexpected CheckError: %v", err)
	}
}

type failingReaderAt struct{ size int64 }

func (f failingReaderAt) ReadAt([]byte, int64) (int, error) { return 0, io.ErrUnexpectedEOF }
func (f failingReaderAt) Size() int64                       { return f.size }

// lbaImage is a disk whose every sector starts with its own number.
type lbaImage struct{ size int64 }

func (l lbaImage) Size() int64 { return l.size }
func (l lbaImage) ReadAt(p []byte, off int64) (int, error) {
	clear(p)
	for at := 0; at < len(p); at += SectorBytes {
		binary.LittleEndian.PutUint32(p[at:], uint32((off+int64(at))/int64(SectorBytes)))
	}
	return len(p), nil
}

// A disk past 4 GiB (fes.fabric.de25-ata-paged-large): 19,914 cylinders of 16 x 63.
func TestServerLargeDisk(t *testing.T) {
	const sectors = 19914 * 16 * 63
	store, err := NewFATDeltaStore(newMemDeltaVolume(), "FES/SAVES/LARGE")
	if err != nil {
		t.Fatal(err)
	}
	reg := make([]byte, generated.FesDe25AtaPagedWindowBytes)
	srv, err := Open(reg, nil, lbaImage{sectors * int64(SectorBytes)}, sectors, store)
	if err != nil {
		t.Fatal(err)
	}
	seq := uint32(0)
	request := func(op uint32, lba uint64) (uint32, uint32) {
		seq++
		binary.LittleEndian.PutUint64(reg[generated.FesDe25AtaPagedRequestOffset:], issueRequest(seq, op, lba))
		if handled, err := srv.ServiceOnce(t.Context()); !handled || err != nil {
			t.Fatalf("lba %d: %v %v", lba, handled, err)
		}
		return uint32(binary.LittleEndian.Uint64(reg[generated.FesDe25AtaPagedResponseOffset:]) >> 32),
			binary.LittleEndian.Uint32(reg[generated.FesDe25AtaPagedDataOffset:])
	}
	for _, lba := range []uint64{0, 8388608, sectors - 1} {
		if status, got := request(generated.FesDe25AtaPagedOpRead, lba); status != generated.FesDe25AtaPagedStatusOk || uint64(got) != lba {
			t.Fatalf("lba %d: status %d data %d", lba, status, got)
		}
	}
	if status, _ := request(generated.FesDe25AtaPagedOpRead, sectors); status != generated.FesDe25AtaPagedStatusOutOfRange {
		t.Fatalf("past the end: status %d", status)
	}
	binary.LittleEndian.PutUint32(reg[generated.FesDe25AtaPagedDataOffset:], 0xfeedface)
	if status, _ := request(generated.FesDe25AtaPagedOpWrite, sectors-1); status != generated.FesDe25AtaPagedStatusOk {
		t.Fatalf("write status %d", status)
	}
	if err := srv.FlushDirty(t.Context()); err != nil {
		t.Fatal(err)
	}
	if saved, ok, err := store.LoadChunk(t.Context(), (sectors-1)/uint32(ChunkSectors)); err != nil || !ok || len(saved) != ChunkBytes {
		t.Fatalf("saved chunk %v %v", ok, err)
	}
}

func TestServerIOErrorsAndValidation(t *testing.T) {
	if _, err := Open(make([]byte, 128), nil, BytesBaseImage{Data: make([]byte, 1<<20)}, generated.FesDe25AtaPagedMinSectors, nil); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("expected ErrInvalidImage for short region, got %v", err)
	}
	if _, err := Open(make([]byte, generated.FesDe25AtaPagedWindowBytes), nil, BytesBaseImage{Data: make([]byte, 1<<20)}, generated.FesDe25AtaPagedMinSectors-1, nil); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("expected ErrInvalidImage for tiny disk, got %v", err)
	}

	reg := make([]byte, generated.FesDe25AtaPagedWindowBytes)
	srv, err := Open(reg, nil, failingReaderAt{size: int64(generated.FesDe25AtaPagedMinSectors) * int64(SectorBytes)}, generated.FesDe25AtaPagedMinSectors, nil)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	binary.LittleEndian.PutUint64(reg[generated.FesDe25AtaPagedRequestOffset:], issueRequest(1, generated.FesDe25AtaPagedOpRead, 0))
	handled, opErr := srv.ServiceOnce(context.Background())
	if !handled || opErr == nil {
		t.Fatalf("expected handled=true and opErr!=nil on IO error, got (%v, %v)", handled, opErr)
	}
	resp := binary.LittleEndian.Uint64(reg[generated.FesDe25AtaPagedResponseOffset:])
	if uint32(resp>>32) != generated.FesDe25AtaPagedStatusIoError {
		t.Fatalf("expected StatusIoError, got 0x%x", resp)
	}
	if srv.CheckError() == nil {
		t.Fatalf("expected CheckError to retain first IO error")
	}
}

func TestNoDirtyChunkEvictionWithoutDeltaStore(t *testing.T) {
	sectors := generated.FesDe25AtaPagedMinSectors * 2
	baseBytes := makeTestBaseImage(sectors)
	reg := make([]byte, generated.FesDe25AtaPagedWindowBytes)
	srv, err := Open(reg, nil, BytesBaseImage{Data: baseBytes}, sectors, nil)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	writeLBA := func(seq uint32, lba uint64, val uint32) uint32 {
		var sec [SectorBytes]byte
		binary.LittleEndian.PutUint32(sec[:4], val)
		copy(reg[generated.FesDe25AtaPagedDataOffset:], sec[:])
		binary.LittleEndian.PutUint64(reg[generated.FesDe25AtaPagedRequestOffset:], issueRequest(seq, generated.FesDe25AtaPagedOpWrite, lba))
		handled, err := srv.ServiceOnce(context.Background())
		if !handled {
			t.Fatalf("expected write seq=%d handled", seq)
		}
		_ = err
		return uint32(binary.LittleEndian.Uint64(reg[generated.FesDe25AtaPagedResponseOffset:]) >> 32)
	}

	// Fill all MaxResidentDirtyChunks (16) dirty chunks when delta store is nil.
	seq := uint32(1)
	for i := 0; i < MaxResidentDirtyChunks; i++ {
		lba := uint64(i * ChunkSectors)
		if st := writeLBA(seq, lba, uint32(0xbeef0000)+uint32(i)); st != generated.FesDe25AtaPagedStatusOk {
			t.Fatalf("write chunk %d failed with status=%d", i, st)
		}
		seq++
	}

	// Writing a 17th distinct chunk must fail instead of discarding chunk 0.
	if st := writeLBA(seq, uint64(MaxResidentDirtyChunks*ChunkSectors), 0xdead9999); st != generated.FesDe25AtaPagedStatusIoError {
		t.Fatalf("17th dirty chunk status=%d, want StatusIoError (%d)", st, generated.FesDe25AtaPagedStatusIoError)
	}
	seq++

	// Rewriting chunk 0 still succeeds and all 16 acknowledged dirty chunks remain intact.
	if st := writeLBA(seq, 1, 0xcafe0000); st != generated.FesDe25AtaPagedStatusOk {
		t.Fatalf("rewrite within resident dirty chunk 0 failed status=%d", st)
	}
	seq++
	binary.LittleEndian.PutUint64(reg[generated.FesDe25AtaPagedRequestOffset:], issueRequest(seq, generated.FesDe25AtaPagedOpRead, 0))
	if handled, err := srv.ServiceOnce(context.Background()); !handled || err != nil {
		t.Fatalf("read chunk 0 failed: handled=%v err=%v", handled, err)
	}
	got := binary.LittleEndian.Uint32(reg[generated.FesDe25AtaPagedDataOffset:])
	if got != 0xbeef0000 {
		t.Fatalf("resident dirty chunk 0 lost after full cache: got 0x%x want 0xbeef0000", got)
	}
}
