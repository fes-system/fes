//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/ext4"
	"github.com/fes-system/fes/platform/embedded/tamago/nativefabric"
	"github.com/fes-system/fes/platform/embedded/tamago/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
	"github.com/fes-system/fes/sources/software/ext4part"
	"github.com/fes-system/fes/sources/software/hostclient"
)

var programStorageCtrl *programStorageController

type programStorageController struct {
	opMu        sync.Mutex
	mu          sync.Mutex
	disk        block.Device
	writableVol *storagepolicy.Volume
	ext4Vol     *ext4.Volume
	service     *nativefabric.ProgramService
	lease       *sdcontrol.Session
	plan        ext4part.Plan
	hasPlan     bool
	planErr     error
}

func newProgramStorageController(disk block.Device, writableVol *storagepolicy.Volume, ext4Vol *ext4.Volume) *programStorageController {
	ctrl := &programStorageController{
		disk:        disk,
		writableVol: writableVol,
		ext4Vol:     ext4Vol,
	}
	if disk != nil {
		plan, err := ext4part.PlanDataPartition(disk, ext4part.DefaultLabel)
		if err != nil {
			ctrl.planErr = err
		} else {
			ctrl.plan = plan
			ctrl.hasPlan = true
		}
	}
	return ctrl
}

// WritableExt4 reports whether FESDATA3 is mounted writable for LAN uploads.
func (s *programStorageController) WritableExt4() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writableVol != nil && s.ext4Vol != nil && s.ext4Vol.Writable()
}

func runWithServiceOrLease(ctx context.Context, service *nativefabric.ProgramService, lease *sdcontrol.Session, action func(context.Context) error) error {
	if service != nil {
		return service.RunWithStorage(ctx, action)
	}
	err := action(ctx)
	if errors.Is(err, sdhci.ErrQuiesced) && lease != nil {
		if rErr := lease.Resume(); rErr == nil {
			defer func() { _ = lease.Quiesce() }()
			err = action(ctx)
		}
	}
	return err
}

func (s *programStorageController) runExt4(ctx context.Context, action func(context.Context, *ext4.Volume) error) error {
	return s.runExt4IfMediaIdle(ctx, "", action)
}

func (s *programStorageController) currentExt4() (*ext4.Volume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writableVol == nil || s.ext4Vol == nil || !s.ext4Vol.Writable() {
		return nil, errors.New("writable ext4 volume unavailable")
	}
	return s.ext4Vol, nil
}

func (s *programStorageController) runExt4IfMediaIdle(ctx context.Context, fesPath string, action func(context.Context, *ext4.Volume) error) error {
	if s == nil {
		return errors.New("storage controller unavailable")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	writableVol := s.writableVol
	vol := s.ext4Vol
	service := s.service
	lease := s.lease
	s.mu.Unlock()
	if writableVol == nil || vol == nil || !vol.Writable() {
		return errors.New("writable ext4 volume unavailable")
	}
	run := func(runCtx context.Context) error {
		curVol, err := s.currentExt4()
		if err != nil {
			return err
		}
		return action(runCtx, curVol)
	}
	if service != nil && fesPath != "" {
		return service.RunWithStorageIfMediaIdle(ctx, fesPath, run)
	}
	return runWithServiceOrLease(ctx, service, lease, run)
}

func (s *programStorageController) setRuntime(service *nativefabric.ProgramService, lease *sdcontrol.Session) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.service = service
	s.lease = lease
	s.mu.Unlock()
}

func (s *programStorageController) dataPartitionStatusLocked() (hostclient.DataPartitionStatus, error) {
	if !s.hasPlan {
		if s.planErr != nil {
			return hostclient.DataPartitionStatus{}, s.planErr
		}
		return hostclient.DataPartitionStatus{Action: string(ext4part.ActionNone)}, nil
	}
	var freeBytes, totalBytes uint64
	if s.ext4Vol != nil {
		st := s.ext4Vol.StatFS()
		freeBytes = st.FreeBytes
		totalBytes = st.TotalBytes
	}
	return hostclient.DataPartitionStatus{
		Available:       true,
		Action:          string(s.plan.Action),
		CanExpand:       s.plan.Action == ext4part.ActionExpand || s.plan.Action == ext4part.ActionCreate,
		Reason:          s.plan.Reason,
		PartitionIndex:  s.plan.PartitionIndex,
		CurrentBytes:    s.plan.CurrentBytes,
		TargetBytes:     s.plan.TargetBytes,
		DiskBytes:       s.plan.DiskBytes,
		ExpandableBytes: s.plan.ExpandableBytes,
		DiskFreeBytes:   freeBytes,
		DiskTotalBytes:  totalBytes,
	}, nil
}

func (s *programStorageController) libraryStorageLocked() (hostclient.LibraryStorage, error) {
	dp, err := s.dataPartitionStatusLocked()
	if err != nil {
		return hostclient.LibraryStorage{}, err
	}
	out := hostclient.LibraryStorage{
		DataPartition: &dp,
	}
	if s.ext4Vol != nil {
		st := s.ext4Vol.StatFS()
		out.DiskFreeBytes = int64(st.FreeBytes)
		out.DiskTotalBytes = int64(st.TotalBytes)
	}
	return out, nil
}

func (s *programStorageController) DataPartitionStatus(_ context.Context) (hostclient.DataPartitionStatus, error) {
	if s == nil {
		return hostclient.DataPartitionStatus{}, errors.New("storage controller unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dataPartitionStatusLocked()
}

func (s *programStorageController) StorageStatus(_ context.Context) (hostclient.LibraryStorage, error) {
	if s == nil {
		return hostclient.LibraryStorage{}, errors.New("storage controller unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.libraryStorageLocked()
}

func (s *programStorageController) ExpandDataPartition(ctx context.Context) (hostclient.DataPartitionExpandResult, error) {
	if s == nil || s.disk == nil || s.writableVol == nil {
		return hostclient.DataPartitionExpandResult{}, errors.New("writable appliance storage required")
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.Lock()
	disk := s.disk
	writableVol := s.writableVol
	service := s.service
	lease := s.lease
	s.mu.Unlock()

	expandCtx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()

	var executedAction ext4part.Action
	action := func(actionCtx context.Context) error {
		newVol, plan, err := ext4.ExpandPartitionByLabel(disk, ext4part.DefaultLabel)
		if err != nil {
			return err
		}
		if err := writableVol.RefreshMBR(actionCtx); err != nil {
			return err
		}
		if err := writableVol.ReplaceWritableMount(nativefabric.FESData3MountPrefix, newVol); err != nil {
			return err
		}
		nextPlan, planErr := ext4part.PlanDataPartition(disk, ext4part.DefaultLabel)
		s.mu.Lock()
		s.ext4Vol = newVol
		executedAction = plan.Action
		if planErr == nil {
			s.plan = nextPlan
			s.hasPlan = true
			s.planErr = nil
		}
		s.mu.Unlock()
		info := newVol.Info()
		fmt.Printf("FES_NATIVE_FESDATA3_EXPANDED action=%s blocks=%d block_size=%d\n", plan.Action, info.BlockCount, info.BlockSize)
		return nil
	}

	err := runWithServiceOrLease(expandCtx, service, lease, action)
	if err != nil {
		return hostclient.DataPartitionExpandResult{}, err
	}
	st, err := s.StorageStatus(ctx)
	if err != nil {
		return hostclient.DataPartitionExpandResult{}, err
	}
	return hostclient.DataPartitionExpandResult{
		Action:  string(executedAction),
		Storage: st,
	}, nil
}

// WriteSnapshot implements agentapi.FlightSnapshotStore on writable FESDATA3 ext4.
func (s *programStorageController) WriteSnapshot(ctx context.Context, relDir string, manifest []byte, artifacts map[string][]byte) (string, string, error) {
	baseRel := path.Join("fogcast/evidence", relDir)
	err := s.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		if err := vol.MkdirAll(runCtx, baseRel); err != nil {
			return err
		}
		if len(artifacts) > 0 {
			if err := vol.MkdirAll(runCtx, path.Join(baseRel, "paths")); err != nil {
				return err
			}
			for relPath, data := range artifacts {
				if err := vol.WriteFile(path.Join(baseRel, relPath), data); err != nil {
					return err
				}
			}
		}
		if err := vol.WriteFile(path.Join(baseRel, "manifest.json"), manifest); err != nil {
			return err
		}
		return vol.Sync()
	})
	if err != nil {
		return "", "", err
	}
	dir := "/media/fat/" + baseRel
	return dir, dir + "/manifest.json", nil
}

var contentTmpSeq atomic.Uint64

type snapshotFileInfo struct {
	name    string
	size    int64
	mode    fs.FileMode
	modTime time.Time
	isDir   bool
}

func (f snapshotFileInfo) Name() string       { return f.name }
func (f snapshotFileInfo) Size() int64        { return f.size }
func (f snapshotFileInfo) Mode() fs.FileMode  { return f.mode }
func (f snapshotFileInfo) ModTime() time.Time { return f.modTime }
func (f snapshotFileInfo) IsDir() bool        { return f.isDir }
func (f snapshotFileInfo) Sys() any           { return nil }

type snapshotDirEntry struct {
	info snapshotFileInfo
}

func (e snapshotDirEntry) Name() string               { return e.info.name }
func (e snapshotDirEntry) IsDir() bool                { return e.info.isDir }
func (e snapshotDirEntry) Type() fs.FileMode          { return e.info.mode.Type() }
func (e snapshotDirEntry) Info() (fs.FileInfo, error) { return e.info, nil }

// ReadDir implements agentapi.ContentFS on writable FESDATA3 ext4.
func (s *programStorageController) ReadDir(ctx context.Context, relDir string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(relDir) {
		return nil, fs.ErrInvalid
	}
	var out []fs.DirEntry
	err := s.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
		entries, err := vol.ReadDir(relDir)
		if err != nil {
			return err
		}
		snaps := make([]fs.DirEntry, 0, len(entries))
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			snaps = append(snaps, snapshotDirEntry{
				info: snapshotFileInfo{
					name:    entry.Name(),
					size:    info.Size(),
					mode:    info.Mode(),
					modTime: info.ModTime(),
					isDir:   info.IsDir(),
				},
			})
		}
		out = snaps
		return nil
	})
	return out, err
}

// Stat implements agentapi.ContentFS on writable FESDATA3 ext4.
func (s *programStorageController) Stat(ctx context.Context, relPath string) (fs.FileInfo, error) {
	if !fs.ValidPath(relPath) {
		return nil, fs.ErrInvalid
	}
	var out fs.FileInfo
	err := s.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
		info, err := vol.Stat(relPath)
		if err != nil {
			return err
		}
		out = snapshotFileInfo{
			name:    info.Name(),
			size:    info.Size(),
			mode:    info.Mode(),
			modTime: info.ModTime(),
			isDir:   info.IsDir(),
		}
		return nil
	})
	return out, err
}

// ReadFile implements agentapi.ContentFS on writable FESDATA3 ext4.
func (s *programStorageController) ReadFile(ctx context.Context, relPath string) ([]byte, error) {
	if !fs.ValidPath(relPath) {
		return nil, fs.ErrInvalid
	}
	var out []byte
	err := s.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
		data, err := vol.ReadFile(relPath)
		if err != nil {
			return err
		}
		out = data
		return nil
	})
	return out, err
}

// WriteAtomic implements agentapi.ContentFS on writable FESDATA3 ext4.
func (s *programStorageController) WriteAtomic(ctx context.Context, relPath string, data []byte) error {
	if !fs.ValidPath(relPath) {
		return fs.ErrInvalid
	}
	dir, base := path.Split(relPath)
	dir = strings.TrimSuffix(dir, "/")
	if base == "" || base == "." || base == ".." {
		return fs.ErrInvalid
	}
	tmpName := fmt.Sprintf(".tmp-%s-%d", base, contentTmpSeq.Add(1))
	tmpPath := tmpName
	if dir != "" {
		tmpPath = path.Join(dir, tmpName)
	}
	return s.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		if dir != "" {
			if err := vol.MkdirAll(runCtx, dir); err != nil {
				return err
			}
		}
		if err := vol.WriteFile(tmpPath, data); err != nil {
			_ = vol.Remove(tmpPath)
			return err
		}
		if err := vol.Rename(runCtx, tmpPath, relPath); err != nil {
			_ = vol.Remove(tmpPath)
			return err
		}
		return vol.Sync()
	})
}

// Remove implements agentapi.ContentFS on writable FESDATA3 ext4.
func (s *programStorageController) Remove(ctx context.Context, relPath string) error {
	if !fs.ValidPath(relPath) {
		return fs.ErrInvalid
	}
	return s.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
		return vol.Remove(relPath)
	})
}

// StatFS implements agentapi.ContentFS on writable FESDATA3 ext4.
func (s *programStorageController) StatFS(ctx context.Context) (uint64, uint64, error) {
	if s == nil {
		return 0, 0, errors.New("storage controller unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writableVol == nil || s.ext4Vol == nil || !s.ext4Vol.Writable() {
		return 0, 0, errors.New("writable ext4 volume unavailable")
	}
	st := s.ext4Vol.StatFS()
	return st.TotalBytes, st.FreeBytes, nil
}

// CheckExt4 runs a read-only integrity check against FESDATA3 under the storage lock.
func (s *programStorageController) CheckExt4(ctx context.Context) (ext4.CheckReport, error) {
	var rep ext4.CheckReport
	err := s.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		var checkErr error
		rep, checkErr = vol.Check(runCtx)
		return checkErr
	})
	return rep, err
}
