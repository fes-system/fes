// SPDX-License-Identifier: GPL-3.0-or-later

// Package atapicd implements the secondary-IDE ATAPI CD-ROM (unit 3) MMC-1
// device and HPS DDR window transport for DE25-Nano standard computer cores.
package atapicd

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	SectorBytes    = int(generated.FesPc386AtapiCdSectorBytes)
	RawSectorBytes = int(generated.FesPc386AtapiCdRawSectorBytes)
)

// BackingImage provides random-access reads over an immutable CD-ROM track file.
type BackingImage interface {
	io.ReaderAt
	Size() int64
	Close() error
}

// BytesImage wraps an in-memory byte slice as a read-only BackingImage.
type BytesImage struct {
	Data []byte
}

func (b BytesImage) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off > int64(len(b.Data)) {
		return 0, io.EOF
	}
	n := copy(p, b.Data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (b BytesImage) Size() int64 { return int64(len(b.Data)) }

func (b BytesImage) Close() error { return nil }

type readerAtImage struct {
	r      io.ReaderAt
	size   int64
	closer io.Closer
}

// NewReaderAtImage adapts an io.ReaderAt with explicit size and optional closer to BackingImage.
func NewReaderAtImage(r io.ReaderAt, size int64, closer io.Closer) BackingImage {
	return &readerAtImage{r: r, size: size, closer: closer}
}

func (img *readerAtImage) ReadAt(p []byte, off int64) (int, error) {
	return img.r.ReadAt(p, off)
}

func (img *readerAtImage) Size() int64 { return img.size }

func (img *readerAtImage) Close() error {
	if img.closer == nil {
		return nil
	}
	return img.closer.Close()
}

// Track describes one CD-ROM session track mapped to a BackingImage index.
type Track struct {
	Number     uint8
	Control    uint8 // Data track (0x14); Audio track (0x10).
	SectorSize uint16
	UserOffset uint16
	StartLBA   uint32
	EndLBA     uint32
	PregapLBA  uint32
	FileIndex  int
	FileOffset uint64
	IsAudio    bool
}

// Disc serves user (2048-byte) and raw (2352-byte) sector reads from ISO or
// multi-track CUE/BIN backing sources.
type Disc struct {
	files        []BackingImage
	tracks       []Track
	totalSectors uint32
}

// LbaToMsf converts a 0-based LBA to 24-bit MSF with the standard 150-frame (2s) offset.
func LbaToMsf(lba uint32) (m, s, f uint8) {
	absFrames := lba + 150
	m = uint8(absFrames / (75 * 60))
	s = uint8((absFrames / 75) % 60)
	f = uint8(absFrames % 75)
	return m, s, f
}

// MsfToLba converts an MSF address to a 0-based LBA.
func MsfToLba(m, s, f uint8) uint32 {
	frames := (uint32(m)*60+uint32(s))*75 + uint32(f)
	if frames >= 150 {
		return frames - 150
	}
	return 0
}

func toBCD(v uint8) uint8 {
	return ((v / 10) << 4) | (v % 10)
}

// FromISOImage creates a single data-track ISO-9660 Disc from a random-access BackingImage.
func FromISOImage(img BackingImage) (*Disc, error) {
	if img == nil {
		return nil, errors.New("atapicd: backing image is required")
	}
	size := img.Size()
	if size <= 0 || size > int64(generated.FesComputerAtapiCdMaxBytes) || size%int64(SectorBytes) != 0 {
		return nil, errors.New("atapicd: ISO size must be 2048-byte aligned within 900 MiB")
	}
	sectors := uint32(size / int64(SectorBytes))
	return &Disc{
		files: []BackingImage{img},
		tracks: []Track{{
			Number:     1,
			Control:    0x14,
			SectorSize: uint16(SectorBytes),
			UserOffset: 0,
			StartLBA:   0,
			EndLBA:     sectors,
			PregapLBA:  0,
			FileIndex:  0,
			FileOffset: 0,
			IsAudio:    false,
		}},
		totalSectors: sectors,
	}, nil
}

// FromImage creates a Disc from a staged CD image: the FESCD01 container that
// FogCast makes of a CUE sheet and its files, or else a plain ISO.
func FromImage(img BackingImage) (*Disc, error) {
	if img == nil {
		return nil, errors.New("atapicd: backing image is required")
	}
	var magic [len(protocol.FesCdMagic)]byte
	if img.Size() >= int64(len(magic)) {
		if err := readFull(img, magic[:]); err != nil {
			return nil, err
		}
	}
	if string(magic[:]) == protocol.FesCdMagic {
		return fromFesCdImage(img)
	}
	return FromISOImage(img)
}

func readFull(img BackingImage, dst []byte) error {
	if _, err := io.ReadFull(io.NewSectionReader(img, 0, int64(len(dst))), dst); err != nil {
		return fmt.Errorf("atapicd: read CD image header: %w", err)
	}
	return nil
}

func fromFesCdImage(img BackingImage) (*Disc, error) {
	size := img.Size()
	if size <= protocol.FesCdHeaderBytes {
		return nil, errors.New("atapicd: truncated FESCD01 image")
	}
	hdr := make([]byte, protocol.FesCdHeaderBytes)
	if err := readFull(img, hdr); err != nil {
		return nil, err
	}
	if err := protocol.ValidateFesCdHeader(hdr, size); err != nil {
		return nil, fmt.Errorf("atapicd: %w", err)
	}
	le := binary.LittleEndian
	tracks := make([]Track, le.Uint32(hdr[12:16]))
	for i := range tracks {
		e := hdr[32+i*protocol.FesCdTrackBytes:]
		tracks[i] = Track{
			Number:     e[0],
			Control:    e[1],
			IsAudio:    e[2]&0x01 != 0,
			SectorSize: le.Uint16(e[4:6]),
			UserOffset: le.Uint16(e[6:8]),
			PregapLBA:  le.Uint32(e[8:12]),
			StartLBA:   le.Uint32(e[12:16]),
			EndLBA:     le.Uint32(e[16:20]),
			FileOffset: le.Uint64(e[24:32]),
		}
	}
	return &Disc{
		files:        []BackingImage{img},
		tracks:       tracks,
		totalSectors: le.Uint32(hdr[16:20]),
	}, nil
}

// FromBytes creates a Disc backed by an in-memory CD image.
func FromBytes(image []byte) (*Disc, error) {
	return FromImage(BytesImage{Data: image})
}

func (d *Disc) TotalSectors() uint32 {
	if d == nil {
		return 0
	}
	return d.totalSectors
}

func (d *Disc) Tracks() []Track {
	if d == nil {
		return nil
	}
	return d.tracks
}

func (d *Disc) FindTrack(lba uint32) *Track {
	if d == nil {
		return nil
	}
	for i := range d.tracks {
		tr := &d.tracks[i]
		if lba >= tr.PregapLBA && lba < tr.EndLBA {
			return tr
		}
	}
	return nil
}

func (d *Disc) readBacking(fileIndex int, offset uint64, dst []byte) bool {
	if fileIndex < 0 || fileIndex >= len(d.files) {
		return false
	}
	bf := d.files[fileIndex]
	if bf == nil {
		return false
	}
	sz := bf.Size()
	if sz < 0 || offset > uint64(sz) || uint64(len(dst)) > uint64(sz)-offset {
		return false
	}
	done := 0
	for done < len(dst) {
		n, err := bf.ReadAt(dst[done:], int64(offset)+int64(done))
		done += n
		if err != nil {
			if errors.Is(err, io.EOF) && done == len(dst) {
				break
			}
			return false
		}
		if n == 0 {
			return false
		}
	}
	return done == len(dst)
}

// ReadUser2048 reads 2048 user data bytes for a non-audio track sector.
func (d *Disc) ReadUser2048(lba uint32, out []byte) bool {
	if d == nil || len(out) != SectorBytes || lba >= d.totalSectors {
		return false
	}
	tr := d.FindTrack(lba)
	if tr == nil || tr.IsAudio || lba < tr.StartLBA {
		return false
	}
	byteOff := tr.FileOffset + uint64(lba-tr.StartLBA)*uint64(tr.SectorSize) + uint64(tr.UserOffset)
	return d.readBacking(tr.FileIndex, byteOff, out)
}

// ReadRaw2352 reads a raw 2352-byte sector, synthesizing a Mode-1 header around
// cooked 2048-byte ISO tracks.
func (d *Disc) ReadRaw2352(lba uint32, out []byte) bool {
	if d == nil || len(out) != RawSectorBytes || lba >= d.totalSectors {
		return false
	}
	tr := d.FindTrack(lba)
	if tr == nil {
		return false
	}
	if lba < tr.StartLBA {
		clear(out)
		return true
	}
	if int(tr.SectorSize) == RawSectorBytes {
		byteOff := tr.FileOffset + uint64(lba-tr.StartLBA)*uint64(RawSectorBytes)
		return d.readBacking(tr.FileIndex, byteOff, out)
	}
	clear(out)
	out[0] = 0x00
	for i := 1; i <= 10; i++ {
		out[i] = 0xff
	}
	out[11] = 0x00
	m, s, f := LbaToMsf(lba)
	out[12] = toBCD(m)
	out[13] = toBCD(s)
	out[14] = toBCD(f)
	out[15] = 0x01
	return d.ReadUser2048(lba, out[16:16+SectorBytes])
}

// Close closes any underlying BackingImage handles held by the Disc.
func (d *Disc) Close() error {
	if d == nil {
		return nil
	}
	var err error
	for _, bf := range d.files {
		if bf != nil {
			err = errors.Join(err, bf.Close())
		}
	}
	d.files = nil
	return err
}
