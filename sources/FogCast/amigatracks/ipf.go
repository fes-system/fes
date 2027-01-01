package amigatracks

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"slices"
)

// The format of an IPF file is in "IPF Documentation" by Jean Louis-Guerin,
// https://www.kryoflux.com/download/ipf_documentation_v1.6.pdf. This reader is
// written from it. It does not use the Software Preservation Society's library,
// whose licence allows no commercial use.

const (
	// MaxIPFBytes bounds a file; a disk takes about one megabyte.
	MaxIPFBytes = 16 << 20

	encoderCAPS, encoderSPS = 1, 2
	platformAmiga           = 1
	platformAtariST         = 2

	densityNoise        = 1
	densityCopylock     = 3
	densityCopylockNew  = 4
	densitySpeedlock    = 6
	densitySpeedlockOld = 7

	flagForward, flagBackward, flagBits = 1, 2, 4

	elementSync, elementData, elementGap, elementRaw, elementFuzzy = 1, 2, 3, 4, 5
	gapLength, gapSample                                           = 1, 2
)

var signature = []byte("CAPS\x00\x00\x00\x0c")

// ErrUnknownComputer reports a disk of a computer that FES plays no IPF of.
var ErrUnknownComputer = errors.New("this IPF is not an Amiga or Atari ST disk")

// HeadBytes is how much of a file IsIPF needs.
const HeadBytes = 8

// IsIPF recognises a file by its first bytes.
func IsIPF(head []byte) bool { return bytes.HasPrefix(head, signature) }

type ipfTrack struct {
	cylinder, side, density, start, cells, blocks uint32
}

// FromIPF makes what a drive plays of an IPF file: the image of an Amiga disk,
// or the sectors of an Atari ST disk.
func FromIPF(file []byte) ([]byte, error) {
	platforms, tracks, err := readIPF(file)
	if err != nil {
		return nil, err
	}
	// A file that names no computer is as old as the Amiga's.
	if platforms != nil && !slices.Contains(platforms, platformAmiga) {
		if slices.Contains(platforms, platformAtariST) {
			return sectorImage(tracks)
		}
		return nil, ErrUnknownComputer
	}
	image := make([]byte, ImageBytes)
	for n, t := range tracks {
		if t == nil {
			noise := noiseTrack()
			t = &noise
		}
		if err := t.put(image[n*slotBytes : (n+1)*slotBytes]); err != nil {
			return nil, fmt.Errorf("IPF track %d.%d: %w", n/2, n%2, err)
		}
	}
	return image, nil
}

// readIPF reads the computers that an IPF file names and the tracks it has, by
// cylinder*2+side.
func readIPF(file []byte) (platforms []uint32, tracks []*track, err error) {
	if len(file) > MaxIPFBytes || !IsIPF(file) {
		return nil, nil, errors.New("not an IPF file")
	}
	var encoder uint32
	headers := map[uint32]ipfTrack{}
	tracks = make([]*track, Tracks)
	for at := 0; at < len(file); {
		if len(file)-at < 12 {
			return nil, nil, errors.New("IPF file is cut short")
		}
		kind, size := string(file[at:at+4]), int(binary.BigEndian.Uint32(file[at+4:]))
		if size < 12 || size > len(file)-at {
			return nil, nil, errors.New("IPF file is cut short")
		}
		record := file[at : at+size]
		sum := crc32.ChecksumIEEE(record[:8])
		sum = crc32.Update(sum, crc32.IEEETable, []byte{0, 0, 0, 0})
		if crc32.Update(sum, crc32.IEEETable, record[12:]) != binary.BigEndian.Uint32(record[8:]) {
			return nil, nil, fmt.Errorf("IPF file is damaged: checksum of %q at %d", kind, at)
		}
		body := record[12:]
		field := func(n int) uint32 { return binary.BigEndian.Uint32(body[4*n:]) }
		at += size
		switch kind {
		case "INFO":
			if len(body) < 84 {
				return nil, nil, errors.New("IPF INFO record is too short")
			}
			encoder = field(1)
			if field(0) != 1 || encoder != encoderCAPS && encoder != encoderSPS {
				return nil, nil, errors.New("IPF file has an unknown encoder")
			}
			for n := 12; n < 16; n++ {
				if field(n) != 0 {
					platforms = append(platforms, field(n))
				}
			}
		case "IMGE":
			if len(body) < 68 {
				return nil, nil, errors.New("IPF IMGE record is too short")
			}
			headers[field(13)] = ipfTrack{cylinder: field(0), side: field(1), density: field(2),
				start: field(6), cells: field(9), blocks: field(10)}
		case "DATA":
			if len(body) < 16 {
				return nil, nil, errors.New("IPF DATA record is too short")
			}
			length, sum, key := int(field(0)), field(2), field(3)
			if length > len(file)-at {
				return nil, nil, errors.New("IPF file is cut short")
			}
			extra := file[at : at+length]
			at += length
			if length != 0 && crc32.ChecksumIEEE(extra) != sum {
				return nil, nil, fmt.Errorf("IPF file is damaged: checksum of data %d", key)
			}
			h, ok := headers[key]
			if !ok || encoder == 0 {
				return nil, nil, fmt.Errorf("IPF data %d belongs to no track", key)
			}
			if h.side > 1 || h.cylinder >= Tracks/2 {
				continue // further than the head goes
			}
			n := h.cylinder*2 + h.side
			if tracks[n] != nil {
				return nil, nil, fmt.Errorf("IPF file has track %d.%d twice", h.cylinder, h.side)
			}
			t, err := h.render(encoder, extra)
			if err != nil {
				return nil, nil, fmt.Errorf("IPF track %d.%d: %w", h.cylinder, h.side, err)
			}
			tracks[n] = &t
		}
	}
	if len(headers) == 0 {
		return nil, nil, errors.New("IPF file has no tracks")
	}
	return platforms, tracks, nil
}

// builder writes cells one after another.
type builder struct {
	track
	last byte
}

func (b *builder) cell(v byte, noise bool, speed float32) {
	b.cells, b.noise, b.speed = append(b.cells, v), append(b.noise, noise), append(b.speed, speed)
	b.last = v
}

// bit is a data bit with its clock cell before it.
func (b *builder) bit(v byte, speed float32) {
	b.cell(1&^(b.last|v), false, speed)
	b.cell(v, false, speed)
}

func bitOf(data []byte, n int) byte { return data[n/8] >> (7 - n%8) & 1 }

// element reads the head and the size of a stream's next element. kind 0 ends
// the stream.
func element(data []byte, at int) (kind byte, size, next int, err error) {
	if at >= len(data) {
		return 0, 0, 0, errors.New("stream runs past its data")
	}
	head := data[at]
	if head == 0 {
		return 0, 0, at + 1, nil
	}
	width := int(head >> 5)
	if width > 4 || len(data)-at-1 < width {
		return 0, 0, 0, errors.New("stream element has a wrong size")
	}
	for _, v := range data[at+1 : at+1+width] {
		size = size<<8 | int(v)
	}
	return head & 31, size, at + 1 + width, nil
}

func (h ipfTrack) render(encoder uint32, extra []byte) (track, error) {
	if h.density == densityNoise || h.blocks == 0 {
		return noiseTrack(), nil
	}
	if h.cells == 0 || h.cells > maxCells || int64(len(extra)) < int64(h.blocks)*32 {
		return track{}, errTrackLength
	}
	b := &builder{}
	for n := range int(h.blocks) {
		descriptor := extra[32*n : 32*n+32]
		field := func(n int) int { return int(binary.BigEndian.Uint32(descriptor[4*n:])) }
		dataCells, gapCells, flags := field(0), field(1), field(5)
		if encoder == encoderCAPS {
			flags = 0
		}
		if dataCells+gapCells > maxCells-len(b.cells) {
			return track{}, errTrackLength
		}
		speed := h.speed(n, firstSync(extra, field(7), flags&flagBits != 0))
		start := len(b.cells)
		if err := b.data(extra, field(7), flags&flagBits != 0, start+dataCells, speed); err != nil {
			return track{}, fmt.Errorf("block %d: %w", n, err)
		}
		if len(b.cells) != start+dataCells {
			return track{}, fmt.Errorf("block %d has %d cells of %d", n, len(b.cells)-start, dataCells)
		}
		offset := 0
		if flags&(flagForward|flagBackward) != 0 {
			offset = field(2)
		}
		if err := b.gap(extra, offset, flags, byte(field(6)), gapCells, speed); err != nil {
			return track{}, fmt.Errorf("gap %d: %w", n, err)
		}
	}
	if len(b.cells) != int(h.cells) {
		return track{}, fmt.Errorf("blocks have %d cells of %d", len(b.cells), h.cells)
	}
	return b.track.rotate(int(h.start % h.cells)), nil
}

// rotate moves the first cell to position n after the index.
func (t track) rotate(n int) track {
	at := len(t.cells) - n
	return track{
		cells: append(t.cells[at:len(t.cells):len(t.cells)], t.cells[:at]...),
		noise: append(t.noise[at:len(t.noise):len(t.noise)], t.noise[:at]...),
		speed: append(t.speed[at:len(t.speed):len(t.speed)], t.speed[:at]...),
	}
}

func (b *builder) data(extra []byte, at int, bits bool, limit int, speed float32) error {
	for {
		kind, size, next, err := element(extra, at)
		if err != nil || kind == 0 {
			return err
		}
		if !bits {
			size *= 8
		}
		cells := size
		if kind == elementData || kind == elementGap || kind == elementFuzzy {
			cells *= 2
		}
		if cells > limit-len(b.cells) {
			return errors.New("more cells than the block has")
		}
		if kind == elementFuzzy {
			for range cells {
				b.cell(0, true, speed)
			}
			at = next
			continue
		}
		if (size+7)/8 > len(extra)-next {
			return errors.New("stream runs past its data")
		}
		sample := extra[next:]
		switch kind {
		case elementSync, elementRaw:
			for i := range size {
				b.cell(bitOf(sample, i), false, speed)
			}
		case elementData, elementGap:
			for i := range size {
				b.bit(bitOf(sample, i), speed)
			}
		default:
			return fmt.Errorf("unknown element %d", kind)
		}
		at = next + (size+7)/8
	}
}

// filler is one element of a gap: sample, over and over. cells is 0 when the
// element takes what the others leave.
type filler struct {
	sample []byte
	bits   int
	cells  int
}

// fillers reads a gap stream: elements of an optional length, in data bits, and
// a sample.
func fillers(extra []byte, at int) (list []filler, next int, err error) {
	cells := 0
	for {
		kind, size, after, err := element(extra, at)
		if err != nil || kind == 0 {
			return list, after, err
		}
		at = after
		switch kind {
		case gapLength:
			cells = 2 * size
		case gapSample:
			if size == 0 || (size+7)/8 > len(extra)-at {
				return nil, 0, errors.New("gap sample has a wrong size")
			}
			list = append(list, filler{extra[at:], size, cells})
			at, cells = at+(size+7)/8, 0
		default:
			return nil, 0, fmt.Errorf("unknown gap element %d", kind)
		}
	}
}

// gap fills the cells between a block and the next one. A forward list starts
// at the block, a backward list ends at the next one, and where they meet is
// where the drive that wrote the track was switched off. Both lists are in the
// order in which their elements pass the head.
func (b *builder) gap(extra []byte, at, flags int, value byte, cells int, speed float32) error {
	forward, backward := []filler{{[]byte{value}, 8, 0}}, []filler{{[]byte{value}, 8, 0}}
	var err error
	if flags&flagForward != 0 {
		if forward, at, err = fillers(extra, at); err != nil {
			return err
		}
	}
	if flags&flagBackward != 0 {
		if backward, _, err = fillers(extra, at); err != nil {
			return err
		}
	}
	switch {
	case flags&flagForward != 0 && flags&flagBackward == 0:
		backward = nil
	case flags&flagBackward != 0 && flags&flagForward == 0:
		forward = nil
	}
	share(forward, backward, cells)
	for _, f := range forward {
		b.fill(f, false, speed)
	}
	for _, f := range backward {
		b.fill(f, true, speed)
	}
	return nil
}

// share makes the lists' elements add up to cells.
func share(forward, backward []filler, cells int) {
	left, open := cells, []*filler{}
	for _, list := range [][]filler{forward, backward} {
		for i := range list {
			f := &list[i]
			if f.cells == 0 {
				open = append(open, f)
			}
			f.cells = min(f.cells, left)
			left -= f.cells
		}
	}
	if len(open) == 0 {
		// Every element has a length and there is room left: those next to
		// the splice go on.
		if len(forward) != 0 {
			open = append(open, &forward[len(forward)-1])
		}
		if len(backward) != 0 {
			open = append(open, &backward[0])
		}
	}
	for i, f := range open {
		part := left
		if rest := len(open) - i; rest > 1 {
			part = left / rest &^ 15
		}
		f.cells += part
		left -= part
	}
}

// fill writes f. At the end of a gap the sample's last bit is the last one.
func (b *builder) fill(f filler, toEnd bool, speed float32) {
	bits, phase := (f.cells+1)/2, 0
	if toEnd {
		phase = (f.bits - bits%f.bits) % f.bits
	}
	stop := len(b.cells) + f.cells
	for i := range bits {
		v := bitOf(f.sample, (phase+i)%f.bits)
		if toEnd && i == 0 && f.cells%2 != 0 {
			b.cell(v, false, speed)
			continue
		}
		b.bit(v, speed)
	}
	if len(b.cells) > stop {
		b.cells, b.noise, b.speed = b.cells[:stop], b.noise[:stop], b.speed[:stop]
		b.last = b.cells[stop-1]
	}
}

// speed is how long a block's cells last, against the rest of the track. The
// file only names the protection. The tracks of these protections have one
// block that passes faster than the others and one that passes slower, or only
// a slow one, and the protected program measures that.
func (h ipfTrack) speed(block int, sync uint16) float32 {
	switch h.density {
	case densityCopylock, densityCopylockNew:
		switch sync {
		case 0x8912, 0x6492: // the older Copylock's syncs start with 64
			return 0.95
		case 0x8914, 0x6494:
			return 1.05
		}
	case densitySpeedlock:
		switch block {
		case 1:
			return 1.1
		case 2:
			return 0.9
		}
	case densitySpeedlockOld:
		if block == 1 {
			return 1.05
		}
	}
	return 1
}

// firstSync is the first sync word in a block's stream, or 0. A block may start
// with some data before it.
func firstSync(data []byte, at int, bits bool) uint16 {
	for {
		kind, size, next, err := element(data, at)
		if err != nil || kind == 0 {
			return 0
		}
		if !bits {
			size *= 8
		}
		length := (size + 7) / 8
		if kind == elementFuzzy {
			length = 0
		}
		if length > len(data)-next {
			return 0
		}
		if kind == elementSync {
			if size < 16 {
				return 0
			}
			return binary.BigEndian.Uint16(data[next:])
		}
		at = next + length
	}
}
