// SPDX-License-Identifier: GPL-3.0-or-later
package atapaged

import (
	"bytes"
	"context"
	"math/rand/v2"
	"testing"
)

type countingStore struct {
	DeltaStore
	loads int
}

func (c *countingStore) LoadChunk(ctx context.Context, index uint32) ([]byte, bool, error) {
	c.loads++
	return c.DeltaStore.LoadChunk(ctx, index)
}

func TestSequentialReadsTouchTheCardOncePerChunk(t *testing.T) {
	const sectors = 20*ChunkSectors + 8 // the last chunk is short
	base := &countingBase{BytesBaseImage: BytesBaseImage{Data: makeTestBaseImage(uint32(sectors))}}
	disk, err := NewFATDeltaStore(newMemDeltaVolume(), "saves/cache")
	if err != nil {
		t.Fatal(err)
	}
	store := &countingStore{DeltaStore: disk}
	srv, err := OpenRegion(newSyncedRegion(), base, uint32(sectors), store)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, SectorBytes)
	for lba := range uint32(sectors) {
		if err := srv.readSectorLocked(t.Context(), lba, got); err != nil {
			t.Fatal(err)
		}
		if at := int(lba) * SectorBytes; !bytes.Equal(got, base.Data[at:at+SectorBytes]) {
			t.Fatalf("sector %d differs", lba)
		}
	}
	if base.reads != 21 || store.loads != 21 {
		t.Fatalf("21 chunks took %d image reads and %d delta lookups", base.reads, store.loads)
	}
}

// Random reads and writes over more chunks than either cache holds must agree
// with a plain copy of the disk, also after a flush and a fresh server.
func TestReadCacheAgreesWithDisk(t *testing.T) {
	const sectors = 40*ChunkSectors + 3
	rng := rand.New(rand.NewPCG(1, 2))
	base := BytesBaseImage{Data: makeTestBaseImage(uint32(sectors))}
	want := bytes.Clone(base.Data)
	store, err := NewFATDeltaStore(newMemDeltaVolume(), "saves/cache")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, SectorBytes)
	for range 3 {
		srv, err := OpenRegion(newSyncedRegion(), base, uint32(sectors), store)
		if err != nil {
			t.Fatal(err)
		}
		for range 5000 {
			lba := rng.Uint32N(uint32(sectors))
			at := int(lba) * SectorBytes
			if rng.IntN(3) == 0 {
				for i := range buf {
					buf[i] = byte(rng.Uint32())
				}
				if err := srv.writeSectorLocked(t.Context(), lba, buf); err != nil {
					t.Fatal(err)
				}
				copy(want[at:], buf)
			} else {
				if err := srv.readSectorLocked(t.Context(), lba, buf); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(buf, want[at:at+SectorBytes]) {
					t.Fatalf("sector %d differs", lba)
				}
			}
			if len(srv.readChunks) > maxReadChunks {
				t.Fatalf("%d chunks in the read cache", len(srv.readChunks))
			}
		}
		if err := srv.FlushDirty(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}
