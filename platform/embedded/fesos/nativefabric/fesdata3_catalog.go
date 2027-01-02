// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/systems"
)

const (
	// FESData3MountPrefix is the mount point for Linux's ext4 FESDATA3 partition.
	FESData3MountPrefix = "fesdata3"
	// FESData3CoreLibrarySelections is Linux's durable core selection manifest on FESDATA3.
	FESData3CoreLibrarySelections = "fesdata3/core-library/selections.json"
	// FESData3CoreLibraryArchives is Linux's core archive directory on FESDATA3.
	FESData3CoreLibraryArchives = "fesdata3/core-library/archives"
	// FATCorePackageSelections is the FAT32 agent package store selection manifest.
	FATCorePackageSelections = "FES/COREPKGS/SELECTIONS.JSON"
	// FATCorePackageArchives is the FAT32 agent package archive directory.
	FATCorePackageArchives = "FES/COREPKGS"
	// FESData3GamesRoot is Linux's shared user media library root on FESDATA3.
	FESData3GamesRoot = "fesdata3/games"
	// FESData3DiskImagesRoot is Linux's shared PC disk image root on FESDATA3.
	FESData3DiskImagesRoot = "fesdata3/disk-images"
)

type fesData3SelectionFile struct {
	Version    int `json:"version"`
	Selections []struct {
		CoreID    string `json:"core_id"`
		PackageID string `json:"package_id"`
	} `json:"selections"`
}

var de25CoreTitles = map[string]string{
	protocol.DreamcastCore: "Dreamcast",
	"fes.zx81":             "ZX81",
	"fes.spectrum":         "ZX Spectrum",
	"fes.atari-st":         "Atari ST",
	"fes.c64":              "Commodore 64",
	"fes.pcxt-dos":         "PC/XT",
	"fes.ramtest":          "RAM Tester",
	"fes.pc286":            "PC 286",
	"fes.pc386":            "PC 386",
	"fes.pcp5":             "PC P5",
	"fes.neogeo":           "Neo Geo",
	"fes.amiga":            "Amiga",
}

// misterCartridgeCoreSystems maps actual MiSTer shell package core IDs to the
// logical FESDATA3 system IDs each core launches.
var misterCartridgeCoreSystems = map[string][]string{
	"mister.megadrive":        {string(protocol.SystemMegaDrive)},
	"mister.snes":             {string(protocol.SystemSNES)},
	"mister.nes":              {string(protocol.SystemNES)},
	"mister.gameboy":          {string(protocol.SystemGameBoy), string(protocol.SystemGameBoyColor)},
	"mister.gba":              {string(protocol.SystemGBA)},
	"mister.sms":              {string(protocol.SystemSMS), string(protocol.SystemGameGear)},
	"mister.pce":              {string(protocol.SystemPCE)},
	protocol.MisterFesPCECore: {string(protocol.SystemPCE)},
	"mister.atari2600":        {string(protocol.SystemAtari2600)},
	"mister.atari7800":        {string(protocol.SystemAtari7800)},
	"mister.coleco":           {string(protocol.SystemColecoVision), string(protocol.SystemSG1000)},
	"mister.lynx":             {string(protocol.SystemAtariLynx)},
	"mister.wonderswan":       {string(protocol.SystemWonderSwan), string(protocol.SystemWonderSwanColor)},
	"mister.intv":             {string(protocol.SystemIntellivision)},
	protocol.MisterN64Core:    {string(protocol.N64Platform)},
}

var sharedSystemTargets = map[string][]string{
	string(protocol.SystemGameBoy):      {string(protocol.SystemGameBoy), string(protocol.SystemGameBoyColor)},
	string(protocol.SystemSMS):          {string(protocol.SystemSMS), string(protocol.SystemGameGear)},
	string(protocol.SystemColecoVision): {string(protocol.SystemColecoVision), string(protocol.SystemSG1000)},
	string(protocol.SystemWonderSwan):   {string(protocol.SystemWonderSwan), string(protocol.SystemWonderSwanColor)},
}

func isSelectableDE25StandardCore(coreID string) bool {
	if _, ok := misterCartridgeCoreSystems[coreID]; ok {
		return true
	}
	if !strings.HasPrefix(coreID, "fes.") || coreID == "fes.menu" {
		return false
	}
	if spec, ok := runtimeadmission.FindDE25StandardCore(coreID); ok {
		return spec.FirmwareBytes[0] == 0
	}
	return true
}

func coreDisplayTitle(coreID, id string) string {
	if title, ok := de25CoreTitles[coreID]; ok {
		return title
	}
	return id
}

func systemDisplayTitle(system string) string {
	if title, ok := de25CoreTitles["fes."+system]; ok {
		return title
	}
	if row, ok := systems.Lookup(protocol.System(system)); ok && row.Label != "" {
		return row.Label
	}
	return system
}

func cloneProgramEntries(initial []ProgramEntry) ([]ProgramEntry, map[string]bool, error) {
	if len(initial) > MaxProgramEntries {
		return nil, nil, ErrProgramSession
	}
	entries := make([]ProgramEntry, 0, len(initial))
	seenID := map[string]bool{}
	for _, e := range initial {
		if !validProgramEntry(e) || seenID[e.ID] {
			return nil, nil, ErrProgramSession
		}
		seenID[e.ID] = true
		e.Request.Sources = append([]packagestore.Source(nil), e.Request.Sources...)
		e.Request.Parts = append([]packagestore.Part(nil), e.Request.Parts...)
		entries = append(entries, e)
	}
	return entries, seenID, nil
}

// ReadFESData3CoreLibrary discovers Linux-selected DE25 standard core packages
// on an attached FESDATA3 volume and merges any missing entries into
// initial without overriding explicit FAT32 entries.
func ReadFESData3CoreLibrary(ctx context.Context, store *packagestore.Store, initial []ProgramEntry) ([]ProgramEntry, error) {
	return mergeCoreSelectionFile(ctx, store, initial, FESData3CoreLibrarySelections, FESData3CoreLibraryArchives, false)
}

// ReadFATCorePackageLibrary discovers agent-installed DE25 standard core
// packages recorded in FES/COREPKGS/SELECTIONS.JSON and merges them into
// initial, replacing FESDATA3 machine entries when the agent store selects a
// newer package archive for the same core ID.
func ReadFATCorePackageLibrary(ctx context.Context, store *packagestore.Store, initial []ProgramEntry) ([]ProgramEntry, error) {
	return mergeCoreSelectionFile(ctx, store, initial, FATCorePackageSelections, FATCorePackageArchives, true)
}

func readCoreSelections(ctx context.Context, store *packagestore.Store, selectionsPath string) (fesData3SelectionFile, error) {
	raw, err := store.ReadDataFile(ctx, selectionsPath, 64<<10)
	if err != nil {
		if _, activeErr := store.ActiveReceipt(); activeErr != nil {
			return fesData3SelectionFile{}, errors.Join(err, activeErr)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return fesData3SelectionFile{}, nil
		}
		return fesData3SelectionFile{}, err
	}

	var doc fesData3SelectionFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fesData3SelectionFile{}, ErrProgramSession
	}
	if doc.Version != 1 {
		return fesData3SelectionFile{}, ErrProgramSession
	}
	return doc, nil
}

func mergeCoreSelectionFile(ctx context.Context, store *packagestore.Store, initial []ProgramEntry, selectionsPath, archiveDir string, overrideFESData3 bool) ([]ProgramEntry, error) {
	if ctx == nil || store == nil {
		return nil, ErrProgramSession
	}
	entries, seenID, err := cloneProgramEntries(initial)
	if err != nil {
		return nil, err
	}
	idIndex := make(map[string]int, len(entries))
	seenPkg := map[string]bool{}
	for idx, e := range entries {
		idIndex[e.ID] = idx
		seenPkg[e.Request.PackageID] = true
	}

	doc, err := readCoreSelections(ctx, store, selectionsPath)
	if err != nil {
		return entries, err
	}
	for _, sel := range doc.Selections {
		if !nonzeroDigest(sel.PackageID) || seenPkg[sel.PackageID] {
			continue
		}
		if !isSelectableDE25StandardCore(sel.CoreID) {
			continue
		}
		id := strings.TrimPrefix(sel.CoreID, "fes.")
		title := coreDisplayTitle(sel.CoreID, id)
		if sysList, ok := misterCartridgeCoreSystems[sel.CoreID]; ok {
			id = sysList[0]
			title = systemDisplayTitle(id)
		}
		if protocol.ValidateGameID(id) != nil {
			continue
		}
		replaceIdx := -1
		if seenID[id] {
			if overrideFESData3 {
				if idx, ok := idIndex[id]; ok && programEntryKind(entries[idx]) == "machine" &&
					strings.HasPrefix(entries[idx].Request.Path, FESData3CoreLibraryArchives+"/") {
					replaceIdx = idx
				}
			}
			if replaceIdx < 0 {
				continue
			}
		} else if len(entries) >= MaxProgramEntries {
			break
		}
		archivePath := archiveDir + "/" + sel.PackageID + ".fcore"
		info, statErr := store.StatDataFile(ctx, archivePath)
		if statErr != nil {
			if _, activeErr := store.ActiveReceipt(); activeErr != nil {
				return nil, errors.Join(statErr, activeErr)
			}
			continue
		}
		if info.IsDir() || info.Size() <= 0 {
			continue
		}
		entry := ProgramEntry{
			ID:     id,
			Title:  title,
			System: id,
			Request: packagestore.Request{
				Path:      archivePath,
				PackageID: sel.PackageID,
			},
		}
		if !validProgramEntry(entry) {
			continue
		}
		if replaceIdx >= 0 {
			delete(seenPkg, entries[replaceIdx].Request.PackageID)
			entries[replaceIdx] = entry
			seenPkg[sel.PackageID] = true
			continue
		}
		seenID[id] = true
		idIndex[id] = len(entries)
		seenPkg[sel.PackageID] = true
		entries = append(entries, entry)
	}
	return entries, ctx.Err()
}

type fesData3MediaSlot uint8

const (
	fesMediaSlotTape fesData3MediaSlot = iota + 1
	fesMediaSlotAtaDisk
	fesMediaSlotC64Tape
)

type fesData3MediaRule struct {
	ext      string
	format   string
	maxBytes int64
	minBytes int64
	exact    int64
	align512 bool
	slot     fesData3MediaSlot
}

type fesData3SystemScan struct {
	system string
	dirs   []string
	rules  []fesData3MediaRule
}

var fesData3SystemScans = []fesData3SystemScan{
	{
		system: "dreamcast",
		dirs: []string{FESData3GamesRoot + "/dc"},
		rules: []fesData3MediaRule{{ext: ".gdi", format: packagestore.DreamcastGDIFormat, minBytes: 1, maxBytes: dc.MaxGDIBytes, slot: fesMediaSlotTape}},
	},
	{
		system: "zx81",
		dirs:   []string{FESData3GamesRoot + "/zx81", FESData3GamesRoot + "/zx80", FESData3GamesRoot + "/ts1000", FESData3GamesRoot + "/ts1500"},
		rules: []fesData3MediaRule{
			{ext: ".p", minBytes: 1, maxBytes: packagestore.MaxRetainedTapeBytes, slot: fesMediaSlotTape},
			{ext: ".o", minBytes: 1, maxBytes: packagestore.MaxRetainedTapeBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: "spectrum",
		dirs:   []string{FESData3GamesRoot + "/spectrum", FESData3GamesRoot + "/spectrum128", FESData3GamesRoot + "/spectrum-plus3", FESData3GamesRoot + "/pentagon"},
		rules: []fesData3MediaRule{
			{ext: ".tap", format: packagestore.SpectrumTapeFormat, minBytes: 1, maxBytes: packagestore.MaxRetainedSpectrumTapeBytes, slot: fesMediaSlotTape},
			{ext: ".tzx", format: packagestore.SpectrumTapeFormat, minBytes: 1, maxBytes: packagestore.MaxRetainedSpectrumTapeBytes, slot: fesMediaSlotTape},
			{ext: ".pzx", format: packagestore.SpectrumFullTapeFormat, minBytes: 1, maxBytes: packagestore.MaxRetainedSpectrumFullTapeBytes, slot: fesMediaSlotTape},
			{ext: ".sna", format: packagestore.SpectrumSnapshotFormat, minBytes: 1, maxBytes: packagestore.MaxRetainedSpectrumSnapshotBytes, slot: fesMediaSlotTape},
			{ext: ".dsk", format: packagestore.SpectrumDiskFormat, minBytes: 1, maxBytes: packagestore.MaxRetainedSpectrumDiskBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: "c64",
		dirs:   []string{FESData3GamesRoot + "/c64"},
		rules: []fesData3MediaRule{
			{ext: ".d64", format: packagestore.C64DiskFormat, exact: int64(cg.FesComputerC64DiskBytes), slot: fesMediaSlotTape},
			{ext: ".tap", format: packagestore.C64TapeFormat, minBytes: int64(cg.FesComputerC64TapeMinBytes), maxBytes: int64(cg.FesComputerC64TapeMaxBytes), slot: fesMediaSlotC64Tape},
		},
	},
	{
		system: "atari-st",
		dirs:   []string{FESData3GamesRoot + "/atari-st"},
		rules: []fesData3MediaRule{
			{ext: ".st", format: packagestore.AtariStFloppyFormat, minBytes: 1, maxBytes: packagestore.MaxRetainedAtariStFloppyBytes, slot: fesMediaSlotTape},
			{ext: ".ipf", format: packagestore.AtariStIpfFormat, minBytes: 1, maxBytes: packagestore.MaxRetainedAtariStIpfBytes, slot: fesMediaSlotTape},
			{ext: ".zip", format: packagestore.AtariStZipFormat, minBytes: 1, maxBytes: packagestore.MaxRetainedAtariStZipBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: "pcxt-dos",
		dirs:   []string{FESData3GamesRoot + "/pcxt-dos", FESData3GamesRoot + "/pcxt"},
		rules:  []fesData3MediaRule{{ext: ".img", format: packagestore.PcxtFloppyFormat, minBytes: 512, maxBytes: packagestore.MaxRetainedPcxtFloppyBytes, align512: true, slot: fesMediaSlotTape}},
	},
	{
		system: "pc386",
		dirs:   []string{FESData3GamesRoot + "/pc386", FESData3DiskImagesRoot},
		rules: []fesData3MediaRule{
			{ext: ".img", format: packagestore.AtaDiskFormat, minBytes: packagestore.MinAtaDiskBytes, maxBytes: protocol.AtaDiskPagedMaxBytes, align512: true, slot: fesMediaSlotAtaDisk},
			{ext: ".vhd", format: packagestore.AtaDiskFormat, minBytes: packagestore.MinAtaDiskBytes, maxBytes: protocol.AtaDiskPagedMaxBytes, align512: true, slot: fesMediaSlotAtaDisk},
		},
	},
	{
		system: "pcp5",
		dirs:   []string{FESData3GamesRoot + "/pcp5", FESData3DiskImagesRoot},
		rules: []fesData3MediaRule{
			{ext: ".img", format: packagestore.AtaDiskFormat, minBytes: packagestore.MinAtaDiskBytes, maxBytes: protocol.AtaDiskPagedMaxBytes, align512: true, slot: fesMediaSlotAtaDisk},
			{ext: ".vhd", format: packagestore.AtaDiskFormat, minBytes: packagestore.MinAtaDiskBytes, maxBytes: protocol.AtaDiskPagedMaxBytes, align512: true, slot: fesMediaSlotAtaDisk},
		},
	},
	{
		system: "neogeo",
		dirs:   []string{FESData3GamesRoot + "/neogeo"},
		rules: []fesData3MediaRule{
			{ext: ".neo", minBytes: 1, maxBytes: mistershell.NeoGeoMaximumBytes, slot: fesMediaSlotTape},
			{ext: ".zip", minBytes: 1, maxBytes: mistershell.NeoGeoMaximumBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: string(protocol.SystemMegaDrive),
		dirs:   []string{FESData3GamesRoot + "/megadrive", FESData3GamesRoot + "/genesis"},
		rules: []fesData3MediaRule{
			{ext: ".md", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".gen", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".bin", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: string(protocol.SystemSNES),
		dirs:   []string{FESData3GamesRoot + "/snes"},
		rules: []fesData3MediaRule{
			{ext: ".sfc", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".smc", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".bin", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: string(protocol.SystemNES),
		dirs:   []string{FESData3GamesRoot + "/nes"},
		rules:  []fesData3MediaRule{{ext: ".nes", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemGameBoy),
		dirs:   []string{FESData3GamesRoot + "/gb"},
		rules:  []fesData3MediaRule{{ext: ".gb", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemGameBoyColor),
		dirs:   []string{FESData3GamesRoot + "/gbc"},
		rules:  []fesData3MediaRule{{ext: ".gbc", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemGBA),
		dirs:   []string{FESData3GamesRoot + "/gba"},
		rules:  []fesData3MediaRule{{ext: ".gba", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemSMS),
		dirs:   []string{FESData3GamesRoot + "/sms"},
		rules:  []fesData3MediaRule{{ext: ".sms", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemGameGear),
		dirs:   []string{FESData3GamesRoot + "/gg"},
		rules:  []fesData3MediaRule{{ext: ".gg", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemPCE),
		dirs:   []string{FESData3GamesRoot + "/pce"},
		rules:  []fesData3MediaRule{{ext: ".pce", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemAtari2600),
		dirs:   []string{FESData3GamesRoot + "/a2600", FESData3GamesRoot + "/atari2600"},
		rules: []fesData3MediaRule{
			{ext: ".a26", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".bin", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: string(protocol.SystemAtari7800),
		dirs:   []string{FESData3GamesRoot + "/a7800", FESData3GamesRoot + "/atari7800"},
		rules: []fesData3MediaRule{
			{ext: ".a78", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".bin", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: string(protocol.SystemColecoVision),
		dirs:   []string{FESData3GamesRoot + "/coleco", FESData3GamesRoot + "/colecovision"},
		rules: []fesData3MediaRule{
			{ext: ".col", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".bin", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".rom", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: string(protocol.SystemSG1000),
		dirs:   []string{FESData3GamesRoot + "/sg1000", FESData3GamesRoot + "/sg-1000"},
		rules:  []fesData3MediaRule{{ext: ".sg", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemAtariLynx),
		dirs:   []string{FESData3GamesRoot + "/lynx", FESData3GamesRoot + "/atarilynx"},
		rules: []fesData3MediaRule{
			{ext: ".lnx", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".lyx", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: string(protocol.SystemWonderSwan),
		dirs:   []string{FESData3GamesRoot + "/ws", FESData3GamesRoot + "/wonderswan"},
		rules:  []fesData3MediaRule{{ext: ".ws", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemWonderSwanColor),
		dirs:   []string{FESData3GamesRoot + "/wsc", FESData3GamesRoot + "/wonderswan-color"},
		rules:  []fesData3MediaRule{{ext: ".wsc", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape}},
	},
	{
		system: string(protocol.SystemIntellivision),
		dirs:   []string{FESData3GamesRoot + "/intv", FESData3GamesRoot + "/intellivision"},
		rules: []fesData3MediaRule{
			{ext: ".rom", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".int", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
			{ext: ".bin", format: packagestore.MisterCartridgeFormat, minBytes: 1, maxBytes: protocol.MaxMediaStreamBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: string(protocol.N64Platform),
		dirs:   []string{FESData3GamesRoot + "/n64"},
		rules: []fesData3MediaRule{
			{ext: ".z64", format: packagestore.MisterN64Format, minBytes: 1, maxBytes: mistershell.N64MaximumBytes, slot: fesMediaSlotTape},
			{ext: ".n64", format: packagestore.MisterN64Format, minBytes: 1, maxBytes: mistershell.N64MaximumBytes, slot: fesMediaSlotTape},
			{ext: ".v64", format: packagestore.MisterN64Format, minBytes: 1, maxBytes: mistershell.N64MaximumBytes, slot: fesMediaSlotTape},
		},
	},
	{
		system: "amiga",
		dirs:   []string{FESData3GamesRoot + "/amiga"},
		rules: []fesData3MediaRule{
			{ext: ".adf", format: packagestore.PcFloppyFormat, exact: protocol.AdfBytes, slot: fesMediaSlotAtaDisk},
		},
	},
}

func baseSystemsForEntry(e ProgramEntry) []string {
	if e.Request.Tape != (packagestore.TapeRequest{}) || e.Request.Disk != (packagestore.TapeRequest{}) {
		return nil
	}
	sys := e.System
	if sys == "" {
		if _, ok := de25CoreTitles["fes."+e.ID]; ok {
			sys = e.ID
		}
	}
	if sys == "" {
		return nil
	}
	if shared, ok := sharedSystemTargets[sys]; ok {
		return shared
	}
	return []string{sys}
}

func isIgnoredMediaFilename(name string) bool {
	return strings.EqualFold(name, "README.md")
}

func matchMediaRule(name string, rules []fesData3MediaRule) (fesData3MediaRule, string, bool) {
	if name == "" || strings.HasPrefix(name, ".") || isIgnoredMediaFilename(name) {
		return fesData3MediaRule{}, "", false
	}
	ext := strings.ToLower(path.Ext(name))
	if ext == "" || ext == name {
		return fesData3MediaRule{}, "", false
	}
	for _, rule := range rules {
		if rule.ext == ext {
			stem := strings.TrimSuffix(name, name[len(name)-len(rule.ext):])
			return rule, stem, true
		}
	}
	return fesData3MediaRule{}, "", false
}

func sanitizeMediaSlug(system, stem, digest string, seenID map[string]bool) (string, bool) {
	var b strings.Builder
	b.WriteString(system)
	needDash := true
	for i := 0; i < len(stem) && b.Len() < 52; i++ {
		c := stem[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			if needDash {
				b.WriteByte('-')
				needDash = false
			}
			b.WriteByte(c)
		} else {
			needDash = true
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" || base == system {
		base = system + "-game"
	}
	candidate := base
	if seenID[candidate] && len(digest) >= 8 {
		candidate = base + "-" + digest[:8]
	}
	if seenID[candidate] || protocol.ValidateGameID(candidate) != nil {
		return "", false
	}
	return candidate, true
}

func formatMediaTitle(stem string) string {
	title := strings.TrimSpace(strings.ReplaceAll(stem, "_", " "))
	if title == "" {
		return "Game"
	}
	if len(title) > 256 {
		title = title[:256]
	}
	return title
}

// FESData3SystemSpec describes a system's shared FESDATA3 user-media upload folder and rules.
type FESData3SystemSpec struct {
	ID         string
	Label      string
	Dir        string
	Extensions []string
	MaxBytes   int64
}

// FESData3UserGame describes a validated user media file discovered on FESDATA3.
type FESData3UserGame struct {
	ID           string
	System       string
	Title        string
	Path         string
	RelativePath string
	Folder       string
	SizeBytes    int64
}

func validateContentFilename(name string) bool {
	return name != "" && len(name) <= 200 && !strings.ContainsAny(name, "/\\\x00") &&
		!strings.HasPrefix(name, ".") && name == strings.TrimSpace(name)
}

// FESData3Systems returns every system accepting user game uploads on FESDATA3,
// sorted by display label.
func FESData3Systems() []FESData3SystemSpec {
	out := make([]FESData3SystemSpec, 0, len(fesData3SystemScans))
	for _, scan := range fesData3SystemScans {
		exts := make([]string, 0, len(scan.rules))
		seenExt := make(map[string]bool, len(scan.rules))
		var maxBytes int64
		for _, rule := range scan.rules {
			if !seenExt[rule.ext] {
				seenExt[rule.ext] = true
				exts = append(exts, rule.ext)
			}
			lim := rule.maxBytes
			if lim <= 0 {
				lim = rule.exact
			}
			if lim > maxBytes {
				maxBytes = lim
			}
		}
		sort.Strings(exts)
		out = append(out, FESData3SystemSpec{
			ID:         scan.system,
			Label:      systemDisplayTitle(scan.system),
			Dir:        scan.dirs[0],
			Extensions: exts,
			MaxBytes:   maxBytes,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// ValidateFESData3Upload checks whether a proposed upload file name and size
// are valid for system, returning the FESDATA3 virtual dir and ext4-relative target path.
func ValidateFESData3Upload(system, name string, size int64) (dir, relPath string, err error) {
	if !validateContentFilename(name) {
		return "", "", errors.New("content file name is not allowed")
	}
	var matched *fesData3SystemScan
	for i := range fesData3SystemScans {
		if fesData3SystemScans[i].system == system {
			matched = &fesData3SystemScans[i]
			break
		}
	}
	if matched == nil {
		return "", "", fmt.Errorf("unknown system %q", system)
	}
	rule, _, ok := matchMediaRule(name, matched.rules)
	if !ok {
		return "", "", fmt.Errorf("unsupported file type for %s", systemDisplayTitle(system))
	}
	if size <= 0 {
		return "", "", errors.New("upload size must be positive")
	}
	if rule.exact > 0 && size != rule.exact {
		return "", "", fmt.Errorf("file size %d must be exact %d bytes", size, rule.exact)
	}
	if rule.minBytes > 0 && size < rule.minBytes {
		return "", "", fmt.Errorf("file size %d is below minimum %d bytes", size, rule.minBytes)
	}
	if rule.maxBytes > 0 && size > rule.maxBytes {
		return "", "", fmt.Errorf("file size %d exceeds maximum %d bytes", size, rule.maxBytes)
	}
	if rule.align512 && size%int64(cg.FesDe25AtaPagedSectorBytes) != 0 {
		return "", "", fmt.Errorf("file size %d must be a multiple of %d bytes", size, cg.FesDe25AtaPagedSectorBytes)
	}
	dir = matched.dirs[0]
	relDir := strings.TrimPrefix(dir, FESData3MountPrefix+"/")
	return dir, relDir + "/" + name, nil
}

type scannedFESData3Entry struct {
	userGame FESData3UserGame
	rule     fesData3MediaRule
	digest   string
}

func scanFESData3UserGamesInternal(
	ctx context.Context,
	store *packagestore.Store,
	seenID map[string]bool,
	includeSystem func(system string) bool,
	needDigest bool,
) ([]scannedFESData3Entry, error) {
	seenMedia := map[string]bool{}
	var out []scannedFESData3Entry
	for _, scan := range fesData3SystemScans {
		if len(out) >= MaxProgramEntries {
			break
		}
		if includeSystem != nil && !includeSystem(scan.system) {
			continue
		}
		// Keep each GD-ROM's descriptor and tracks together. Search at
		// most one title directory below games/dc, never the track files.
		dirs := scan.dirs
		for n := 0; n < len(dirs); n++ {
			dir := dirs[n]
			if len(out) >= MaxProgramEntries {
				break
			}
			dirEntries, dirErr := store.ReadDataDir(ctx, dir)
			if dirErr != nil {
				if _, activeErr := store.ActiveReceipt(); activeErr != nil {
					return nil, errors.Join(dirErr, activeErr)
				}
				continue
			}
			sort.Slice(dirEntries, func(i, j int) bool { return dirEntries[i].Name() < dirEntries[j].Name() })
			for _, de := range dirEntries {
				if len(out) >= MaxProgramEntries {
					break
				}
				if de.IsDir() {
					if systems.IsBIOSFolderName(de.Name()) {
						continue
					}
					if scan.system == "dreamcast" && n == 0 && validateContentFilename(de.Name()) {
						dirs = append(dirs, dir+"/"+de.Name())
					}
					continue
				}
				rule, stem, ok := matchMediaRule(de.Name(), scan.rules)
				if !ok {
					continue
				}
				fullPath := dir + "/" + de.Name()
				if scan.system == "dreamcast" && n > 0 && (strings.EqualFold(stem, "disc") || strings.EqualFold(stem, "disk")) {
					stem = path.Base(dir)
				}
				if seenMedia[fullPath] {
					continue
				}
				info, statErr := store.StatDataFile(ctx, fullPath)
				if statErr != nil {
					if _, activeErr := store.ActiveReceipt(); activeErr != nil {
						return nil, errors.Join(statErr, activeErr)
					}
					continue
				}
				sz := info.Size()
				if !info.Mode().IsRegular() || sz < 1 {
					continue
				}
				if rule.exact > 0 && sz != rule.exact {
					continue
				}
				if rule.minBytes > 0 && sz < rule.minBytes {
					continue
				}
				if rule.maxBytes > 0 && sz > rule.maxBytes {
					continue
				}
				if rule.align512 && sz%int64(cg.FesDe25AtaPagedSectorBytes) != 0 {
					continue
				}
				if rule.format == packagestore.AtariStZipFormat {
					rawZip, readErr := store.ReadDataFile(ctx, fullPath, rule.maxBytes)
					if readErr != nil {
						if _, activeErr := store.ActiveReceipt(); activeErr != nil {
							return nil, errors.Join(readErr, activeErr)
						}
						continue
					}
					if !atariStZipHasDisk(rawZip) {
						continue
					}
				}

				hashLimit := rule.maxBytes
				if hashLimit <= 0 {
					hashLimit = rule.exact
				}
				var digestHex string
				id, ok := "", false
				if !needDigest {
					id, ok = sanitizeMediaSlug(scan.system, stem, "", seenID)
				}
				if needDigest || !ok {
					var hashedSize int64
					var hashErr error
					digestHex, hashedSize, hashErr = store.HashDataFile(ctx, fullPath, hashLimit)
					if hashErr != nil {
						if _, activeErr := store.ActiveReceipt(); activeErr != nil {
							return nil, errors.Join(hashErr, activeErr)
						}
						continue
					}
					if hashedSize != sz {
						continue
					}
					id, ok = sanitizeMediaSlug(scan.system, stem, digestHex, seenID)
					if !ok {
						continue
					}
				}
				title := formatMediaTitle(stem)
				seenMedia[fullPath] = true
				seenID[id] = true
				out = append(out, scannedFESData3Entry{
					userGame: FESData3UserGame{
						ID:           id,
						System:       scan.system,
						Title:        title,
						Path:         fullPath,
						RelativePath: de.Name(),
						Folder:       dir,
						SizeBytes:    sz,
					},
					rule:   rule,
					digest: digestHex,
				})
			}
		}
	}
	return out, ctx.Err()
}

// ScanFESData3UserGames discovers every valid user game file on FESDATA3 across
// all system folders, with deterministic IDs matching ReadFESData3GamesLibrary.
func ScanFESData3UserGames(ctx context.Context, store *packagestore.Store) ([]FESData3UserGame, error) {
	if ctx == nil || store == nil {
		return nil, ErrProgramSession
	}
	scanned, err := scanFESData3UserGamesInternal(ctx, store, map[string]bool{}, nil, false)
	if err != nil {
		return nil, err
	}
	out := make([]FESData3UserGame, 0, len(scanned))
	for _, item := range scanned {
		out = append(out, item.userGame)
	}
	return out, nil
}

// ReadFESData3GamesLibrary discovers user media files on an attached FESDATA3
// volume under fesdata3/games/<system>/ (and fesdata3/disk-images/ for pc386)
// and appends launchable entries backed by matching base cores already present
// in initial. Absent directories or unreadable/oversized files are skipped.
func ReadFESData3GamesLibrary(ctx context.Context, store *packagestore.Store, initial []ProgramEntry) ([]ProgramEntry, error) {
	if ctx == nil || store == nil {
		return nil, ErrProgramSession
	}
	entries, seenID, err := cloneProgramEntries(initial)
	if err != nil {
		return nil, err
	}
	baseBySystem := map[string]ProgramEntry{}
	for _, e := range entries {
		for _, sys := range baseSystemsForEntry(e) {
			if _, exists := baseBySystem[sys]; !exists {
				baseBySystem[sys] = e
			}
		}
	}
	if len(baseBySystem) == 0 {
		return entries, ctx.Err()
	}

	scanned, err := scanFESData3UserGamesInternal(ctx, store, seenID, func(system string) bool {
		_, ok := baseBySystem[system]
		return ok
	}, true)
	if err != nil {
		return nil, err
	}
	for _, item := range scanned {
		if len(entries) >= MaxProgramEntries {
			break
		}
		base := baseBySystem[item.userGame.System]
		req := base.Request
		req.Sources = append([]packagestore.Source(nil), base.Request.Sources...)
		req.Parts = append([]packagestore.Part(nil), base.Request.Parts...)
		mediaReq := packagestore.TapeRequest{
			Path:   item.userGame.Path,
			Format: item.rule.format,
			SHA256: item.digest,
			Size:   item.userGame.SizeBytes,
		}
		if item.rule.slot == fesMediaSlotAtaDisk || item.rule.slot == fesMediaSlotC64Tape {
			req.Disk = mediaReq
		} else {
			req.Tape = mediaReq
		}
		entry := ProgramEntry{
			ID:      item.userGame.ID,
			Title:   item.userGame.Title,
			System:  item.userGame.System,
			Request: req,
		}
		if !validProgramEntry(entry) {
			continue
		}
		entries = append(entries, entry)
	}
	return entries, ctx.Err()
}
