// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	g "github.com/fes-system/fes/platform/de25runtime/generated"
)

func TestN64PrepareByteOrdersAndErrors(t *testing.T) {
	if _, err := N64Prepare(make([]byte, 1024)); err == nil {
		t.Fatal("expected error for short ROM")
	}
	if _, err := N64Prepare(make([]byte, n64HeaderBytes)); err == nil {
		t.Fatal("expected error for invalid magic")
	}

	// Build a canonical big-endian (.z64) homebrew header ("NED0" -> ED game code).
	z64 := make([]byte, n64HeaderBytes)
	z64[0] = 0x80
	z64[1] = 0x37
	z64[2] = 0x12
	z64[3] = 0x40
	copy(z64[0x34:0x38], []byte{3, 2, 1, 0}) // transfer, controller, rumble
	copy(z64[0x3b:0x3f], []byte("NEDE"))    // ED homebrew, NTSC ('E')
	z64[0x3f] = (3 << 4) | 1                // SRAM 32 KiB + RTC clock

	// .v64 byte-swapped pairs.
	v64 := append([]byte(nil), z64...)
	for i := 0; i < len(v64); i += 2 {
		v64[i], v64[i+1] = v64[i+1], v64[i]
	}
	// .n64 32-bit word-reversed.
	n64 := append([]byte(nil), z64...)
	for i := 0; i < len(n64); i += 4 {
		n64[i], n64[i+1], n64[i+2], n64[i+3] = n64[i+3], n64[i+2], n64[i+1], n64[i]
	}

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"z64", append([]byte(nil), z64...)},
		{"v64", v64},
		{"n64", n64},
	} {
		game, err := N64Prepare(tc.data)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if !bytes.Equal(tc.data, z64) {
			t.Fatalf("%s: ROM not normalized to big-endian .z64 order", tc.name)
		}
		if game.Known || game.Save != 3 || !game.Clock || !game.TransferPak || !game.ControllerPak || !game.RumblePak || game.PAL {
			t.Fatalf("%s: unexpected homebrew settings: %+v", tc.name, game)
		}
		if got := N64SaveBytes(game); got != (32<<10)+N64PaksBytes {
			t.Fatalf("%s: N64SaveBytes = %d, want %d", tc.name, got, (32<<10)+N64PaksBytes)
		}
	}
}

func TestN64BlankSaveAndStatusOptions(t *testing.T) {
	game := N64Game{Save: 1, CIC: 5, PAL: true, SmallRAM: true, ControllerPak: true, RumblePak: false, TransferPak: false, Clock: true}
	if got := N64SaveBytes(game); got != 512+N64PaksBytes {
		t.Fatalf("N64SaveBytes = %d, want %d", got, 512+N64PaksBytes)
	}
	save := N64BlankSave(game)
	if len(save) != 512+N64PaksBytes {
		t.Fatalf("len(save) = %d", len(save))
	}
	for i := 0; i < 512; i++ {
		if save[i] != 0xff {
			t.Fatalf("cartridge save byte %d = %#x, want 0xff", i, save[i])
		}
	}
	// Verify pak 1 ID block (reversed 32-bit words) starts with reversed "FES ".
	pak0 := save[512:]
	if string(pak0[32:36]) != " SEF" {
		t.Fatalf("pak0 ID block word0 = %q, want %q", string(pak0[32:36]), " SEF")
	}

	var words [8]uint16
	N64StatusOptions(&words, game)
	bit := func(pos uint) uint16 { return (words[pos/16] >> (pos % 16)) & 1 }
	if cic := (words[4] >> 1) & 0xf; cic != 5 {
		t.Fatalf("CIC bits = %d, want 5", cic)
	}
	if bit(70) != 1 || bit(71) != 1 || bit(72) != 0 || bit(73) != 0 || bit(74) != 1 {
		t.Fatalf("unexpected N64 feature bits in %#x", words[4])
	}
	if saveType := (words[4] >> 11) & 7; saveType != 1 {
		t.Fatalf("save type bits = %d, want 1", saveType)
	}
	if region := (words[4] >> 15) | ((words[5] & 1) << 1); region != 1 {
		t.Fatalf("region bits = %d, want 1", region)
	}
	if pad1 := (words[3] >> 1) & 7; pad1 != 2 {
		t.Fatalf("pad1 pak bits = %d, want 2 (controller pak)", pad1)
	}
}

func TestN64FindIDWildcardAndReadBound(t *testing.T) {
	if _, ok := n64FindID("QQQQ00"); ok {
		t.Fatal("unexpected match for bogus ID")
	}
	// First database ID entry must match itself.
	if len(n64IDEntries) == 0 {
		t.Fatal("empty n64IDEntries")
	}
	want := n64IDEntries[0]
	probe := []byte(want.id)
	for i := range probe {
		if probe[i] == '_' {
			probe[i] = 'X'
		}
	}
	got, ok := n64FindID(string(probe))
	if !ok || got != want.settings {
		t.Fatalf("n64FindID(%q) = (%#x, %v), want (%#x, true)", string(probe), got, ok, want.settings)
	}

	payload := []byte("FESBOOT1payload")
	gotBytes, err := N64ReadBound(context.Background(), bytes.NewReader(payload), int64(len(payload)))
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("N64ReadBound failed: %v", err)
	}
	if _, err := N64ReadBound(context.Background(), bytes.NewReader(payload), N64MaximumBytes+1); err == nil {
		t.Fatal("expected error for oversized N64 stream")
	}
}

func buildTestNeoGeo(flags uint32, psize, ssize, msize, v1size, v2size, csize, ngh uint32, name string) []byte {
	neoLen := neoHeaderBytes + int(psize+ssize+msize+v1size+v2size+csize)
	total := NeoGeoHeaderBytes + int(NeoGeoSystemBytes+NeoGeoLoBytes+NeoGeoSfixBytes) + neoLen
	buf := make([]byte, total)
	copy(buf[:8], NeoGeoMagic)
	binary.LittleEndian.PutUint32(buf[8:12], flags)
	binary.LittleEndian.PutUint32(buf[12:16], NeoGeoSystemBytes)
	binary.LittleEndian.PutUint32(buf[16:20], NeoGeoLoBytes)
	binary.LittleEndian.PutUint32(buf[20:24], NeoGeoSfixBytes)
	binary.LittleEndian.PutUint32(buf[24:28], uint32(neoLen))
	neoAt := NeoGeoHeaderBytes + int(NeoGeoSystemBytes+NeoGeoLoBytes+NeoGeoSfixBytes)
	copy(buf[neoAt:neoAt+4], []byte{'N', 'E', 'O', 1})
	binary.LittleEndian.PutUint32(buf[neoAt+neoPSize:], psize)
	binary.LittleEndian.PutUint32(buf[neoAt+neoSSize:], ssize)
	binary.LittleEndian.PutUint32(buf[neoAt+neoMSize:], msize)
	binary.LittleEndian.PutUint32(buf[neoAt+neoV1Size:], v1size)
	binary.LittleEndian.PutUint32(buf[neoAt+neoV2Size:], v2size)
	binary.LittleEndian.PutUint32(buf[neoAt+neoCSize:], csize)
	binary.LittleEndian.PutUint32(buf[neoAt+neoNGH:], ngh)
	copy(buf[neoAt+neoName:], name)
	return buf
}

func TestNeoGeoPlanWordsAndReadBound(t *testing.T) {
	// Blue's Journey (0x022) sets mir=1 (unmirrored V ROMs padded to 16 MiB with 0x08).
	container := buildTestNeoGeo(NeoGeoMVS, 1<<20, 128<<10, 128<<10, 128<<10, 0, 256<<10, 0x022, "Blues Journey")
	plan, err := NeoGeoPlan(container, NeoGeoSdramChipBytes)
	if err != nil {
		t.Fatalf("NeoGeoPlan failed: %v", err)
	}
	if !plan.MVS {
		t.Fatal("expected MVS=true")
	}
	// Section order: P(4), S(8), M(9), V1(16), C(15), sys(0), SFIX(2), LO(1).
	wantIdx := []uint8{4, 8, 9, 16, 15, 0, 2, 1}
	if len(plan.Sections) != len(wantIdx) {
		t.Fatalf("got %d sections, want %d", len(plan.Sections), len(wantIdx))
	}
	for i, w := range wantIdx {
		if plan.Sections[i].Index != w {
			t.Fatalf("section %d index = %d, want %d", i, plan.Sections[i].Index, w)
		}
	}
	if plan.Sections[3].Padded != neoVromBytes || plan.Sections[3].Fill != 0x08 {
		t.Fatalf("unmirrored V1 section = %+v, want padded=%d fill=0x08", plan.Sections[3], neoVromBytes)
	}
	// One-chip SDRAM must reject a sprite section that overflows 64 MiB.
	big := buildTestNeoGeo(0, 1<<20, 0, 0, 0, 0, 62<<20, 0, "TooBig")
	if _, err := NeoGeoPlan(big, NeoGeoSdramChipBytes); err == nil {
		t.Fatal("expected SDRAM overflow error on 64 MiB")
	}
	if _, err := NeoGeoPlan(big, 2*NeoGeoSdramChipBytes); err != nil {
		t.Fatalf("expected 128 MiB SDRAM to fit: %v", err)
	}

	// Verify config record encoding.
	rec := NeoGeoConfigRecord(0x12345678)
	if len(rec) != 5 || rec[0] != 0x8000 || rec[1] != 0x5678 || rec[2] != 0x1234 || rec[3] != 0 || rec[4] != 0 {
		t.Fatalf("unexpected NeoGeoConfigRecord: %#v", rec)
	}

	// Verify NeoGeoWords fill past end of V1 section and LO byte-per-word.
	fillWords := NeoGeoWords(container, plan.Sections[3], plan.Sections[3].Size, 4)
	if len(fillWords) != 2 || fillWords[0] != 0x0808 || fillWords[1] != 0x0808 {
		t.Fatalf("unexpected fill words: %#x", fillWords)
	}
	loSec := plan.Sections[len(plan.Sections)-1]
	container[loSec.Offset] = 0xab
	container[loSec.Offset+1] = 0xcd
	loWords := NeoGeoWords(container, loSec, 0, 2)
	if len(loWords) != 2 || loWords[0] != 0x00ab || loWords[1] != 0x00cd {
		t.Fatalf("unexpected LO words: %#x", loWords)
	}

	// Verify FIX and sprite transforms are bijections over a 128-byte block.
	blk := make([]byte, 128)
	for i := range blk {
		blk[i] = byte(i)
	}
	fixWords := NeoGeoWords(blk, NeoGeoSection{Kind: NeoGeoFixKind, Offset: 0, Size: 128, Padded: 128}, 0, 128)
	sprWords := NeoGeoWords(blk, NeoGeoSection{Kind: NeoGeoSpriteKind, Offset: 0, Size: 128, Padded: 128}, 0, 128)
	for name, ws := range map[string][]uint16{"fix": fixWords, "sprite": sprWords} {
		var seen [128]bool
		for _, w := range ws {
			seen[byte(w)] = true
			seen[byte(w>>8)] = true
		}
		for i, ok := range seen {
			if !ok {
				t.Fatalf("%s transform dropped byte %d", name, i)
			}
		}
	}

	// NeoGeoReadBound digest check.
	sum := sha256.Sum256(container)
	digest := hex.EncodeToString(sum[:])
	got, err := NeoGeoReadBound(context.Background(), bytes.NewReader(container), int64(len(container)), digest)
	if err != nil || len(got) != len(container) {
		t.Fatalf("NeoGeoReadBound failed: %v", err)
	}
	if _, err := NeoGeoReadBound(context.Background(), bytes.NewReader(container), int64(len(container)), "0000"); err == nil {
		t.Fatal("expected digest mismatch error")
	}
}

func TestPceCdHeadersAndRawOpen(t *testing.T) {
	cooked := make([]byte, PceCdDiscOffset+2*PceCdSectorBytes)
	copy(cooked[:8], PceCdHeader)
	if !HasPceCdHeader(cooked) || !IsPceCdMedia(cooked) {
		t.Fatal("expected valid cooked FESPCD1 media")
	}
	if IsPceCdMedia(cooked[:len(cooked)-1]) {
		t.Fatal("expected misaligned cooked media to be rejected")
	}
	cd, err := NewPceCd(cooked)
	if err != nil {
		t.Fatalf("NewPceCd failed: %v", err)
	}
	if cd.sectors != 2 {
		t.Fatalf("sectors = %d, want 2", cd.sectors)
	}

	// Build a minimal raw FESPCD2 stream (2 tracks: 1 data sector, 1 audio sector).
	var raw bytes.Buffer
	raw.WriteString(PceCdRawMagic)
	_ = binary.Write(&raw, binary.LittleEndian, uint32(2)) // tracks
	_ = binary.Write(&raw, binary.LittleEndian, uint32(2)) // sectors
	// Track 0: data at LBA 0.
	_ = binary.Write(&raw, binary.LittleEndian, uint32(0))
	_ = binary.Write(&raw, binary.LittleEndian, uint32(0))
	_ = binary.Write(&raw, binary.LittleEndian, uint32(1))
	// Track 1: audio at LBA 1.
	_ = binary.Write(&raw, binary.LittleEndian, uint32(1))
	_ = binary.Write(&raw, binary.LittleEndian, uint32(1))
	_ = binary.Write(&raw, binary.LittleEndian, uint32(0))
	bios := make([]byte, PceCdBiosBytes)
	bios[0] = 0x42
	raw.Write(bios)
	s0 := make([]byte, RawSectorBytes)
	s0[16] = 0xaa // data payload byte 0
	s1 := make([]byte, RawSectorBytes)
	s1[0] = 0xbb // audio byte 0
	raw.Write(s0)
	raw.Write(s1)
	rawBytes := raw.Bytes()
	sum := sha256.Sum256(rawBytes)
	outBios, rawCd, err := OpenPceCdRaw(context.Background(), bytes.NewReader(rawBytes), nil, int64(len(rawBytes)), hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatalf("OpenPceCdRaw failed: %v", err)
	}
	defer func() { _ = rawCd.Close() }()
	if len(outBios) != len(PceCdHeader)+PceCdBiosBytes || !HasPceCdHeader(outBios) || outBios[8] != 0x42 {
		t.Fatal("unexpected PCE CD BIOS envelope")
	}
	var out [RawSectorBytes]byte
	if !rawCd.readSector(0, false, out[:]) || out[0] != 0xaa {
		t.Fatalf("data sector read failed: got %#x", out[0])
	}
	if !rawCd.readSector(1, true, out[:]) || out[0] != 0xbb {
		t.Fatalf("audio sector read failed: got %#x", out[0])
	}
}

func TestPceCdPollCommands(t *testing.T) {
	cooked := make([]byte, PceCdDiscOffset+2*PceCdSectorBytes)
	copy(cooked[:8], PceCdHeader)
	cooked[PceCdDiscOffset] = 0x55
	cd, err := NewPceCd(cooked)
	if err != nil {
		t.Fatalf("NewPceCd failed: %v", err)
	}

	io := newFakeShellIO("PCECD;O1,Test,A,B", true)
	io.version = (uint32(g.FesMisterShellABIMajor) << 16) | 12
	clk := newFakeClock()
	d, err := Open(context.Background(), io, computer.Limits{Now: clk.Now, Yield: clk.Yield, Timeout: time.Second}, 0)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	deadline := clk.Now().Add(time.Second)

	// Verify command helpers directly with a known command sequence.
	// TEST UNIT READY (0x00).
	io.mu.Lock()
	io.userCmds = nil
	io.fileCmds = nil
	io.mu.Unlock()
	if err := cd.command(context.Background(), d, []uint16{1, 0x00, 0, 0, 0, 0, 0, 0}, 0, deadline); err != nil {
		t.Fatalf("TEST UNIT READY failed: %v", err)
	}
	// Unknown opcode sets Illegal Request sense (5, 0x20).
	if err := cd.command(context.Background(), d, []uint16{2, 0x99, 0, 0, 0, 0, 0, 0}, 10, deadline); err != nil {
		t.Fatalf("unknown opcode failed: %v", err)
	}
	if cd.senseKey != 5 || cd.senseCode != 0x20 {
		t.Fatalf("sense = (%d, %#x), want (5, 0x20)", cd.senseKey, cd.senseCode)
	}
	// READ DIRECTORY INFORMATION arg=0 (track count).
	if err := cd.command(context.Background(), d, []uint16{3, 0x00de, 0, 0, 0, 0, 0, 0}, 20, deadline); err != nil {
		t.Fatalf("READ DIR failed: %v", err)
	}
	// READ(6) for 2 sectors followed by Poll delivering data then status.
	if err := cd.command(context.Background(), d, []uint16{4, 0x0008, 0, 2, 0, 0, 0, 0}, 30, deadline); err != nil {
		t.Fatalf("READ(6) failed: %v", err)
	}
	if cd.remaining != 2 || !cd.readyForSector {
		t.Fatalf("after READ(6): remaining=%d ready=%v", cd.remaining, cd.readyForSector)
	}
	if err := cd.Poll(context.Background(), d, 30+pceReadTickMs, deadline); err != nil {
		t.Fatalf("Poll data failed: %v", err)
	}
	if cd.remaining != 0 || !cd.statusDue {
		t.Fatalf("after data Poll: remaining=%d statusDue=%v", cd.remaining, cd.statusDue)
	}
	// Mark drained and send final status.
	cd.readyForSector = true
	if err := cd.Poll(context.Background(), d, 30+2*pceReadTickMs, deadline); err != nil {
		t.Fatalf("Poll status failed: %v", err)
	}
	if cd.statusDue {
		t.Fatal("expected statusDue=false after status sent")
	}
}
