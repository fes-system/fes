//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
	"github.com/fes-system/fes/platform/embedded/fesos/nativecatalog"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func newProgramCatalogRemote(iface *network.Interface, timeout time.Duration) (*corecatalog.RemoteClient, error) {
	if iface == nil {
		return nil, errors.New("network interface unavailable")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	resolver, err := network.NewDNSResolverFunc(func(ctx context.Context, name string) (network.DNSAnswer, error) {
		addrs, err := iface.ResolveA(ctx, name, network.DNSConfig{})
		return network.DNSAnswer{Addrs: addrs, TTL: time.Minute}, err
	}, nil)
	if err != nil {
		return nil, err
	}
	client, err := iface.NewHTTPClient(network.TransportConfig{
		TLSConfig:     &tls.Config{},
		Resolver:      resolver,
		WallClock:     func() time.Time { t, _ := de25nano.WallTime(); return t },
		ClientTimeout: timeout,
	})
	if err != nil {
		return nil, err
	}
	return &corecatalog.RemoteClient{HTTPClient: client, BlobHTTPClient: client}, nil
}

type programCatalogCoreStore struct {
	pkgStore *programPackageStore
	backend  *nativefabric.ProgramBackend
	service  *nativefabric.ProgramService
	store    *packagestore.Store
}

func (c *programCatalogCoreStore) InstalledCores(ctx context.Context) (map[string]string, error) {
	out := c.backend.InstalledCorePackages()
	if c.pkgStore != nil {
		if pkgs, err := c.pkgStore.List(ctx); err == nil {
			for _, p := range pkgs {
				if p.Descriptor.Core.ID != "" && p.PackageID != "" {
					out[p.Descriptor.Core.ID] = p.PackageID
				}
			}
		}
		if sels, err := c.pkgStore.Selections(ctx); err == nil {
			for _, sel := range sels {
				if sel.CoreID != "" && sel.PackageID != "" {
					out[sel.CoreID] = sel.PackageID
				}
			}
		}
	}
	return out, nil
}

func (c *programCatalogCoreStore) InstallAndSelect(ctx context.Context, coreID string, archive []byte, ins corepackage.Inspection) error {
	if c.pkgStore == nil {
		return errors.New("writable core package store unavailable")
	}
	installed, _, err := c.pkgStore.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		return err
	}
	if installed.PackageID != ins.PackageID {
		return fmt.Errorf("catalog install: installed package %q does not match %q", installed.PackageID, ins.PackageID)
	}
	if apiErr := c.pkgStore.Select(ctx, coreID, protocol.KitCoreSelectionRequest{PackageID: installed.PackageID}); apiErr != nil {
		return errors.New(apiErr.Message)
	}
	if c.backend != nil && c.store != nil && c.service != nil {
		_ = c.service.RunWithStorage(ctx, func(runCtx context.Context) error {
			return c.backend.RefreshCorePackages(runCtx, c.store)
		})
	}
	return nil
}

func (c *programCatalogCoreStore) RemoveCore(ctx context.Context, coreID string) error {
	if c.pkgStore == nil {
		return errors.New("writable core package store unavailable")
	}
	coreID = strings.TrimSpace(coreID)
	if coreID == "" {
		return errors.New("core ID is required")
	}
	pkgs, err := c.pkgStore.List(ctx)
	if err != nil {
		return err
	}
	sels, err := c.pkgStore.Selections(ctx)
	if err != nil {
		return err
	}
	selectedPkg := ""
	for _, sel := range sels {
		if sel.CoreID == coreID {
			selectedPkg = sel.PackageID
			break
		}
	}
	seen := map[string]bool{}
	var pkgIDs []string
	if selectedPkg != "" {
		seen[selectedPkg] = true
		pkgIDs = append(pkgIDs, selectedPkg)
	}
	for _, p := range pkgs {
		if p.Descriptor.Core.ID == coreID && p.PackageID != "" && !seen[p.PackageID] {
			seen[p.PackageID] = true
			pkgIDs = append(pkgIDs, p.PackageID)
		}
	}
	if selectedPkg == "" && len(pkgIDs) == 0 {
		return fmt.Errorf("core %q is not installed in package store", coreID)
	}
	if selectedPkg != "" {
		removed, apiErr := c.pkgStore.Deselect(ctx, coreID, selectedPkg)
		if apiErr != nil {
			return errors.New(apiErr.Message)
		}
		if !removed {
			return fmt.Errorf("core %q was not deselected", coreID)
		}
	}
	var firstErr error
	for _, pkgID := range pkgIDs {
		if apiErr := c.pkgStore.Remove(ctx, pkgID, nil); apiErr != nil {
			if apiErr.Code == protocol.CodeCorePackageNotFound {
				continue
			}
			if firstErr == nil {
				firstErr = errors.New(apiErr.Message)
			}
		}
	}
	if c.backend != nil && c.store != nil && c.service != nil {
		_ = c.service.RunWithStorage(ctx, func(runCtx context.Context) error {
			return c.backend.RefreshCorePackages(runCtx, c.store)
		})
	}
	return firstErr
}

type programCatalogFileStore struct {
	ctrl *programStorageController
}

func (s *programCatalogFileStore) ReadFile(ctx context.Context, relPath string) ([]byte, error) {
	var data []byte
	err := s.ctrl.runExt4(ctx, func(_ context.Context, vol *ext4.Volume) error {
		var rErr error
		data, rErr = vol.ReadFile(relPath)
		return rErr
	})
	return data, err
}

func (s *programCatalogFileStore) WriteFile(ctx context.Context, relPath string, data []byte) error {
	return s.ctrl.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		if dir := path.Dir(relPath); dir != "." && dir != "/" {
			if err := vol.MkdirAll(runCtx, dir); err != nil {
				return err
			}
		}
		if _, err := vol.Stat(relPath); err == nil {
			if err := vol.ReplaceFile(runCtx, relPath, data); err != nil {
				return err
			}
		} else if errors.Is(err, fs.ErrNotExist) {
			if err := vol.CreateFile(runCtx, relPath, data); err != nil {
				return err
			}
		} else {
			return err
		}
		return vol.Flush()
	})
}

func (s *programCatalogFileStore) RemoveFile(ctx context.Context, relPath string) error {
	return s.ctrl.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		if err := vol.RemoveFile(runCtx, relPath); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		return vol.Flush()
	})
}

func (s *programCatalogFileStore) RemoveAll(ctx context.Context, relDir string) error {
	return s.ctrl.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		if err := removeExt4Recursive(runCtx, vol, relDir); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		return vol.Flush()
	})
}

func (s *programCatalogFileStore) Rename(ctx context.Context, oldPath, newPath string) error {
	return s.ctrl.runExt4(ctx, func(runCtx context.Context, vol *ext4.Volume) error {
		if err := vol.Rename(runCtx, oldPath, newPath); err != nil {
			return err
		}
		return vol.Flush()
	})
}

func removeExt4Recursive(ctx context.Context, vol *ext4.Volume, target string) error {
	entries, err := vol.ReadDir(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		child := path.Join(target, entry.Name())
		if entry.IsDir() {
			if err := removeExt4Recursive(ctx, vol, child); err != nil {
				return err
			}
		} else {
			if err := vol.RemoveFile(ctx, child); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return vol.RemoveDir(ctx, target)
}

func startProgramCatalog(
	app *tenfoot.App,
	iface *network.Interface,
	backend *nativefabric.ProgramBackend,
	service *nativefabric.ProgramService,
	store *packagestore.Store,
	pkgStore *agentapi.FATPackageStore,
	storageCtrl *programStorageController,
	startup *nativefabric.ProgramStartup,
	hasPRShell bool,
) func() {
	if app == nil || backend == nil {
		return func() {}
	}
	var pps *programPackageStore
	if pkgStore != nil && service != nil {
		pps = &programPackageStore{store: pkgStore, service: service}
	}
	var files nativecatalog.FileStore
	writableExt4 := storageCtrl != nil && storageCtrl.WritableExt4()
	if writableExt4 {
		files = &programCatalogFileStore{ctrl: storageCtrl}
	}
	initialRecords := nativefabric.DefaultDE25CoreRecords()
	if startup != nil && startup.CoreRecords != nil {
		initialRecords = startup.CoreRecords
	}
	var initialRooms []rooms.Pack
	roomsLabel := ""
	var initialThemes []theme.InstalledTheme
	if startup != nil {
		initialRooms = startup.Rooms
		roomsLabel = startup.RoomsLabel
		initialThemes = startup.Themes
	}
	svc := nativecatalog.New(context.Background(), nativecatalog.Config{
		Remote: func() (*corecatalog.RemoteClient, error) {
			return newProgramCatalogRemote(iface, 30*time.Second)
		},
		WallClockReady: func() bool {
			_, ok := de25nano.WallTime()
			return ok
		},
		Channel: app.UpdateChannel,
		Capabilities: func(context.Context) (corecatalog.RuntimeCapabilities, error) {
			return nativefabric.DE25RuntimeCapabilities(hasPRShell), nil
		},
		Cores: &programCatalogCoreStore{
			pkgStore: pps,
			backend:  backend,
			service:  service,
			store:    store,
		},
		Files:              files,
		ActiveThemeName:    app.ActiveThemeName,
		ApplyThemeBySpec:   app.ApplyThemeBySpec,
		ActiveRoomID:       app.ActiveRoomID,
		InitialRooms:       initialRooms,
		InitialThemes:      initialThemes,
		InitialCoreRecords: initialRecords,
		OnRoomsChanged: func(next []rooms.Pack) {
			app.SetRooms(rooms.NewIndex(rooms.Examples(), next), roomsLabel)
		},
		OnThemesChanged: func(next []theme.InstalledTheme) {
			app.SetInstalledThemes(next)
		},
		OnCoreRecordsChanged: func(next []corecatalog.CoreRecord) {
			backend.SetCoreOptionRecords(next)
			app.SetCoreRecords(next)
		},
		Log: func(format string, args ...any) {
			fmt.Printf("FES_NATIVE_CATALOG "+format+"\n", args...)
		},
	})
	// Restore exact-package metadata on offline boots without offering a
	// network catalog when there is no interface.
	if iface == nil {
		_ = svc.Close()
		return func() {}
	}
	app.SetCatalogService(svc)
	app.SetCatalogSourcesService(svc)
	app.SetCatalogChannelSetter(svc.SetChannel)
	fmt.Printf("FES_NATIVE_CATALOG_READY channel=%s writable_cores=%t writable_ext4=%t\n",
		app.UpdateChannel(), pps != nil, writableExt4)
	return func() {
		_ = svc.Close()
	}
}
