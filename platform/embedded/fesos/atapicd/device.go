// SPDX-License-Identifier: GPL-3.0-or-later
package atapicd

import (
	"encoding/binary"
	"math"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
)

// AudioStatus encodes MMC-1 CD audio playback status values.
type AudioStatus uint8

const (
	AudioNotSupported AudioStatus = 0x00
	AudioPlaying      AudioStatus = 0x11
	AudioPaused       AudioStatus = 0x12
	AudioCompleted    AudioStatus = 0x13
	AudioError        AudioStatus = 0x14
	AudioNoStatus     AudioStatus = 0x15
)

// AudioControlPage stores Mode Page 0Eh audio routing and channel volumes.
type AudioControlPage struct {
	OutPortSel [4]uint8
	Volume     [4]uint8
}

// DataInStream incrementally generates READ(10)/READ(12)/READ CD sector data
// into bounded transport buffers without allocating the full transfer size.
type DataInStream interface {
	Fill(dst []byte) (int, *CommandResult)
}

// CommandResult captures the outcome and optional data payload of one ATAPI packet.
type CommandResult struct {
	Direction      uint8
	Status         uint8
	SenseKey       uint8
	ASC            uint8
	ASCQ           uint8
	ErrorFlags     uint8
	TotalBytes     uint32
	DataIn         []byte
	Stream         DataInStream
	ExpectsDataOut bool
}

// Device implements the MMC-1 / SFF-8020i ATAPI CD-ROM command set.
type Device struct {
	disc          *Disc
	trayOpen      bool
	locked        bool
	unitAttention bool
	mediaEvent    uint8
	mediaGen      uint8

	senseKey uint8
	asc      uint8
	ascq     uint8

	currentLBA    uint32
	audioStatus   AudioStatus
	audioStartLBA uint32
	audioLBA      uint32
	audioEndLBA   uint32
	audioControl  AudioControlPage
	// audioPlaySeq counts PLAY AUDIO commands, audioEpoch every change of the
	// playback state or volume that a command makes. The CD-DA pump follows both.
	audioPlaySeq uint32
	audioEpoch   uint32
}

// NewDevice constructs an empty closed ATAPI CD-ROM Device.
func NewDevice() *Device {
	return &Device{
		mediaGen:    1,
		audioStatus: AudioNoStatus,
		audioControl: AudioControlPage{
			OutPortSel: [4]uint8{0x01, 0x02, 0x00, 0x00},
			Volume:     [4]uint8{0xff, 0xff, 0x00, 0x00},
		},
	}
}

func (d *Device) HasDisc() bool                  { return d.disc != nil && !d.trayOpen }
func (d *Device) TrayOpen() bool                 { return d.trayOpen }
func (d *Device) Locked() bool                   { return d.locked }
func (d *Device) MediaGen() uint8                { return d.mediaGen }
func (d *Device) SenseKey() uint8                { return d.senseKey }
func (d *Device) ASC() uint8                     { return d.asc }
func (d *Device) ASCQ() uint8                    { return d.ascq }
func (d *Device) AudioStatus() AudioStatus       { return d.audioStatus }
func (d *Device) AudioLBA() uint32               { return d.audioLBA }
func (d *Device) AudioEndLBA() uint32            { return d.audioEndLBA }
func (d *Device) AudioControl() AudioControlPage { return d.audioControl }
func (d *Device) Disc() *Disc                    { return d.disc }

// syncAudioPosition takes over the position that the core's player reports.
func (d *Device) syncAudioPosition(lba uint32, completed bool) {
	d.audioLBA = lba
	d.currentLBA = lba
	if completed && (d.audioStatus == AudioPlaying || d.audioStatus == AudioPaused) {
		d.audioStatus = AudioCompleted
	}
}

func (d *Device) clearAudio() {
	d.audioStatus = AudioNoStatus
	d.audioStartLBA = 0
	d.audioLBA = 0
	d.audioEndLBA = 0
	d.audioEpoch++
}

func (d *Device) setSense(key, asc, ascq uint8) {
	d.senseKey = key
	d.asc = asc
	d.ascq = ascq
}

// InsertDisc replaces the active disc (nil leaves an empty closed tray) and closes any prior Disc.
func (d *Device) InsertDisc(disc *Disc) {
	if d.disc != nil && d.disc != disc {
		_ = d.disc.Close()
	}
	d.disc = disc
	d.trayOpen = false
	d.currentLBA = 0
	d.clearAudio()
	d.mediaEvent = 2 // New Media
	d.mediaGen++
	if d.disc != nil {
		d.unitAttention = true
		d.setSense(0x06, 0x28, 0x00)
	} else {
		d.unitAttention = false
		d.setSense(0x02, 0x3a, 0x00)
	}
}

// EjectDisc drops any mounted Disc, opens the tray, and releases any guest lock.
func (d *Device) EjectDisc() {
	if d.disc != nil {
		_ = d.disc.Close()
		d.disc = nil
	}
	d.trayOpen = true
	d.locked = false
	d.clearAudio()
	d.mediaEvent = 3 // Media Removal
	d.mediaGen++
	d.setSense(0x02, 0x3a, 0x00)
}

// ResetDevice handles ATAPI DEVICE RESET without ejecting an inserted disc.
func (d *Device) ResetDevice() {
	d.clearAudio()
	d.locked = false
	if d.HasDisc() {
		d.unitAttention = true
		d.setSense(0x06, 0x29, 0x00)
	} else {
		d.unitAttention = false
		d.setSense(0x00, 0x00, 0x00)
	}
}

// Close releases any underlying Disc resources.
func (d *Device) Close() error {
	if d.disc == nil {
		return nil
	}
	err := d.disc.Close()
	d.disc = nil
	return err
}

func storeIdentifyWord(words *[256]uint16, start, count int, text string) {
	for i := 0; i < count; i++ {
		c0 := byte(' ')
		c1 := byte(' ')
		if i*2 < len(text) {
			c0 = text[i*2]
		}
		if i*2+1 < len(text) {
			c1 = text[i*2+1]
		}
		words[start+i] = (uint16(c0) << 8) | uint16(c1)
	}
}

// FillIdentifyPacket populates the 256-word ATAPI IDENTIFY PACKET DEVICE response.
func FillIdentifyPacket(words *[256]uint16) {
	*words = [256]uint16{}
	words[0] = 0x85c0
	storeIdentifyWord(words, 10, 10, "FESCD00001")
	storeIdentifyWord(words, 23, 4, "1.0")
	storeIdentifyWord(words, 27, 20, "FES pc386 ATAPI CD-ROM")
	words[49] = 0x0200
	words[53] = 0x0002
	words[64] = 0x0003
	words[65] = 120
	words[66] = 120
	words[67] = 120
	words[68] = 120
	words[80] = 0x003e
}

func readBE16(b []byte) uint16 {
	return binary.BigEndian.Uint16(b[:2])
}

func readBE24(b []byte) uint32 {
	return (uint32(b[0]) << 16) | (uint32(b[1]) << 8) | uint32(b[2])
}

func readBE32(b []byte) uint32 {
	return binary.BigEndian.Uint32(b[:4])
}

func writeAddr(dst []byte, lba uint32, msf bool) {
	if msf {
		dst[0] = 0
		dst[1], dst[2], dst[3] = LbaToMsf(lba)
		return
	}
	binary.BigEndian.PutUint32(dst[:4], lba)
}

func clampAllocation(data []byte, alloc int) []byte {
	if len(data) > alloc {
		return data[:alloc]
	}
	return data
}

func (d *Device) goodNone() CommandResult {
	d.setSense(0x00, 0x00, 0x00)
	return CommandResult{
		Direction: uint8(generated.FesPc386AtapiCdDirNone),
		Status:    uint8(generated.FesPc386AtapiCdStatusGood),
	}
}

func (d *Device) goodDataIn(data []byte) CommandResult {
	d.setSense(0x00, 0x00, 0x00)
	if len(data) == 0 {
		return CommandResult{
			Direction: uint8(generated.FesPc386AtapiCdDirNone),
			Status:    uint8(generated.FesPc386AtapiCdStatusGood),
		}
	}
	return CommandResult{
		Direction:  uint8(generated.FesPc386AtapiCdDirIn),
		Status:     uint8(generated.FesPc386AtapiCdStatusGood),
		TotalBytes: uint32(len(data)),
		DataIn:     data,
	}
}

func (d *Device) checkCondition(key, asc, ascq uint8) CommandResult {
	d.setSense(key, asc, ascq)
	return CommandResult{
		Direction:  uint8(generated.FesPc386AtapiCdDirNone),
		Status:     uint8(generated.FesPc386AtapiCdStatusCheck),
		SenseKey:   key,
		ASC:        asc,
		ASCQ:       ascq,
		ErrorFlags: 0x04,
	}
}

func (d *Device) checkReady() (CommandResult, bool) {
	if !d.HasDisc() {
		return d.checkCondition(0x02, 0x3a, 0x00), false
	}
	if d.unitAttention {
		d.unitAttention = false
		return d.checkCondition(0x06, 0x28, 0x00), false
	}
	return CommandResult{}, true
}

func (d *Device) handleReadTOC(cdb [12]byte) CommandResult {
	if errRes, ok := d.checkReady(); !ok {
		return errRes
	}
	msf := (cdb[1] & 0x02) != 0
	format := cdb[2] & 0x0f
	if format == 0 {
		format = cdb[9] >> 6
	}
	startTrack := cdb[6]
	alloc := int(readBE16(cdb[7:9]))
	tracks := d.disc.Tracks()
	firstTrack := tracks[0].Number
	lastTrack := tracks[len(tracks)-1].Number

	switch format {
	case 0:
		if startTrack > lastTrack && startTrack != 0xaa {
			return d.checkCondition(0x05, 0x24, 0x00)
		}
		out := make([]byte, 4)
		out[2] = firstTrack
		out[3] = lastTrack
		for _, t := range tracks {
			if startTrack == 0xaa || t.Number < startTrack {
				continue
			}
			var desc [8]byte
			desc[1] = t.Control
			desc[2] = t.Number
			writeAddr(desc[4:8], t.StartLBA, msf)
			out = append(out, desc[:]...)
		}
		var leadout [8]byte
		leadout[1] = tracks[len(tracks)-1].Control
		leadout[2] = 0xaa
		writeAddr(leadout[4:8], d.disc.TotalSectors(), msf)
		out = append(out, leadout[:]...)
		binary.BigEndian.PutUint16(out[0:2], uint16(len(out)-2))
		return d.goodDataIn(clampAllocation(out, alloc))
	case 1:
		out := make([]byte, 12)
		binary.BigEndian.PutUint16(out[0:2], 10)
		out[2] = 1
		out[3] = 1
		out[5] = tracks[0].Control
		out[6] = firstTrack
		writeAddr(out[8:12], tracks[0].StartLBA, msf)
		return d.goodDataIn(clampAllocation(out, alloc))
	case 2:
		out := make([]byte, 4)
		out[2] = 1
		out[3] = 1
		appendPoint := func(adrCtrl, point, pmin, psec, pframe uint8) {
			var p [11]byte
			p[0] = 1
			p[1] = adrCtrl
			p[3] = point
			p[8] = pmin
			p[9] = psec
			p[10] = pframe
			out = append(out, p[:]...)
		}
		appendPoint(tracks[0].Control, 0xa0, firstTrack, 0x00, 0x00)
		appendPoint(tracks[len(tracks)-1].Control, 0xa1, lastTrack, 0x00, 0x00)
		lm, ls, lf := LbaToMsf(d.disc.TotalSectors())
		appendPoint(tracks[len(tracks)-1].Control, 0xa2, lm, ls, lf)
		for _, t := range tracks {
			tm, ts, tf := LbaToMsf(t.StartLBA)
			appendPoint(t.Control, t.Number, tm, ts, tf)
		}
		binary.BigEndian.PutUint16(out[0:2], uint16(len(out)-2))
		return d.goodDataIn(clampAllocation(out, alloc))
	default:
		return d.checkCondition(0x05, 0x24, 0x00)
	}
}

func (d *Device) handleReadSubChannel(cdb [12]byte) CommandResult {
	if errRes, ok := d.checkReady(); !ok {
		return errRes
	}
	msf := (cdb[1] & 0x02) != 0
	subq := (cdb[2] & 0x40) != 0
	format := cdb[3]
	alloc := int(readBE16(cdb[7:9]))
	if subq && format != 0x01 && format != 0x00 {
		return d.checkCondition(0x05, 0x24, 0x00)
	}
	size := 4
	if subq {
		size = 16
	}
	out := make([]byte, size)
	out[1] = uint8(d.audioStatus)
	if !subq {
		return d.goodDataIn(clampAllocation(out, alloc))
	}
	binary.BigEndian.PutUint16(out[2:4], 12)
	out[4] = 0x01
	pos := d.currentLBA
	if d.audioStatus == AudioPlaying || d.audioStatus == AudioPaused || d.audioStatus == AudioCompleted {
		pos = d.audioLBA
	}
	if tr := d.disc.FindTrack(pos); tr != nil {
		out[5] = tr.Control
		out[6] = tr.Number
		if pos < tr.StartLBA {
			out[7] = 0x00
		} else {
			out[7] = 0x01
		}
		rel := uint32(0)
		if pos >= tr.StartLBA {
			rel = pos - tr.StartLBA
		}
		writeAddr(out[8:12], pos, msf)
		writeAddr(out[12:16], rel, msf)
	} else {
		ctrl := uint8(0x14)
		if tracks := d.disc.Tracks(); len(tracks) > 0 {
			ctrl = tracks[0].Control
		}
		out[5] = ctrl
		out[6] = 1
		out[7] = 1
	}
	return d.goodDataIn(clampAllocation(out, alloc))
}

func (d *Device) handleReadHeader(cdb [12]byte) CommandResult {
	if errRes, ok := d.checkReady(); !ok {
		return errRes
	}
	msf := (cdb[1] & 0x02) != 0
	lba := readBE32(cdb[2:6])
	alloc := int(readBE16(cdb[7:9]))
	tr := d.disc.FindTrack(lba)
	if tr == nil {
		return d.checkCondition(0x05, 0x21, 0x00)
	}
	out := make([]byte, 8)
	if !tr.IsAudio {
		out[0] = 0x01
	}
	writeAddr(out[4:8], lba, msf)
	return d.goodDataIn(clampAllocation(out, alloc))
}

func (d *Device) handleModeSense(cdb [12]byte, tenByte bool) CommandResult {
	pc := cdb[2] >> 6
	pageCode := cdb[2] & 0x3f
	alloc := int(cdb[4])
	if tenByte {
		alloc = int(readBE16(cdb[7:9]))
	}
	mediaType := uint8(0x71)
	if d.HasDisc() {
		mediaType = 0x70
	}

	var pages []byte
	appendP01 := func() {
		p := []byte{0x01, 0x06, 0x00, 0x05, 0x00, 0x00, 0x00, 0x00}
		if pc == 1 {
			clear(p[2:])
		}
		pages = append(pages, p...)
	}
	appendP0d := func() {
		p := []byte{0x0d, 0x06, 0x00, 0x05, 0x00, 60, 0x00, 75}
		if pc == 1 {
			clear(p[2:])
		}
		pages = append(pages, p...)
	}
	appendP0e := func() {
		p := []byte{
			0x0e, 0x0e, 0x04, 0x00, 0x00, 0x00, 0x00, 75,
			d.audioControl.OutPortSel[0], d.audioControl.Volume[0],
			d.audioControl.OutPortSel[1], d.audioControl.Volume[1],
			d.audioControl.OutPortSel[2], d.audioControl.Volume[2],
			d.audioControl.OutPortSel[3], d.audioControl.Volume[3],
		}
		switch pc {
		case 1:
			clear(p[2:])
			for ch := 0; ch < 4; ch++ {
				p[8+ch*2] = 0x0f
				p[9+ch*2] = 0xff
			}
		case 2:
			p[8], p[9] = 0x01, 0xff
			p[10], p[11] = 0x02, 0xff
			clear(p[12:])
		}
		pages = append(pages, p...)
	}
	appendP2a := func() {
		p := make([]byte, 26)
		p[0] = 0x2a
		p[1] = 0x18
		if pc != 1 {
			p[2] = 0x07
			p[4] = 0x71
			p[5] = 0x60
			p[6] = 0x29
			if d.locked {
				p[6] |= 0x02
			}
			binary.BigEndian.PutUint16(p[8:10], 706)
			binary.BigEndian.PutUint16(p[10:12], 256)
			binary.BigEndian.PutUint16(p[12:14], 256)
			binary.BigEndian.PutUint16(p[14:16], 706)
			binary.BigEndian.PutUint16(p[18:20], 706)
		}
		pages = append(pages, p...)
	}

	switch pageCode {
	case 0x01:
		appendP01()
	case 0x0d:
		appendP0d()
	case 0x0e:
		appendP0e()
	case 0x2a:
		appendP2a()
	case 0x3f:
		appendP01()
		appendP0d()
		appendP0e()
		appendP2a()
	default:
		return d.checkCondition(0x05, 0x24, 0x00)
	}

	var out []byte
	if tenByte {
		out = make([]byte, 8)
		binary.BigEndian.PutUint16(out[0:2], uint16(6+len(pages)))
		out[2] = mediaType
	} else {
		out = make([]byte, 4)
		out[0] = uint8(3 + len(pages))
		out[1] = mediaType
	}
	out = append(out, pages...)
	return d.goodDataIn(clampAllocation(out, alloc))
}

type userReadStream struct {
	dev     *Device
	disc    *Disc
	nextLBA uint32
	rem     uint32
}

func (s *userReadStream) Fill(dst []byte) (int, *CommandResult) {
	if s.rem == 0 {
		return 0, nil
	}
	if s.disc == nil || s.disc != s.dev.disc || !s.dev.HasDisc() {
		res := s.dev.checkCondition(0x02, 0x3a, 0x00)
		return 0, &res
	}
	n := 0
	for s.rem > 0 && n+SectorBytes <= len(dst) {
		if !s.disc.ReadUser2048(s.nextLBA, dst[n:n+SectorBytes]) {
			res := s.dev.checkCondition(0x05, 0x64, 0x00)
			return 0, &res
		}
		s.nextLBA++
		s.rem--
		n += SectorBytes
	}
	return n, nil
}

type cdReadStream struct {
	dev     *Device
	disc    *Disc
	nextLBA uint32
	rem     uint32
	flags   uint8
	raw     [RawSectorBytes]byte
}

func readCDSectorLen(tr *Track, flags uint8) int {
	n := 0
	if tr.IsAudio {
		if (flags & 0xf8) != 0 {
			n += RawSectorBytes
		}
	} else {
		wantSync := (flags & 0x80) != 0
		headerCode := (flags >> 5) & 0x03
		wantUser := (flags & 0x10) != 0
		wantEDC := (flags & 0x08) != 0
		if wantSync {
			n += 12
		}
		if headerCode&0x01 != 0 {
			n += 4
		}
		if headerCode&0x02 != 0 && tr.UserOffset == 24 {
			n += 8
		}
		if wantUser {
			n += SectorBytes
		}
		if wantEDC {
			if tr.UserOffset == 24 {
				n += RawSectorBytes - 2072
			} else {
				n += RawSectorBytes - 2064
			}
		}
	}
	switch (flags >> 1) & 0x03 {
	case 1:
		n += 294
	case 2:
		n += 296
	}
	return n
}

func writeCDSector(dst []byte, tr *Track, raw []byte, flags uint8) int {
	n := 0
	if tr.IsAudio {
		if (flags & 0xf8) != 0 {
			n += copy(dst[n:], raw[:RawSectorBytes])
		}
	} else {
		wantSync := (flags & 0x80) != 0
		headerCode := (flags >> 5) & 0x03
		wantUser := (flags & 0x10) != 0
		wantEDC := (flags & 0x08) != 0
		if wantSync {
			n += copy(dst[n:], raw[:12])
		}
		if headerCode&0x01 != 0 {
			n += copy(dst[n:], raw[12:16])
		}
		if headerCode&0x02 != 0 && tr.UserOffset == 24 {
			n += copy(dst[n:], raw[16:24])
		}
		if wantUser {
			uoff := 16
			if tr.UserOffset == 24 {
				uoff = 24
			}
			n += copy(dst[n:], raw[uoff:uoff+SectorBytes])
		}
		if wantEDC {
			eoff := 2064
			if tr.UserOffset == 24 {
				eoff = 2072
			}
			n += copy(dst[n:], raw[eoff:RawSectorBytes])
		}
	}
	switch (flags >> 1) & 0x03 {
	case 1:
		clear(dst[n : n+294])
		n += 294
	case 2:
		clear(dst[n : n+296])
		n += 296
	}
	return n
}

func (s *cdReadStream) Fill(dst []byte) (int, *CommandResult) {
	if s.rem == 0 {
		return 0, nil
	}
	if s.disc == nil || s.disc != s.dev.disc || !s.dev.HasDisc() {
		res := s.dev.checkCondition(0x02, 0x3a, 0x00)
		return 0, &res
	}
	n := 0
	for s.rem > 0 {
		tr := s.disc.FindTrack(s.nextLBA)
		if tr == nil {
			res := s.dev.checkCondition(0x05, 0x21, 0x00)
			return 0, &res
		}
		need := readCDSectorLen(tr, s.flags)
		if need > len(dst) {
			res := s.dev.checkCondition(0x05, 0x24, 0x00)
			return 0, &res
		}
		if n+need > len(dst) {
			break
		}
		if !s.disc.ReadRaw2352(s.nextLBA, s.raw[:]) {
			res := s.dev.checkCondition(0x03, 0x11, 0x00)
			return 0, &res
		}
		n += writeCDSector(dst[n:], tr, s.raw[:], s.flags)
		s.nextLBA++
		s.rem--
	}
	return n, nil
}

func (d *Device) handleReadUser(lba, blocks uint32) CommandResult {
	if errRes, ok := d.checkReady(); !ok {
		return errRes
	}
	if blocks == 0 {
		return d.goodNone()
	}
	total := d.disc.TotalSectors()
	if lba >= total || blocks > total-lba {
		return d.checkCondition(0x05, 0x21, 0x00)
	}
	totalBytes := uint64(blocks) * uint64(SectorBytes)
	if totalBytes > math.MaxUint32 {
		return d.checkCondition(0x05, 0x24, 0x00)
	}
	d.currentLBA = lba + blocks - 1
	return CommandResult{
		Direction:  uint8(generated.FesPc386AtapiCdDirIn),
		Status:     uint8(generated.FesPc386AtapiCdStatusGood),
		TotalBytes: uint32(totalBytes),
		Stream: &userReadStream{
			dev:     d,
			disc:    d.disc,
			nextLBA: lba,
			rem:     blocks,
		},
	}
}

func (d *Device) handleReadCD(cdb [12]byte, lba, count uint32) CommandResult {
	if errRes, ok := d.checkReady(); !ok {
		return errRes
	}
	if count == 0 {
		return d.goodNone()
	}
	total := d.disc.TotalSectors()
	if lba >= total || count > total-lba {
		return d.checkCondition(0x05, 0x21, 0x00)
	}
	sectorType := (cdb[1] >> 2) & 0x07
	flags := cdb[9]
	if flags == 0 {
		return d.goodNone()
	}
	var totalBytes uint64
	cur := lba
	end := lba + count
	for cur < end {
		tr := d.disc.FindTrack(cur)
		if tr == nil {
			return d.checkCondition(0x05, 0x21, 0x00)
		}
		if sectorType == 1 && !tr.IsAudio {
			return d.checkCondition(0x05, 0x64, 0x00)
		}
		if sectorType == 2 && tr.IsAudio {
			return d.checkCondition(0x05, 0x64, 0x00)
		}
		spanEnd := tr.EndLBA
		if end < spanEnd {
			spanEnd = end
		}
		if spanEnd <= cur {
			return d.checkCondition(0x05, 0x21, 0x00)
		}
		span := spanEnd - cur
		totalBytes += uint64(span) * uint64(readCDSectorLen(tr, flags))
		if totalBytes > math.MaxUint32 {
			return d.checkCondition(0x05, 0x24, 0x00)
		}
		cur = spanEnd
	}
	d.currentLBA = lba + count - 1
	if totalBytes == 0 {
		return d.goodNone()
	}
	return CommandResult{
		Direction:  uint8(generated.FesPc386AtapiCdDirIn),
		Status:     uint8(generated.FesPc386AtapiCdStatusGood),
		TotalBytes: uint32(totalBytes),
		Stream: &cdReadStream{
			dev:     d,
			disc:    d.disc,
			nextLBA: lba,
			rem:     count,
			flags:   flags,
		},
	}
}

func (d *Device) handlePlayAudio(lba, length uint32) CommandResult {
	if errRes, ok := d.checkReady(); !ok {
		return errRes
	}
	if length == 0 {
		return d.goodNone()
	}
	total := d.disc.TotalSectors()
	if lba >= total || length > total-lba {
		return d.checkCondition(0x05, 0x21, 0x00)
	}
	tr := d.disc.FindTrack(lba)
	if tr == nil || !tr.IsAudio {
		return d.checkCondition(0x05, 0x64, 0x00)
	}
	d.audioStartLBA = lba
	d.audioLBA = lba
	d.audioEndLBA = lba + length
	d.audioStatus = AudioPlaying
	d.currentLBA = lba
	d.audioPlaySeq++
	d.audioEpoch++
	return d.goodNone()
}

// ExecutePacket executes one 12-byte ATAPI SCSI packet command.
func (d *Device) ExecutePacket(cdb [12]byte) CommandResult {
	switch cdb[0] {
	case 0x00: // TEST UNIT READY
		if errRes, ok := d.checkReady(); !ok {
			return errRes
		}
		return d.goodNone()
	case 0x03: // REQUEST SENSE
		alloc := int(cdb[4])
		out := make([]byte, 18)
		out[0] = 0x70
		out[2] = d.senseKey & 0x0f
		out[7] = 10
		out[12] = d.asc
		out[13] = d.ascq
		d.setSense(0x00, 0x00, 0x00)
		d.unitAttention = false
		return d.goodDataIn(clampAllocation(out, alloc))
	case 0x12: // INQUIRY
		alloc := int(cdb[4])
		out := make([]byte, 36)
		out[0] = 0x05
		out[1] = 0x80
		out[2] = 0x00
		out[3] = 0x02
		out[4] = 31
		copy(out[8:16], "FES     ")
		copy(out[16:32], "pc386 CD-ROM    ")
		copy(out[32:36], "1.0 ")
		return d.goodDataIn(clampAllocation(out, alloc))
	case 0x1a: // MODE SENSE(6)
		return d.handleModeSense(cdb, false)
	case 0x5a: // MODE SENSE(10)
		return d.handleModeSense(cdb, true)
	case 0x55: // MODE SELECT(10)
		paramLen := uint32(readBE16(cdb[7:9]))
		if paramLen == 0 {
			return d.goodNone()
		}
		if paramLen < 8 || paramLen > 256 {
			return d.checkCondition(0x05, 0x24, 0x00)
		}
		return CommandResult{
			Direction:      uint8(generated.FesPc386AtapiCdDirOut),
			TotalBytes:     paramLen,
			ExpectsDataOut: true,
		}
	case 0x1b: // START STOP UNIT
		loej := (cdb[4] & 0x02) != 0
		start := (cdb[4] & 0x01) != 0
		if loej && !start {
			if d.locked {
				return d.checkCondition(0x05, 0x53, 0x02)
			}
			d.EjectDisc()
		} else if loej && start {
			d.trayOpen = false
		}
		return d.goodNone()
	case 0x1e: // PREVENT ALLOW MEDIUM REMOVAL
		d.locked = (cdb[4] & 0x01) != 0
		return d.goodNone()
	case 0x25: // READ CAPACITY(10)
		if errRes, ok := d.checkReady(); !ok {
			return errRes
		}
		out := make([]byte, 8)
		lastLBA := uint32(0)
		if total := d.disc.TotalSectors(); total > 0 {
			lastLBA = total - 1
		}
		binary.BigEndian.PutUint32(out[0:4], lastLBA)
		binary.BigEndian.PutUint32(out[4:8], generated.FesPc386AtapiCdSectorBytes)
		return d.goodDataIn(out)
	case 0x28: // READ(10)
		return d.handleReadUser(readBE32(cdb[2:6]), uint32(readBE16(cdb[7:9])))
	case 0xa8: // READ(12)
		return d.handleReadUser(readBE32(cdb[2:6]), readBE32(cdb[6:10]))
	case 0x2b: // SEEK(10)
		if errRes, ok := d.checkReady(); !ok {
			return errRes
		}
		lba := readBE32(cdb[2:6])
		if lba >= d.disc.TotalSectors() {
			return d.checkCondition(0x05, 0x21, 0x00)
		}
		d.currentLBA = lba
		if d.audioStatus == AudioPlaying || d.audioStatus == AudioPaused {
			d.audioStatus = AudioNoStatus
			d.audioEpoch++
		}
		return d.goodNone()
	case 0x42: // READ SUB-CHANNEL
		return d.handleReadSubChannel(cdb)
	case 0x43: // READ TOC/PMA/ATIP
		return d.handleReadTOC(cdb)
	case 0x44: // READ HEADER
		return d.handleReadHeader(cdb)
	case 0x45: // PLAY AUDIO(10)
		return d.handlePlayAudio(readBE32(cdb[2:6]), uint32(readBE16(cdb[7:9])))
	case 0x47: // PLAY AUDIO MSF
		if cdb[3] == 0xff && cdb[4] == 0xff && cdb[5] == 0xff {
			if errRes, ok := d.checkReady(); !ok {
				return errRes
			}
			return d.goodNone()
		}
		start := MsfToLba(cdb[3], cdb[4], cdb[5])
		end := MsfToLba(cdb[6], cdb[7], cdb[8])
		if end < start {
			return d.checkCondition(0x05, 0x24, 0x00)
		}
		return d.handlePlayAudio(start, end-start)
	case 0xa5: // PLAY AUDIO(12)
		return d.handlePlayAudio(readBE32(cdb[2:6]), readBE32(cdb[6:10]))
	case 0x4b: // PAUSE / RESUME
		if errRes, ok := d.checkReady(); !ok {
			return errRes
		}
		resume := (cdb[8] & 0x01) != 0
		if !resume && d.audioStatus == AudioPlaying {
			d.audioStatus = AudioPaused
		} else if resume && d.audioStatus == AudioPaused {
			d.audioStatus = AudioPlaying
		} else {
			return d.checkCondition(0x05, 0x2c, 0x00)
		}
		d.audioEpoch++
		return d.goodNone()
	case 0x4e: // STOP PLAY / SCAN
		if errRes, ok := d.checkReady(); !ok {
			return errRes
		}
		d.audioStatus = AudioNoStatus
		d.audioEpoch++
		return d.goodNone()
	case 0x46: // GET CONFIGURATION
		rt := cdb[1] & 0x03
		startFeature := readBE16(cdb[2:4])
		alloc := int(readBE16(cdb[7:9]))
		out := make([]byte, 8)
		if d.HasDisc() {
			binary.BigEndian.PutUint16(out[6:8], 0x0008)
		}
		appendFeat := func(code uint16, verPers uint8, body []byte) {
			if rt == 2 && code != startFeature {
				return
			}
			if rt != 2 && code < startFeature {
				return
			}
			out = append(out, byte(code>>8), byte(code), verPers, byte(len(body)))
			out = append(out, body...)
		}
		profFlag := uint8(0x00)
		randPers := uint8(0x00)
		if d.HasDisc() {
			profFlag = 0x01
			randPers = 0x01
		}
		appendFeat(0x0000, 0x03, []byte{0x00, 0x08, profFlag, 0x00})
		appendFeat(0x0001, 0x03, []byte{0x00, 0x00, 0x00, 0x02})
		appendFeat(0x0002, 0x03, []byte{0x02, 0x00, 0x00, 0x00})
		appendFeat(0x0003, 0x03, []byte{0x29, 0x00, 0x00, 0x00})
		appendFeat(0x0010, randPers, []byte{0x00, 0x00, 0x08, 0x00, 0x00, 0x01, 0x00, 0x00})
		binary.BigEndian.PutUint32(out[0:4], uint32(len(out)-4))
		return d.goodDataIn(clampAllocation(out, alloc))
	case 0x4a: // GET EVENT STATUS NOTIFICATION
		reqClasses := cdb[4]
		alloc := int(readBE16(cdb[7:9]))
		if reqClasses&0x10 == 0 {
			out := make([]byte, 4)
			out[2] = 0x80
			out[3] = 0x10
			return d.goodDataIn(clampAllocation(out, alloc))
		}
		out := make([]byte, 8)
		binary.BigEndian.PutUint16(out[0:2], 6)
		out[2] = 0x04
		out[3] = 0x10
		out[4] = d.mediaEvent
		status := uint8(0)
		if d.trayOpen {
			status |= 0x01
		}
		if d.HasDisc() {
			status |= 0x02
		}
		out[5] = status
		d.mediaEvent = 0
		return d.goodDataIn(clampAllocation(out, alloc))
	case 0xbd: // MECHANISM STATUS
		alloc := int(readBE16(cdb[8:10]))
		out := make([]byte, 8)
		if d.audioStatus == AudioPlaying {
			out[1] = 0x20
		}
		if d.trayOpen {
			out[1] |= 0x10
		}
		out[5] = 0x01
		return d.goodDataIn(clampAllocation(out, alloc))
	case 0xb9: // READ CD MSF
		start := MsfToLba(cdb[3], cdb[4], cdb[5])
		end := MsfToLba(cdb[6], cdb[7], cdb[8])
		if end < start {
			return d.checkCondition(0x05, 0x24, 0x00)
		}
		return d.handleReadCD(cdb, start, end-start)
	case 0xbe: // READ CD
		return d.handleReadCD(cdb, readBE32(cdb[2:6]), readBE24(cdb[6:9]))
	default:
		return d.checkCondition(0x05, 0x20, 0x00)
	}
}

// FinishDataOut completes a MODE SELECT(10) packet with host parameter bytes.
func (d *Device) FinishDataOut(cdb [12]byte, data []byte) CommandResult {
	if cdb[0] != 0x55 {
		return d.checkCondition(0x05, 0x20, 0x00)
	}
	if len(data) < 8 {
		return d.checkCondition(0x05, 0x1a, 0x00)
	}
	blockDescLen := int(readBE16(data[6:8]))
	off := 8 + blockDescLen
	if off > len(data) {
		return d.checkCondition(0x05, 0x26, 0x00)
	}
	for off+2 <= len(data) {
		code := data[off] & 0x3f
		pageLen := int(data[off+1])
		if off+2+pageLen > len(data) {
			return d.checkCondition(0x05, 0x26, 0x00)
		}
		if code == 0x0e && pageLen >= 14 {
			for ch := 0; ch < 4; ch++ {
				d.audioControl.OutPortSel[ch] = data[off+8+ch*2] & 0x0f
				d.audioControl.Volume[ch] = data[off+9+ch*2]
			}
			d.audioEpoch++
		}
		off += 2 + pageLen
	}
	return d.goodNone()
}
