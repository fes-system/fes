package catalog

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strings"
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
	disc, err := OpenDreamcast(root, name, bios, flash)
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
		if f, err := OpenDreamcast(root, gdi, boot, save); err == nil {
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

// A sparse uncompressed v5 CHD. The 45000-LBA break fits in a tiny
// fixture because each unallocated hunk represents zeroes. The two
// low-density tracks occupy 3 + 44997 disc frames but 4 + 45000 CHD
// frames. Only 2 + 1 sectors from them should reach the staged image.
func dreamcastCHD() []byte {
	const frame = 2448
	const hunk = 4 * frame
	const blocks = 45008 / 4
	const table = 1024
	const first = 5 // leave room for the header, metadata and map
	b := make([]byte, (first+3)*hunk)
	be := binary.BigEndian
	copy(b, "MComprHD")
	be.PutUint32(b[8:], 124)
	be.PutUint32(b[12:], 5)
	be.PutUint64(b[32:], blocks*hunk)
	be.PutUint64(b[40:], table)
	be.PutUint64(b[48:], 124)
	be.PutUint32(b[56:], hunk)
	be.PutUint32(b[60:], frame)
	off := 124
	for i, desc := range []string{
		"TRACK:1 TYPE:MODE1_RAW SUBTYPE:NONE FRAMES:3 PAD:1",
		"TRACK:2 TYPE:AUDIO SUBTYPE:NONE FRAMES:44997 PAD:44996",
		"TRACK:3 TYPE:MODE1_RAW SUBTYPE:NONE FRAMES:4 PAD:0",
	} {
		body := desc + " PREGAP:0 PGTYPE:MODE1 PGSUB:NONE POSTGAP:0\x00"
		copy(b[off:], "CHGD")
		be.PutUint32(b[off+4:], uint32(len(body)))
		copy(b[off+16:], body)
		next := off + 16 + len(body)
		if i < 2 {
			be.PutUint64(b[off+8:], uint64(next))
		}
		off = next
	}
	for i, index := range []int{0, 1, blocks - 1} {
		be.PutUint32(b[table+4*index:], uint32(first+i))
		for j := range hunk {
			b[(first+i)*hunk+j] = byte(17*i + j)
		}
	}
	return b
}

func TestDreamcastGDROMCHD(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	bios := write("boot.bin", make([]byte, dreamcast.BIOSSize))
	buf := dreamcastCHD()
	name := "disc.ChD"
	write(name, buf)
	if !IsDreamcastImage(name) || IsDreamcastImage("disc.cdi") {
		t.Fatal("unexpected Dreamcast admission")
	}
	// Construct the equivalent standalone raw GDI independently.
	write("disc.gdi", []byte("3\n1 0 4 2352 a.bin 0\n2 3 0 2352 b.raw 0\n3 45000 4 2352 c.bin 0\n"))
	for i, base := range []string{"a.bin", "b.raw", "c.bin"} {
		data := make([]byte, []int{2, 1, 4}[i]*2352)
		for j := range data {
			pos := j/2352*2448 + j%2352
			if i == 1 {
				pos ^= 1
			}
			data[j] = byte(i*17 + pos)
		}
		write(base, data)
	}
	read := func(name string) []byte {
		t.Helper()
		image, err := OpenDreamcast(dir, name, bios, "")
		if err != nil {
			t.Fatal(err)
		}
		defer image.Close()
		got, err := io.ReadAll(image)
		if err != nil || int64(len(got)) != image.Size {
			t.Fatalf("stream %s: %v (%d bytes)", name, err, len(got))
		}
		return got
	}
	if !bytes.Equal(read(name), read("disc.gdi")) {
		t.Fatal("CHD and GDI differ")
	}
	// The kit's copy is found again without reading the disc, until the disc or
	// either firmware file changes.
	key := func(flash string) string {
		t.Helper()
		image, err := OpenDreamcast(dir, name, bios, flash)
		if err != nil {
			t.Fatal(err)
		}
		defer image.Close()
		key, err := image.SourceKey(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	first := key("")
	if key("") != first {
		t.Fatal("the same disc got two keys")
	}
	flash := make([]byte, dreamcast.FlashSize)
	flash[dreamcast.FlashSize-1] = 1
	if key(write("flash.bin", flash)) == first {
		t.Fatal("another flash kept the disc's key")
	}
	reject := func(file string) {
		t.Helper()
		if img, err := OpenDreamcast(dir, file, bios, ""); err == nil {
			img.Close()
			t.Fatalf("accepted %q", file)
		}
	}
	reject("../" + name)
	if os.Symlink(name, filepath.Join(dir, "alias.chd")) == nil {
		reject("alias.chd")
	}
	for _, bad := range [][]byte{
		bytes.Replace(buf, []byte("FRAMES:3"), []byte("FRAMES:4"), 1),
		bytes.Replace(buf, []byte("TYPE:AUDIO"), []byte("TYPE:MODE1"), 1),
		bytes.ReplaceAll(buf, []byte("CHGD"), []byte("CHT2")),
		buf[:len(buf)-1],
	} {
		write("bad.chd", bad)
		reject("bad.chd")
	}
}

// A disc of another region than the player's flash starts: the stream's flash
// has the disc's region, and a ZIP does for a firmware file.
func TestDreamcastRegion(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	bios := func(version string) []byte {
		data := make([]byte, dreamcast.BIOSSize)
		copy(data[dreamcast.BIOSTitleOffset:], "SEGA SEGAKATANA  KABUTO Ver."+version)
		return data
	}
	flash := make([]byte, dreamcast.FlashSize)
	copy(flash[0x1a000:], "00010Dreamcast  ")
	copy(flash[0x1a0a0:], "00010Dreamcast  ")
	var packed bytes.Buffer
	archive := zip.NewWriter(&packed)
	for name, data := range map[string][]byte{"readme.txt": []byte("hello"), "boot.bin": bios("1.01d"), "flash.bin": flash} {
		w, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	both := write("firmware.zip", packed.Bytes())
	japanese, saved := write("jp.bin", bios("1.004")), write("flash.bin", flash)
	write("one.bin", make([]byte, 2048))
	write("two.raw", make([]byte, 2352))
	boot := make([]byte, 2048)
	copy(boot, "SEGA SEGAKATANA SEGA ENTERPRISES0000 GD-ROM1/1  U       ")
	write("three.bin", boot)
	write("us.gdi", []byte("3\n1 0 4 2048 one.bin 0\n2 450 0 2352 two.raw 0\n3 45000 4 2048 three.bin 0\n"))
	disc, err := OpenDreamcast(dir, "us.gdi", both, both)
	if err != nil {
		t.Fatal(err)
	}
	defer disc.Close()
	blob, err := io.ReadAll(disc)
	if err != nil || int64(len(blob)) != disc.Size {
		t.Fatal(err, len(blob))
	}
	at := dreamcast.HeaderSize + dreamcast.BIOSSize + 0x1a000
	if got := string(blob[at : at+16]); got != "00110Dreamcast  " || !bytes.Equal(blob[dreamcast.HeaderSize:][:dreamcast.BIOSSize], bios("1.01d")) {
		t.Fatalf("flash record %q", got)
	}
	if kept, _ := os.ReadFile(saved); !bytes.Equal(kept, flash) {
		t.Fatal("the player's flash changed")
	}
	if image, err := OpenDreamcast(dir, "us.gdi", japanese, saved); err == nil || !strings.Contains(err.Error(), "Japanese discs only") {
		if err == nil {
			image.Close()
		}
		t.Fatalf("US disc with the Japanese BIOS: %v", err)
	}
	copy(boot[0x30:], "JUE")
	write("three.bin", boot)
	image, err := OpenDreamcast(dir, "us.gdi", japanese, saved)
	if err != nil {
		t.Fatal(err)
	}
	image.Close()
}
