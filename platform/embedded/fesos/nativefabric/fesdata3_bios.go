// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/systems"
)

// FESData3BIOSDir returns the virtual FESDATA3 path (e.g. "fesdata3/games/zx81/BIOS")
// and ext4-relative directory path (e.g. "games/zx81/BIOS") for system's BIOS folder.
func FESData3BIOSDir(system protocol.System) (fesDir, relDir string, ok bool) {
	sysID := string(system)
	for _, scan := range fesData3SystemScans {
		if scan.system == sysID {
			dir := scan.dirs[0] + "/" + contentpage.BIOSFolder
			return dir, strings.TrimPrefix(dir, FESData3MountPrefix+"/"), true
		}
	}
	if protocol.ValidateGameID(sysID) != nil {
		return "", "", false
	}
	rel := "games/" + sysID + "/" + contentpage.BIOSFolder
	return FESData3MountPrefix + "/" + rel, rel, true
}

// ScanFESData3BIOSSizes walks per-system BIOS folders (<games>/<sys>/BIOS) and
// shared BIOS roots (BIOS/<sys> and games/BIOS/<sys>) on fsys using
// systems.SortBIOSFolderFS, returning sorted, deduplicated regular file sizes
// keyed by system ID.
func ScanFESData3BIOSSizes(ctx context.Context, fsys fs.FS) map[string][]int64 {
	if fsys == nil || (ctx != nil && ctx.Err() != nil) {
		return nil
	}
	shared := make(map[protocol.System][]string)
	for _, root := range []string{"BIOS", "games/BIOS"} {
		classified, err := systems.SortBIOSFolderFS(fsys, root)
		if err != nil {
			continue
		}
		for sys, dirs := range classified {
			for _, d := range dirs {
				if !slices.Contains(shared[sys], d) {
					shared[sys] = append(shared[sys], d)
				}
			}
		}
	}
	seenSys := make(map[protocol.System]bool)
	var allSystems []protocol.System
	addSys := func(sys protocol.System) {
		if sys != "" && !seenSys[sys] {
			seenSys[sys] = true
			allSystems = append(allSystems, sys)
		}
	}
	for _, spec := range FESData3Systems() {
		addSys(protocol.System(spec.ID))
	}
	for _, spec := range protocol.SystemBIOSes {
		addSys(spec.System)
	}
	for sys := range shared {
		addSys(sys)
	}

	out := make(map[string][]int64)
	for _, sys := range allSystems {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		var dirs []string
		if _, relDir, ok := FESData3BIOSDir(sys); ok {
			dirs = append(dirs, relDir)
		}
		for _, d := range shared[sys] {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
		var sizes []int64
		for _, dir := range dirs {
			entries, err := fs.ReadDir(fsys, path.Clean(strings.TrimPrefix(dir, "/")))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				name := entry.Name()
				if entry.IsDir() || strings.HasPrefix(name, ".") {
					continue
				}
				info, err := entry.Info()
				if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
					continue
				}
				sizes = append(sizes, info.Size())
			}
		}
		if len(sizes) > 0 {
			slices.Sort(sizes)
			sizes = slices.Compact(sizes)
			out[string(sys)] = sizes
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// InspectInstalledDescriptors reads only manifest.toml from each unique machine
// package archive in entries using store.ReadDataPrefix. Unreadable or missing
// entries are skipped unless the storage lease itself is no longer active.
func InspectInstalledDescriptors(ctx context.Context, store *packagestore.Store, entries []ProgramEntry) []corepackage.Descriptor {
	if ctx == nil || store == nil {
		return nil
	}
	seenPkg := make(map[string]bool, len(entries))
	out := make([]corepackage.Descriptor, 0, len(entries))
	for _, e := range entries {
		if ctx.Err() != nil {
			break
		}
		if programEntryKind(e) != "machine" {
			continue
		}
		if e.Request.PackageID == "" || seenPkg[e.Request.PackageID] {
			continue
		}
		seenPkg[e.Request.PackageID] = true
		prefix, err := store.ReadDataPrefix(ctx, e.Request.Path, corepackage.MaxManifestSize+4096)
		if err != nil {
			if _, activeErr := store.ActiveReceipt(); activeErr != nil {
				break
			}
			continue
		}
		desc, err := corepackage.ReadArchiveDescriptor(bytes.NewReader(prefix))
		if err != nil {
			continue
		}
		out = append(out, desc)
	}
	return out
}

// CoreFirmwareSizes returns each core's declared firmware source size in bytes
// (from [rom] or the first firmware [[roms]] entry) keyed by core ID.
func CoreFirmwareSizes(descriptors []corepackage.Descriptor) map[string]int64 {
	out := make(map[string]int64)
	for _, d := range descriptors {
		if d.Core.ID == "" {
			continue
		}
		if d.ROM != nil && d.ROM.Role == protocol.FirmwareRole && d.ROM.SourceSize > 0 {
			out[d.Core.ID] = d.ROM.SourceSize
			continue
		}
		for _, rom := range d.ROMs {
			if rom.Role == protocol.FirmwareRole && rom.SourceSize > 0 {
				out[d.Core.ID] = rom.SourceSize
				break
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
