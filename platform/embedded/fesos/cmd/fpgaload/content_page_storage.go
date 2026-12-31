//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync/atomic"

	"github.com/fes-system/fes/platform/embedded/fesos/contentpage"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
)

type contentPageStorage struct {
	ctrl          *programStorageController
	store         *packagestore.Store
	backend       *nativefabric.ProgramBackend
	partsScanned  atomic.Bool
	unusedObjects atomic.Int64
	unusedBytes   atomic.Int64
}

func newContentPageStorage(ctrl *programStorageController, store *packagestore.Store, backend *nativefabric.ProgramBackend) *contentPageStorage {
	return &contentPageStorage{
		ctrl:    ctrl,
		store:   store,
		backend: backend,
	}
}

func walkStagedParts(vol *ext4.Volume, visit func(rel string, size int64) error) error {
	queue := []string{"games", "disk-images"}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		entries, err := fs.ReadDir(vol, dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			rel := path.Join(dir, name)
			if entry.IsDir() {
				queue = append(queue, rel)
				continue
			}
			if !strings.HasPrefix(name, ".fes-upload-") || !strings.HasSuffix(name, ".part") {
				continue
			}
			info, infoErr := entry.Info()
			if infoErr != nil || !info.Mode().IsRegular() {
				continue
			}
			if err := visit(rel, info.Size()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *contentPageStorage) updateStagedPartCounts(vol *ext4.Volume) {
	var count, size int64
	if walkStagedParts(vol, func(_ string, sz int64) error {
		count++
		size += sz
		return nil
	}) == nil {
		s.unusedObjects.Store(count)
		s.unusedBytes.Store(size)
		s.partsScanned.Store(true)
	}
}

func (s *contentPageStorage) StorageStatus(ctx context.Context) (hostclient.LibraryStorage, error) {
	st, err := s.ctrl.StorageStatus(ctx)
	if err != nil {
		return st, err
	}
	if !s.partsScanned.Load() {
		_ = s.ctrl.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
			s.updateStagedPartCounts(vol)
			return nil
		})
	}
	st.UnusedObjects = s.unusedObjects.Load()
	st.UnusedBytes = s.unusedBytes.Load()
	return st, nil
}

func (s *contentPageStorage) ExpandDataPartition(ctx context.Context) (hostclient.DataPartitionExpandResult, error) {
	res, err := s.ctrl.ExpandDataPartition(ctx)
	if err != nil {
		return res, err
	}
	res.Storage.UnusedObjects = s.unusedObjects.Load()
	res.Storage.UnusedBytes = s.unusedBytes.Load()
	return res, nil
}

func (s *contentPageStorage) RemoveUnusedMedia(ctx context.Context) (hostclient.UnusedMediaCleanup, error) {
	deletedCount, deletedBytes, err := s.CleanupParts(ctx)
	if err != nil {
		return hostclient.UnusedMediaCleanup{}, err
	}
	st, err := s.StorageStatus(ctx)
	if err != nil {
		return hostclient.UnusedMediaCleanup{}, err
	}
	return hostclient.UnusedMediaCleanup{
		DeletedObjects: deletedCount,
		DeletedBytes:   deletedBytes,
		Storage:        st,
	}, nil
}

func (s *contentPageStorage) ScanUserGames(ctx context.Context) ([]nativefabric.FESData3UserGame, error) {
	var games []nativefabric.FESData3UserGame
	err := s.ctrl.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		var scanErr error
		games, scanErr = nativefabric.ScanFESData3UserGames(runCtx, s.store)
		if scanErr == nil {
			s.updateStagedPartCounts(vol)
		}
		return scanErr
	})
	return games, err
}

func (s *contentPageStorage) RefreshLibrary(ctx context.Context) error {
	return s.ctrl.runExt4(ctx, func(runCtx context.Context, _ *ext4.Volume) error {
		return s.backend.RefreshFESData3Games(runCtx, s.store)
	})
}

func (s *contentPageStorage) PlayingGameID() string {
	return s.backend.PlayingGameID()
}

func (s *contentPageStorage) StatFile(ctx context.Context, relPath string) (bool, bool, error) {
	var exists, isDir bool
	err := s.ctrl.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
		info, statErr := fs.Stat(vol, relPath)
		if statErr != nil {
			if errors.Is(statErr, fs.ErrNotExist) {
				exists = false
				isDir = false
				return nil
			}
			return statErr
		}
		exists = true
		isDir = info.IsDir()
		return nil
	})
	return exists, isDir, err
}

func (s *contentPageStorage) MkdirAll(ctx context.Context, relDir string) error {
	if relDir == "" || relDir == "." {
		return nil
	}
	return s.ctrl.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		if err := vol.MkdirAll(runCtx, relDir); err != nil {
			return err
		}
		return vol.Flush()
	})
}

func (s *contentPageStorage) AppendPart(ctx context.Context, partRel string, offset int64, data []byte) error {
	return s.ctrl.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
		flags := os.O_WRONLY
		if offset == 0 {
			flags |= os.O_CREATE | os.O_TRUNC
		}
		f, err := vol.OpenFile(partRel, flags, 0o644)
		if err != nil {
			return err
		}
		n, writeErr := f.WriteAt(data, offset)
		if writeErr == nil && n != len(data) {
			writeErr = errors.New("short write")
		}
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr == nil && offset == 0 {
			s.updateStagedPartCounts(vol)
		}
		return closeErr
	})
}

func (s *contentPageStorage) PublishPart(ctx context.Context, partRel, targetRel string, replace bool) error {
	fesPath := nativefabric.FESData3MountPrefix + "/" + targetRel
	return s.ctrl.runExt4IfMediaIdle(ctx, fesPath, func(runCtx context.Context, vol *ext4.Volume) error {
		if !replace {
			if _, err := fs.Stat(vol, targetRel); err == nil {
				return fs.ErrExist
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if err := vol.Rename(runCtx, partRel, targetRel); err != nil {
			return err
		}
		if err := vol.Flush(); err != nil {
			return err
		}
		s.updateStagedPartCounts(vol)
		return nil
	})
}

func (s *contentPageStorage) RemoveFile(ctx context.Context, relPath string) error {
	fesPath := ""
	if !strings.HasSuffix(relPath, ".part") {
		fesPath = nativefabric.FESData3MountPrefix + "/" + relPath
	}
	return s.ctrl.runExt4IfMediaIdle(ctx, fesPath, func(runCtx context.Context, vol *ext4.Volume) error {
		if err := vol.RemoveFile(runCtx, relPath); err != nil {
			return err
		}
		if err := vol.Flush(); err != nil {
			return err
		}
		s.updateStagedPartCounts(vol)
		return nil
	})
}

func (s *contentPageStorage) CleanupParts(ctx context.Context) (int64, int64, error) {
	var deletedCount, deletedBytes int64
	err := s.ctrl.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		if walkErr := walkStagedParts(vol, func(rel string, size int64) error {
			if err := vol.RemoveFile(runCtx, rel); err != nil {
				return err
			}
			deletedCount++
			deletedBytes += size
			return nil
		}); walkErr != nil {
			return walkErr
		}
		if deletedCount > 0 {
			if err := vol.Flush(); err != nil {
				return err
			}
		}
		s.unusedObjects.Store(0)
		s.unusedBytes.Store(0)
		s.partsScanned.Store(true)
		return nil
	})
	return deletedCount, deletedBytes, err
}

func (s *contentPageStorage) InstalledDescriptors(ctx context.Context) ([]corepackage.Descriptor, error) {
	var descs []corepackage.Descriptor
	err := s.ctrl.runExt4(ctx, func(runCtx context.Context, _ *ext4.Volume) error {
		descs = nativefabric.InspectInstalledDescriptors(runCtx, s.store, s.backend.MachineEntries())
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.backend.SetCoreDescriptors(descs)
	return descs, nil
}

func (s *contentPageStorage) WithDataFS(ctx context.Context, fn func(fsys fs.FS) error) error {
	return s.ctrl.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
		return fn(vol)
	})
}

func (s *contentPageStorage) OnBIOSUpdated(ctx context.Context) {
	var sizes map[string][]int64
	if s.ctrl.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		sizes = nativefabric.ScanFESData3BIOSSizes(runCtx, vol)
		return nil
	}) == nil {
		s.backend.SetBIOSSizes(sizes)
	}
}

var (
	_ contentpage.Storage                   = (*contentPageStorage)(nil)
	_ contentpage.BIOSProvider              = (*contentPageStorage)(nil)
	_ nativefabric.ProgramStorageHandler    = (*contentPageStorage)(nil)
	_ nativefabric.ProgramUnusedMediaCleaner = (*contentPageStorage)(nil)
)
