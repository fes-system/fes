// Copyright 2026 FogCast contributors
// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
)

const (
	// PceCdHeader identifies cooked PC Engine CD media streams (FESPCD1\0).
	PceCdHeader = "FESPCD1\x00"
	// PceCdRawMagic identifies raw PC Engine CD media streams (FESPCD2\0).
	PceCdRawMagic = "FESPCD2\x00"
	// PceCdBiosBytes is the PC Engine CD System Card BIOS size (256 KiB).
	PceCdBiosBytes = 256 << 10
	// PceCdSectorBytes is the cooked Mode 1 sector payload size.
	PceCdSectorBytes = 2048
	// PceCdMaximumBytes is the maximum raw PC Engine CD stream size.
	PceCdMaximumBytes = RawCDMaxBytes
	// PceCdDiscOffset is the byte offset where cooked disc sectors begin.
	PceCdDiscOffset = 8 + PceCdBiosBytes

	pceCdReadRequest    uint16 = 0x34
	pceCdSendStatus     uint16 = 0x35
	pceCheckCondition   uint16 = 1
	pceReadTickMs       uint64 = 16
	pceFinalSectorWait  uint64 = 40
	pceDiscBlockBytes          = 512
	pceDiscSectorStride        = 4096
)

type pceAudioState uint8

const (
	pceAudioStopped pceAudioState = iota
	pceAudioPlaying
	pceAudioPaused
)

var pceSeekZoneEnds = [13]uint32{
	12572, 30244, 49523, 70408, 92900, 116998, 142703,
	170014, 198932, 229456, 261587, 295324, 330668,
}

func pceUnbcd(v uint32) uint32 {
	return (v>>4)*10 + (v & 15)
}

func pceBcd(v uint32) byte {
	return byte(((v / 10) << 4) | (v % 10))
}

func pceSetMSF(lba uint32, out []byte) {
	out[0] = pceBcd(lba / (60 * 75))
	out[1] = pceBcd((lba / 75) % 60)
	out[2] = pceBcd(lba % 75)
}

func pceCmdByte(words []uint16, index uint) uint8 {
	return uint8(words[1+index/2] >> ((index % 2) * 8))
}

// pceSeekTicks approximates original PC Engine CD seek time in 75 Hz ticks.
func pceSeekTicks(current, target uint32) uint32 {
	var distance uint32
	if current > target {
		distance = current - target
	} else {
		distance = target - current
	}
	if distance <= 3 {
		return 2
	}
	position := func(lba uint32) (tracks uint32, zone uint32) {
		var start uint32
		for _, end := range pceSeekZoneEnds {
			if lba <= end {
				break
			}
			tracks += (end + 1 - start) / (10 + zone)
			start = end + 1
			zone++
		}
		return tracks + (lba-start)/(10+zone), zone
	}
	from, _ := position(current)
	to, targetZone := position(target)
	var tracks uint32
	if from > to {
		tracks = from - to
	} else {
		tracks = to - from
	}
	rotationTicks := 10 + targetZone
	switch {
	case distance < 7:
		return (9*5 + rotationTicks*3) / 4
	case tracks <= 80:
		return (17*5 + rotationTicks*3) / 4
	case tracks <= 160:
		return (22*5 + rotationTicks*3) / 4
	case tracks <= 644:
		return (22*5+rotationTicks*3)/4 + (tracks-161)/64
	default:
		return (36*5+rotationTicks*2)/4 + (tracks-644)/156
	}
}

// HasPceCdHeader reports whether media starts with the FESPCD1 header.
func HasPceCdHeader(media []byte) bool {
	return len(media) >= len(PceCdHeader) && bytes.Equal(media[:len(PceCdHeader)], []byte(PceCdHeader))
}

// IsPceCdMedia reports whether media is a valid cooked FESPCD1 stream.
func IsPceCdMedia(media []byte) bool {
	return HasPceCdHeader(media) && len(media) > PceCdDiscOffset &&
		(len(media)-PceCdDiscOffset)%PceCdSectorBytes == 0
}

// PceCd implements the PC Engine CD SCSI drive responder over a MiSTer shell
// driver's GP SPI channel (matching MisterPceCd in libmister-runtime).
type PceCd struct {
	sectors uint32
	tracks  []CDTrack
	raw     *RawCDFile
	iso     io.ReaderAt
	isoClos io.Closer
	isoOff  int64
	isoSize uint64
	disc    []byte

	lba            uint32
	remaining      uint32
	readStart      uint32
	audio          pceAudioState
	audioMode      uint32
	audioStart     uint32
	audioEnd       uint32
	nextAudioTick  uint64 // 1/75 ms units
	audioPrime     bool
	audioInterrupt bool
	nextSector     uint64
	readyForSector bool
	statusDue      bool
	request        uint8
	senseKey       uint8
	senseCode      uint8
}

// NewPceCd constructs a cooked FESPCD1 PC Engine CD responder.
func NewPceCd(media []byte) (*PceCd, error) {
	if !IsPceCdMedia(media) {
		return nil, fmt.Errorf("%w: invalid FESPCD1 media stream", computer.ErrArgument)
	}
	disc := make([]byte, len(media)-PceCdDiscOffset)
	copy(disc, media[PceCdDiscOffset:])
	return &PceCd{
		sectors: uint32(len(disc) / PceCdSectorBytes),
		tracks:  []CDTrack{{Pregap: 0, Start: 0, Data: true}},
		disc:    disc,
	}, nil
}

// OpenPceCdRaw opens a raw FESPCD2 PC Engine CD stream, returning the FESPCD1
// header + 256 KiB System Card BIOS payload and the initialized responder.
func OpenPceCdRaw(
	ctx context.Context,
	src io.ReaderAt,
	closer io.Closer,
	size int64,
	digest string,
) ([]byte, *PceCd, error) {
	firmware, raw, err := openRawCD(ctx, PceCdRawMagic, PceCdBiosBytes, src, closer, size, digest, nil, true)
	if err != nil {
		return nil, nil, err
	}
	bios := make([]byte, 0, len(PceCdHeader)+len(firmware))
	bios = append(bios, PceCdHeader...)
	bios = append(bios, firmware...)
	return bios, &PceCd{
		sectors: raw.Sectors(),
		tracks:  raw.Tracks(),
		raw:     raw,
	}, nil
}

// OpenPceCdIso opens a plain ISO image wrapped behind a FESBOOT1 System Card
// envelope (matching FogCast's readPceISO stream format for library ISOs).
func OpenPceCdIso(
	ctx context.Context,
	src io.ReaderAt,
	closer io.Closer,
	size int64,
	digest string,
) ([]byte, *PceCd, error) {
	if ctx == nil || src == nil || size <= 0 || size > PceCdMaximumBytes {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, fmt.Errorf("%w: invalid PC Engine ISO launch stream", computer.ErrArgument)
	}
	var hdr [16]byte
	if _, err := readExactAt(src, hdr[:], 0); err != nil {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, fmt.Errorf("%w: PC Engine ISO header read failed", computer.ErrArgument)
	}
	if string(hdr[:8]) != "FESBOOT1" {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, fmt.Errorf("%w: PC Engine ISO requires FESBOOT1 System Card envelope", computer.ErrArgument)
	}
	count := uint32(hdr[8]) | uint32(hdr[9])<<8 | uint32(hdr[10])<<16 | uint32(hdr[11])<<24
	if count != 1 {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, fmt.Errorf("%w: PC Engine ISO expects one System Card ROM", computer.ErrArgument)
	}
	off := int64(12)
	var entry [8]byte
	if _, err := readExactAt(src, entry[:], off); err != nil {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, fmt.Errorf("%w: PC Engine ISO boot entry read failed", computer.ErrArgument)
	}
	slot := uint32(entry[0]) | uint32(entry[1])<<8 | uint32(entry[2])<<16 | uint32(entry[3])<<24
	biosLen := int64(uint32(entry[4]) | uint32(entry[5])<<8 | uint32(entry[6])<<16 | uint32(entry[7])<<24)
	off += 8
	if slot != 0 || biosLen != PceCdBiosBytes || off+biosLen >= size {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, fmt.Errorf("%w: invalid PC Engine ISO System Card entry", computer.ErrArgument)
	}
	bios := make([]byte, biosLen)
	if _, err := readExactAt(src, bios, off); err != nil {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, fmt.Errorf("%w: PC Engine ISO System Card read failed", computer.ErrArgument)
	}
	isoOff := off + biosLen
	isoSize := size - isoOff
	if isoSize <= 0 || isoSize%PceCdSectorBytes != 0 {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, fmt.Errorf("%w: PC Engine ISO payload must be a multiple of 2048 bytes", computer.ErrArgument)
	}
	if digest != "" {
		h := sha256.New()
		buf := make([]byte, 64<<10)
		for at := int64(0); at < isoSize; {
			if err := ctx.Err(); err != nil {
				if closer != nil {
					_ = closer.Close()
				}
				return nil, nil, err
			}
			n := int64(len(buf))
			if isoSize-at < n {
				n = isoSize - at
			}
			if _, err := readExactAt(src, buf[:n], isoOff+at); err != nil {
				if closer != nil {
					_ = closer.Close()
				}
				return nil, nil, fmt.Errorf("%w: PC Engine ISO read failed", computer.ErrArgument)
			}
			_, _ = h.Write(buf[:n])
			at += n
		}
		if hex.EncodeToString(h.Sum(nil)) != digest {
			if closer != nil {
				_ = closer.Close()
			}
			return nil, nil, fmt.Errorf("%w: PC Engine ISO digest mismatch", computer.ErrArgument)
		}
	}
	return bios, &PceCd{
		sectors: uint32(isoSize / PceCdSectorBytes),
		iso:     src,
		isoClos: closer,
		isoOff:  isoOff,
		isoSize: uint64(isoSize),
	}, nil
}

// Size returns the SD-mapped byte length matching MisterPceDisc::size():
// isoSize for plain ISOs, or 512 + sectors*4096 for raw FESPCD2 discs.
func (p *PceCd) Size() uint64 {
	if p == nil {
		return 0
	}
	if p.iso != nil {
		return p.isoSize
	}
	if p.raw != nil {
		return pceDiscBlockBytes + uint64(p.sectors)*pceDiscSectorStride
	}
	return uint64(p.sectors) * PceCdSectorBytes
}

func (p *PceCd) blockBytes(_ uint, coreBlock int) int { return coreBlock }
func (p *PceCd) takesBurst(slot uint) bool            { return slot == 0 }

func (p *PceCd) writeSD(uint, uint32, int, []byte) error {
	return fmt.Errorf("%w: PC Engine CD drive is read-only", ErrProtocol)
}

// readSD serves the DE25 RTL PC Engine CD SD bridge matching MisterPceDisc::ReadSd.
func (p *PceCd) readSD(slot uint, lba uint32, block int, data []byte) error {
	size := p.Size()
	offset := uint64(lba) * pceDiscBlockBytes
	if slot != 0 || block != pceDiscBlockBytes || len(data) == 0 || len(data)%pceDiscBlockBytes != 0 ||
		offset >= size || uint64(len(data)) > size-offset {
		return fmt.Errorf("%w: invalid PC Engine CD block request", ErrProtocol)
	}
	if p.iso != nil {
		_, err := readExactAt(p.iso, data, p.isoOff+int64(offset))
		return err
	}
	for i := range data {
		data[i] = 0
	}
	if p.raw == nil {
		// Cooked in-memory FESPCD1 disc fallback for unit tests.
		if int(offset) >= len(p.disc) {
			return fmt.Errorf("%w: PC Engine CD block out of range", ErrProtocol)
		}
		n := len(p.disc) - int(offset)
		if n > len(data) {
			n = len(data)
		}
		copy(data, p.disc[offset:int(offset)+n])
		return nil
	}
	putWord := func(idx int, v uint32) {
		data[4*idx] = byte(v)
		data[4*idx+1] = byte(v >> 8)
		data[4*idx+2] = byte(v >> 16)
		data[4*idx+3] = byte(v >> 24)
	}
	if lba == 0 {
		if len(data) != pceDiscBlockBytes {
			return fmt.Errorf("%w: invalid PC Engine CD TOC request", ErrProtocol)
		}
		putWord(0, uint32(len(p.tracks))<<24|p.sectors)
		positions := p.raw.Positions()
		next := 0
		for i, tr := range p.tracks {
			first := next
			for next < len(positions) && positions[next].Track == uint32(i+1) {
				pt := positions[next]
				pw := pt.Sector | uint32(pt.Index)<<24
				if pt.Emphasis {
					pw |= 0x80000000
				}
				putWord(100+next, pw)
				next++
			}
			w := tr.Start | uint32(next-first)<<24
			if tr.Data {
				w |= 0x80000000
			}
			putWord(i+1, w)
		}
		return nil
	}
	sector := uint32((offset - pceDiscBlockBytes) / pceDiscSectorStride)
	at := int((offset - pceDiscBlockBytes) % pceDiscSectorStride)
	if len(data) > pceDiscSectorStride-at {
		return fmt.Errorf("%w: PC Engine CD read crosses sector stride", ErrProtocol)
	}
	idx := sort.Search(len(p.tracks), func(i int) bool { return sector < p.tracks[i].Pregap }) - 1
	if idx < 0 {
		return nil
	}
	tr := p.tracks[idx]
	bytes := RawSectorBytes
	srcOff := at
	if tr.Data {
		bytes = PceCdSectorBytes
		srcOff += 16
	}
	if sector < tr.Start || at >= bytes {
		return nil
	}
	n := bytes - at
	if n > len(data) {
		n = len(data)
	}
	if !p.raw.Read(sector, data[:n], srcOff) {
		return fmt.Errorf("%w: PC Engine CD sector read failed", ErrProtocol)
	}
	return nil
}

// Close releases any underlying raw CD or ISO file handle.
func (p *PceCd) Close() error {
	if p == nil {
		return nil
	}
	var err error
	if p.raw != nil {
		err = p.raw.Close()
	}
	if p.isoClos != nil {
		if cerr := p.isoClos.Close(); err == nil {
			err = cerr
		}
		p.isoClos = nil
	}
	return err
}

func (p *PceCd) trackIndex(lba uint32) int {
	idx := sort.Search(len(p.tracks), func(i int) bool {
		return lba < p.tracks[i].Pregap
	})
	if idx == 0 {
		return 0
	}
	return idx - 1
}

func (p *PceCd) dataRange(lba uint32, count uint32) bool {
	if lba >= p.sectors || count > p.sectors-lba {
		return false
	}
	first := p.trackIndex(lba)
	last := p.trackIndex(lba + count - 1)
	for i := first; i <= last; i++ {
		if !p.tracks[i].Data {
			return false
		}
	}
	return true
}

func (p *PceCd) readSector(lba uint32, audio bool, out []byte) bool {
	if lba >= p.sectors || p.tracks[p.trackIndex(lba)].Data == audio {
		return false
	}
	if p.raw != nil {
		if audio {
			return p.raw.Read(lba, out[:RawSectorBytes], 0)
		}
		return p.raw.Read(lba, out[:PceCdSectorBytes], 16)
	}
	off := int(lba) * PceCdSectorBytes
	copy(out[:PceCdSectorBytes], p.disc[off:off+PceCdSectorBytes])
	return true
}

func (p *PceCd) audioAddress(words []uint16) (uint32, bool) {
	a := uint32(pceCmdByte(words, 2))
	b := uint32(pceCmdByte(words, 3))
	c := uint32(pceCmdByte(words, 4))
	d := uint32(pceCmdByte(words, 5))
	switch pceCmdByte(words, 9) & 0xc0 {
	case 0:
		return (b << 16) | (c << 8) | d, true
	case 0x40:
		frames := (pceUnbcd(a)*60+pceUnbcd(b))*75 + pceUnbcd(c)
		if frames >= 150 {
			return frames - 150, true
		}
		return 0, true
	case 0x80:
		track := pceUnbcd(a)
		if track < 1 {
			track = 1
		}
		if int(track) <= len(p.tracks) {
			return p.tracks[track-1].Start, true
		}
		return p.sectors, true
	default:
		return 0, false
	}
}

func (p *PceCd) reset() {
	p.lba = 0
	p.remaining = 0
	p.senseKey = 0
	p.senseCode = 0
	p.nextSector = 0
	p.audio = pceAudioStopped
	p.audioInterrupt = false
	p.readyForSector = false
	p.statusDue = false
}

func (p *PceCd) sendStatus(ctx context.Context, d *Driver, value uint16, requestData bool, deadline time.Time) error {
	var rd uint16
	if requestData {
		rd = 1
	}
	_, err := d.exchange(ctx, targetUserIO, []uint16{pceCdSendStatus, value, rd}, deadline)
	return err
}

func (p *PceCd) reportSense(ctx context.Context, d *Driver, key, code byte, deadline time.Time) error {
	p.remaining = 0
	p.statusDue = false
	p.readyForSector = false
	p.senseKey = key
	p.senseCode = code
	return p.sendStatus(ctx, d, pceCheckCondition, false, deadline)
}

func (p *PceCd) sendData(ctx context.Context, d *Driver, data []byte, index uint16, deadline time.Time) error {
	flag := uint16(len(data))
	if index == 2 {
		flag |= 0x8000
	}
	words := make([]uint16, 2, 2+(len(data)+1)/2)
	words[0] = 0x54
	words[1] = flag
	for off := 0; off < len(data); off += 2 {
		w := uint16(data[off])
		if off+1 < len(data) {
			w |= uint16(data[off+1]) << 8
		}
		words = append(words, w)
	}
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x55, index}, deadline); err != nil {
		return err
	}
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x53, 0xff}, deadline); err != nil {
		return err
	}
	var err error
	if len(data) >= PceCdSectorBytes {
		err = d.exchangeNoReply(ctx, targetFileIO, words, deadline)
	} else {
		_, err = d.exchange(ctx, targetFileIO, words, deadline)
	}
	_, endErr := d.exchange(ctx, targetFileIO, []uint16{0x53, 0}, deadline)
	if err != nil {
		return err
	}
	return endErr
}

func (p *PceCd) sendSubcode(ctx context.Context, d *Driver, deadline time.Time) error {
	track := p.trackIndex(p.lba)
	info := p.tracks[track]
	pregap := p.lba < info.Start
	var q [12]byte
	q[0] = 1
	q[1] = pceBcd(uint32(track + 1))
	if pregap {
		q[2] = 0
		pceSetMSF(info.Start-p.lba, q[3:6])
	} else {
		q[2] = 1
		pceSetMSF(p.lba-info.Start, q[3:6])
	}
	pceSetMSF(p.lba+150, q[7:10])
	var crc uint16
	for i := 0; i < 10; i++ {
		crc ^= uint16(q[i]) << 8
		for bit := 0; bit < 8; bit++ {
			if crc&0x8000 != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	q[10] = byte(^(crc >> 8))
	q[11] = byte(^crc)
	var symbols [98]byte
	symbols[1] = 0x80
	for i := 0; i < 96; i++ {
		symbols[i+2] = ((q[i/8] >> uint(7-i%8)) & 1) << 6
	}
	return p.sendData(ctx, d, symbols[:], 4, deadline)
}

func (p *PceCd) pollAudio(ctx context.Context, d *Driver, nowMs uint64, deadline time.Time) error {
	if p.audio != pceAudioPlaying || nowMs*75 < p.nextAudioTick {
		return nil
	}
	if p.lba >= p.audioEnd || p.lba >= p.sectors || p.tracks[p.trackIndex(p.lba)].Data {
		if p.audioMode == 1 && p.audioStart < p.audioEnd && !p.tracks[p.trackIndex(p.audioStart)].Data {
			p.lba = p.audioStart
		} else {
			p.audio = pceAudioStopped
			if p.audioInterrupt {
				p.audioInterrupt = false
				return p.sendStatus(ctx, d, 0, false, deadline)
			}
			return nil
		}
	}
	var sector [RawSectorBytes]byte
	count := 1
	if p.audioPrime {
		count = 2
	}
	for i := 0; i < count; i++ {
		if p.lba >= p.audioEnd || p.lba >= p.sectors || p.tracks[p.trackIndex(p.lba)].Data {
			break
		}
		if !p.readSector(p.lba, true, sector[:]) {
			return fmt.Errorf("%w: could not read CD audio sector", ErrProtocol)
		}
		if err := p.sendData(ctx, d, sector[:], 3, deadline); err != nil {
			return err
		}
		if err := p.sendSubcode(ctx, d, deadline); err != nil {
			return err
		}
		p.lba++
	}
	p.audioPrime = false
	p.nextAudioTick += 1000
	return nil
}

func (p *PceCd) command(ctx context.Context, d *Driver, words []uint16, nowMs uint64, deadline time.Time) error {
	op := byte(words[1])
	arg := byte(words[1] >> 8)
	track := byte(words[2])
	var response [18]byte
	var length int
	switch op {
	case 0x00: // TEST UNIT READY
	case 0x03: // REQUEST SENSE
		response[0] = 0x70
		response[2] = p.senseKey
		response[7] = 0x0a
		response[12] = p.senseCode
		p.senseKey = 0
		p.senseCode = 0
		length = len(response)
	case 0x08: // READ(6)
		address := uint32(arg&0x1f)<<16 | uint32(track)<<8 | uint32(words[2]>>8)
		count := uint32(words[3] & 0xff)
		if count == 0 {
			count = 256
		}
		p.audio = pceAudioStopped
		p.audioInterrupt = false
		if !p.dataRange(address, count) {
			return p.reportSense(ctx, d, 5, 0x21, deadline)
		}
		var seek uint32
		if p.raw != nil && words[7]&0x8000 == 0 {
			seek = pceSeekTicks(p.lba, address)
		}
		p.lba = address
		p.readStart = address
		p.remaining = count
		p.nextSector = nowMs + pceReadTickMs + uint64(seek)*1000/75
		p.readyForSector = true
		p.statusDue = false
		return nil
	case 0x15: // MODE SELECT(6)
		return p.sendStatus(ctx, d, 0, words[3]&0xff != 0, deadline)
	case 0xd8: // SET AUDIO PLAY START
		address, ok := p.audioAddress(words)
		if !ok || address >= p.sectors {
			return p.reportSense(ctx, d, 5, 0x21, deadline)
		}
		var seek uint64
		if p.raw != nil && words[7]&0x8000 == 0 {
			t := pceSeekTicks(p.lba, address)
			if t < 16 {
				t = 16
			}
			seek = uint64(t)
		}
		p.lba = address
		p.audioStart = address
		p.audioEnd = p.sectors
		p.audioMode = uint32(arg & 3)
		if p.audioMode != 0 {
			p.audio = pceAudioPlaying
		} else {
			p.audio = pceAudioPaused
		}
		p.audioPrime = true
		p.audioInterrupt = false
		p.nextAudioTick = nowMs*75 + (seek+1)*1000
	case 0xd9: // SET AUDIO PLAY END
		address, ok := p.audioAddress(words)
		if !ok || address > p.sectors {
			return p.reportSense(ctx, d, 5, 0x21, deadline)
		}
		p.audioEnd = address
		p.audioMode = uint32(arg & 3)
		if p.audio != pceAudioPlaying {
			if next := nowMs*75 + 1000; next > p.nextAudioTick {
				p.nextAudioTick = next
			}
		}
		if p.audioMode != 0 {
			p.audio = pceAudioPlaying
		} else {
			p.audio = pceAudioStopped
		}
		p.audioInterrupt = p.audioMode == 2
		if p.audioInterrupt {
			return nil
		}
	case 0xda: // PAUSE AUDIO
		p.audio = pceAudioPaused
		p.audioInterrupt = false
	case 0xdd: // READ SUBCHANNEL Q
		idx := p.trackIndex(p.lba)
		info := p.tracks[idx]
		pregap := p.lba < info.Start
		switch p.audio {
		case pceAudioPlaying:
			response[0] = 0
		case pceAudioPaused:
			response[0] = 2
		default:
			response[0] = 3
		}
		if info.Data {
			response[1] = 0x41
		} else {
			response[1] = 0x01
		}
		response[2] = pceBcd(uint32(idx + 1))
		if pregap {
			response[3] = 0
			pceSetMSF(info.Start-p.lba, response[4:7])
		} else {
			response[3] = 1
			pceSetMSF(p.lba-info.Start, response[4:7])
		}
		pceSetMSF(p.lba+150, response[7:10])
		length = 10
	case 0xde: // READ DIRECTORY INFORMATION
		switch arg {
		case 0:
			response[0] = 1
			response[1] = pceBcd(uint32(len(p.tracks)))
		case 1:
			pceSetMSF(p.sectors+150, response[0:3])
		case 2:
			number := pceUnbcd(uint32(track))
			if number == 0 || int(number) > len(p.tracks) {
				return p.reportSense(ctx, d, 5, 0x22, deadline)
			}
			info := p.tracks[number-1]
			pceSetMSF(info.Start+150, response[0:3])
			if info.Data {
				response[3] = 4
			}
		default:
			return p.reportSense(ctx, d, 5, 0x22, deadline)
		}
		length = 4
	default:
		return p.reportSense(ctx, d, 5, 0x20, deadline)
	}
	if length > 0 {
		if err := p.sendData(ctx, d, response[:length], 2, deadline); err != nil {
			return err
		}
	}
	return p.sendStatus(ctx, d, 0, false, deadline)
}

// Poll services one PC Engine CD request poll cycle using driver d's GP SPI
// channel. Caller must serialize access with d.mu (or own d for the call).
func (p *PceCd) Poll(ctx context.Context, d *Driver, nowMs uint64, deadline time.Time) error {
	if p == nil || d == nil || ctx == nil {
		return computer.ErrArgument
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return p.pollLocked(ctx, d, nowMs, deadline)
}

// pollLocked expects d.mu to be held by the caller.
func (p *PceCd) pollLocked(ctx context.Context, d *Driver, nowMs uint64, deadline time.Time) error {
	response, err := d.exchange(ctx, targetUserIO, []uint16{pceCdReadRequest, 0, 0, 0, 0, 0, 0, 0}, deadline)
	if err != nil {
		return err
	}
	if len(response) != 8 {
		return fmt.Errorf("%w: incomplete PC Engine CD request", ErrProtocol)
	}
	req := byte(response[0])
	if req != p.request {
		p.request = req
		switch byte(response[7]) {
		case 0:
			err = p.command(ctx, d, response, nowMs, deadline)
		case 1:
			err = p.sendStatus(ctx, d, 0, false, deadline)
		case 2:
			p.readyForSector = true
		default:
			p.reset()
		}
	}
	if err != nil {
		return err
	}
	if p.remaining == 0 && !p.statusDue {
		return p.pollAudio(ctx, d, nowMs, deadline)
	}
	if nowMs < p.nextSector {
		return nil
	}
	if p.statusDue {
		drained := p.readyForSector
		if !drained && (p.raw == nil || nowMs < p.nextSector+pceFinalSectorWait) {
			return nil
		}
		p.statusDue = false
		p.readyForSector = false
		return p.sendStatus(ctx, d, 0, false, deadline)
	}
	queueFinal := p.raw != nil && p.remaining == 1 && nowMs >= p.nextSector+pceFinalSectorWait
	if !p.readyForSector && !queueFinal {
		return nil
	}
	sectors := uint32(1)
	if p.raw == nil && p.remaining > 1 {
		sectors = 2
	}
	var data [2 * PceCdSectorBytes]byte
	for i := uint32(0); i < sectors; i++ {
		if !p.readSector(p.lba+i, false, data[int(i)*PceCdSectorBytes:int(i+1)*PceCdSectorBytes]) {
			return p.reportSense(ctx, d, 3, 0x11, deadline)
		}
	}
	if err := p.sendData(ctx, d, data[:int(sectors)*PceCdSectorBytes], 2, deadline); err != nil {
		return err
	}
	p.lba += sectors
	p.remaining -= sectors
	p.readyForSector = false
	p.statusDue = p.remaining == 0
	p.nextSector = nowMs + pceReadTickMs
	return nil
}
