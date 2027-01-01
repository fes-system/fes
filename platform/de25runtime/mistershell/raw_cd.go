// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"runtime"

	"github.com/fes-system/fes/platform/de25runtime/computer"
)

const (
	// RawSectorBytes is the size of one raw CD-ROM sector (2352 bytes).
	RawSectorBytes = 2352
	// RawCDMaxBytes is the maximum raw CD stream size accepted on DE25 (900 MiB).
	RawCDMaxBytes = 900 << 20
	maxCDLBA      = 100*60*75 - 151

	rawCDCacheBytes = 64 << 10
)

// CDTrack describes one track in a raw CD image header.
type CDTrack struct {
	Pregap uint32
	Start  uint32
	Data   bool
}

// CDPosition describes an extended sub-index or pre-emphasis transition in a
// raw PC Engine CD (FESPCD2) track table.
type CDPosition struct {
	Track    uint32
	Sector   uint32
	Index    uint8
	Emphasis bool
}

// RawCDBoot describes an optional fixed firmware envelope in front of a raw CD stream.
type RawCDBoot struct {
	Header       []byte
	PayloadBytes uint32
}

// RawCDFile provides random-access raw sector reads over a verified staged or
// temp-streamed CD image, keeping a small sequential read-ahead buffer.
type RawCDFile struct {
	src       io.ReaderAt
	closer    io.Closer
	rawOffset int64
	sectors   uint32
	tracks    []CDTrack
	positions []CDPosition
	boot      []byte

	cacheValid bool
	cacheOff   int64
	cacheLen   int
	cache      [rawCDCacheBytes]byte
}

// Positions returns a copy of the parsed extended CD position table.
func (f *RawCDFile) Positions() []CDPosition {
	if f == nil || len(f.positions) == 0 {
		return nil
	}
	out := make([]CDPosition, len(f.positions))
	copy(out, f.positions)
	return out
}

// Sectors returns the total number of 2352-byte sectors in the disc.
func (f *RawCDFile) Sectors() uint32 {
	if f == nil {
		return 0
	}
	return f.sectors
}

// Tracks returns a copy of the disc track table.
func (f *RawCDFile) Tracks() []CDTrack {
	if f == nil {
		return nil
	}
	out := make([]CDTrack, len(f.tracks))
	copy(out, f.tracks)
	return out
}

// Boot returns the optional expansion firmware payload preceding the disc header.
func (f *RawCDFile) Boot() []byte {
	if f == nil || len(f.boot) == 0 {
		return nil
	}
	return f.boot
}

// Close releases the underlying file handle.
func (f *RawCDFile) Close() error {
	if f == nil || f.closer == nil {
		return nil
	}
	c := f.closer
	f.closer = nil
	return c.Close()
}

// Read reads len(out) bytes from raw sector lba starting at byte offset within that sector.
func (f *RawCDFile) Read(lba uint32, out []byte, offset int) bool {
	if f == nil || f.src == nil || lba >= f.sectors || offset < 0 || offset+len(out) > RawSectorBytes {
		return false
	}
	pos := f.rawOffset + int64(lba)*RawSectorBytes + int64(offset)
	end := f.rawOffset + int64(f.sectors)*RawSectorBytes
	if pos+int64(len(out)) > end {
		return false
	}
	rem := out
	for len(rem) > 0 {
		if f.cacheValid && pos >= f.cacheOff && pos < f.cacheOff+int64(f.cacheLen) {
			in := int(pos - f.cacheOff)
			avail := f.cacheLen - in
			n := len(rem)
			if n > avail {
				n = avail
			}
			copy(rem[:n], f.cache[in:in+n])
			rem = rem[n:]
			pos += int64(n)
			continue
		}
		// Fill the read-ahead cache up to the end of the raw sector region.
		toRead := rawCDCacheBytes
		if left := end - pos; left < int64(toRead) {
			toRead = int(left)
		}
		if toRead <= 0 {
			return false
		}
		n, err := readExactAt(f.src, f.cache[:toRead], pos)
		if err != nil && n == 0 {
			return false
		}
		f.cacheValid = true
		f.cacheOff = pos
		f.cacheLen = n
		if n < len(rem) && err != nil {
			return false
		}
	}
	return true
}

func readExactAt(src io.ReaderAt, dst []byte, off int64) (int, error) {
	total := 0
	for total < len(dst) {
		n, err := src.ReadAt(dst[total:], off+int64(total))
		total += n
		if err != nil {
			if total == len(dst) && err == io.EOF {
				return total, nil
			}
			return total, err
		}
		if n == 0 {
			return total, io.ErrUnexpectedEOF
		}
	}
	return total, nil
}

// OpenRawCD validates a raw CD container (FESPSX1\0 or FESMCD1\0) with optional
// fixed boot envelope, verifies the SHA-256 digest of the raw CD payload from
// base to size, reads the embedded BIOS, and returns the opened RawCDFile.
// On error, closer is closed before returning.
func OpenRawCD(
	ctx context.Context,
	magic string,
	biosBytes int,
	src io.ReaderAt,
	closer io.Closer,
	size int64,
	expectedDigest string,
	boot *RawCDBoot,
) ([]byte, *RawCDFile, error) {
	return openRawCD(ctx, magic, biosBytes, src, closer, size, expectedDigest, boot, false)
}

func openRawCD(
	ctx context.Context,
	magic string,
	biosBytes int,
	src io.ReaderAt,
	closer io.Closer,
	size int64,
	expectedDigest string,
	boot *RawCDBoot,
	allowPositions bool,
) ([]byte, *RawCDFile, error) {
	invalid := fmt.Errorf("%w: invalid raw CD disc", computer.ErrArgument)
	fail := func(err error) ([]byte, *RawCDFile, error) {
		if closer != nil {
			_ = closer.Close()
		}
		return nil, nil, err
	}
	if ctx == nil || src == nil || len(magic) != 8 || biosBytes <= 0 || size <= 16 || size > RawCDMaxBytes {
		return fail(invalid)
	}
	var header [16]byte
	if _, err := readExactAt(src, header[:], 0); err != nil {
		return fail(invalid)
	}
	var base int64
	if !bytes.Equal(header[:8], []byte(magic)) {
		if boot == nil || len(boot.Header) == 0 || int64(len(boot.Header)) > size ||
			int64(boot.PayloadBytes) > size-int64(len(boot.Header)) {
			return fail(invalid)
		}
		prefix := make([]byte, len(boot.Header))
		if _, err := readExactAt(src, prefix, 0); err != nil || !bytes.Equal(prefix, boot.Header) {
			return fail(invalid)
		}
		base = int64(len(boot.Header)) + int64(boot.PayloadBytes)
		if base+16 > size {
			return fail(invalid)
		}
		if _, err := readExactAt(src, header[:], base); err != nil || !bytes.Equal(header[:8], []byte(magic)) {
			return fail(invalid)
		}
	}
	table := binary.LittleEndian.Uint32(header[8:12])
	var extra uint32
	count := table
	if allowPositions {
		extra = table >> 8
		count = table & 0xff
	}
	sectors := binary.LittleEndian.Uint32(header[12:16])
	if extra > 28 || count == 0 || count > 99 || sectors == 0 || sectors > maxCDLBA {
		return fail(invalid)
	}
	biosOffset := base + 16 + int64(count)*12 + int64(extra)*8
	rawOffset := biosOffset + int64(biosBytes)
	if size != rawOffset+int64(sectors)*RawSectorBytes {
		return fail(invalid)
	}
	disc := &RawCDFile{
		src:       src,
		closer:    closer,
		rawOffset: rawOffset,
		sectors:   sectors,
		tracks:    make([]CDTrack, 0, count),
	}
	if base > 0 {
		disc.boot = make([]byte, boot.PayloadBytes)
		if _, err := readExactAt(src, disc.boot, int64(len(boot.Header))); err != nil {
			return fail(invalid)
		}
	}
	var entry [12]byte
	for i := uint32(0); i < count; i++ {
		if _, err := readExactAt(src, entry[:], base+16+int64(i)*12); err != nil {
			return fail(invalid)
		}
		gap := binary.LittleEndian.Uint32(entry[0:4])
		start := binary.LittleEndian.Uint32(entry[4:8])
		mode := binary.LittleEndian.Uint32(entry[8:12])
		if gap > start || start >= sectors || mode > 1 {
			return fail(invalid)
		}
		if i == 0 && gap != 0 {
			return fail(invalid)
		}
		if i > 0 && gap <= disc.tracks[len(disc.tracks)-1].Start {
			return fail(invalid)
		}
		disc.tracks = append(disc.tracks, CDTrack{Pregap: gap, Start: start, Data: mode == 1})
	}
	if extra > 0 {
		next := uint32(0)
		var mark [8]byte
		for i := uint32(0); i < count; i++ {
			track := disc.tracks[i]
			end := sectors
			if i+1 < count {
				end = disc.tracks[i+1].Pregap
			}
			gap := track.Pregap < track.Start
			if gap {
				disc.positions = append(disc.positions, CDPosition{Track: i + 1, Sector: track.Pregap, Index: 0, Emphasis: false})
			}
			previous := uint32(1)
			lastLBA := track.Start
			emphasis := false
			for next < extra {
				if _, err := readExactAt(src, mark[:], biosOffset-int64(extra-next)*8); err != nil {
					return fail(invalid)
				}
				tag := binary.LittleEndian.Uint32(mark[0:4])
				number := (tag >> 8) & 0xff
				index := tag & 0xff
				address := binary.LittleEndian.Uint32(mark[4:8])
				if number > i+1 {
					break
				}
				if number != i+1 || (tag>>17) != 0 || index > 99 || address >= end {
					return fail(invalid)
				}
				pre := (tag & 0x10000) != 0
				if index == 1 {
					if !pre || track.Data || emphasis || previous != 1 || address != track.Start {
						return fail(invalid)
					}
					emphasis = true
					if gap {
						disc.positions[len(disc.positions)-1].Emphasis = true
					}
				} else if index != previous+1 || address <= lastLBA || pre != emphasis {
					return fail(invalid)
				}
				disc.positions = append(disc.positions, CDPosition{Track: number, Sector: address, Index: uint8(index), Emphasis: pre})
				previous = index
				lastLBA = address
				next++
			}
			if len(disc.positions) > 28 {
				return fail(invalid)
			}
		}
		if next != extra {
			return fail(invalid)
		}
	}
	// Verify SHA-256 of the raw CD payload (excluding any optional boot envelope).
	if expectedDigest != "" {
		hash := sha256.New()
		buf := make([]byte, 128<<10)
		for off := base; off < size; {
			if err := ctx.Err(); err != nil {
				return fail(err)
			}
			n := int64(len(buf))
			if size-off < n {
				n = size - off
			}
			got, err := readExactAt(src, buf[:n], off)
			if err != nil || int64(got) != n {
				return fail(invalid)
			}
			_, _ = hash.Write(buf[:got])
			off += n
			if runtime.GOOS == "tamago" {
				runtime.Gosched()
			}
		}
		if hex.EncodeToString(hash.Sum(nil)) != expectedDigest {
			return fail(fmt.Errorf("%w: raw CD digest mismatch", computer.ErrArgument))
		}
	}
	bios := make([]byte, biosBytes)
	if _, err := readExactAt(src, bios, biosOffset); err != nil {
		return fail(invalid)
	}
	return bios, disc, nil
}
