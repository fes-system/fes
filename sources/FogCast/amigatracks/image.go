// Package amigatracks makes the image of an Amiga or Atari ST floppy as the
// drive's head sees it: every track as its MFM cells, how long they last and
// which of them are noise. The FES Amiga and Atari ST cores play such an image,
// so a disk that no list of sectors can hold, a copy-protected original above
// all, still works.
//
// An image is Tracks slots of slotBytes, track cylinder*2+side. A slot is
// 1,024 beats of 16 bytes. Beat 0 is the header: the magic "FATR", the number of
// data beats (16 bits) and the number of cells in the last one (16 bits), then
// zeros. The data beats follow. Each has 112 cells, first cell in the top bit of
// the first byte, and a 16-bit word: bit 15 says that a run of more than three
// empty cells in this beat is noise, bits 12 to 0 how many drive clocks the
// beat's cells last. The beats of a track last exactly Revolution clocks. All
// numbers are big-endian.
package amigatracks

import (
	"encoding/binary"
	"errors"
)

const (
	// Tracks is 84 cylinders of two sides, as far as a drive's head goes.
	Tracks    = 168
	slotBytes = 16 * 1024
	// ImageBytes is the size of every image: 84 cylinders, 2 sides and 32
	// sectors of 512 bytes, as the drive's host interface sees it.
	ImageBytes = Tracks * slotBytes
	// Revolution is one turn of the disk in clocks of the drive, 56 to a cell of
	// 2 us: the 6,334 words of a standard track.
	Revolution = 6334 * 16 * 56

	beatCells = 112
	maxCells  = (slotBytes/16 - 1) * beatCells
	noiseBit  = 1 << 15
	maxClocks = 1<<13 - 1
)

// errTrackLength reports cells that do not fit a slot or a revolution.
var errTrackLength = errors.New("track length is out of range")

// track is one revolution, starting at the index hole.
type track struct {
	cells []byte    // 0 or 1; a noise cell is 0
	noise []bool    // cells without a signal
	speed []float32 // how long each cell lasts, against the others of the track
}

// noiseTrack is one that was never written.
func noiseTrack() track {
	n := Revolution / 56
	t := track{cells: make([]byte, n), noise: make([]bool, n), speed: make([]float32, n)}
	for i := range t.noise {
		t.noise[i], t.speed[i] = true, 1
	}
	return t
}

// put writes the track's slot.
func (t track) put(slot []byte) error {
	n := len(t.cells)
	beats := (n + beatCells - 1) / beatCells
	if n == 0 || n > maxCells {
		return errTrackLength
	}
	copy(slot, "FATR")
	binary.BigEndian.PutUint16(slot[4:], uint16(beats))
	binary.BigEndian.PutUint16(slot[6:], uint16(n-(beats-1)*beatCells))
	var total float64
	for _, s := range t.speed {
		total += float64(s)
	}
	var at float64
	done := 0
	for b := range beats {
		out := slot[16*(b+1) : 16*(b+2)]
		first, last := b*beatCells, min((b+1)*beatCells, n)
		word := 0
		for i := first; i < last; i++ {
			out[(i-first)/8] |= t.cells[i] << (7 - (i-first)%8)
			if t.noise[i] {
				word = noiseBit
			}
			at += float64(t.speed[i])
		}
		end := int(at/total*Revolution + 0.5)
		if b == beats-1 {
			end = Revolution
		}
		// A cell's pulse ends 32 clocks after the cell begins.
		if end-done > maxClocks || end-done < 40*(last-first) {
			return errTrackLength
		}
		binary.BigEndian.PutUint16(out[14:], uint16(word|(end-done)))
		done = end
	}
	return nil
}
