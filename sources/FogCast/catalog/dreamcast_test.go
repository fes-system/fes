package catalog

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/dreamcast"
)

func TestDreamcastDiscImage(t *testing.T) {
	root := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	bios := write("boot.bin", bytes.Repeat([]byte{7}, dreamcast.BIOSSize))
	flash := write("flash.bin", bytes.Repeat([]byte{5}, dreamcast.FlashSize))
	track := append(bytes.Repeat([]byte{1}, 2048), bytes.Repeat([]byte{3}, 2352)...)
	audio := bytes.Repeat([]byte{2}, 2352)
	name := "disc.GDI"
	write(name, []byte("3\n1 0 4 2048 tracks.bin 0\n2 2 0 2352 audio.raw 0\n3 45000 4 2352 tracks.bin 2048\n"))
	three := write("tracks.bin", track)
	two := write("audio.raw", audio)
	disc, err := OpenDreamcast(context.Background(), root, name, bios, flash)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := io.ReadAll(disc)
	if err != nil {
		t.Fatal(err)
	}
	if err = disc.Close(); err != nil {
		t.Fatal(err)
	}
	data := dreamcast.HeaderSize + dreamcast.BIOSSize + dreamcast.FlashSize
	want := bytes.Join([][]byte{track[:2048], audio, track[2048:]}, nil)
	if blob[dreamcast.HeaderSize] != 7 || blob[data-1] != 5 || binary.LittleEndian.Uint32(blob[48:]) != 45150 || !bytes.Equal(blob[data:data+len(want)], want) || len(blob)%512 != 0 || len(blob)-data-len(want) >= 512 {
		t.Fatal("wrong FESGDI1 layout")
	}
	reject := func(gdi, boot, save string) {
		t.Helper()
		if f, err := OpenDreamcast(context.Background(), root, gdi, boot, save); err == nil {
			f.Close()
			t.Fatalf("accepted %q %q %q", gdi, boot, save)
		}
	}
	reject(name, two, flash)
	reject(name, bios, three)
	reject("../"+name, bios, flash)
	reject("disc.chd", bios, flash)
	write("tracks.bin", track[:len(track)-1])
	reject(name, bios, flash)
	write("tracks.bin", track)
	if err := os.Rename(two, two+".orig"); err != nil {
		t.Fatal(err)
	}
	if os.Symlink("audio.raw.orig", two) == nil {
		reject(name, bios, flash)
	}
}
