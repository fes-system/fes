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

	"github.com/fes-system/fes/platform/embedded/fesos/dreamcast"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
)

const (
	dreamcastBIOSPath  = FESData3MountPrefix + "/firmware/dc/dc_boot.bin"
	dreamcastFlashPath = FESData3MountPrefix + "/firmware/dc/dc_flash.bin"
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
	bios, err := p.store.ReadDataFile(ctx, dreamcastBIOSPath, dc.BIOSSize)
	if err != nil || len(bios) != dc.BIOSSize {
		return errors.Join(fmt.Errorf("Dreamcast needs a %d-byte %s", dc.BIOSSize, dreamcastBIOSPath), err)
	}
	flash, err := p.store.ReadDataFile(ctx, dreamcastFlashPath, dc.FlashSize)
	if errors.Is(err, fs.ErrNotExist) {
		flash = bytes.Repeat([]byte{0xff}, dc.FlashSize)
	} else if err != nil || len(flash) != dc.FlashSize {
		return errors.Join(fmt.Errorf("Dreamcast expects a %d-byte %s when present", dc.FlashSize, dreamcastFlashPath), err)
	}
	program.firmware = append(bios, flash...)
	program.disc = disc
	return nil
}

func (d *dreamcastDisc) open(ctx context.Context, store *packagestore.Store) (*dreamcast.Drive, func() error, error) {
	files := make(map[string]io.ReaderAt, len(d.sizes))
	var handles []io.Closer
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
		files[base] = file
		handles = append(handles, closer)
	}
	drive, err := dreamcast.New(d.tracks, files)
	if err != nil {
		return nil, nil, errors.Join(err, closeAll())
	}
	return drive, closeAll, nil
}
