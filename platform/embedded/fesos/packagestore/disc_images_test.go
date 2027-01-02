// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/storagepolicy"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestMediaDataPsxAndMegaCdRecords(t *testing.T) {
	base := strings.Repeat("a", 64)
	cases := []struct {
		name      string
		coreID    string
		wrongCore string
		layout    string
		size      int
	}{
		{"psx", protocol.MisterPsxCore, protocol.MisterMegaCDCore, LayoutPsxMemcard, psxMemcardBytes},
		{"megacd", protocol.MisterMegaCDCore, protocol.MisterPsxCore, LayoutMegaCdBram, megaCdBramBytes},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := protocol.MediaRecordIdentity{CoreID: tc.coreID, GameID: tc.name + "-game", BaseMediaID: base, Unit: 0}
			payload := bytes.Repeat([]byte{0x5c}, tc.size)
			enc, err := EncodeMediaDataRecord(id, tc.layout, payload)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			dec, err := DecodeMediaDataRecord(enc, id)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if dec.LayoutID != tc.layout || !bytes.Equal(dec.Payload, payload) {
				t.Fatalf("round-trip mismatch: layout=%s len=%d", dec.LayoutID, len(dec.Payload))
			}
			wrongID := id
			wrongID.CoreID = tc.wrongCore
			if _, err := EncodeMediaDataRecord(wrongID, tc.layout, payload); !errors.Is(err, ErrIncompatibleData) {
				t.Fatalf("expected ErrIncompatibleData for wrong core encode, got %v", err)
			}
			if _, err := DecodeMediaDataRecord(enc, wrongID); !errors.Is(err, ErrIncompatibleData) {
				t.Fatalf("expected ErrIncompatibleData for wrong core decode, got %v", err)
			}
			if _, err := EncodeMediaDataRecord(id, tc.layout, payload[:tc.size-1]); !errors.Is(err, ErrCorruptData) {
				t.Fatalf("expected ErrCorruptData for wrong size, got %v", err)
			}
		})
	}
}

func TestDiscImageProbeStageOpenAndTempStream(t *testing.T) {
	ctx := context.Background()
	mfs := newWritableMemFS(64 << 20)
	lease := &uploadTestLease{r: sdcontrol.Receipt{Owner: 11, Generation: 2, Active: true, Prepared: true}}
	store, err := New(mfs, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLibraryDataRoots(FESData3CoreDataRoot, FESData3MediaDataRoot, FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	source := strings.Repeat("b", 64)
	disc := []byte("FESPSX1\x00test-disc-data")
	sum := sha256.Sum256(disc)
	wantSHA := hex.EncodeToString(sum[:])

	got, err := store.ProbeDiscImage(ctx, source)
	if err != nil || got.Staged {
		t.Fatalf("initial probe=%+v err=%v", got, err)
	}
	staged, err := store.StageDiscImage(ctx, source, int64(len(disc)), bytes.NewReader(disc))
	if err != nil || !staged.Staged || staged.SHA256 != wantSHA || staged.Size != int64(len(disc)) {
		t.Fatalf("stage=%+v err=%v", staged, err)
	}
	got, err = store.ProbeDiscImage(ctx, source)
	if err != nil || !got.Staged || got.SHA256 != wantSHA {
		t.Fatalf("probe after stage=%+v err=%v", got, err)
	}
	ra, closer, err := store.OpenStagedDiscImage(ctx, wantSHA, int64(len(disc)))
	if err != nil {
		t.Fatalf("OpenStagedDiscImage: %v", err)
	}
	buf := make([]byte, len(disc))
	if _, err := ra.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt: %v", err)
	}
	if !bytes.Equal(buf, disc) {
		t.Fatalf("read back=%q want %q", buf, disc)
	}
	_ = closer.Close()

	// Boot ROMs in front of a disc leave its name as it is.
	withBoot := append([]byte("FESBOOT1\x01\x00\x00\x00\x06\x00\x00\x00\x04\x00\x00\x00rom1"), disc...)
	staged, err = store.StageDiscImage(ctx, strings.Repeat("c", 64), int64(len(withBoot)), bytes.NewReader(withBoot))
	if err != nil || staged.SHA256 != wantSHA || staged.Size != int64(len(withBoot)) {
		t.Fatalf("stage with boot ROMs=%+v err=%v", staged, err)
	}

	// Eviction removes matching .source sidecar alongside .img.
	srcKey := func(i byte) string { return strings.Repeat(string('0'+i), 64) }
	for i := byte(1); i <= StagedDiskImagesKept; i++ {
		body := append([]byte("disc-"), i)
		if _, err := store.StageDiscImage(ctx, srcKey(i), int64(len(body)), bytes.NewReader(body)); err != nil {
			t.Fatalf("stage %d: %v", i, err)
		}
	}
	if _, err := fs.Stat(mfs, path.Join(store.activeDiskImagesRootLocked(), wantSHA+".img.source")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected evicted .img.source to be removed, err=%v", err)
	}

	// StageTempDiscStream removes its temp file on close.
	ra, closer, err = store.StageTempDiscStream(ctx, int64(len(disc)), bytes.NewReader(disc))
	if err != nil {
		t.Fatalf("StageTempDiscStream: %v", err)
	}
	tmpBuf := make([]byte, len(disc))
	if _, err := ra.ReadAt(tmpBuf, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("temp ReadAt: %v", err)
	}
	if !bytes.Equal(tmpBuf, disc) {
		t.Fatal("temp stream mismatch")
	}
	if err := closer.Close(); err != nil {
		t.Fatalf("temp Close: %v", err)
	}
}

type tinyChunkReader struct {
	data  []byte
	chunk int
}

func (r *tinyChunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := r.chunk
	if n > len(p) {
		n = len(p)
	}
	if n > len(r.data) {
		n = len(r.data)
	}
	copy(p[:n], r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

type countingStreamFile struct {
	storagepolicy.StreamWriteFile
	sizes []int
}

func (f *countingStreamFile) Write(p []byte) (int, error) {
	f.sizes = append(f.sizes, len(p))
	return f.StreamWriteFile.Write(p)
}

type countingStreamFS struct {
	*writableMemFS
	files []*countingStreamFile
}

func (c *countingStreamFS) OpenWriteStream(ctx context.Context, name string) (storagepolicy.StreamWriteFile, error) {
	sf, err := c.writableMemFS.OpenWriteStream(ctx, name)
	if err != nil {
		return nil, err
	}
	wrapped := &countingStreamFile{StreamWriteFile: sf}
	c.files = append(c.files, wrapped)
	return wrapped, nil
}

func TestDiscImageStreamCoalescesSmallReads(t *testing.T) {
	ctx := context.Background()
	base := newWritableMemFS(64 << 20)
	cfs := &countingStreamFS{writableMemFS: base}
	lease := &uploadTestLease{r: sdcontrol.Receipt{Owner: 12, Generation: 2, Active: true, Prepared: true}}
	store, err := New(cfs, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLibraryDataRoots(FESData3CoreDataRoot, FESData3MediaDataRoot, FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	disc := make([]byte, 300<<10)
	for i := range disc {
		disc[i] = byte(i*31 + 7)
	}
	sum := sha256.Sum256(disc)
	wantSHA := hex.EncodeToString(sum[:])
	source := strings.Repeat("c", 64)

	staged, err := store.StageDiscImage(ctx, source, int64(len(disc)), &tinyChunkReader{data: disc, chunk: 1460})
	if err != nil || !staged.Staged || staged.SHA256 != wantSHA || staged.Size != int64(len(disc)) {
		t.Fatalf("StageDiscImage=%+v err=%v", staged, err)
	}
	if len(cfs.files) != 1 {
		t.Fatalf("expected 1 stream write file, got %d", len(cfs.files))
	}
	gotSizes := cfs.files[0].sizes
	if len(gotSizes) > 3 || len(gotSizes) < 3 || gotSizes[0] != 128<<10 || gotSizes[1] != 128<<10 || gotSizes[2] != 44<<10 {
		t.Fatalf("unexpected coalesced Write sizes: %v (want [131072 131072 45056])", gotSizes)
	}
	ra, closer, err := store.OpenStagedDiscImage(ctx, wantSHA, int64(len(disc)))
	if err != nil {
		t.Fatalf("OpenStagedDiscImage: %v", err)
	}
	defer closer.Close()
	got := make([]byte, len(disc))
	if _, err := ra.ReadAt(got, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt: %v", err)
	}
	if !bytes.Equal(got, disc) {
		t.Fatal("coalesced staged disc bytes mismatch")
	}
}

func TestStageDiskImageCoalescesSmallReads(t *testing.T) {
	ctx := context.Background()
	base := newWritableMemFS(64 << 20)
	cfs := &countingStreamFS{writableMemFS: base}
	lease := &uploadTestLease{r: sdcontrol.Receipt{Owner: 12, Generation: 2, Active: true, Prepared: true}}
	store, err := New(cfs, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLibraryDataRoots(FESData3CoreDataRoot, FESData3MediaDataRoot, FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	raw := bytes.Repeat([]byte{0x5a}, 600<<10)
	sum := sha256.Sum256(raw)
	sha := hex.EncodeToString(sum[:])

	st, err := store.StageDiskImage(ctx, sha, int64(len(raw)), &tinyChunkReader{data: raw, chunk: 4380})
	if err != nil || !st.Staged || st.SHA256 != sha || st.Size != int64(len(raw)) {
		t.Fatalf("StageDiskImage = %+v err=%v", st, err)
	}
	if len(cfs.files) != 1 {
		t.Fatalf("expected 1 stream write file, got %d", len(cfs.files))
	}
	gotSizes := cfs.files[0].sizes
	if len(gotSizes) != 3 || gotSizes[0] != 256<<10 || gotSizes[1] != 256<<10 || gotSizes[2] != 88<<10 {
		t.Fatalf("unexpected coalesced Write sizes: %v (want [262144 262144 90112])", gotSizes)
	}
}
