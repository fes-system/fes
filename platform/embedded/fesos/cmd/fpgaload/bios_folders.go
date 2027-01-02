//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"sync"

	"github.com/fes-system/fes/platform/embedded/fesos/contentpage"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/sources/software/hostclient"
)

type nativeBIOSFoldersProvider struct {
	service   *nativefabric.ProgramService
	lease     *sdcontrol.Session
	biosStore *contentpage.BIOSStore
	cpStorage contentpage.BIOSProvider

	mu      sync.Mutex
	folders []string
}

func newNativeBIOSFoldersProvider(
	service *nativefabric.ProgramService,
	lease *sdcontrol.Session,
	biosStore *contentpage.BIOSStore,
	cpStorage contentpage.BIOSProvider,
	initial []string,
) *nativeBIOSFoldersProvider {
	p := &nativeBIOSFoldersProvider{
		service:   service,
		lease:     lease,
		biosStore: biosStore,
		cpStorage: cpStorage,
	}
	p.mu.Lock()
	for _, raw := range initial {
		if clean, _, ok := nativefabric.NormalizeBIOSFolderPath(raw); ok && !slices.Contains(p.folders, clean) {
			p.folders = append(p.folders, clean)
		}
	}
	p.applyRootsLocked()
	p.mu.Unlock()
	return p
}

func (p *nativeBIOSFoldersProvider) applyRootsLocked() {
	rels := make([]string, 0, len(p.folders))
	for _, full := range p.folders {
		if _, rel, ok := nativefabric.NormalizeBIOSFolderPath(full); ok && rel != "" {
			rels = append(rels, rel)
		}
	}
	nativefabric.SetExtraBIOSRoots(rels)
	if p.biosStore != nil {
		p.biosStore.SetExtraBIOSRoots(rels)
	}
}

func (p *nativeBIOSFoldersProvider) persist(ctx context.Context, folders []string) error {
	if programWritableVol == nil || p.service == nil {
		return nil
	}
	if len(folders) == 0 {
		return runWithShellStorage(ctx, p.service, p.lease, func(rCtx context.Context) error {
			if err := programWritableVol.RemoveFile(rCtx, nativefabric.BIOSFoldersConfigPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return programWritableVol.Flush()
		})
	}
	raw, err := nativefabric.EncodeBIOSFolders(folders)
	if err != nil {
		return err
	}
	return runWithShellStorage(ctx, p.service, p.lease, func(rCtx context.Context) error {
		return writeShellFATFile(rCtx, nativefabric.BIOSFoldersConfigPath, raw)
	})
}

func (p *nativeBIOSFoldersProvider) buildList(ctx context.Context, folders []string) hostclient.BIOSFolders {
	out := make([]hostclient.BIOSFolder, 0, len(folders))
	states := make(map[string]string, len(folders))
	if p.cpStorage != nil && len(folders) > 0 {
		_ = p.cpStorage.WithDataFS(ctx, func(fsys fs.FS) error {
			for _, full := range folders {
				_, rel, ok := nativefabric.NormalizeBIOSFolderPath(full)
				if !ok || rel == "" {
					states[full] = "offline"
					continue
				}
				if info, err := fs.Stat(fsys, rel); err == nil && info.IsDir() {
					states[full] = "read"
				} else {
					states[full] = "offline"
				}
			}
			return nil
		})
	}
	for _, full := range folders {
		st := states[full]
		if st == "" {
			st = "read"
		}
		out = append(out, hostclient.BIOSFolder{
			Path:   full,
			Chosen: true,
			State:  st,
		})
	}
	return hostclient.BIOSFolders{
		Folders: out,
		Offers:  []hostclient.BIOSShareOffer{},
	}
}

func (p *nativeBIOSFoldersProvider) ListBIOSFolders(ctx context.Context, _ bool) (hostclient.BIOSFolders, error) {
	p.mu.Lock()
	snap := append([]string(nil), p.folders...)
	p.mu.Unlock()
	return p.buildList(ctx, snap), nil
}

func (p *nativeBIOSFoldersProvider) ChooseBIOSFolder(ctx context.Context, folderPath string) (hostclient.BIOSFolders, error) {
	clean, _, ok := nativefabric.NormalizeBIOSFolderPath(folderPath)
	if !ok {
		return hostclient.BIOSFolders{}, nativefabric.ErrInvalidShareRequest
	}
	p.mu.Lock()
	next := append([]string(nil), p.folders...)
	if !slices.Contains(next, clean) {
		next = append(next, clean)
	}
	p.mu.Unlock()
	if err := p.persist(ctx, next); err != nil {
		return hostclient.BIOSFolders{}, err
	}
	p.mu.Lock()
	p.folders = next
	p.applyRootsLocked()
	p.mu.Unlock()
	if p.cpStorage != nil {
		p.cpStorage.OnBIOSUpdated(ctx)
	}
	return p.buildList(ctx, next), nil
}

func (p *nativeBIOSFoldersProvider) ForgetBIOSFolder(ctx context.Context, folderPath string) (hostclient.BIOSFolders, error) {
	clean, _, ok := nativefabric.NormalizeBIOSFolderPath(folderPath)
	if !ok {
		return hostclient.BIOSFolders{}, nativefabric.ErrInvalidShareRequest
	}
	p.mu.Lock()
	idx := slices.Index(p.folders, clean)
	if idx < 0 {
		p.mu.Unlock()
		return hostclient.BIOSFolders{}, nativefabric.ErrUnknownBIOSFolder
	}
	next := make([]string, 0, len(p.folders)-1)
	next = append(next, p.folders[:idx]...)
	next = append(next, p.folders[idx+1:]...)
	p.mu.Unlock()
	if err := p.persist(ctx, next); err != nil {
		return hostclient.BIOSFolders{}, err
	}
	p.mu.Lock()
	p.folders = next
	p.applyRootsLocked()
	p.mu.Unlock()
	if p.cpStorage != nil {
		p.cpStorage.OnBIOSUpdated(ctx)
	}
	return p.buildList(ctx, next), nil
}
