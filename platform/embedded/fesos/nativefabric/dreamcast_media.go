// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/dreamcast"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
)

const (
	dreamcastBIOSPath  = FESData3MountPrefix + "/firmware/dc/dc_boot.bin"
	dreamcastFlashPath = FESData3MountPrefix + "/firmware/dc/dc_flash.bin"

	// maxBootSectorEnd bounds the read for the disc's region.
	maxBootSectorEnd = 1 << 20
)

// Only the descriptor, geometry and firmware cross storage containment.
// Open tracks after SD resumes, while still holding the storage lock.
type dreamcastDisc struct {
	dir    string
	tracks []dc.Track
	sizes  map[string]int64
}

func (p *programService) prepareDreamcast(ctx context.Context, program *selectedProgram, descriptor []byte, name string) error {
	if p.hpsWindowOpen == nil {
		return errors.New("Dreamcast requires the DE25 HPS capture window")
	}
	disc := &dreamcastDisc{}
	if len(descriptor) != 0 {
		rel, ok := strings.CutPrefix(name, FESData3GamesRoot+"/dc/")
		if !ok || !fs.ValidPath(rel) || strings.Count(rel, "/") > 1 || !strings.EqualFold(path.Ext(name), ".gdi") || !p.store.Shared() {
			return errors.New("Dreamcast requires a GDI and its sibling tracks on shared FESDATA3 storage")
		}
		disc.dir, disc.sizes = path.Dir(name), make(map[string]int64)
		remaining := int64(dc.MaxImageBytes - dc.HeaderSize - dc.BIOSSize - dc.FlashSize)
		tracks, err := dc.ParseGDI(descriptor, func(base string) (int64, error) {
			f, err := p.store.StatDataFile(ctx, path.Join(disc.dir, base))
			if err != nil {
				return 0, err
			}
			if !f.Mode().IsRegular() || f.Size() <= 0 || f.Size() > remaining || base == path.Base(name) {
				return 0, fmt.Errorf("invalid Dreamcast track %q", base)
			}
			remaining -= f.Size()
			disc.sizes[base] = f.Size()
			return f.Size(), nil
		})
		if err != nil {
			return fmt.Errorf("Dreamcast GDI: %w", err)
		}
		disc.tracks = tracks
	}
	bios, err := readDreamcastFirmware(ctx, p.store, dc.BIOSSize, dreamcastBIOSPath, dc.BIOSRank)
	if err != nil {
		return errors.Join(fmt.Errorf("Dreamcast needs a %d-byte %s", dc.BIOSSize, dreamcastBIOSPath), err)
	}
	flash, err := readDreamcastFirmware(ctx, p.store, dc.FlashSize, dreamcastFlashPath, func([]byte) int { return 0 })
	if errors.Is(err, fs.ErrNotExist) {
		flash = bytes.Repeat([]byte{0xff}, dc.FlashSize)
	} else if err != nil {
		return err
	}
	firmware := append(bios, flash...)
	// The disc's first high-density sector says which regions it is for. It is
	// at the start of its track file, except in a GDI whose tracks share one.
	if len(disc.tracks) > 2 {
		track := disc.tracks[2]
		if end := track.Offset + int64(track.Stride); end <= maxBootSectorEnd {
			head, err := p.store.ReadDataPrefix(ctx, path.Join(disc.dir, track.Name), end)
			if err != nil || int64(len(head)) != end {
				return errors.Join(errors.New("cannot read the Dreamcast disc"), err)
			}
			if err := dc.FitRegion(firmware, head[track.Offset:]); err != nil {
				return err
			}
		}
	}
	program.firmware = firmware
	program.disc = disc
	return nil
}

func (d *dreamcastDisc) open(ctx context.Context, store *packagestore.Store, stats *dreamcastStorageStats) (*dreamcast.Drive, func() error, error) {
	files := make(map[string]io.ReaderAt, len(d.sizes))
	var handles []io.Closer
	window := &dreamcastReadWindow{stats: stats}
	closeAll := func() error {
		var err error
		for _, h := range handles {
			err = errors.Join(err, h.Close())
		}
		handles = nil
		return err
	}
	for base, size := range d.sizes {
		file, closer, err := store.OpenDiscTrack(ctx, path.Join(d.dir, base), size)
		if err != nil {
			return nil, nil, errors.Join(err, closeAll())
		}
		files[base] = &dreamcastTrackReader{source: file, size: size, window: window}
		handles = append(handles, closer)
	}
	drive, err := dreamcast.New(d.tracks, files)
	if err != nil {
		return nil, nil, errors.Join(err, closeAll())
	}
	return drive, closeAll, nil
}

type dreamcastStorageStats struct {
	reads   uint64
	elapsed time.Duration
}

// A single GD-ROM worker reads one sector at a time. Share a bounded window
// across files so a long DMA doesn't pay for a separate ext4 lookup per sector.
// A seek or track change starts with an exact read. Only a consecutive request
// can fetch more sectors, and never past this track file's verified size.
type dreamcastReadWindow struct {
	owner      *dreamcastTrackReader
	stats      *dreamcastStorageStats
	start, end int64
	data       [32 << 10]byte
}

type dreamcastTrackReader struct {
	source io.ReaderAt
	size   int64
	window *dreamcastReadWindow
}

func (r *dreamcastTrackReader) readTrack(p []byte, off int64) (int, error) {
	before := time.Now()
	n, err := r.source.ReadAt(p, off)
	if stats := r.window.stats; stats != nil {
		stats.reads++
		stats.elapsed += time.Since(before)
	}
	return n, err
}

func (r *dreamcastTrackReader) ReadAt(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if off < 0 || off >= r.size {
		return 0, io.EOF
	}
	if int64(len(p)) > r.size-off {
		n, err := r.readTrack(p[:r.size-off], off)
		if err == nil {
			err = io.EOF
		}
		return n, err
	}
	w := r.window
	if w.owner == r && off >= w.start && off+int64(len(p)) <= w.end {
		return copy(p, w.data[off-w.start:]), nil
	}
	if w.owner == r && off == w.end {
		// Keep the window a whole number of the caller's sectors, including
		// 2352-byte raw sectors at nonzero file offsets.
		count := min(len(w.data), int(r.size-off)) / len(p)
		if count > 1 {
			buf := w.data[:count*len(p)]
			if n, err := r.readTrack(buf, off); err == nil && n == len(buf) {
				w.start, w.end = off, off+int64(n)
				return copy(p, buf), nil
			}
			// A later sector may be unreadable. Discard the partial window
			// and let an exact read determine this sector's result.
		}
	}
	w.owner = nil
	n, err := r.readTrack(p, off)
	if n == len(p) && err == nil {
		w.owner = r
		w.start, w.end = off+int64(n), off+int64(n)
	}
	return n, err
}
