// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

type dreamcastTestTrack struct {
	data  []byte
	reads []int
	fault int64
	err   error
}

func (r *dreamcastTestTrack) ReadAt(p []byte, off int64) (int, error) {
	r.reads = append(r.reads, len(p))
	if r.err != nil && off <= r.fault && off+int64(len(p)) > r.fault {
		return copy(p, r.data[off:r.fault]), r.err
	}
	return bytes.NewReader(r.data).ReadAt(p, off)
}

func TestDreamcastDiscWindow(t *testing.T) {
	for _, stride := range []int{2048, 2352} {
		const start, sectors = 113, 512
		end := start + sectors*stride
		src := &dreamcastTestTrack{data: make([]byte, end+4096)}
		for i := range src.data {
			src.data[i] = byte((i >> 9) ^ i)
		}
		w := &dreamcastReadWindow{stats: new(dreamcastStorageStats)}
		file := &dreamcastTrackReader{source: src, size: int64(end), window: w}
		p := make([]byte, stride)
		for off := start; off < end; off += stride {
			n, err := file.ReadAt(p, int64(off))
			if n != stride || err != nil || !bytes.Equal(p, src.data[off:off+stride]) {
				t.Fatalf("stride %d at %d: n=%d err=%v", stride, off, n, err)
			}
		}
		if w.stats.reads != uint64(len(src.reads)) || w.stats.elapsed < 0 {
			t.Fatalf("unexpected storage accounting %+v for %d reads", w.stats, len(src.reads))
		}
		batch := len(w.data) / stride
		if got, want := len(src.reads), 1+(sectors-1+batch-1)/batch; got != want {
			t.Fatalf("stride %d: %d reads, want %d", stride, got, want)
		}
		total := start
		for i, n := range src.reads {
			if n > len(w.data) || n%stride != 0 || i == 0 && n != stride {
				t.Fatalf("stride %d: read %d of %d bytes", stride, i, n)
			}
			total += n
		}
		if total != end {
			t.Fatalf("read up to %d, track ends at %d", total, end)
		}
		if n, err := file.ReadAt(p, int64(end-3)); n != 3 || err != io.EOF {
			t.Fatalf("short tail n=%d err=%v", n, err)
		}
		if n, err := file.ReadAt(p, int64(end)); n != 0 || err != io.EOF {
			t.Fatalf("past end n=%d err=%v", n, err)
		}
		if n, err := file.ReadAt(p, start); n != stride || err != nil || src.reads[len(src.reads)-1] != stride {
			t.Fatal("seek must start with one exact sector")
		}
	}
}

func TestDreamcastDiscWindowErrorsAndTrackChange(t *testing.T) {
	const stride = 2352
	w := new(dreamcastReadWindow)
	var p [stride]byte
	failure := errors.New("disc read failed")
	src := &dreamcastTestTrack{data: bytes.Repeat([]byte{0x55}, 32*stride)}
	a := &dreamcastTrackReader{source: src, size: int64(len(src.data)), window: w}
	bSrc := &dreamcastTestTrack{data: bytes.Repeat([]byte{0xaa}, 32*stride)}
	b := &dreamcastTrackReader{source: bSrc, size: int64(len(bSrc.data)), window: w}
	read := func(f *dreamcastTrackReader, index int64, expected byte) {
		t.Helper()
		n, err := f.ReadAt(p[:], index*stride)
		if n != stride || err != nil || !bytes.Equal(p[:], bytes.Repeat([]byte{expected}, stride)) {
			t.Fatalf("index %d: n=%d err=%v", index, n, err)
		}
	}
	read(a, 0, 0x55)
	read(a, 1, 0x55)
	read(b, 2, 0xaa) // same offsets as the previous file's cached data
	read(b, 3, 0xaa)
	read(a, 4, 0x55)
	src.err, src.fault = failure, 6*stride+3
	read(a, 5, 0x55) // read-ahead failed beyond this sector
	if n, err := a.ReadAt(p[:], 6*stride); n != 3 || !errors.Is(err, failure) {
		t.Fatalf("requested sector error lost: n=%d err=%v", n, err)
	}
	read(b, 5, 0xaa)
}
