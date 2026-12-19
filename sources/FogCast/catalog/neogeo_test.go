package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// neoGeoFiles writes a synthetic BIOS folder (no real BIOS bytes) and a
// one-section .neo cartridge, returning the library root and BIOS folder.
func neoGeoFiles(t *testing.T, system string) (string, string, []byte) {
	t.Helper()
	root, bios := t.TempDir(), t.TempDir()
	for name, size := range map[string]int{system: 128 << 10, neoGeoLO: 64 << 10, neoGeoSFIX: 128 << 10} {
		if err := os.WriteFile(filepath.Join(bios, name), bytes.Repeat([]byte{name[0]}, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	neo := make([]byte, neoGeoHeaderSize+16)
	copy(neo, "NEO\x01")
	binary.LittleEndian.PutUint32(neo[4:], 16) // P
	copy(neo[neoGeoHeaderSize:], "cartridge P rom!")
	if err := os.MkdirAll(filepath.Join(root, "games"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "games", "test.neo"), neo, 0o644); err != nil {
		t.Fatal(err)
	}
	return root, bios, neo
}

func TestNeoGeoStreamJoinsCartridgeAndBIOS(t *testing.T) {
	root, bios, neo := neoGeoFiles(t, neoGeoMVSSystem)
	image, err := OpenNeoGeo(context.Background(), root, "games/test.neo", bios)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	data, err := io.ReadAll(image)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(data)) != image.Size || len(data) != 32+(128+64+128)<<10+len(neo) {
		t.Fatalf("size %d, declared %d", len(data), image.Size)
	}
	sum := sha256.Sum256(data)
	if image.Digest != hex.EncodeToString(sum[:]) {
		t.Fatal("digest is not the stream's")
	}
	want := []uint32{1, 128 << 10, 64 << 10, 128 << 10, uint32(len(neo)), 0}
	if string(data[:8]) != "FESNEO1\x00" {
		t.Fatalf("magic %q", data[:8])
	}
	for i, w := range want {
		if got := binary.LittleEndian.Uint32(data[8+4*i:]); got != w {
			t.Fatalf("header word %d = %d, want %d", i, got, w)
		}
	}
	if data[32] != 's' || data[32+128<<10] != '0' || data[32+192<<10] != 's' ||
		!bytes.Equal(data[32+320<<10:], neo) {
		t.Fatal("sections are not system, LO, SFIX, .neo")
	}
}

func TestNeoGeoStreamFallsBackToAESAndChecksFiles(t *testing.T) {
	root, bios, _ := neoGeoFiles(t, neoGeoAESSystem)
	image, err := OpenNeoGeo(context.Background(), root, "games/test.neo", bios)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 12)
	if _, err := io.ReadFull(image, head); err != nil || binary.LittleEndian.Uint32(head[8:]) != 0 {
		t.Fatalf("AES-only folder: flags %v, %v", head[8:], err)
	}
	image.Close()

	// A 128 KiB LO (newer MAME sets) and the older SFIX name are accepted.
	if err := os.WriteFile(filepath.Join(bios, neoGeoLO), bytes.Repeat([]byte{'L'}, 128<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(bios, neoGeoSFIX), filepath.Join(bios, neoGeoOldSFIX)); err != nil {
		t.Fatal(err)
	}
	image, err = OpenNeoGeo(context.Background(), root, "games/test.neo", bios)
	if err != nil {
		t.Fatal(err)
	}
	if image.Size != 32+(128+64+128)<<10+neoGeoHeaderSize+16 {
		t.Fatalf("128 KiB LO stream is %d bytes", image.Size)
	}
	image.Close()

	if err := os.WriteFile(filepath.Join(bios, neoGeoLO), []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenNeoGeo(context.Background(), root, "games/test.neo", bios); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("short LO: %v", err)
	}
	root, bios, neo := neoGeoFiles(t, neoGeoMVSSystem)
	if err := os.WriteFile(filepath.Join(root, "games", "test.neo"), neo[:len(neo)-1], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenNeoGeo(context.Background(), root, "games/test.neo", bios); err == nil || !strings.Contains(err.Error(), "shorter") {
		t.Fatalf("truncated .neo: %v", err)
	}
	if _, err := OpenNeoGeo(context.Background(), root, "../escape.neo", bios); err == nil {
		t.Fatal("a path outside the library root opened")
	}
}
