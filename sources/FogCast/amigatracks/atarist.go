package amigatracks

import (
	"encoding/binary"
	"errors"
	"slices"

	"github.com/fes-system/fes/sources/software/corepackage"
)

// The FES Atari ST's drive reads and writes sectors: an image of 80 to 82
// cylinders with 9 or 10 sectors of 512 bytes a track, its .st file. An IPF
// whose tracks all have that plain format holds the same disk. One that a list
// of sectors can't hold, for its protection above all, needs a drive that plays
// raw tracks, which nothing writes to.

var (
	// ErrNotAtariST reports a disk of another computer.
	ErrNotAtariST = errors.New("this IPF is not an Atari ST disk")
	// ErrSTProtected reports a disk that needs its raw tracks, for a drive without them.
	ErrSTProtected = errors.New("this disk has a copy protection or a format that the FES Atari ST can't play yet")
	// ErrSTFull reports a disk with more sectors a track than a .st has, for the same drive.
	ErrSTFull = errors.New("this disk has more on each track than the FES Atari ST can read yet")
)

const (
	stSector       = 512
	stMaxSectors   = 10
	stPlainSectors = 9 // the fewest on a formatted track
	stMinCylinders = 80
	stMaxCylinders = 82

	// A game that measures a track, as Silkworm does with the last one, looks
	// for one shorter than a drive writes. A full one has 6,250 bytes.
	stShortCells = 6100 * 16

	// A drive that hears no transition for this many cells, 32 us, has turned up
	// its gain until it hears noise. A track's format has at most three.
	stQuietCells = 16

	markID, markData = 0xfe, 0xfb
	stSync           = 0x448944894489 // three $A1 bytes with a missing clock
	stSyncCells      = 48
	stSyncCRC        = 0xcdb4 // the checksum after the three bytes
)

// AtariSTFromIPF makes the image of an Atari ST disk in an IPF file: its .st,
// which a game can also write to, or for a drive that takes raw tracks the image
// of those where a .st does not hold the whole disk.
func AtariSTFromIPF(file []byte, raw bool) ([]byte, error) {
	platforms, tracks, err := readIPF(file)
	if err != nil {
		return nil, err
	}
	if platforms != nil && !slices.Contains(platforms, platformAtariST) {
		return nil, ErrNotAtariST
	}
	image, short, err := stImage(tracks)
	if raw && (short || errors.Is(err, ErrSTProtected) || errors.Is(err, ErrSTFull)) {
		for _, t := range tracks {
			if t != nil {
				t.hearSilence()
			}
		}
		return rawImage(tracks)
	}
	return image, err
}

// hearSilence marks the long stretches without a transition as noise. An IPF
// has them as empty cells. Some protections, Exolon's for one, want to read
// something else there each time.
func (t *track) hearSilence() {
	empty := 0
	for i, cell := range t.cells {
		if cell != 0 {
			empty = 0
		} else if empty++; empty > stQuietCells {
			t.noise[i] = true
		}
	}
}

// stImage is the .st image of a disk's tracks. short reports a formatted track
// of a length that the image doesn't hold.
func stImage(tracks []*track) (image []byte, short bool, err error) {
	var found [stMaxCylinders * 2][][]byte
	perTrack, cylinders, heads := stPlainSectors, stMinCylinders, 1
	for n, t := range tracks {
		if t == nil {
			continue
		}
		sectors, err := t.stSectors(n / 2)
		if err != nil {
			return nil, false, err
		}
		if len(sectors) == 0 {
			continue
		}
		if n >= len(found) {
			return nil, false, ErrSTProtected
		}
		short = short || len(t.cells) < stShortCells
		found[n] = sectors
		perTrack = max(perTrack, len(sectors))
		cylinders, heads = max(cylinders, n/2+1), max(heads, n%2+1)
	}
	if perTrack > stMaxSectors {
		return nil, false, ErrSTFull
	}
	if found[0] == nil {
		return nil, false, errors.New("this Atari ST disk has no start track")
	}
	cylinders, heads, perTrack = stLayout(found[0][0], cylinders, heads, perTrack)
	image = make([]byte, cylinders*heads*perTrack*stSector)
	for n, sectors := range found {
		for i, data := range sectors {
			copy(image[((n/2*heads+n%2)*perTrack+i)*stSector:], data)
		}
	}
	return image, short, nil
}

// stLayout is the layout of the image for a disk that fills cylinders, heads
// and sectors. A larger one reads the same, with empty sectors where the disk
// has none. So a disk that fits the standard layout takes that, which every
// package loads, and any other one the layout that its boot sector names.
func stLayout(boot []byte, cylinders, heads, sectors int) (int, int, int) {
	if cylinders == stMinCylinders && sectors == stPlainSectors {
		return cylinders, 2, sectors
	}
	total, perTrack, sides := int(binary.LittleEndian.Uint16(boot[19:])), int(binary.LittleEndian.Uint16(boot[24:])), int(binary.LittleEndian.Uint16(boot[26:]))
	size := int64(total) * stSector
	if g, ok := corepackage.AtariStGeometryForSize(size); ok && g.Sectors == perTrack && g.Heads == sides &&
		g.Tracks >= cylinders && g.Heads >= heads && g.Sectors >= sectors {
		return g.Tracks, g.Heads, g.Sectors
	}
	return cylinders, 2, sectors
}

// stSectors reads the sectors of a track in the ST's format, none for one that
// was never formatted.
func (t track) stSectors(cylinder int) ([][]byte, error) {
	marks := t.stMarks()
	if len(marks) == 0 {
		for i, noise := range t.noise {
			if !noise && t.cells[i] != 0 {
				return nil, ErrSTProtected // something that isn't the format
			}
		}
		return nil, nil
	}
	var sectors [stMaxSectors + 2][]byte
	count, id := 0, 0
	// The data of the track's last sector may come after the index.
	if kind, ok := t.stBytes(marks[0], 1); ok && kind[0] != markID {
		marks = append(marks[1:], marks[0])
	}
	for _, at := range marks {
		kind, ok := t.stBytes(at, 1)
		switch {
		case ok && kind[0] == 0xa1: // one more byte of the sync
		case ok && kind[0] == markID && id == 0:
			head, ok := t.stBytes(at, 7)
			if !ok || stCRC(head) != 0 || int(head[1]) != cylinder || head[4] != 2 ||
				head[3] == 0 || int(head[3]) >= len(sectors) || sectors[head[3]] != nil {
				return nil, ErrSTProtected
			}
			id = int(head[3])
		case ok && kind[0] == markData && id != 0:
			data, ok := t.stBytes(at, 1+stSector+2)
			if !ok || stCRC(data) != 0 {
				return nil, ErrSTProtected
			}
			sectors[id] = data[1 : 1+stSector]
			count, id = count+1, 0
		default:
			return nil, ErrSTProtected
		}
	}
	if id != 0 || count < stPlainSectors {
		return nil, ErrSTProtected
	}
	for _, data := range sectors[1 : count+1] {
		if data == nil {
			return nil, ErrSTProtected
		}
	}
	return sectors[1 : count+1], nil
}

// stMarks is where the bytes after each sync start, in cells.
func (t track) stMarks() (marks []int) {
	var word uint64
	n := len(t.cells)
	for i := range n + stSyncCells - 1 {
		word = (word<<1 | uint64(t.cells[i%n])) & (1<<stSyncCells - 1)
		if word == stSync && i >= stSyncCells-1 {
			marks = append(marks, (i+1)%n)
		}
	}
	return marks
}

// stBytes decodes count bytes from cell at on. ok is false where the track has
// no signal.
func (t track) stBytes(at, count int) (data []byte, ok bool) {
	data, ok = make([]byte, count), true
	for bit := range 8 * count {
		cell := (at + 2*bit + 1) % len(t.cells)
		ok = ok && !t.noise[cell]
		data[bit/8] = data[bit/8]<<1 | t.cells[cell]
	}
	return data, ok
}

// stCRC is the checksum that a mark's sync, its bytes and their own checksum
// bring to 0.
func stCRC(data []byte) uint16 {
	sum := uint16(stSyncCRC)
	for _, v := range data {
		sum ^= uint16(v) << 8
		for range 8 {
			if sum&0x8000 != 0 {
				sum = sum<<1 ^ 0x1021
			} else {
				sum <<= 1
			}
		}
	}
	return sum
}
