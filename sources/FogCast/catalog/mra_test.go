package catalog

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type arcadeStream struct {
	names, defaults       string
	nvramIndex, nvramSize uint32
	turn                  uint32
	downloads             []arcadeDownload
}

func writeArcadeZip(t *testing.T, name string, members ...zipMember) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	writeZip(t, name, members...)
}

func openArcadeText(t *testing.T, root, text string) (arcadeStream, error) {
	t.Helper()
	return openArcadeFor(t, root, text, "")
}

func openArcadeFor(t *testing.T, root, text, coreID string) (arcadeStream, error) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "game.mra"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	image, err := OpenArcade(context.Background(), root, "game.mra", coreID, true, nil)
	if err != nil {
		return arcadeStream{}, err
	}
	defer image.Close()
	data, err := io.ReadAll(image)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != image.Size || image.Digest != hex.EncodeToString(sum[:]) || string(data[:8]) != arcadeMagic {
		t.Fatalf("stream of %d bytes, declared %d", len(data), image.Size)
	}
	word := func(at int) int { return int(binary.LittleEndian.Uint32(data[at:])) }
	at := arcadeHeaderBytes + 8*word(8)
	stream := arcadeStream{names: string(data[at : at+word(12)]), nvramIndex: uint32(word(20)), nvramSize: uint32(word(24)), turn: uint32(word(28))}
	at += word(12)
	stream.defaults = string(data[at : at+word(16)])
	at += word(16)
	for i := range word(8) {
		size := word(arcadeHeaderBytes + 8*i + 4)
		stream.downloads = append(stream.downloads, arcadeDownload{uint8(word(arcadeHeaderBytes + 8*i)), data[at : at+size]})
		at += size
	}
	if at != len(data) {
		t.Fatalf("stream has %d bytes past its downloads", len(data)-at)
	}
	return stream, nil
}

func TestAnMRABecomesItsCoresDownloads(t *testing.T) {
	root := t.TempDir()
	program, tiles := []byte("program!"), []byte("tiles")
	writeArcadeZip(t, filepath.Join(root, "mame", "parent.zip"), zipMember{"renamed.bin", tiles})
	writeArcadeZip(t, filepath.Join(root, "mame", "clone.zip"), zipMember{"prog.6e", program})
	// The md5 covers the parts before the patches.
	sum := md5.Sum([]byte("program!tilesogr\xff\xff\xff\x12\x34"))
	stream, err := openArcadeText(t, root, fmt.Sprintf(`<?xml version="1.0" encoding="ISO-8859-1"?>
<!-- a comment -- as published MRAs have them -->
<misterromdescription>
	<name>Caf`+"\xe9"+` & Game</name>
	<setname>game</setname>
	<rbf>PacMan</rbf>
	<switches default="C9, FF 01,80,02">
		<dip bits="0,1" name="Lives" ids="1,2,3,5"/>
	</switches>
	<rom index="1"><part> 05 </part></rom>
	<ROM index="0" zip="clone.zip|parent.zip" md5="%x">
		<part name="prog.6e"/>
		<part name="missing-name.bin" crc="%08x" offset="0x0" length="0"/>
		<part name="PROG.6E" crc="deadbeef" offset="2" length="3" repeat="1"></part>
		<part repeat="3">FF</part>
		<part>12<!-- low --> 34</part>
		<patch offset="0">50</patch>
		<patch offset="0x1" operation="xor">20,20</patch>
		<patch offset="0x100">00</patch>
	</ROM>
	<nvram index="4" size="0x20"/>
	<buttons names="Fire,-,Start" default="A,Start" count="2"/>
</misterromdescription>`, sum, crc32.ChecksumIEEE(tiles)))
	if err != nil {
		t.Fatal(err)
	}
	want := []arcadeDownload{{1, []byte{0x05}}, {0, []byte("PROgram!tilesogr\xff\xff\xff\x12\x34")},
		{254, []byte{0xc9, 0xff, 0x01, 0x80, 0x02, 0, 0, 0}}}
	if fmt.Sprintf("%q", stream.downloads) != fmt.Sprintf("%q", want) {
		t.Fatalf("downloads\n %q\nwant\n %q", stream.downloads, want)
	}
	if stream.names != "Fire,-,Start" || stream.defaults != "A,Start" || stream.nvramIndex != 4 || stream.nvramSize != 32 {
		t.Fatalf("stream %+v", stream)
	}
	if id, err := ArcadeCoreID(root, "game.mra"); err != nil || id != "mister.pacman" {
		t.Fatalf("core %q, %v", id, err)
	}
}

func TestJTCPSUsesFileIOForTheMRAStagingAddress(t *testing.T) {
	root := t.TempDir()
	writeArcadeZip(t, filepath.Join(root, "mame", "test.zip"),
		zipMember{"word", []byte("ABIJ")}, zipMember{"pair", []byte("CDKL")},
		zipMember{"even", []byte("EFMN")}, zipMember{"odd", []byte("GHOP")})
	// asm_md5 covers the assembled bytes before the patch.
	sum := md5.Sum([]byte("ABCDEFGHIJKLMNOP"))
	text := fmt.Sprintf(`<x><rbf>JTCPS1</rbf>
		<buttons names="LP,MP,SP,LK,MK,HK,Start,Coin" default="A,B,X,Y,L,R,Start,Select"/>
		<rom index="0" zip="test.zip" address="0x30000000" md5="None" asm_md5="%x">
			<interleave output="64">
				<part name="word" map="00000021"/><part name="pair" map="00002100"/>
				<part name="even" map="00210000"/><part name="odd" map="21000000"/>
			</interleave>
			<patch offset="1">21</patch>
		</rom>
		<rom index="1"><part>01 02</part></rom>
		<switches default="FF,00,AA"><dip bits="1"/></switches>
	</x>`, sum)
	stream, err := openArcadeFor(t, root, text, "mister.jtcps1")
	if err != nil {
		t.Fatal(err)
	}
	if len(stream.downloads) != 3 || stream.downloads[0].index != 0 ||
		string(stream.downloads[0].data) != "A!CDEFGHIJKLMNOP" || stream.downloads[1].index != 1 ||
		stream.downloads[2].index != 254 || !bytes.Equal(stream.downloads[2].data, []byte{255, 0, 170, 0, 0, 0, 0, 0}) {
		t.Fatalf("unexpected downloads %+v", stream.downloads)
	}
	if stream.defaults != "X,Y,L,A,B,R,Start,Select" {
		t.Fatalf("a fighting game's buttons are %q", stream.defaults)
	}
	for _, trial := range []struct{ core, replace, with, want string }{
		{"mister.jtcps1", hex.EncodeToString(sum[:]), strings.Repeat("0", 32), "md5"},
		{"mister.jtcps1", `offset="1"`, `offset="bad"`, "patch offset"},
		{"mister.jtcps1", `offset="1"`, `offset="-1"`, "patch offset"},
		{"mister.jtcps1", `offset="1"`, `offset="0x100000000"`, "patch offset"},
		{"mister.jtcps1", `offset="1"`, `offset="16"`, "patch falls outside"},
		{"mister.jtcps1", `offset="1">21`, `offset="15">21 22`, "patch falls outside"},
		{"mister.jtcps1", "0x30000000", "0x30000001", "DDR3"},
		{"mister.jtcps1", "0x30000000", "0xzz", "DDR3"},
		{"mister.jtcps2", "0x30000000", "0x30000000junk", "DDR3"},
		{"mister.jtcps1", `index="0"`, `index="2"`, "DDR3"},
		{"mister.jtcps1", `index="0"`, `index="0xzz"`, "invalid ROM index"},
		{"mister.jts16", "JTCPS1", "JTCPS1", "selected"},
		{"mister.jts16b", "JTCPS1", "JTCPS1", "selected"},
		{"mister.jts18", "JTCPS1", "JTCPS1", "selected"},
		{"mister.jtoutrun", "JTCPS1", "JTCPS1", "selected"},
		{"mister.jtharier", "JTCPS1", "JTCPS1", "selected"},
		{"mister.jtshanon", "JTCPS1", "JTCPS1", "selected"},
		{"mister.jtcps15", "JTCPS1", "JTCPS1", "selected"},
		{"mister.jtcps2", "JTCPS1", "JTCPS1", "selected"},
		{"mister.other", "JTCPS1", "other", "DDR3"},
	} {
		_, err := openArcadeFor(t, root, strings.Replace(text, trial.replace, trial.with, 1), trial.core)
		if err == nil || !strings.Contains(err.Error(), trial.want) {
			t.Errorf("%+v: %v", trial, err)
		}
	}
}

func TestJTCPS15UsesItsMRAsControlsAndEEPROM(t *testing.T) {
	root := t.TempDir()
	writeArcadeZip(t, filepath.Join(root, "mame", "game.zip"), zipMember{"main", []byte("main")})
	writeArcadeZip(t, filepath.Join(root, "mame", "qsound.zip"), zipMember{"sound", []byte("audio")})
	const names = "Attack,Jump,-,-,-,-,Start,Coin,Core credits,Test,Service"
	const defaults = "A,B,Start,Select,L2,R2,L3"
	const text = `<x><rbf>JTCPS15</rbf>
		<rom index="0" zip="game.zip|qsound.zip" address="0x30000000">
			<part name="main"/><part name="sound"/>
		</rom>
		<rom index="2"><part repeat="128">FF</part></rom>
		<nvram index="2" size="128"/>
		<rom index="1"><part>01 02</part></rom>
		<buttons names="` + names + `" default="` + defaults + `" count="2"/>
	</x>`
	stream, err := openArcadeFor(t, root, text, "mister.jtcps15")
	if err != nil {
		t.Fatal(err)
	}
	if id, err := ArcadeCoreID(root, "game.mra"); err != nil || id != "mister.jtcps15" {
		t.Fatalf("core %q, %v", id, err)
	}
	if stream.names != names || stream.defaults != defaults || stream.nvramIndex != 2 || stream.nvramSize != 128 {
		t.Fatalf("stream %+v", stream)
	}
	d := stream.downloads
	if len(d) != 3 || d[0].index != 0 || string(d[0].data) != "mainaudio" ||
		d[1].index != 2 || !bytes.Equal(d[1].data, bytes.Repeat([]byte{0xff}, 128)) ||
		d[2].index != 1 || !bytes.Equal(d[2].data, []byte{1, 2}) {
		t.Fatalf("unexpected downloads %+v", d)
	}
}

func TestJTFRAMENeedsANonemptyProgramDownload(t *testing.T) {
	root := t.TempDir()
	for _, core := range []string{"jtcps1", "jtcps15", "jtcps2", "jts16", "jts16b", "jts18", "jtoutrun", "jtharier", "jtshanon"} {
		for _, program := range []string{"", `<rom index="0"/>`, `<rom index="0"><part></part></rom>`} {
			text := fmt.Sprintf(`<x><rbf>%s</rbf>%s<rom index="1"><part>01 02</part></rom></x>`, core, program)
			if _, err := openArcadeFor(t, root, text, "mister."+core); err == nil || !strings.Contains(err.Error(), "index 0") {
				t.Errorf("%s %q: %v", core, program, err)
			}
		}
	}
}

func TestJTFRAMEPrefersTheCRCInAnyListedZip(t *testing.T) {
	root := t.TempDir()
	writeArcadeZip(t, filepath.Join(root, "mame", "first.zip"), zipMember{"same", []byte("first")})
	writeArcadeZip(t, filepath.Join(root, "mame", "second.zip"), zipMember{"renamed", []byte("second")})
	for _, trial := range []struct{ core, crc, want string }{
		{"jtcps2", "second", "second"},
		{"jtcps15", "second", "second"},
		{"jts16", "second", "second"},
		{"jts16b", "second", "second"},
		{"jts18", "second", "second"},
		{"jtoutrun", "second", "second"},
		{"jtharier", "second", "second"},
		{"jtshanon", "second", "second"},
		{"jtcps1", "absent", "first"},
		{"other", "second", "first"},
	} {
		text := fmt.Sprintf(`<x><rbf>%s</rbf><rom index="0" zip="first.zip|second.zip">
			<part name="same" crc="%08x"/></rom></x>`, trial.core, crc32.ChecksumIEEE([]byte(trial.crc)))
		stream, err := openArcadeFor(t, root, text, "mister."+trial.core)
		if err != nil || len(stream.downloads) != 1 || string(stream.downloads[0].data) != trial.want {
			t.Errorf("%+v: %+v, %v", trial, stream.downloads, err)
		}
	}
}

func TestJTCPS2StreamMayExceed32MiB(t *testing.T) {
	root := t.TempDir()
	// A synthetic set with a partial final file burst, default EEPROM and mod.
	writeArcadeZip(t, filepath.Join(root, "mame", "test.zip"), zipMember{"chunk", bytes.Repeat([]byte{0xab}, 1<<20)})
	text := `<x><rbf>jtcps2</rbf><rom index="0" zip="test.zip" address="0x30000000">
		<part name="chunk" repeat="44"/><part name="chunk" length="0x42040"/></rom>
		<rom index="2"><part repeat="128">FF</part></rom>
		<rom index="1"><part>01 02</part></rom><nvram index="2" size="128"/></x>`
	if err := os.WriteFile(filepath.Join(root, "game.mra"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	image, err := OpenArcade(context.Background(), root, "game.mra", "mister.jtcps2", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	const rom = 0x2c42040
	header := make([]byte, arcadeHeaderBytes+3*8)
	if _, err := io.ReadFull(image, header); err != nil {
		t.Fatal(err)
	}
	word := func(at int) uint32 { return binary.LittleEndian.Uint32(header[at:]) }
	if image.Size != int64(len(header)+rom+128+2) || word(8) != 3 || word(20) != 2 || word(24) != 128 ||
		word(32) != 0 || word(36) != rom || word(40) != 2 || word(44) != 128 || word(48) != 1 || word(52) != 2 {
		t.Fatalf("size %d, header %x", image.Size, header)
	}
	if _, err := io.CopyN(io.Discard, image, rom-1); err != nil {
		t.Fatal(err)
	}
	tail, err := io.ReadAll(image)
	if err != nil || len(tail) != 131 || tail[0] != 0xab || tail[128] != 0xff || tail[129] != 1 || tail[130] != 2 {
		t.Fatalf("tail %x, %v", tail, err)
	}
	for core, limit := range map[string]int{"jtcps1": 32, "jtcps15": 32, "jtcps2": 64, "jts16": 32, "jts16b": 32, "jts18": 32, "jtoutrun": 32, "jtharier": 32, "jtshanon": 32} {
		over := fmt.Sprintf(`<x><rbf>%s</rbf><rom index="0"><part repeat="%d">00</part></rom></x>`, core, (limit<<20)+1)
		if _, err := openArcadeFor(t, root, over, "mister."+core); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d MiB", limit)) {
			t.Errorf("%s oversize stream: %v", core, err)
		}
	}
}

func TestMRAInterleavesPartsByTheirMaps(t *testing.T) {
	root := t.TempDir()
	writeArcadeZip(t, filepath.Join(root, "mame", "set.zip"), zipMember{"even", []byte("ACEG")}, zipMember{"odd", []byte("BDFH")}, zipMember{"word", []byte("1234")})
	for name, test := range map[string]struct{ parts, want string }{
		"16-bit pair":           {`<interleave output="16"><part name="even" map="01"/><part name="odd" map="10"/></interleave>`, "ABCDEFGH"},
		"after plain bytes":     {`<part>2a</part><interleave output="16"><part name="odd" map="01"/><part name="even" map="10"/></interleave><part>2a</part>`, "*BADCFEHG*"},
		"byte swap":             {`<interleave output="16"><part name="word" map="12"/></interleave>`, "2143"},
		"map without a group":   {`<part name="word" map="12"/><part>2a</part>`, "2143*"},
		"32-bit with a 16 half": {`<interleave output="32"><part name="word" map="0021"/><part name="even" map="0100"/><part name="odd" map="1000"/></interleave>`, "12AB34CD"},
	} {
		stream, err := openArcadeText(t, root, `<x><rom index="0" zip="set.zip">`+test.parts+`</rom></x>`)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := string(stream.downloads[0].data); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

func TestMRATurnsThePictureOnlyForACoreThatAsks(t *testing.T) {
	root := t.TempDir()
	for tag, want := range map[string]uint32{
		"<rotation>horizontal</rotation>":        1,
		"<rotation>vertical (cw)</rotation>":     2,
		"<rotation> Vertical (CCW)\n</rotation>": 3,
		"<rotation>horizontal (180)</rotation>":  4,
		"<rotation>vertical</rotation>":          0,
		"<rotation/>":                            0,
		"":                                       0,
	} {
		stream, err := openArcadeText(t, root, "<x>"+tag+`<rom index="0"><part>00</part></rom></x>`)
		if err != nil || stream.turn != want {
			t.Errorf("%q: turn %d, want %d, %v", tag, stream.turn, want, err)
		}
		image, err := OpenArcade(context.Background(), root, "game.mra", "", false, nil)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(image)
		if err != nil || binary.LittleEndian.Uint32(data[28:]) != 0 {
			t.Errorf("%q: header % x for a core that does not ask, %v", tag, data[:arcadeHeaderBytes], err)
		}
	}
}

func TestMRAUsesTheFirstWholeSet(t *testing.T) {
	root := t.TempDir()
	writeArcadeZip(t, filepath.Join(root, "mame", "new.zip"), zipMember{"a", []byte("new")})
	good := md5.Sum([]byte("new"))
	old := `<rom index="0" zip="old.zip" md5="00112233445566778899aabbccddeeff"><part name="a"/></rom>`
	current := fmt.Sprintf(`<rom index="0" zip="new.zip" md5="%x"><part name="a"/></rom>`, good)
	for name, text := range map[string]string{"missing first": old + current, "valid first": current + old} {
		stream, err := openArcadeText(t, root, "<x>"+text+"</x>")
		if err != nil || len(stream.downloads) != 1 || string(stream.downloads[0].data) != "new" {
			t.Fatalf("%s: %+v, %v", name, stream, err)
		}
	}
	sound := `<rom index="2" zip="old.zip" md5="none"><part name="a"/></rom>`
	stale := `<rom index="2" zip="new.zip" md5="00112233445566778899aabbccddeeff"><part name="a"/></rom>`
	for name, test := range map[string]struct{ text, want string }{
		"no zip beside a valid ROM":  {current + sound, "old.zip is not in the library's mame folder"},
		"no zip before a valid ROM":  {sound + current, "old.zip is not in the library's mame folder"},
		"wrong ROM 2 beside a valid": {current + stale, "ROM 2 from new.zip does not match"},
		"no zip":                     {old, "old.zip is not in the library's mame folder"},
		"no member":                  {`<rom index="0" zip="new.zip" md5="none"><part name="b"/></rom>`, "b is not in new.zip"},
		"wrong version":              {`<rom index="0" zip="new.zip" md5="00112233445566778899aabbccddeeff"><part name="a"/></rom>`, "different MAME version"},
		"DDR load":                   {`<rom index="0" zip="new.zip" address="0x30000000"><part name="a"/></rom>`, "DDR3"},
		"short member":               {`<rom index="0" zip="new.zip"><part name="a" offset="4"/></rom>`, "shorter"},
		"too large":                  {`<rom index="0"><part repeat="0x2000001">00</part></rom>`, "32 MiB"},
		"bad index":                  {`<rom index="300"><part>00</part></rom>`, "invalid index"},
	} {
		if _, err := openArcadeText(t, root, "<x>"+test.text+"</x>"); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMRAFindsItsZipsAsMiSTerLaysThemOut(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "_Arcade", "_alternatives"), 0o755); err != nil {
		t.Fatal(err)
	}
	text := `<x><rbf>core</rbf><rom index="0" zip="set.zip"><part name="a"/><part name="b" zip="/hbmame/set.zip"/></rom></x>`
	mra := filepath.Join("_Arcade", "_alternatives", "game.mra")
	if err := os.WriteFile(filepath.Join(root, mra), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	writeArcadeZip(t, filepath.Join(root, "_Arcade", "mame", "set.zip"), zipMember{"a", []byte("A")})
	writeArcadeZip(t, filepath.Join(root, "hbmame", "set.zip"), zipMember{"b", []byte("B")})
	image, err := OpenArcade(context.Background(), root, filepath.ToSlash(mra), "mister.core", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(image)
	if !bytes.HasSuffix(data, []byte("AB")) {
		t.Fatalf("ROM ends %q", data[len(data)-2:])
	}
	for _, name := range []string{"../../etc/x", "a b", ""} {
		if err := os.WriteFile(filepath.Join(root, "bad.mra"), []byte("<x><rbf>"+name+"</rbf></x>"), 0o644); err != nil {
			t.Fatal(err)
		}
		if id, err := ArcadeCoreID(root, "bad.mra"); err == nil {
			t.Fatalf("core name %q became %q", name, id)
		}
	}
}

func TestAnArcadeLibrarySkipsTheZipsItsMRAsRead(t *testing.T) {
	rootPath := t.TempDir()
	writeArcadeZip(t, filepath.Join(rootPath, "mame", "dkong.zip"), zipMember{"a", []byte("A")})
	if err := os.WriteFile(filepath.Join(rootPath, "Donkey Kong.mra"), []byte("<x><rbf>dkong</rbf></x>"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := openScannerStore(t)
	root := Root{ID: "arcade", System: protocol.ArcadePlatform, Path: rootPath}
	report, err := (Scanner{Store: store}).Scan(context.Background(), []Root{root})
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Roots[0]; got.Added != 1 || got.Invalid != 0 || got.Unrecognised != 0 {
		t.Fatalf("scan %+v", got)
	}
}
