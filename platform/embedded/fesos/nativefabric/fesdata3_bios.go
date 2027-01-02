// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/corepackage"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romfiles"
	"github.com/fes-system/fes/sources/software/systems"
)

// FESData3BIOSDir returns the virtual FESDATA3 path (e.g. "fesdata3/games/zx81/BIOS")
// and ext4-relative directory path (e.g. "games/zx81/BIOS") for system's BIOS folder.
// Both protocol.DreamcastPlatform ("dc") and "dreamcast" resolve to fesdata3/games/dc/BIOS.
func FESData3BIOSDir(system protocol.System) (fesDir, relDir string, ok bool) {
	sysID := string(system)
	if system == protocol.DreamcastPlatform || sysID == "dreamcast" {
		return FESData3GamesRoot + "/dc/" + contentpage.BIOSFolder, "games/dc/" + contentpage.BIOSFolder, true
	}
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

var (
	extraBIOSRootsMu sync.RWMutex
	extraBIOSRoots   []string
)

// SetExtraBIOSRoots registers player-picked BIOS folder roots (relative to
// FESDATA3, or prefixed with "smb0/" for mounted network shares) for both
// inventory scans and launch-time firmware loaders.
func SetExtraBIOSRoots(roots []string) {
	cleaned := make([]string, 0, len(roots))
	for _, raw := range roots {
		r := path.Clean(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
		if !fs.ValidPath(r) || r == "." || slices.Contains(cleaned, r) {
			continue
		}
		cleaned = append(cleaned, r)
	}
	extraBIOSRootsMu.Lock()
	extraBIOSRoots = cleaned
	extraBIOSRootsMu.Unlock()
}

// ExtraBIOSRoots returns a snapshot of the registered extra BIOS folder roots.
func ExtraBIOSRoots() []string {
	extraBIOSRootsMu.RLock()
	out := append([]string(nil), extraBIOSRoots...)
	extraBIOSRootsMu.RUnlock()
	return out
}

func dreamcastBIOSDirs() []string {
	dirs := []string{
		FESData3GamesRoot + "/dc/" + contentpage.BIOSFolder,
		FESData3MountPrefix + "/" + contentpage.BIOSFolder + "/dc",
		FESData3GamesRoot + "/" + contentpage.BIOSFolder + "/dc",
	}
	for _, rel := range ExtraBIOSRoots() {
		base := FESData3MountPrefix + "/" + rel
		if strings.HasPrefix(rel, SMBMountPrefix+"/") {
			base = rel
		}
		for _, cand := range []string{base + "/dc", base + "/dreamcast", base} {
			if !slices.Contains(dirs, cand) {
				dirs = append(dirs, cand)
			}
		}
	}
	return dirs
}

// readDreamcastFirmware reads Dreamcast's BIOS or flash of size bytes: a plain
// file or one in a ZIP, in its BIOS folders (games/dc/BIOS, BIOS/dc,
// games/BIOS/dc) or at legacyPath. Of several it takes the one of the highest
// rank, and the first of those. It is fs.ErrNotExist when there is none, and
// another error when legacyPath is all there is and isn't one.
func readDreamcastFirmware(ctx context.Context, store *packagestore.Store, size int64, legacyPath string, rank func([]byte) int) ([]byte, error) {
	var best []byte
	bestRank := 0
	try := func(name string) error {
		info, err := store.StatDataFile(ctx, name)
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= contentpage.SystemBIOSMaxBytes &&
			(info.Size() == size || romfiles.IsZIP(name)) {
			var raw, data []byte
			if raw, err = store.ReadDataFile(ctx, name, info.Size()); err == nil {
				if data, err = dc.ReadFirmware(bytes.NewReader(raw), int64(len(raw)), size); err == nil {
					if r := rank(data); best == nil || r > bestRank {
						best, bestRank = data, r
					}
				}
			}
		}
		// A file that can't be read is passed over, a lost lease is not.
		_, err = store.ActiveReceipt()
		return err
	}
	for _, dir := range dreamcastBIOSDirs() {
		entries, err := store.ReadDataDir(ctx, dir)
		if err != nil {
			if _, activeErr := store.ActiveReceipt(); activeErr != nil {
				return nil, activeErr
			}
			continue
		}
		var names []string
		for _, entry := range entries {
			if !entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				names = append(names, entry.Name())
			}
		}
		sort.SliceStable(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
		for _, name := range names {
			if err := try(dir + "/" + name); err != nil {
				return nil, err
			}
		}
	}
	if best == nil {
		if err := try(legacyPath); err != nil {
			return nil, err
		}
	}
	if best == nil {
		if _, err := store.StatDataFile(ctx, legacyPath); err == nil {
			return nil, fmt.Errorf("Dreamcast expects a %d-byte %s", size, legacyPath)
		}
		return nil, errors.Join(fs.ErrNotExist, ctx.Err())
	}
	return best, ctx.Err()
}

// ScanFESData3BIOSSizes walks per-system BIOS folders (<games>/<sys>/BIOS),
// shared BIOS roots (BIOS/<sys> and games/BIOS/<sys>), and legacy Dreamcast
// firmware/dc on fsys using systems.SortBIOSFolderFS, returning sorted,
// deduplicated firmware sizes keyed by system ID (Dreamcast under "dc").
// Single-member ZIP archives report the contained member's uncompressed size.
func ScanFESData3BIOSSizes(ctx context.Context, fsys fs.FS) map[string][]int64 {
	sizes, _ := ScanFESData3BIOSSizesAndMissing(ctx, fsys)
	return sizes
}

type biosFolderFile struct {
	name string
	size int64
}

// ScanFESData3BIOSSizesAndMissing walks the same BIOS folders as
// ScanFESData3BIOSSizes and returns both the per-system firmware sizes and
// the core IDs whose required system BIOS is missing (matching FogCast's
// CoresMissingBIOS rules and exceptions).
func ScanFESData3BIOSSizesAndMissing(ctx context.Context, fsys fs.FS) (map[string][]int64, []string) {
	if fsys == nil || (ctx != nil && ctx.Err() != nil) {
		return nil, nil
	}
	shared := make(map[protocol.System][]string)
	extra := ExtraBIOSRoots()
	roots := make([]string, 0, 2+len(extra))
	roots = append(roots, "BIOS", "games/BIOS")
	for _, r := range extra {
		if !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	for _, root := range roots {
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
		if sys == "dreamcast" {
			sys = protocol.DreamcastPlatform
		}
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
	// Player-picked folders may also hold BIOS files directly at the top level.
	for _, root := range extra {
		if info, statErr := fs.Stat(fsys, root); statErr != nil || !info.IsDir() {
			continue
		}
		for _, sys := range allSystems {
			if !slices.Contains(shared[sys], root) {
				shared[sys] = append(shared[sys], root)
			}
		}
	}

	out := make(map[string][]int64)
	filesBySys := make(map[protocol.System][][]biosFolderFile)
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
		if sys == protocol.DreamcastPlatform && !slices.Contains(dirs, "firmware/dc") {
			dirs = append(dirs, "firmware/dc")
		}
		var sizes []int64
		for _, dir := range dirs {
			cleanDir := path.Clean(strings.TrimPrefix(dir, "/"))
			entries, err := fs.ReadDir(fsys, cleanDir)
			if err != nil {
				continue
			}
			var folderFiles []biosFolderFile
			for _, entry := range entries {
				name := entry.Name()
				if entry.IsDir() || strings.HasPrefix(name, ".") {
					continue
				}
				info, err := entry.Info()
				if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
					continue
				}
				if romfiles.IsZIP(name) {
					if info.Size() <= contentpage.SystemBIOSMaxBytes {
						if memberName, sz, ok := singleZIPMemberInfoFS(fsys, path.Join(cleanDir, name), info.Size()); ok {
							sizes = append(sizes, sz)
							folderFiles = append(folderFiles, biosFolderFile{name: memberName, size: sz})
						}
					}
					continue
				}
				sizes = append(sizes, info.Size())
				folderFiles = append(folderFiles, biosFolderFile{name: name, size: info.Size()})
			}
			if len(folderFiles) > 0 {
				filesBySys[sys] = append(filesBySys[sys], folderFiles)
			}
		}
		if len(sizes) > 0 {
			slices.Sort(sizes)
			sizes = slices.Compact(sizes)
			out[string(sys)] = sizes
		}
	}
	if len(out) == 0 {
		out = nil
	}
	if ctx != nil && ctx.Err() != nil {
		return out, nil
	}
	plays32X := hasFESData332XGamesDir(fsys)
	var missing []string
	for _, spec := range protocol.SystemBIOSes {
		if spec.System == protocol.PceCDPlatform {
			continue // its cores also play HuCards, which need no BIOS
		}
		if spec.System == protocol.MegaCDPlatform && plays32X {
			continue // its core also plays 32X cartridges, which need no Mega CD BIOS
		}
		if !hasSystemBIOSInFolders(spec, filesBySys[spec.System]) {
			missing = append(missing, spec.Cores...)
		}
	}
	return out, missing
}

func hasFESData332XGamesDir(fsys fs.FS) bool {
	for _, dir := range []string{"games/" + string(protocol.Sega32XPlatform), "games/sega32x"} {
		if info, err := fs.Stat(fsys, dir); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func hasSystemBIOSInFolders(spec protocol.SystemBIOS, folders [][]biosFolderFile) bool {
	if len(spec.Parts) == 0 {
		return true
	}
	if len(spec.Parts[0].Names) == 0 {
		for _, folder := range folders {
			for _, f := range folder {
				if slices.Contains(spec.Parts[0].Sizes, f.size) {
					return true
				}
			}
		}
		return false
	}
	for _, folder := range folders {
		complete := true
		for _, part := range spec.Parts {
			if part.Optional {
				continue
			}
			if !folderHasBIOSPart(folder, part) {
				complete = false
				break
			}
		}
		if complete {
			return true
		}
	}
	return false
}

func folderHasBIOSPart(folder []biosFolderFile, part protocol.SystemBIOSPart) bool {
	if len(part.Names) > 0 {
		for _, wantName := range part.Names {
			for _, f := range folder {
				if strings.EqualFold(f.name, wantName) && slices.Contains(part.Sizes, f.size) {
					return true
				}
			}
		}
		return false
	}
	for _, f := range folder {
		if slices.Contains(part.Sizes, f.size) {
			return true
		}
	}
	return false
}

func singleZIPMemberInfoFS(fsys fs.FS, filePath string, maxSize int64) (string, int64, bool) {
	f, err := fsys.Open(filePath)
	if err != nil {
		return "", 0, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || int64(len(raw)) > maxSize {
		return "", 0, false
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", 0, false
	}
	var match *zip.File
	for _, member := range zr.File {
		base := path.Base(member.Name)
		if !member.Mode().IsRegular() || strings.HasPrefix(base, ".") {
			continue
		}
		if match != nil {
			return "", 0, false
		}
		match = member
	}
	if match == nil || match.UncompressedSize64 == 0 {
		return "", 0, false
	}
	return path.Base(match.Name), int64(match.UncompressedSize64), true
}

// coreInventory includes selected MiSTer packages that need game media. They
// must be visible to the BIOS picker without becoming standalone programs.
type coreInventory struct {
	descriptors   []corepackage.Descriptor
	firmwareSizes map[string]int64
	biosCores     []nativeLocalCore
}

func inspectCoreInventory(ctx context.Context, store *packagestore.Store, entries []ProgramEntry) (coreInventory, error) {
	var inv coreInventory
	// Read one bounded header per selected BIOS core. A usable FAT selection
	// takes precedence over the same core on the Linux data partition.
	seen := make(map[string]bool)
	for _, src := range []struct{ file, dir string }{
		{FATCorePackageSelections, FATCorePackageArchives},
		{FESData3CoreLibrarySelections, FESData3CoreLibraryArchives},
	} {
		doc, err := readCoreSelections(ctx, store, src.file)
		if err != nil {
			return coreInventory{}, err
		}
		for _, sel := range doc.Selections {
			if err := ctx.Err(); err != nil {
				return coreInventory{}, err
			}
			if !strings.HasPrefix(sel.CoreID, "mister.") || !nonzeroDigest(sel.PackageID) || seen[sel.CoreID] {
				continue
			}
			if _, ok := protocol.SystemBIOSForCore(sel.CoreID); !ok {
				continue
			}
			desc, err := readCoreDescriptor(ctx, store, src.dir+"/"+sel.PackageID+".fcore")
			if err != nil || desc.Core.ID != sel.CoreID || runtimeadmission.CheckDE25MisterShellContract(desc) != nil {
				if _, activeErr := store.ActiveReceipt(); activeErr != nil {
					return coreInventory{}, activeErr
				}
				continue
			}
			seen[sel.CoreID] = true
			inv.descriptors = append(inv.descriptors, desc)
			inv.biosCores = append(inv.biosCores, nativeLocalCore{
				CoreID: sel.CoreID, PackageID: sel.PackageID, Name: desc.Core.Name, ABI: desc.ABI.ID,
				Needs: "media", Block: "Choose a game for this system.",
			})
		}
	}
	for _, desc := range InspectInstalledDescriptors(ctx, store, entries) {
		if !seen[desc.Core.ID] {
			inv.descriptors = append(inv.descriptors, desc)
		}
	}
	if _, err := store.ActiveReceipt(); err != nil {
		return coreInventory{}, err
	}
	inv.firmwareSizes = CoreFirmwareSizes(inv.descriptors)
	return inv, ctx.Err()
}

func readCoreDescriptor(ctx context.Context, store *packagestore.Store, file string) (corepackage.Descriptor, error) {
	prefix, err := store.ReadDataPrefix(ctx, file, corepackage.MaxManifestSize+4096)
	if err != nil {
		return corepackage.Descriptor{}, err
	}
	return corepackage.ReadArchiveDescriptor(bytes.NewReader(prefix))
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
		desc, err := readCoreDescriptor(ctx, store, e.Request.Path)
		if err != nil {
			if _, activeErr := store.ActiveReceipt(); activeErr != nil {
				break
			}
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

const (
	n64BootBytes     = 2 << 10
	n64BootROMBytes  = n64BootBytes - 64
	n64HeaderBytes   = 64
	n64CountryOffset = 0x3e
)

type n64BootSpec struct {
	names []string
	index uint32
}

var (
	n64NTSCBoot = n64BootSpec{names: []string{"boot.rom", "pif.ntsc.rom"}, index: 0x00}
	n64PALBoot  = n64BootSpec{names: []string{"boot1.rom", "pif.pal.rom"}, index: 0x40}
)

func n64BIOSDirs() []string {
	dirs := []string{
		FESData3GamesRoot + "/n64/" + contentpage.BIOSFolder,
		FESData3MountPrefix + "/" + contentpage.BIOSFolder + "/n64",
		FESData3GamesRoot + "/" + contentpage.BIOSFolder + "/n64",
	}
	for _, rel := range ExtraBIOSRoots() {
		base := FESData3MountPrefix + "/" + rel
		if strings.HasPrefix(rel, SMBMountPrefix+"/") {
			base = rel
		}
		for _, cand := range []string{base + "/n64", base} {
			if !slices.Contains(dirs, cand) {
				dirs = append(dirs, cand)
			}
		}
	}
	return dirs
}

func n64CountryCode(header []byte) (byte, error) {
	if len(header) < n64HeaderBytes {
		return 0, errors.New("native fabric: N64 cartridge ends in its header")
	}
	switch binary.BigEndian.Uint32(header) {
	case 0x80371240: // .z64
		return header[n64CountryOffset], nil
	case 0x37804012: // .v64
		return header[n64CountryOffset^1], nil
	case 0x40123780: // .n64
		return header[n64CountryOffset^3], nil
	}
	return 0, errors.New("native fabric: not an N64 cartridge dump (.z64, .v64 or .n64)")
}

func readN64BootFromStore(ctx context.Context, store *packagestore.Store, spec n64BootSpec) ([]byte, error) {
	if store == nil {
		return nil, fs.ErrNotExist
	}
	for _, dir := range n64BIOSDirs() {
		entries, err := store.ReadDataDir(ctx, dir)
		if err != nil {
			if _, activeErr := store.ActiveReceipt(); activeErr != nil {
				return nil, activeErr
			}
			continue
		}
		for _, want := range spec.names {
			for _, entry := range entries {
				if entry.IsDir() || !strings.EqualFold(entry.Name(), want) {
					continue
				}
				full := dir + "/" + entry.Name()
				info, statErr := store.StatDataFile(ctx, full)
				if statErr != nil || !info.Mode().IsRegular() {
					if _, activeErr := store.ActiveReceipt(); activeErr != nil {
						return nil, activeErr
					}
					continue
				}
				if info.Size() != n64BootBytes && info.Size() != n64BootROMBytes {
					return nil, fmt.Errorf("native fabric: N64 boot ROM %s must be %d or %d bytes", entry.Name(), n64BootROMBytes, n64BootBytes)
				}
				data, readErr := store.ReadDataFile(ctx, full, info.Size())
				if readErr != nil {
					if _, activeErr := store.ActiveReceipt(); activeErr != nil {
						return nil, activeErr
					}
					return nil, readErr
				}
				return data[:n64BootROMBytes], nil
			}
		}
	}
	return nil, fmt.Errorf("native fabric: N64 firmware folder needs %s: %w", strings.Join(spec.names, " or "), fs.ErrNotExist)
}

// prepareMisterN64 ensures program.tape carries the required N64 PIF boot ROM
// (matching sources/FogCast/catalog/n64.go OpenN64) inside a FESBOOT1 envelope
// while storage is still active. Cartridges that already include FESBOOT1 boot
// entries (for example host-streamed launches) are left unchanged.
func prepareMisterN64(ctx context.Context, store *packagestore.Store, program *selectedProgram) error {
	if program == nil || len(program.tape) == 0 {
		return nil
	}
	cartridge, err := mistershell.ParseCartridgeLimit(program.tape, mistershell.N64MaximumBytes)
	if err != nil {
		return err
	}
	if len(cartridge.Game()) != len(program.tape) {
		return nil
	}
	game := cartridge.Game()
	country, err := n64CountryCode(game)
	if err != nil {
		return err
	}
	pal := strings.ContainsRune("DFHILPSUWXYZ", rune(country))
	var entries, roms []byte
	var count uint32
	for _, spec := range []n64BootSpec{n64NTSCBoot, n64PALBoot} {
		data, readErr := readN64BootFromStore(ctx, store, spec)
		if errors.Is(readErr, fs.ErrNotExist) && pal != (spec.index == n64PALBoot.index) {
			continue
		}
		if readErr != nil {
			return readErr
		}
		entries = binary.LittleEndian.AppendUint32(entries, spec.index)
		entries = binary.LittleEndian.AppendUint32(entries, uint32(len(data)))
		roms = append(roms, data...)
		count++
	}
	prefix := binary.LittleEndian.AppendUint32([]byte("FESBOOT1"), count)
	prefix = append(append(prefix, entries...), roms...)
	if len(prefix)+len(game) > mistershell.N64MaximumBytes {
		return fmt.Errorf("native fabric: N64 cartridge with PIF boot ROM exceeds %d bytes", mistershell.N64MaximumBytes)
	}
	combined := make([]byte, len(prefix)+len(game))
	copy(combined, prefix)
	copy(combined[len(prefix):], game)
	program.tape = combined
	return nil
}
