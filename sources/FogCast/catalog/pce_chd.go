package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/fes-system/fes/sources/software/internal/chd"
	"github.com/fes-system/fes/sources/software/protocol"
)

func openPceCHD(ctx context.Context, libraryRoot, discPath, systemCard string, kind rawCDKind) (_ *PceCDImage, resultErr error) {
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	source, err := openPceRegular(root, discPath)
	if err != nil {
		return nil, err
	}
	image := &PceCDImage{files: []*os.File{source}}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, image.Close())
		}
	}()
	srcInfo, err := source.Stat()
	if err != nil {
		return nil, err
	}
	magic, biosBytes := kind.magic, kind.biosBytes
	// Allow 4-frame per-track CHD padding headroom (up to 99 tracks * 3 frames);
	// exact linear disc size is enforced below against protocol.PceCDMaxBytes.
	maxLinearSectors := (protocol.PceCDMaxBytes - biosBytes) / pceSectorBytes
	maxCHDFrames := maxLinearSectors + 99*(chd.TrackPadding-1)
	cd, err := chd.OpenCD(source, srcInfo.Size(), maxCHDFrames)
	if err != nil {
		return nil, err
	}
	tracks := cd.Tracks()
	bios, err := os.Open(systemCard)
	if err != nil {
		return nil, err
	}
	image.files = append(image.files, bios)
	biosInfo, err := bios.Stat()
	if err != nil || !biosInfo.Mode().IsRegular() || biosInfo.Size() != biosBytes {
		return nil, fmt.Errorf("CD launch requires a %d KiB BIOS", biosBytes>>10)
	}

	header := make([]byte, 16+len(tracks)*12)
	copy(header, magic)
	binary.LittleEndian.PutUint32(header[8:12], uint32(len(tracks)))

	type span struct {
		trackIdx int   // -1 for synthesized silence (pregap not stored in CHD)
		offset   int64 // starting frame inside the CHD track
		frames   int64
		baseLBA  int64
	}
	var spans []span
	var sectors int64
	var dataTrack bool
	for i, track := range tracks {
		var mode uint32
		switch track.Type {
		case chd.TrackAudio:
			mode = 0
		case chd.TrackMode1Raw, chd.TrackMode1:
			mode = 1
		case chd.TrackMode2Raw:
			// The PlayStation's data tracks: 2352-byte raw Mode 2 sectors, as a
			// cue sheet's MODE2/2352.
			if !kind.mode2 {
				return nil, fmt.Errorf("unsupported CD track mode %d", track.Type)
			}
			mode = 1
		default:
			return nil, fmt.Errorf("unsupported CD track mode %d", track.Type)
		}
		if track.Frames == 0 {
			return nil, fmt.Errorf("invalid frame count for CD track %d", track.Number)
		}
		var synthPregap, inFilePregap int64
		if track.PregapInFile {
			inFilePregap = track.Pregap
		} else {
			synthPregap = track.Pregap
		}
		if inFilePregap >= track.Frames {
			return nil, fmt.Errorf("invalid index bounds for CD track %d", track.Number)
		}
		entry := header[16+i*12:]
		binary.LittleEndian.PutUint32(entry, uint32(sectors))
		binary.LittleEndian.PutUint32(entry[4:], uint32(sectors+synthPregap+inFilePregap))
		binary.LittleEndian.PutUint32(entry[8:], mode)
		dataTrack = dataTrack || mode == 1
		if synthPregap != 0 {
			spans = append(spans, span{trackIdx: -1, frames: synthPregap})
		}
		spans = append(spans, span{
			trackIdx: i,
			offset:   0,
			frames:   track.Frames,
			baseLBA:  sectors + synthPregap,
		})
		sectors += synthPregap + track.Frames
	}
	image.Size = int64(len(header)) + biosBytes + sectors*pceSectorBytes
	if !dataTrack || sectors+150 >= 100*60*75 || image.Size > protocol.PceCDMaxBytes {
		return nil, errors.New("PC Engine CD disc geometry is unsupported")
	}
	binary.LittleEndian.PutUint32(header[12:16], uint32(sectors))
	reader := func() io.Reader {
		sections := []io.Reader{bytes.NewReader(header), io.NewSectionReader(bios, 0, biosBytes)}
		for _, s := range spans {
			if s.trackIdx < 0 {
				sections = append(sections, io.LimitReader(pceSilence{}, s.frames*pceSectorBytes))
			} else {
				sections = append(sections, cd.NewTrackReader(s.trackIdx, s.offset, s.frames, s.baseLBA))
			}
		}
		return io.MultiReader(sections...)
	}
	hash := sha256.New()
	r := reader()
	buf := make([]byte, 128<<10)
	var read int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := r.Read(buf)
		hash.Write(buf[:n])
		read += int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if read != image.Size {
		return nil, io.ErrUnexpectedEOF
	}
	image.Digest = hex.EncodeToString(hash.Sum(nil))
	image.Reader = reader()
	return image, nil
}
