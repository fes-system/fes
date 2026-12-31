// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

type nopCloser struct{ closed bool }

func (n *nopCloser) Close() error { n.closed = true; return nil }

func buildTestRawCD(magic string, bios []byte, tracks []CDTrack, sectors uint32, boot *RawCDBoot, bootPayload []byte) ([]byte, string) {
	var raw bytes.Buffer
	var cd bytes.Buffer
	cd.WriteString(magic)
	_ = binary.Write(&cd, binary.LittleEndian, uint32(len(tracks)))
	_ = binary.Write(&cd, binary.LittleEndian, sectors)
	for _, tr := range tracks {
		mode := uint32(0)
		if tr.Data {
			mode = 1
		}
		_ = binary.Write(&cd, binary.LittleEndian, tr.Pregap)
		_ = binary.Write(&cd, binary.LittleEndian, tr.Start)
		_ = binary.Write(&cd, binary.LittleEndian, mode)
	}
	cd.Write(bios)
	for s := uint32(0); s < sectors; s++ {
		sec := make([]byte, RawSectorBytes)
		binary.LittleEndian.PutUint32(sec[:4], s)
		sec[4] = byte(s)
		cd.Write(sec)
	}
	sum := sha256.Sum256(cd.Bytes())
	if boot != nil && len(bootPayload) > 0 {
		raw.Write(boot.Header)
		raw.Write(bootPayload)
	}
	raw.Write(cd.Bytes())
	return raw.Bytes(), hex.EncodeToString(sum[:])
}

func TestOpenRawCDAndReadCache(t *testing.T) {
	bios := bytes.Repeat([]byte{0x5a}, 128<<10)
	tracks := []CDTrack{{Pregap: 0, Start: 0, Data: true}, {Pregap: 20, Start: 22, Data: false}}
	data, digest := buildTestRawCD(MegaCdDiscMagic, bios, tracks, 40, nil, nil)
	closer := &nopCloser{}
	gotBIOS, disc, err := OpenRawCD(context.Background(), MegaCdDiscMagic, len(bios), bytes.NewReader(data), closer, int64(len(data)), digest, nil)
	if err != nil {
		t.Fatalf("OpenRawCD: %v", err)
	}
	defer disc.Close()
	if !bytes.Equal(gotBIOS, bios) || disc.Sectors() != 40 || len(disc.Tracks()) != 2 {
		t.Fatalf("unexpected disc metadata: sectors=%d tracks=%+v", disc.Sectors(), disc.Tracks())
	}
	// Read non-sequentially and sequentially across cache fills.
	sec := make([]byte, RawSectorBytes)
	for _, lba := range []uint32{35, 0, 1, 2, 39} {
		if !disc.Read(lba, sec, 0) {
			t.Fatalf("Read(%d) failed", lba)
		}
		if got := binary.LittleEndian.Uint32(sec[:4]); got != lba {
			t.Fatalf("sector %d header=%d", lba, got)
		}
	}
	if disc.Read(40, sec, 0) {
		t.Fatal("expected out-of-range read to fail")
	}

	// Wrong digest closes closer and fails.
	badCloser := &nopCloser{}
	badDigest := hex.EncodeToString(make([]byte, 32))
	if _, _, err := OpenRawCD(context.Background(), MegaCdDiscMagic, len(bios), bytes.NewReader(data), badCloser, int64(len(data)), badDigest, nil); err == nil {
		t.Fatal("expected digest mismatch error")
	}
	if !badCloser.closed {
		t.Fatal("expected closer to be closed on failure")
	}
}

func TestOpenRawCDWithBootEnvelope(t *testing.T) {
	bios := bytes.Repeat([]byte{0x33}, MegaCdBiosBytes)
	bootData := bytes.Repeat([]byte{0x77}, int(megaCdBootEnvelope.PayloadBytes))
	tracks := []CDTrack{{Pregap: 0, Start: 0, Data: true}}
	data, digest := buildTestRawCD(MegaCdDiscMagic, bios, tracks, 4, &megaCdBootEnvelope, bootData)

	gotBIOS, disc, err := OpenRawCD(context.Background(), MegaCdDiscMagic, MegaCdBiosBytes, bytes.NewReader(data), &nopCloser{}, int64(len(data)), digest, &megaCdBootEnvelope)
	if err != nil {
		t.Fatalf("OpenRawCD with boot: %v", err)
	}
	defer disc.Close()
	if !bytes.Equal(gotBIOS, bios) || !bytes.Equal(disc.Boot(), bootData) {
		t.Fatal("boot or BIOS payload mismatch")
	}

	// Without opt-in boot envelope, prefix must fail.
	if _, _, err := OpenRawCD(context.Background(), MegaCdDiscMagic, MegaCdBiosBytes, bytes.NewReader(data), &nopCloser{}, int64(len(data)), digest, nil); err == nil {
		t.Fatal("expected failure without boot envelope opt-in")
	}
}
