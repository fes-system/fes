// SPDX-License-Identifier: GPL-3.0-or-later
package atapicd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	testDataSectors  = 20
	testAudioSectors = 600 // more than the ring holds
	testPregap       = 150
)

// audioSector is the content of one sector of the test disc's audio tracks.
func audioSector(track, n int) []byte {
	s := make([]byte, RawSectorBytes)
	for i := range s {
		s[i] = byte(track*31 + n*7 + i)
	}
	return s
}

// makeMixedCD builds the image that FogCast stages for a CUE sheet with a data
// track and two audio tracks.
func makeMixedCD(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("data.iso", makeISO(testDataSectors, 0x5a))
	for track := 2; track <= 3; track++ {
		var pcm []byte
		for n := 0; n < testAudioSectors; n++ {
			pcm = append(pcm, audioSector(track, n)...)
		}
		write(fmt.Sprintf("%d.bin", track), pcm)
	}
	write("disc.cue", []byte(`FILE "data.iso" BINARY
  TRACK 01 MODE1/2048
    INDEX 01 00:00:00
FILE "2.bin" BINARY
  TRACK 02 AUDIO
    PREGAP 00:02:00
    INDEX 01 00:00:00
FILE "3.bin" BINARY
  TRACK 03 AUDIO
    INDEX 01 00:00:00
`))
	plan, err := protocol.PlanCueDisc(filepath.Join(dir, "disc.cue"))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := protocol.OpenCueDiscStream(plan)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	image, err := io.ReadAll(stream)
	if err != nil {
		t.Fatal(err)
	}
	return image
}

func mixedDisc(t *testing.T) *Disc {
	t.Helper()
	disc, err := FromBytes(makeMixedCD(t))
	if err != nil {
		t.Fatal(err)
	}
	return disc
}

func TestFesCdImage(t *testing.T) {
	image := makeMixedCD(t)
	disc, err := FromBytes(image)
	if err != nil {
		t.Fatal(err)
	}
	start2 := uint32(testDataSectors + testPregap)
	if got := disc.Tracks(); len(got) != 3 || got[0].IsAudio || !got[1].IsAudio || got[1].StartLBA != start2 ||
		got[1].PregapLBA != testDataSectors || got[2].StartLBA != start2+testAudioSectors {
		t.Fatalf("tracks %+v", got)
	}
	if disc.TotalSectors() != start2+2*testAudioSectors {
		t.Fatalf("total %d", disc.TotalSectors())
	}
	user := make([]byte, SectorBytes)
	if !disc.ReadUser2048(3, user) || user[0] != 0x5a || user[1] != 3 {
		t.Fatalf("data sector % x", user[:2])
	}
	if disc.ReadUser2048(start2, user) {
		t.Fatal("an audio sector was read as data")
	}
	raw := make([]byte, RawSectorBytes)
	if !disc.ReadRaw2352(start2+5, raw) || !bytes.Equal(raw, audioSector(2, 5)) {
		t.Fatal("wrong audio sector")
	}
	if !disc.ReadRaw2352(start2-1, raw) || !bytes.Equal(raw, make([]byte, RawSectorBytes)) {
		t.Fatal("the pregap isn't silent")
	}

	for name, bad := range map[string][]byte{
		"truncated header": image[:100],
		"truncated tracks": image[:len(image)-1],
		"version":          append(append(bytes.Clone(image[:8]), 9), image[9:]...),
	} {
		if _, err := FromBytes(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// fakePlayer is the core's half of the CD-DA protocol (pc386_cdda.sv).
type fakePlayer struct {
	t        *testing.T
	buf      []byte
	gen      uint16
	active   bool
	consumed uint32
}

// step looks at the control word once and plays up to n sectors, which it returns.
func (p *fakePlayer) step(n int) (played []byte) {
	const base = generated.FesPc386AtapiCdControlOffset
	ctl := readLE64(p.buf, generated.FesPc386AtapiCdCddaCtlOffset)
	gen := uint16(ctl >> 32)
	play := ctl&uint64(generated.FesPc386AtapiCdCddaCtlPlayBit) != 0
	status := func(flags uint32) {
		writeLE64(p.buf, generated.FesPc386AtapiCdCddaStatusOffset, uint64(p.gen)<<32|uint64(flags)<<48)
	}
	if play && gen != p.gen {
		p.gen, p.active, p.consumed = gen, true, 0
		status(0)
	}
	if !p.active {
		return nil
	}
	if !play {
		p.active = false
		status(generated.FesPc386AtapiCdCddaStatusIdleBit)
		return nil
	}
	if ctl&uint64(generated.FesPc386AtapiCdCddaCtlPauseBit) != 0 {
		return nil
	}
	length := uint32(readLE64(p.buf, generated.FesPc386AtapiCdCddaRangeOffset) >> 32)
	for ; n > 0 && p.consumed < length; n-- {
		prod := readLE64(p.buf, generated.FesPc386AtapiCdCddaProducedOffset)
		if uint16(prod>>32) != p.gen || uint32(prod) <= p.consumed {
			break
		}
		off := generated.FesPc386AtapiCdCddaOffset - base +
			p.consumed%generated.FesPc386AtapiCdCddaSlots*generated.FesPc386AtapiCdRawSectorBytes
		played = append(played, p.buf[off:off+generated.FesPc386AtapiCdRawSectorBytes]...)
		p.consumed++
	}
	writeLE64(p.buf, generated.FesPc386AtapiCdCddaPositionOffset, uint64(p.consumed)|uint64(p.gen)<<48)
	if p.consumed == length {
		p.active = false
		status(generated.FesPc386AtapiCdCddaStatusIdleBit | generated.FesPc386AtapiCdCddaStatusDoneBit)
	}
	return played
}

type cddaBench struct {
	t      *testing.T
	region regionMem
	svc    *WindowService
	player *fakePlayer
	seq    uint32
}

func newCddaBench(t *testing.T) *cddaBench {
	t.Helper()
	buf := make([]byte, RequiredRegionBytes)
	region, err := newRegionMem(buf, nil)
	if err != nil {
		t.Fatal(err)
	}
	dev := NewDevice()
	dev.InsertDisc(mixedDisc(t))
	svc := NewWindowService(dev)
	svc.Init(region)
	b := &cddaBench{t: t, region: region, svc: svc, player: &fakePlayer{t: t, buf: buf}}
	b.command(0x00) // takes the unit attention
	return b
}

// command runs one packet and returns whether it ended well.
func (b *cddaBench) command(cdb ...byte) bool {
	b.t.Helper()
	b.seq++
	var packet [12]byte
	copy(packet[:], cdb)
	sendPacketClean(b.region.buf, b.seq, packet, 2048)
	for i := 0; i < 10; i++ {
		b.svc.Poll(b.region)
		if final := b.region.load64(generated.FesPc386AtapiCdFinalOffset); uint32(final) == b.seq {
			return uint8(final>>32) == uint8(generated.FesPc386AtapiCdStatusGood)
		}
	}
	b.t.Fatalf("command %#x did not end", cdb[0])
	return false
}

func (b *cddaBench) play(lba, sectors uint32) {
	b.t.Helper()
	if !b.command(0xa5, 0, byte(lba>>24), byte(lba>>16), byte(lba>>8), byte(lba),
		byte(sectors>>24), byte(sectors>>16), byte(sectors>>8), byte(sectors)) {
		b.t.Fatal("PLAY AUDIO failed")
	}
}

func (b *cddaBench) run(steps, sectors int) (played []byte) {
	for i := 0; i < steps; i++ {
		b.svc.Poll(b.region)
		played = append(played, b.player.step(sectors)...)
	}
	b.svc.Poll(b.region)
	return played
}

func expectAudio(t *testing.T, played []byte, track, first, count int) {
	t.Helper()
	if len(played) != count*RawSectorBytes {
		t.Fatalf("played %d sectors, want %d", len(played)/RawSectorBytes, count)
	}
	for i := 0; i < count; i++ {
		if !bytes.Equal(played[i*RawSectorBytes:][:RawSectorBytes], audioSector(track, first+i)) {
			t.Fatalf("sector %d of the range is wrong", i)
		}
	}
}

func TestCddaPlaysARangeLongerThanTheRing(t *testing.T) {
	b := newCddaBench(t)
	start := uint32(testDataSectors + testPregap)
	b.play(start, testAudioSectors)
	expectAudio(t, b.run(200, 10), 2, 0, testAudioSectors)
	if dev := b.svc.Device(); dev.AudioStatus() != AudioCompleted || dev.AudioLBA() != start+testAudioSectors-1 {
		t.Fatalf("status %#x at %d", dev.AudioStatus(), dev.AudioLBA())
	}
	if b.svc.cdda.state != cddaIdle {
		t.Fatalf("state %d", b.svc.cdda.state)
	}
}

func TestCddaPauseResumeAndPosition(t *testing.T) {
	b := newCddaBench(t)
	start := uint32(testDataSectors + testPregap)
	b.play(start, 100)
	played := b.run(5, 4)
	if got := b.svc.Device().AudioLBA(); got != start+uint32(len(played)/RawSectorBytes) {
		t.Fatalf("position %d after %d sectors", got, len(played)/RawSectorBytes)
	}
	if !b.command(0x4b) { // pause
		t.Fatal("PAUSE failed")
	}
	if more := b.run(5, 4); len(more) != 0 {
		t.Fatal("played while paused")
	}
	if !b.command(0x4b, 0, 0, 0, 0, 0, 0, 0, 1) { // resume
		t.Fatal("RESUME failed")
	}
	expectAudio(t, append(played, b.run(50, 4)...), 2, 0, 100)
}

func TestCddaNewRangeReplacesTheOldOne(t *testing.T) {
	b := newCddaBench(t)
	start := uint32(testDataSectors + testPregap)
	b.play(start, testAudioSectors)
	b.run(5, 4)
	b.play(start+testAudioSectors+50, 40)
	expectAudio(t, b.run(50, 4), 3, 50, 40)

	// A stop before the core has seen the range must not be lost.
	b.play(start, 100)
	if !b.command(0x4e) {
		t.Fatal("STOP failed")
	}
	if ctl := b.region.load64(generated.FesPc386AtapiCdCddaCtlOffset); ctl&uint64(generated.FesPc386AtapiCdCddaCtlPlayBit) == 0 {
		t.Fatal("PLAY went before the core took over the range")
	}
	b.run(5, 0)
	if b.svc.cdda.state != cddaIdle || b.player.active {
		t.Fatalf("state %d, player active %v", b.svc.cdda.state, b.player.active)
	}
}

func TestCddaMediaChangeWaitsForThePlayer(t *testing.T) {
	b := newCddaBench(t)
	dev := b.svc.Device()
	b.play(testDataSectors+testPregap, 100)
	b.run(3, 4)
	if b.svc.cdda.stop(b.region, dev) {
		t.Fatal("stopped while the player was still running")
	}
	b.player.step(0)
	if !b.svc.cdda.stop(b.region, dev) {
		t.Fatal("an idle player still blocks the media change")
	}
	dev.EjectDisc()
	b.run(3, 4)
	if b.svc.cdda.state != cddaIdle || dev.AudioStatus() != AudioNoStatus {
		t.Fatalf("state %d, status %#x", b.svc.cdda.state, dev.AudioStatus())
	}
}
