package dreamcast

import (
	"errors"
	"fmt"
	"io"

	"github.com/fes-system/fes/sources/software/internal/chd"
)

// OpenCHD exposes the same track ranges and raw sector bytes as a GDI
// extraction. The caller keeps r open while using the returned readers.
// Track names are local keys only, never paths taken from the CHD.
func OpenCHD(r io.ReaderAt, size int64) ([]Track, map[string]io.ReaderAt, error) {
	const maxFrames = MaxImageBytes/chd.SectorBytes + 99*(chd.TrackPadding-1)
	disc, err := chd.OpenGD(r, size, maxFrames)
	if err != nil {
		return nil, nil, fmt.Errorf("Dreamcast requires a standalone GD-ROM CHD: %w", err)
	}
	table := disc.Tracks()
	if len(table) < 3 || len(table) > 99 {
		return nil, nil, errors.New("invalid Dreamcast CHD track count")
	}
	tracks := make([]Track, len(table))
	files := make(map[string]io.ReaderAt, len(table))
	fad := uint32(firstFAD)
	for i, t := range table {
		// CHGD FRAMES includes trailing PAD. It advances the disc address,
		// but PAD is not readable. CHD's separate four-frame alignment only
		// affects the backing file and is handled by ReadSector.
		end := fad + uint32(t.Frames-t.Pad)
		ctrl := uint32(4)
		if t.Type == chd.TrackAudio {
			ctrl = 0
		}
		if !validDensity(i, fad, ctrl) {
			return nil, nil, fmt.Errorf("invalid Dreamcast CHD density layout at track %d", i+1)
		}
		name := fmt.Sprintf("track%02d", i+1)
		tracks[i] = Track{Start: fad, End: end, Control: ctrl, Stride: chd.SectorBytes, Name: name}
		files[name] = &chdTrack{disc: disc, index: i, base: int64(fad - firstFAD), size: int64(end-fad) * chd.SectorBytes}
		fad += uint32(t.Frames)
	}
	return tracks, files, nil
}

type chdTrack struct {
	disc       *chd.CD
	index      int
	base, size int64
}

// ReadAt supports both sector reads and unaligned streaming through a
// SectionReader. Decode aligned sectors straight into the caller's buffer.
func (t *chdTrack) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative Dreamcast track offset")
	}
	n := 0
	for len(p) > 0 {
		if off >= t.size {
			return n, io.EOF
		}
		frame, skip := off/chd.SectorBytes, off%chd.SectorBytes
		step := min(len(p), chd.SectorBytes-int(skip))
		var sector [chd.SectorBytes]byte
		buf := p
		if step != chd.SectorBytes {
			buf = sector[:]
		}
		if err := t.disc.ReadSector(buf, t.index, frame, t.base+frame); err != nil {
			return n, err
		}
		if step != chd.SectorBytes {
			copy(p[:step], buf[skip:])
		}
		n += step
		off += int64(step)
		p = p[step:]
	}
	return n, nil
}
