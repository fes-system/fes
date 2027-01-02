// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/dreamcast"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
)

const (
	dreamcastBIOSPath         = FESData3MountPrefix + "/firmware/dc/dc_boot.bin"
	dreamcastFlashPath        = FESData3MountPrefix + "/firmware/dc/dc_flash.bin"
	dreamcastSMBCacheDir      = FESData3MountPrefix + "/cache/smb-dc/active"
	dreamcastSMBCacheManifest = dreamcastSMBCacheDir + "/manifest.json"
)

type dreamcastSMBCacheTrack struct {
	Size            int64 `json:"size"`
	ModTimeUnixNano int64 `json:"mod_time_unix_nano"`
}

type dreamcastSMBCacheDoc struct {
	SourceGDI string                            `json:"source_gdi"`
	GDISHA256 string                            `json:"gdi_sha256"`
	Tracks    map[string]dreamcastSMBCacheTrack `json:"tracks"`
}

func stageSMBDreamcastDisc(ctx context.Context, store *packagestore.Store, gdiPath string, descriptor []byte) (string, error) {
	if store == nil || ctx == nil {
		return "", ErrProgramSession
	}
	gdiBase := path.Base(gdiPath)
	if !strings.EqualFold(path.Ext(gdiBase), ".gdi") || len(descriptor) == 0 {
		return "", errors.New("Dreamcast requires a non-empty .gdi descriptor")
	}
	srcDir := path.Dir(gdiPath)
	tracks := make(map[string]dreamcastSMBCacheTrack)
	remaining := int64(dc.MaxImageBytes - dc.HeaderSize - dc.BIOSSize - dc.FlashSize)
	if _, err := dc.ParseGDI(descriptor, func(base string) (int64, error) {
		f, err := store.StatDataFile(ctx, path.Join(srcDir, base))
		if err != nil {
			return 0, err
		}
		if !f.Mode().IsRegular() || f.Size() <= 0 || f.Size() > remaining || base == gdiBase {
			return 0, fmt.Errorf("invalid Dreamcast track %q", base)
		}
		remaining -= f.Size()
		var mtime int64
		if !f.ModTime().IsZero() {
			mtime = f.ModTime().UnixNano()
		}
		tracks[base] = dreamcastSMBCacheTrack{Size: f.Size(), ModTimeUnixNano: mtime}
		return f.Size(), nil
	}); err != nil {
		return "", fmt.Errorf("Dreamcast GDI: %w", err)
	}

	gdiSum := sha256.Sum256(descriptor)
	gdiSHA := hex.EncodeToString(gdiSum[:])
	stagedGDI := path.Join(dreamcastSMBCacheDir, gdiBase)

	if manifestRaw, err := store.ReadDataFile(ctx, dreamcastSMBCacheManifest, 16<<10); err == nil {
		var cached dreamcastSMBCacheDoc
		if json.Unmarshal(manifestRaw, &cached) == nil &&
			cached.SourceGDI == gdiPath &&
			cached.GDISHA256 == gdiSHA &&
			len(cached.Tracks) == len(tracks) {
			hit := true
			if gdiInfo, sErr := store.StatDataFile(ctx, stagedGDI); sErr != nil || !gdiInfo.Mode().IsRegular() || gdiInfo.Size() != int64(len(descriptor)) {
				hit = false
			}
			for base, src := range tracks {
				ct, ok := cached.Tracks[base]
				if !hit || !ok || src.ModTimeUnixNano == 0 || ct.Size != src.Size || ct.ModTimeUnixNano != src.ModTimeUnixNano {
					hit = false
					break
				}
				if info, sErr := store.StatDataFile(ctx, path.Join(dreamcastSMBCacheDir, base)); sErr != nil || !info.Mode().IsRegular() || info.Size() != src.Size {
					hit = false
					break
				}
			}
			if hit {
				return stagedGDI, nil
			}
		}
	} else if _, activeErr := store.ActiveReceipt(); activeErr != nil {
		return "", errors.Join(err, activeErr)
	}

	// Evict any previously cached SMB Dreamcast disc so at most one occupies SD.
	if existing, err := store.ReadDataDir(ctx, dreamcastSMBCacheDir); err == nil {
		for _, de := range existing {
			if de.IsDir() {
				continue
			}
			if rmErr := store.RemoveDataFile(ctx, path.Join(dreamcastSMBCacheDir, de.Name())); rmErr != nil {
				return "", fmt.Errorf("Dreamcast SMB cache clear %q: %w", de.Name(), rmErr)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		if _, activeErr := store.ActiveReceipt(); activeErr != nil {
			return "", errors.Join(err, activeErr)
		}
	}

	bases := make([]string, 0, len(tracks))
	for base := range tracks {
		bases = append(bases, base)
	}
	sort.Strings(bases)
	for _, base := range bases {
		src := path.Join(srcDir, base)
		dst := path.Join(dreamcastSMBCacheDir, base)
		if err := store.StageDataFile(ctx, src, dst, tracks[base].Size); err != nil {
			return "", fmt.Errorf("Dreamcast SMB stage %q: %w", base, err)
		}
	}
	if err := store.WriteDataFile(ctx, stagedGDI, descriptor); err != nil {
		return "", fmt.Errorf("Dreamcast SMB stage GDI: %w", err)
	}
	manifestBytes, err := json.Marshal(dreamcastSMBCacheDoc{
		SourceGDI: gdiPath,
		GDISHA256: gdiSHA,
		Tracks:    tracks,
	})
	if err != nil {
		return "", err
	}
	if err := store.WriteDataFile(ctx, dreamcastSMBCacheManifest, manifestBytes); err != nil {
		return "", fmt.Errorf("Dreamcast SMB cache manifest: %w", err)
	}
	return stagedGDI, nil
}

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
		if !ok {
			rel, ok = strings.CutPrefix(name, dreamcastSMBCacheDir+"/")
		}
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
	// The disc's first high-density sector says which regions it is for.
	if len(disc.tracks) > 2 {
		track := disc.tracks[2]
		file, closer, err := p.store.OpenDiscTrack(ctx, path.Join(disc.dir, track.Name), disc.sizes[track.Name])
		if err != nil {
			return errors.Join(errors.New("cannot read the Dreamcast disc"), err)
		}
		sector := make([]byte, track.Stride)
		_, err = io.ReadFull(io.NewSectionReader(file, track.Offset, int64(len(sector))), sector)
		if err = errors.Join(err, closer.Close()); err != nil {
			return errors.Join(errors.New("cannot read the Dreamcast disc"), err)
		}
		if err := dc.FitRegion(firmware, sector); err != nil {
			return err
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
