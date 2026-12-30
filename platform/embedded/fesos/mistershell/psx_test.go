// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
)

func buildPsxTestDisc(t *testing.T, licence, rootEntry string, sectors uint32) ([]byte, *RawCDFile) {
	t.Helper()
	bios := bytes.Repeat([]byte{0x11}, PsxBiosBytes)
	tracks := []CDTrack{{Pregap: 0, Start: 0, Data: true}, {Pregap: 30, Start: 32, Data: false}}
	raw, digest := buildTestRawCD(PsxDiscMagic, bios, tracks, sectors, nil, nil)
	rawOff := 16 + len(tracks)*12 + len(bios)
	if licence != "" {
		copy(raw[rawOff+4*RawSectorBytes:], licence)
	}
	if rootEntry != "" {
		copy(raw[rawOff+22*RawSectorBytes:], rootEntry)
	}
	gotBIOS, disc, err := OpenRawCD(context.Background(), PsxDiscMagic, PsxBiosBytes, bytes.NewReader(raw), &nopCloser{}, int64(len(raw)), "", nil)
	if err != nil {
		t.Fatalf("OpenRawCD PSX (digest %s): %v", digest, err)
	}
	return gotBIOS, disc
}

func TestPsxRegionGameIDTrackInfoAndBlankMemcard(t *testing.T) {
	_, disc := buildPsxTestDisc(t, "          Licensed  by          Sony Computer Entertainment Amer  ica ", "SLUS_005.94;1", 40)
	defer disc.Close()

	read := func(lba uint32, out []byte) { PsxReadSector(disc, lba, out) }
	if got := PsxDetectRegion(read); got != PsxRegionUSA {
		t.Fatalf("region=%d want USA", got)
	}
	id, prefReg := PsxGameID(read)
	if id != "SLUS-00594" || prefReg != PsxRegionUSA {
		t.Fatalf("gameID=%q prefixRegion=%d", id, prefReg)
	}

	// Lead-in is zeros, beyond disc is 0xAA.
	sec := make([]byte, RawSectorBytes)
	PsxReadSector(disc, 0, sec)
	if sec[0] != 0 || sec[RawSectorBytes-1] != 0 {
		t.Fatal("lead-in sector not zeroed")
	}
	PsxReadSector(disc, PsxLeadInSectors+40, sec)
	if sec[0] != 0xaa || sec[RawSectorBytes-1] != 0xaa {
		t.Fatal("past-end sector not 0xAA")
	}

	info := PsxTrackInfo(disc.Tracks(), disc.Sectors(), PsxRegionUSA, true)
	if len(info) != PsxTrackInfoBytes {
		t.Fatalf("track info len=%d", len(info))
	}
	if binary.LittleEndian.Uint32(info[0:4]) != (0x02<<8)|2 {
		t.Fatalf("track count word=%#x", binary.LittleEndian.Uint32(info[0:4]))
	}
	if info[14] != (byte(PsxRegionUSA) | 4) {
		t.Fatalf("meta=%#x", info[14])
	}
	// Track 2 is audio (bit 16 set).
	if binary.LittleEndian.Uint32(info[16+16+8:16+16+12])&(1<<16) == 0 {
		t.Fatal("expected audio flag on track 2")
	}

	card := PsxBlankMemcard()
	if len(card) != PsxMemcardBytes || card[0] != 'M' || card[1] != 'C' || card[127] != ('M'^'C') || card[63*128] != 'M' {
		t.Fatal("invalid blank memory card header")
	}
	if card[128] != 0xa0 || card[128+127] != 0xa0 {
		t.Fatal("invalid blank memory card directory frame")
	}
}

func TestPsxMountPollAndMemcardDrain(t *testing.T) {
	clk := newFakeClock()
	f := newFakeShellIO("PSX;;S0,CUE,Load;jn,A,B;", true)
	d, err := Open(context.Background(), f, computer.Limits{Now: clk.Now, Yield: clk.Yield, Timeout: 2 * time.Second}, 6)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	bios, disc := buildPsxTestDisc(t, "          Licensed  by          Sony Computer Entertainment Euro pe", "SCES_000.01;1", 40)
	defer disc.Close()

	card := PsxBlankMemcard()
	if err := d.LoadPsxDisc(context.Background(), bios, disc, card, nil); err != nil {
		t.Fatalf("LoadPsxDisc: %v", err)
	}
	defer d.StopDisc()

	if !d.HasActiveDisc() {
		t.Fatal("expected HasActiveDisc=true")
	}
	// A repeat load must be rejected without stopping the active worker or replacing the card.
	if err := d.LoadPsxDisc(context.Background(), bios, disc, PsxBlankMemcard(), nil); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected repeat LoadPsxDisc ErrArgument, got %v", err)
	}
	if !d.HasActiveDisc() {
		t.Fatal("rejected repeat LoadPsxDisc stopped active worker")
	}
	f.mu.Lock()
	var sawBios, sawTracks, sawCardMount, sawCDMount bool
	for _, cmd := range f.fileCmds {
		if len(cmd) == 2 && cmd[0] == 0x55 && cmd[1] == 0xc0 {
			sawBios = true
		}
		if len(cmd) == 2 && cmd[0] == 0x55 && cmd[1] == 251 {
			sawTracks = true
		}
	}
	for _, cmd := range f.userCmds {
		if len(cmd) == 2 && cmd[0] == uioSdMounted {
			if cmd[1] == (1 << psxMemcardSlot) {
				sawCardMount = true
			}
			if cmd[1] == ((1 << psxCdSlot) | 0x80) {
				sawCDMount = true
			}
		}
	}
	commits := f.burstCommits
	f.mu.Unlock()
	if !sawBios || !sawTracks || !sawCardMount || !sawCDMount || commits == 0 {
		t.Fatalf("missing mount steps: bios=%v tracks=%v card=%v cd=%v bursts=%d", sawBios, sawTracks, sawCardMount, sawCDMount, commits)
	}

	// Verify CD sector read bursts and memcard write + drain.
	d.StopDisc()
	d.mu.Lock()
	p := d.psx
	d.mu.Unlock()
	dst := make([]byte, RawSectorBytes)
	if err := p.readSD(psxCdSlot, PsxLeadInSectors+5, RawSectorBytes, dst); err != nil {
		t.Fatalf("readSD CD: %v", err)
	}
	if binary.LittleEndian.Uint32(dst[:4]) != 5 {
		t.Fatalf("CD sector 5 payload=%d", binary.LittleEndian.Uint32(dst[:4]))
	}
	patch := bytes.Repeat([]byte{0x42}, 1024)
	if err := p.writeSD(psxMemcardSlot, 2, 1024, patch); err != nil {
		t.Fatalf("writeSD card: %v", err)
	}
	drained, err := d.ReadBackup(context.Background())
	if err != nil {
		t.Fatalf("ReadBackup: %v", err)
	}
	if !bytes.Equal(drained[2048:3072], patch) {
		t.Fatal("drained memory card missing written block")
	}
}
