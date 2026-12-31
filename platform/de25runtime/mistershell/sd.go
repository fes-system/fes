// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"context"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
)

const (
	uioSdStatus    uint16 = 0x16 // UIO_GET_SDSTAT
	uioSectorRead  uint16 = 0x17 // UIO_SECTOR_RD: data to the core
	uioSectorWrite uint16 = 0x18 // UIO_SECTOR_WR: data from the core
	uioSdMounted   uint16 = 0x1c // UIO_SET_SDSTAT
	uioSdInfo      uint16 = 0x1d // UIO_SET_SDINFO
	sdBufferBytes         = 16384

	// SaveMaximumBytes caps a cartridge battery-RAM (.sav) image on SD slot 0.
	SaveMaximumBytes = 1 << 20
)

// SaveImage backs a cartridge's battery RAM on SD slot 0, matching MisterSaveImage
// in sources/libmister-runtime/src/native/mister_sd.cpp.
type SaveImage struct {
	image     []byte
	writes    int
	readBytes uint64
}

// NewSaveImage constructs a SaveImage seeded with a copy of initial bytes (may be empty).
func NewSaveImage(initial []byte) *SaveImage {
	var cp []byte
	if len(initial) > 0 {
		cp = make([]byte, len(initial))
		copy(cp, initial)
	}
	return &SaveImage{image: cp}
}

func (s *SaveImage) blockBytes(_ uint, coreBlock int) int { return coreBlock }
func (s *SaveImage) takesBurst(_ uint) bool               { return false }

func (s *SaveImage) readSD(slot uint, lba uint32, block int, data []byte) error {
	if slot != 0 {
		return nil
	}
	s.readBytes += uint64(len(data))
	// Bytes past the current image represent erased battery RAM (0xff).
	for i := range data {
		data[i] = 0xff
	}
	offset := uint64(lba) * uint64(block)
	if offset < uint64(len(s.image)) {
		copy(data, s.image[offset:])
	}
	return nil
}

func (s *SaveImage) writeSD(slot uint, lba uint32, block int, data []byte) error {
	if slot != 0 {
		return nil
	}
	offset := uint64(lba) * uint64(block)
	end := offset + uint64(len(data))
	if end > SaveMaximumBytes {
		return fmt.Errorf("%w: MiSTer core saves past the largest battery image (%d > %d)", computer.ErrArgument, end, SaveMaximumBytes)
	}
	if uint64(len(s.image)) < end {
		grown := make([]byte, end)
		copy(grown, s.image)
		for i := len(s.image); i < len(grown); i++ {
			grown[i] = 0xff
		}
		s.image = grown
	}
	copy(s.image[offset:], data)
	s.writes++
	return nil
}

// Image returns a copy of the current battery-RAM image bytes.
func (s *SaveImage) Image() []byte {
	out := make([]byte, len(s.image))
	copy(out, s.image)
	return out
}

// Writes returns the number of core writes committed to slot 0.
func (s *SaveImage) Writes() int { return s.writes }

// ReadBytes returns the total number of bytes read by the core from slot 0.
func (s *SaveImage) ReadBytes() uint64 { return s.readBytes }

type sdBackend interface {
	blockBytes(slot uint, coreBlock int) int
	takesBurst(slot uint) bool
	readSD(slot uint, lba uint32, block int, data []byte) error
	writeSD(slot uint, lba uint32, block int, data []byte) error
}

func ioWords(data []byte, wide bool) []uint16 {
	capWords := len(data)
	if wide {
		capWords = (len(data) + 1) / 2
	}
	words := make([]uint16, 0, capWords)
	for offset := 0; offset < len(data); {
		w := uint16(data[offset])
		offset++
		if wide && offset < len(data) {
			w |= uint16(data[offset]) << 8
			offset++
		}
		words = append(words, w)
	}
	return words
}

func (d *Driver) sdMount(ctx context.Context, slot uint, size uint64, readOnly bool, deadline time.Time) error {
	if _, err := d.exchange(ctx, targetUserIO, []uint16{
		uioSdInfo,
		uint16(size),
		uint16(size >> 16),
		uint16(size >> 32),
		uint16(size >> 48),
	}, deadline); err != nil {
		return err
	}
	flags := uint16(1 << slot)
	if readOnly {
		flags |= 0x80
	}
	_, err := d.exchange(ctx, targetUserIO, []uint16{uioSdMounted, flags}, deadline)
	return err
}

func (d *Driver) fixedBackup(ctx context.Context, wide, load bool, image []byte, deadline time.Time) error {
	if len(image) == 0 || len(image)%512 != 0 {
		return fmt.Errorf("%w: cartridge backup needs complete sectors", computer.ErrArgument)
	}
	wordsPerSector := 512
	if wide {
		wordsPerSector = 256
	}
	wantOp := uint16(2)
	if load {
		wantOp = 1
	}
	sectors := len(image) / 512
	for sector := 0; sector < sectors; sector++ {
		var status []uint16
		for {
			var err error
			status, err = d.exchange(ctx, targetUserIO, []uint16{uioSdStatus, 0, 0, 0}, deadline)
			if err != nil {
				return err
			}
			if len(status) != 4 || status[0]&0x8000 == 0 {
				return fmt.Errorf("%w: invalid cartridge backup status", ErrProtocol)
			}
			if status[0]&3 != 0 {
				break
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !d.limits.Now().Before(deadline) {
				return fmt.Errorf("%w: timeout waiting for cartridge backup sector", computer.ErrLimit)
			}
			d.limits.Yield()
		}
		if status[0]&0x3f != wantOp || int(status[2]) != sector || status[3] != 0 {
			return fmt.Errorf("%w: unexpected cartridge backup sector (stat=%#x lba=%d/%d want=%d)", ErrProtocol, status[0], status[2], status[3], sector)
		}
		words := make([]uint16, 1+wordsPerSector)
		if load {
			words[0] = uioSectorRead
		} else {
			words[0] = uioSectorWrite
		}
		base := sector * 512
		if load {
			for w := 0; w < wordsPerSector; w++ {
				off := base + w
				if wide {
					off = base + 2*w
				}
				v := uint16(image[off])
				if wide {
					v |= uint16(image[off+1]) << 8
				}
				words[w+1] = v
			}
			if err := d.exchangeNoReply(ctx, targetUserIO, words, deadline); err != nil {
				return err
			}
			continue
		}
		reply, err := d.exchange(ctx, targetUserIO, words, deadline)
		if err != nil {
			return err
		}
		if len(reply) != len(words) {
			return fmt.Errorf("%w: incomplete cartridge backup sector", ErrProtocol)
		}
		for w := 0; w < wordsPerSector; w++ {
			off := base + w
			if wide {
				off = base + 2*w
			}
			image[off] = byte(reply[w+1])
			if wide {
				image[off+1] = byte(reply[w+1] >> 8)
			}
		}
	}
	return nil
}

func (d *Driver) sdServe(ctx context.Context, wide bool, backend sdBackend, deadline time.Time) (bool, error) {
	status, err := d.exchange(ctx, targetUserIO, []uint16{uioSdStatus, 0, 0, 0}, deadline)
	if err != nil {
		return false, err
	}
	if len(status) != 4 {
		return false, fmt.Errorf("%w: short SD status reply", ErrProtocol)
	}
	c := status[0]
	op := c & 3
	if c&0x8000 == 0 || op == 0 {
		return false, nil
	}
	slot := uint((c >> 2) & 0xf)
	lba := uint32(status[2]) | (uint32(status[3]) << 16)
	coreBlock := 128 << ((c >> 6) & 7)
	block := backend.blockBytes(slot, coreBlock)
	blocks := int((c>>9)&0x3f) + 1
	maxBlocks := sdBufferBytes / block
	if blocks > maxBlocks {
		blocks = maxBlocks
	}
	if blocks <= 0 {
		return true, fmt.Errorf("%w: invalid SD block size %d", ErrProtocol, block)
	}
	ack := uint16(slot << 8)
	data := make([]byte, block*blocks)
	if op == 2 {
		wordCount := len(data)
		if wide {
			wordCount = (len(data) + 1) / 2
		}
		req := make([]uint16, 1+wordCount)
		req[0] = uioSectorWrite | ack
		received, err := d.exchange(ctx, targetUserIO, req, deadline)
		if err != nil {
			return true, err
		}
		if len(received) != len(req) {
			return true, fmt.Errorf("%w: short SD write data", ErrProtocol)
		}
		for i, w := 0, 1; i < len(data); w++ {
			data[i] = byte(received[w])
			i++
			if wide && i < len(data) {
				data[i] = byte(received[w] >> 8)
				i++
			}
		}
		return true, backend.writeSD(slot, lba, block, data)
	}
	if err := backend.readSD(slot, lba, block, data); err != nil {
		return true, err
	}
	payload := ioWords(data, wide)
	words := make([]uint16, 1+len(payload))
	words[0] = uioSectorRead | ack
	copy(words[1:], payload)
	if backend.takesBurst(slot) {
		return true, d.writeSectorBurst(ctx, words, deadline)
	}
	return true, d.exchangeNoReply(ctx, targetUserIO, words, deadline)
}
