package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/third_party/mameneogeo"
)

// pattern is synthetic ROM data (no real ROM bytes).
func pattern(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7+i>>9) ^ seed
	}
	return b
}

type zipMember struct {
	name string
	data []byte
}

func writeZip(t *testing.T, name string, members ...zipMember) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, m := range members {
		f, err := w.CreateHeader(&zip.FileHeader{Name: m.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(m.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// joyjoyROMs are synthetic files under the names MAME's joyjoy set loads:
// a 512 KiB word-swapped P, the 128 KiB S, a 256 KiB M1 (NEO_BIOS_AUDIO_256K),
// separate ADPCM-A and ADPCM-B ROMs and one C1/C2 pair.
func joyjoyROMs() []zipMember {
	p := pattern(0x80000, 1)
	p[0x108], p[0x109] = 0x21, 0x00 // NGH 021, as the cartridge header word
	return []zipMember{
		{"021-p1.p1", p}, {"021-s1.s1", pattern(0x20000, 2)}, {"021-m1.m1", pattern(0x40000, 3)},
		{"021-v11.v11", pattern(0x80000, 4)}, {"021-v21.v21", pattern(0x80000, 5)},
		{"021-c1.c1", pattern(0x80000, 6)}, {"021-c2.c2", pattern(0x80000, 7)},
	}
}

// joyjoyNeo is the .neo NeoBuilder makes from those files, built here
// without the set table.
func joyjoyNeo(roms []zipMember) []byte {
	c := make([]byte, 0x100000)
	for i := range roms[5].data {
		c[2*i], c[2*i+1] = roms[5].data[i], roms[6].data[i]
	}
	sections := [][]byte{roms[0].data, roms[1].data, roms[2].data, roms[3].data, roms[4].data, c}
	head := make([]byte, neoGeoHeaderSize)
	copy(head, "NEO\x01")
	for i, s := range sections {
		binary.LittleEndian.PutUint32(head[4+4*i:], uint32(len(s)))
	}
	binary.LittleEndian.PutUint32(head[40:], 0x21)
	copy(head[44:], "joyjoy")
	return bytes.Join(append([][]byte{head}, sections...), nil)
}

func TestNeoGeoSetZipStreamsAsItsNeo(t *testing.T) {
	root, bios, _ := neoGeoFiles(t, neoGeoMVSSystem)
	roms := joyjoyROMs()
	writeZip(t, filepath.Join(root, "games", "joyjoy.zip"), roms...)
	neo := joyjoyNeo(roms)
	if err := os.WriteFile(filepath.Join(root, "games", "joyjoy.neo"), neo, 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsNeoGeoCartridge("games/joyjoy.zip") || IsNeoGeoCartridge("games/notaset.zip") {
		t.Fatal("IsNeoGeoCartridge does not follow the set table")
	}
	fromZip, err := OpenNeoGeo(context.Background(), root, "games/joyjoy.zip", bios)
	if err != nil {
		t.Fatal(err)
	}
	defer fromZip.Close()
	fromNeo, err := OpenNeoGeo(context.Background(), root, "games/joyjoy.neo", bios)
	if err != nil {
		t.Fatal(err)
	}
	defer fromNeo.Close()
	if fromZip.Digest != fromNeo.Digest || fromZip.Size != fromNeo.Size {
		t.Fatalf("zip stream %d bytes %s, .neo stream %d bytes %s", fromZip.Size, fromZip.Digest, fromNeo.Size, fromNeo.Digest)
	}
	data, err := io.ReadAll(fromZip)
	if err != nil || !bytes.Equal(data[32+320<<10:], neo) {
		t.Fatalf("zip stream does not end with the .neo: %v", err)
	}
}

func TestNeoGeoSplitCloneUsesItsParentZip(t *testing.T) {
	root, bios, _ := neoGeoFiles(t, neoGeoMVSSystem)
	dir := filepath.Join(root, "games")
	// vliner53 differs from its parent vliner only in its P ROM, so a split
	// vliner53.zip holds just that.
	writeZip(t, filepath.Join(dir, "vliner53.zip"), zipMember{"epr_53.p1", pattern(0x80000, 9)})
	_, err := OpenNeoGeo(context.Background(), root, "games/vliner53.zip", bios)
	if err == nil || !strings.Contains(err.Error(), "vliner53 is missing s-1.s1, m-1.m1, c-1.c1 and 1 more") {
		t.Fatalf("clone without its parent: %v", err)
	}
	writeZip(t, filepath.Join(dir, "vliner.zip"),
		zipMember{"epr_7a.p1", pattern(0x80000, 1)}, zipMember{"s-1.s1", pattern(0x20000, 2)},
		zipMember{"m-1.m1", pattern(0x10000, 3)}, zipMember{"c-1.c1", pattern(0x80000, 4)},
		zipMember{"c-2.c2", pattern(0x80000, 5)})
	image, err := OpenNeoGeo(context.Background(), root, "games/vliner53.zip", bios)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	data, err := io.ReadAll(image)
	if err != nil {
		t.Fatal(err)
	}
	neo := data[32+320<<10:]
	p := binary.LittleEndian.Uint32(neo[4:])
	if p != 0x80000 || !bytes.Equal(neo[neoGeoHeaderSize:neoGeoHeaderSize+p], pattern(0x80000, 9)) ||
		string(neo[44:52]) != "vliner53" {
		t.Fatal("the clone's P or name is not the clone's")
	}
	if m := binary.LittleEndian.Uint32(neo[12:]); m != 0x10000 {
		t.Fatalf("M is %#x bytes, want the 64 KiB M1", m)
	}
}

// A clone zip that holds all its ROMs never reads its parent's, so a damaged
// parent beside it does not block it.
func TestNeoGeoCompleteCloneIgnoresADamagedParent(t *testing.T) {
	root, bios, _ := neoGeoFiles(t, neoGeoMVSSystem)
	dir := filepath.Join(root, "games")
	writeZip(t, filepath.Join(dir, "vliner53.zip"),
		zipMember{"epr_53.p1", pattern(0x80000, 9)}, zipMember{"s-1.s1", pattern(0x20000, 2)},
		zipMember{"m-1.m1", pattern(0x10000, 3)}, zipMember{"c-1.c1", pattern(0x80000, 4)},
		zipMember{"c-2.c2", pattern(0x80000, 5)})
	if err := os.WriteFile(filepath.Join(dir, "vliner.zip"), []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	image, err := OpenNeoGeo(context.Background(), root, "games/vliner53.zip", bios)
	if err != nil {
		t.Fatal(err)
	}
	image.Close()
}

func TestNeoGeoSetRefusals(t *testing.T) {
	root, bios, _ := neoGeoFiles(t, neoGeoMVSSystem)
	dir := filepath.Join(root, "games")
	for name, want := range map[string]string{
		"kof2002.zip": "kof2002 cannot run: its KOF2002-family program encryption",
		"kof98.zip":   "kof98 cannot run: its encrypted 68k program",
		"kof10th.zip": "kof10th cannot run: it is a bootleg",
		"joyjoy.zip":  "joyjoy is missing 021-p1.p1",
	} {
		writeZip(t, filepath.Join(dir, name), zipMember{"readme.txt", []byte("no ROMs")})
		if _, err := OpenNeoGeo(context.Background(), root, "games/"+name, bios); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	// A .neo too large for the SDRAM is refused as the runtime would.
	neo := make([]byte, neoGeoHeaderSize)
	copy(neo, "NEO\x01")
	binary.LittleEndian.PutUint32(neo[4:], 0) // P
	binary.LittleEndian.PutUint32(neo[24:], 126<<20)
	if err := os.WriteFile(filepath.Join(dir, "big.neo"), neo, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(dir, "big.neo"), neoGeoHeaderSize+126<<20); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenNeoGeo(context.Background(), root, "games/big.neo", bios); err == nil || !strings.Contains(err.Error(), "128 MiB SDRAM") {
		t.Fatalf("oversized .neo: %v", err)
	}
}

func TestNeoGeoCartridgeFits(t *testing.T) {
	for _, c := range []struct {
		p, c int64
		fits bool
	}{
		{512 << 10, 125 << 20, true}, // the sprites start at 3 MiB
		{512 << 10, 125<<20 + 1, false},
		{9 << 20, 117 << 20, true},    // P to 11 MiB
		{9<<20 + 1, 117 << 20, false}, // P padded to 10 MiB, sprites from 12
	} {
		if NeoGeoCartridgeFits(c.p, c.c) != c.fits {
			t.Errorf("P %#x C %#x: fits %v", c.p, c.c, !c.fits)
		}
	}
}

// Every set in the table fits the SDRAM, so a set zip is refused only for
// its cartridge or a missing ROM. A larger set added to the table fails here.
func TestEveryNeoGeoSetFitsTheSDRAM(t *testing.T) {
	for _, name := range mameneogeo.Names() {
		p, c := mameneogeo.Lookup(name).SectionSizes()
		if !NeoGeoCartridgeFits(int64(p), int64(c)) {
			t.Errorf("%s: P %#x and C %#x do not fit %d MiB", name, p, c, neoGeoSDRAMBytes>>20)
		}
	}
}

func TestResolveNeoGeoSetPrefersCRCThenName(t *testing.T) {
	a, b := pattern(0x100, 1), pattern(0x100, 2)
	set := &mameneogeo.Set{Name: "synthetic", ROMs: []mameneogeo.ROM{
		{Name: "a.p1", CRC: crc32.ChecksumIEEE(a), Size: 0x100},
		{Name: "b.c1", CRC: 0x12345678, Size: 0x100},
	}}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, m := range []zipMember{{"a.p1", b}, {"sub/renamed.bin", a}, {"B.C1", b}} {
		f, _ := w.Create(m.name)
		f.Write(m.data)
	}
	w.Close()
	archive, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got, members, missing := resolveNeoGeoSet(set, []*zip.Reader{archive})
	if got != set || len(missing) != 0 || members[0].Name != "sub/renamed.bin" || members[1].Name != "B.C1" {
		t.Fatalf("resolved %v, missing %v", members, missing)
	}
}

func TestScannerListsNeoGeoSetZips(t *testing.T) {
	ctx := context.Background()
	rootPath := t.TempDir()
	writeZip(t, filepath.Join(rootPath, "joyjoy.zip"), joyjoyROMs()...)
	writeZip(t, filepath.Join(rootPath, "kof2002.zip"), zipMember{"readme.txt", nil})
	writeZip(t, filepath.Join(rootPath, "neogeo.zip"), zipMember{"sp-s2.sp1", nil})
	store := openScannerStore(t)
	root := Root{ID: "neogeo", System: protocol.NeoGeoPlatform, Path: rootPath}
	if _, err := (Scanner{Store: store, Platforms: DefaultPlatforms()}).Scan(ctx, []Root{root}); err != nil {
		t.Fatal(err)
	}
	games, err := store.Games(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Game{}
	for _, g := range games {
		got[g.RelativePath] = g
	}
	if g := got["joyjoy.zip"]; g.Kind != SourceKindRaw || g.State != SourceStateAvailable ||
		g.Title != mameneogeo.Lookup("joyjoy").Title {
		t.Errorf("joyjoy.zip: %+v", g)
	}
	if g := got["kof2002.zip"]; g.Kind != SourceKindRaw || g.State != SourceStateInvalid || g.Reason != reasonNeoGeoSetUnsupported {
		t.Errorf("kof2002.zip: %+v", g)
	}
	if g := got["neogeo.zip"]; g.Kind != SourceKindZIP {
		t.Errorf("the BIOS zip is not a set: %+v", g)
	}
}
