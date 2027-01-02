package dreamcast

import (
	"errors"
	"fmt"
	"io"

	"github.com/fes-system/fes/sources/software/internal/chd"
)

// OpenCHD exposes the same track ranges and raw sector bytes as a GDI
// extraction. Each call of the returned function opens track i from its start;
// the reader decodes ahead. The caller keeps r open while using the readers.
// Tracks have no name: none is taken from the CHD.
func OpenCHD(r io.ReaderAt, size int64) (_ []Track, open func(i int) io.Reader, _ error) {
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
		tracks[i] = Track{Start: fad, End: end, Control: ctrl, Stride: chd.SectorBytes}
		fad += uint32(t.Frames)
	}
	return tracks, func(i int) io.Reader {
		t := tracks[i]
		return disc.NewTrackReader(i, 0, int64(t.End-t.Start), int64(t.Start-firstFAD))
	}, nil
}
