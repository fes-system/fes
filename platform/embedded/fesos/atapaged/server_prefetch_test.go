// SPDX-License-Identifier: GPL-3.0-or-later

package atapaged

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

type countingBase struct {
	BytesBaseImage
	reads int
}

func (b *countingBase) ReadAt(p []byte, off int64) (int, error) {
	b.reads++
	return b.BytesBaseImage.ReadAt(p, off)
}

func TestPrefetchedSectorIsConsumedAndInvalidatedByWrite(t *testing.T) {
	ctx := context.Background()
	sectors := uint32(generated.FesDe25AtaPagedMinSectors)
	base := &countingBase{BytesBaseImage: BytesBaseImage{Data: makeTestBaseImage(sectors)}}
	region := make([]byte, generated.FesDe25AtaPagedWindowBytes)
	srv, err := Open(region, nil, base, sectors, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.PrefetchSector(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if base.reads != 1 {
		t.Fatalf("prefetch reads=%d, want 1", base.reads)
	}
	read := func(seq uint32) []byte {
		t.Helper()
		binary.LittleEndian.PutUint64(region[generated.FesDe25AtaPagedRequestOffset:], issueRequest(seq, generated.FesDe25AtaPagedOpRead, 0))
		if handled, err := srv.ServiceOnce(ctx); !handled || err != nil {
			t.Fatalf("read handled=%t err=%v", handled, err)
		}
		offset := int(generated.FesDe25AtaPagedDataOffset)
		return bytes.Clone(region[offset : offset+SectorBytes])
	}
	if got := read(1); !bytes.Equal(got, base.Data[:SectorBytes]) || base.reads != 1 {
		t.Fatalf("first request did not use prepared data: reads=%d", base.reads)
	}
	read(2)
	if base.reads != 2 {
		t.Fatalf("prepared data must be consumed once: reads=%d", base.reads)
	}
	if err := srv.PrefetchSector(ctx, 0); err != nil {
		t.Fatal(err)
	}
	written := bytes.Repeat([]byte{0x6b}, SectorBytes)
	copy(region[generated.FesDe25AtaPagedDataOffset:], written)
	binary.LittleEndian.PutUint64(region[generated.FesDe25AtaPagedRequestOffset:], issueRequest(3, generated.FesDe25AtaPagedOpWrite, 0))
	if handled, err := srv.ServiceOnce(ctx); !handled || err != nil {
		t.Fatalf("write handled=%t err=%v", handled, err)
	}
	if got := read(4); !bytes.Equal(got, written) {
		t.Fatal("read returned stale prepared bytes after a write")
	}
}

func TestPrefetchSectorRejectsErrors(t *testing.T) {
	sectors := uint32(generated.FesDe25AtaPagedMinSectors)
	srv, err := Open(make([]byte, generated.FesDe25AtaPagedWindowBytes), nil, failingReaderAt{size: int64(sectors) * int64(SectorBytes)}, sectors, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.PrefetchSector(context.Background(), 0); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("read failure = %v", err)
	}
	if err := srv.PrefetchSector(context.Background(), sectors); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("out-of-range error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := srv.PrefetchSector(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled error = %v", err)
	}
}
