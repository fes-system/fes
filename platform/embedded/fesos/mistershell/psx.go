// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
)

const (
	// PsxCoreID is the package core ID for the DE25 PSX MiSTer port.
	PsxCoreID = "mister.psx"
	// PsxDiscMagic identifies raw PSX disc streams (FESPSX1\0).
	PsxDiscMagic = "FESPSX1\x00"
	// PsxBiosBytes is the required PlayStation BIOS image size (512 KiB).
	PsxBiosBytes = 512 << 10
	// PsxMemcardBytes is the PlayStation memory card image size (128 KiB).
	PsxMemcardBytes = 128 << 10
	// PsxTrackInfoBytes is Main_MiSTer's disk_t table size sent on file slot 251.
	PsxTrackInfoBytes = 16 + 99*16
	// PsxLeadInSectors is the core's LBA offset for track 1 (150 frames / 2 seconds).
	PsxLeadInSectors = 150

	psxCdHeartbeat    uint16 = 0x34 // UIO_CD_GET
	psxCdSlot         uint   = 1
	psxMemcardSlot    uint   = 2
	psxRootDirLBA     uint32 = PsxLeadInSectors + 22
	psxPendingCardBit uint16 = 1 << 10
	psxSavingCardBit  uint16 = 1 << 12
)

// PsxRegion identifies the PlayStation disc region sent in track metadata.
type PsxRegion uint8

const (
	PsxRegionUnknown PsxRegion = 0
	PsxRegionJapan   PsxRegion = 1
	PsxRegionUSA     PsxRegion = 2
	PsxRegionEurope  PsxRegion = 3
)

func bcdByte(v uint32) byte {
	return byte(((v / 10) << 4) | (v % 10))
}

// PsxReadSector reads one raw 2352-byte sector addressed by the core's LBA
// (zeros in the lead-in, 0xAA past the end of the disc).
func PsxReadSector(media *RawCDFile, lba uint32, out []byte) {
	if len(out) < RawSectorBytes {
		return
	}
	sector := out[:RawSectorBytes]
	if lba < PsxLeadInSectors {
		clear(sector)
		return
	}
	if media == nil || lba-PsxLeadInSectors >= media.Sectors() || !media.Read(lba-PsxLeadInSectors, sector, 0) {
		for i := range sector {
			sector[i] = 0xaa
		}
	}
}

var psxPrefixes = []struct {
	prefix string
	region PsxRegion
}{
	{"SCES", PsxRegionEurope}, {"SLES", PsxRegionEurope}, {"SCUS", PsxRegionUSA},
	{"SLUS", PsxRegionUSA}, {"SCPM", PsxRegionJapan}, {"SLPM", PsxRegionJapan},
	{"SCPS", PsxRegionJapan}, {"SLPS", PsxRegionJapan}, {"SIPS", PsxRegionJapan},
	{"PUPX", PsxRegionUSA}, {"PEPX", PsxRegionEurope}, {"PAPX", PsxRegionJapan},
	{"PCPX", PsxRegionJapan}, {"SCZS", PsxRegionJapan}, {"SCED", PsxRegionEurope},
	{"SLED", PsxRegionEurope},
}

// PsxGameID returns the disc game ID (e.g. SLUS-00594) and optional prefix region
// found in the ISO9660 root directory.
func PsxGameID(read func(uint32, []byte)) (string, PsxRegion) {
	sector := make([]byte, RawSectorBytes)
	for lba := psxRootDirLBA; lba < psxRootDirLBA+25; lba++ {
		read(lba, sector)
		idx := -1
		region := PsxRegionUnknown
		for _, entry := range psxPrefixes {
			if at := bytes.Index(sector, []byte(entry.prefix)); at >= 0 {
				idx = at
				region = entry.region
				break
			}
		}
		if idx < 0 {
			continue
		}
		end := bytes.Index(sector[idx:], []byte(";1"))
		if end < 0 {
			continue
		}
		id := []byte(string(sector[idx : idx+end]))
		if len(id) == 11 {
			if id[4] == '_' {
				id[4] = '-'
			}
			if id[8] == '.' {
				id = append(id[:8], id[9:]...)
			}
		}
		if len(id) > 10 {
			id = id[:10]
		}
		return string(id), region
	}
	return "", PsxRegionUnknown
}

// PsxDetectRegion detects the disc region from the licence sector (LBA 154),
// falling back to the root directory game ID prefix.
func PsxDetectRegion(read func(uint32, []byte)) PsxRegion {
	sector := make([]byte, RawSectorBytes)
	read(PsxLeadInSectors+4, sector)
	const licence = "          Licensed  by          Sony Computer Entertainment "
	if at := bytes.Index(sector, []byte(licence)); at >= 0 {
		rest := sector[at+len(licence):]
		switch {
		case bytes.HasPrefix(rest, []byte("Amer  ica ")):
			return PsxRegionUSA
		case bytes.HasPrefix(rest, []byte("Inc.")):
			return PsxRegionJapan
		case bytes.HasPrefix(rest, []byte("Euro pe")):
			return PsxRegionEurope
		}
	}
	_, region := PsxGameID(read)
	return region
}

// PsxTrackInfo encodes Main_MiSTer's disk_t table for file index 251.
func PsxTrackInfo(tracks []CDTrack, sectors uint32, region PsxRegion, reset bool) []byte {
	info := make([]byte, PsxTrackInfoBytes)
	count := len(tracks)
	if count > 99 {
		count = 99
	}
	total := uint32(PsxLeadInSectors) + sectors
	msf := func(lba uint32) uint32 {
		return uint32(bcdByte(lba/75/60))<<8 | uint32(bcdByte((lba/75)%60))
	}
	binary.LittleEndian.PutUint32(info[0:4], uint32(bcdByte(uint32(count)))<<8|uint32(count))
	binary.LittleEndian.PutUint32(info[4:8], total)
	binary.LittleEndian.PutUint32(info[8:12], msf(total))
	meta := byte(region)
	if reset {
		meta |= 4
	}
	info[14] = meta
	for i := 0; i < count; i++ {
		first := uint32(PsxLeadInSectors) + tracks[i].Pregap
		next := total
		if i+1 < count {
			next = uint32(PsxLeadInSectors) + tracks[i+1].Pregap
		}
		if i == 0 {
			first = 0
		}
		at := 16 + i*16
		binary.LittleEndian.PutUint32(info[at:at+4], first)
		binary.LittleEndian.PutUint32(info[at+4:at+8], next-1)
		trackMSF := msf(uint32(PsxLeadInSectors) + tracks[i].Start)
		if !tracks[i].Data {
			trackMSF |= 1 << 16
		}
		binary.LittleEndian.PutUint32(info[at+8:at+12], trackMSF)
	}
	return info
}

// PsxBlankMemcard returns a freshly formatted 128 KiB PlayStation memory card.
func PsxBlankMemcard() []byte {
	card := make([]byte, PsxMemcardBytes)
	for _, header := range []int{0, 63} {
		f := card[header*128 : (header+1)*128]
		f[0] = 'M'
		f[1] = 'C'
		f[127] = 'M' ^ 'C'
	}
	for block := 1; block < 16; block++ {
		f := card[block*128 : (block+1)*128]
		f[0] = 0xa0
		f[8] = 0xff
		f[9] = 0xff
		f[127] = 0xa0
	}
	for broken := 16; broken < 36; broken++ {
		f := card[broken*128 : (broken+1)*128]
		f[0], f[1], f[2], f[3] = 0xff, 0xff, 0xff, 0xff
		f[8], f[9] = 0xff, 0xff
	}
	return card
}

type psxDisc struct {
	wide    bool
	media   *RawCDFile
	memcard []byte
	region  PsxRegion
	gameID  string
}

func newPsxDisc(wide bool, media *RawCDFile, memcard []byte) *psxDisc {
	card := make([]byte, PsxMemcardBytes)
	copy(card, memcard)
	read := func(lba uint32, sector []byte) {
		PsxReadSector(media, lba, sector)
	}
	region := PsxDetectRegion(read)
	gameID, _ := PsxGameID(read)
	return &psxDisc{
		wide:    wide,
		media:   media,
		memcard: card,
		region:  region,
		gameID:  gameID,
	}
}

func (p *psxDisc) blockBytes(slot uint, coreBlock int) int {
	if slot == psxCdSlot {
		return RawSectorBytes
	}
	return coreBlock
}

func (p *psxDisc) takesBurst(slot uint) bool {
	return slot == psxCdSlot
}

func (p *psxDisc) readSD(slot uint, lba uint32, block int, data []byte) error {
	if slot == psxCdSlot {
		for at := 0; at < len(data); at += block {
			PsxReadSector(p.media, lba+uint32(at/block), data[at:at+block])
		}
		return nil
	}
	if slot == psxMemcardSlot {
		off := uint64(lba) * uint64(block)
		if off < uint64(len(p.memcard)) {
			copy(data, p.memcard[off:])
		}
	}
	return nil
}

func (p *psxDisc) writeSD(slot uint, lba uint32, block int, data []byte) error {
	if slot == psxMemcardSlot {
		off := uint64(lba) * uint64(block)
		if off < uint64(len(p.memcard)) {
			copy(p.memcard[off:], data)
		}
	}
	return nil
}

func (p *psxDisc) mount(ctx context.Context, d *Driver, bios []byte, deadline time.Time) error {
	if len(bios) != PsxBiosBytes {
		return fmt.Errorf("%w: PSX launch requires a 512 KiB BIOS", computer.ErrArgument)
	}
	if err := d.sendFile(ctx, FileEntry{Slot: 0xc0}, bios, deadline); err != nil {
		return err
	}
	info := PsxTrackInfo(p.media.Tracks(), p.media.Sectors(), p.region, true)
	if err := d.sendFile(ctx, FileEntry{Slot: 251}, info, deadline); err != nil {
		return err
	}
	if err := d.sdMount(ctx, psxMemcardSlot, PsxMemcardBytes, false, deadline); err != nil {
		return err
	}
	cdBytes := uint64(p.media.Sectors()+PsxLeadInSectors) * RawSectorBytes
	return d.sdMount(ctx, psxCdSlot, cdBytes, true, deadline)
}

func (p *psxDisc) poll(ctx context.Context, d *Driver, deadline time.Time) error {
	if err := d.exchangeNoReply(ctx, targetUserIO, []uint16{psxCdHeartbeat}, deadline); err != nil {
		return err
	}
	for req := 0; req < 4; req++ {
		served, err := d.sdServe(ctx, p.wide, p, deadline)
		if err != nil {
			return err
		}
		if !served {
			break
		}
	}
	return nil
}

func (p *psxDisc) readMemcard(ctx context.Context, d *Driver, deadline time.Time) ([]byte, error) {
	if err := d.pulseStatus(ctx, 13, deadline); err != nil {
		return nil, err
	}
	for quiet := 0; quiet < 2; {
		mask, err := d.menuMask(ctx, deadline)
		if err != nil {
			return nil, err
		}
		if mask&(psxPendingCardBit|psxSavingCardBit) == 0 {
			quiet++
		} else {
			quiet = 0
		}
		if err := p.poll(ctx, d, deadline); err != nil {
			return nil, err
		}
		if !d.limits.Now().Before(deadline) {
			return nil, fmt.Errorf("%w: timeout draining PSX memory card", computer.ErrLimit)
		}
	}
	out := make([]byte, len(p.memcard))
	copy(out, p.memcard)
	return out, nil
}

// LoadPsxDisc mounts a verified raw PSX disc, BIOS, and memory card 1 on an
// open PSX MiSTer shell session and starts the background SD polling worker.
func (d *Driver) LoadPsxDisc(ctx context.Context, bios []byte, media *RawCDFile, memcard []byte, resolve OptionResolver) error {
	if d == nil || ctx == nil || media == nil || len(media.Tracks()) == 0 || !media.Tracks()[0].Data {
		return computer.ErrArgument
	}
	if len(bios) != PsxBiosBytes {
		return fmt.Errorf("%w: PSX launch requires a 512 KiB BIOS", computer.ErrArgument)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !strings.EqualFold(d.coreName, "PSX") {
		return fmt.Errorf("%w: MiSTer core is not the PSX core (%q)", ErrIdentity, d.coreName)
	}
	if d.fileSent || d.psx != nil || d.megacd != nil {
		return fmt.Errorf("%w: invalid PSX launch: media already sent", computer.ErrArgument)
	}
	if resolve != nil {
		if err := d.configureOptions(ctx, resolve, true); err != nil {
			return err
		}
	}
	deadline := d.opDeadline(ctx, defaultMediaTimeout)
	disc := newPsxDisc(d.wide, media, memcard)
	if err := disc.mount(ctx, d, bios, deadline); err != nil {
		return err
	}
	d.fileSent = true
	d.psx = disc
	d.megacd = nil
	d.discErr = nil
	d.startDiscWorker()
	return nil
}
