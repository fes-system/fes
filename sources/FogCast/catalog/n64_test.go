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

// n64Files writes synthetic boot ROMs and one cartridge in each byte order.
func n64Files(t *testing.T, country byte, boots map[string]int) (root, bios string, cart []byte) {
	t.Helper()
	root, bios = t.TempDir(), t.TempDir()
	for name, size := range boots {
		if err := os.WriteFile(filepath.Join(bios, name), bytes.Repeat([]byte{name[len(name)-5]}, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cart = make([]byte, 128)
	for i := range cart {
		cart[i] = byte(i)
	}
	binary.BigEndian.PutUint32(cart, 0x80371240)
	cart[n64CountryOffset] = country
	for name, flip := range map[string]int{"game.z64": 0, "game.v64": 1, "game.n64": 3} {
		data := make([]byte, len(cart))
		for i := range data {
			data[i] = cart[i^flip]
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, bios, cart
}

func TestN64StreamPutsTheBootROMsAheadOfTheCartridge(t *testing.T) {
	root, bios, cart := n64Files(t, 'E', map[string]int{"boot.rom": n64BootBytes, "boot1.rom": n64BootROMBytes})
	image, err := OpenN64(context.Background(), root, "game.z64", bios)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	data, err := io.ReadAll(image)
	if err != nil {
		t.Fatal(err)
	}
	head := 12 + 2*8
	if int64(len(data)) != image.Size || len(data) != head+2*n64BootROMBytes+len(cart) {
		t.Fatalf("size %d, declared %d", len(data), image.Size)
	}
	if sum := sha256.Sum256(cart); image.Digest != hex.EncodeToString(sum[:]) {
		t.Fatal("digest is not the cartridge's, which its save is kept under")
	}
	if string(data[:8]) != "FESBOOT1" {
		t.Fatalf("magic %q", data[:8])
	}
	for i, want := range []uint32{2, 0x00, n64BootROMBytes, 0x40, n64BootROMBytes} {
		if got := binary.LittleEndian.Uint32(data[8+4*i:]); got != want {
			t.Fatalf("header word %d = %#x, want %#x", i, got, want)
		}
	}
	if !bytes.Equal(data[head+2*n64BootROMBytes:], cart) {
		t.Fatal("the cartridge does not follow the boot ROMs unchanged")
	}
}

func TestN64NeedsTheBootROMOfTheCartridgesRegion(t *testing.T) {
	for _, name := range []string{"game.z64", "game.v64", "game.n64"} {
		root, bios, _ := n64Files(t, 'P', map[string]int{"pif.ntsc.rom": n64BootBytes})
		if _, err := OpenN64(context.Background(), root, name, bios); err == nil || !strings.Contains(err.Error(), "boot1.rom") {
			t.Fatalf("%s: a PAL game without the PAL boot ROM: %v", name, err)
		}
		root, bios, _ = n64Files(t, 'E', map[string]int{"pif.ntsc.rom": n64BootBytes})
		image, err := OpenN64(context.Background(), root, name, bios)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		image.Close()
	}
	root, bios, _ := n64Files(t, 'E', map[string]int{"boot.rom": 1024})
	if _, err := OpenN64(context.Background(), root, "game.z64", bios); err == nil {
		t.Fatal("a boot ROM of the wrong size was taken")
	}
	if err := os.WriteFile(filepath.Join(root, "bad.z64"), make([]byte, 128), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenN64(context.Background(), root, "bad.z64", bios); err == nil {
		t.Fatal("a file that is no cartridge was taken")
	}
}
