// Package systems owns FogCast's declarative system table.
package systems

import (
	"path"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

const DefaultSMBShareRoot = "//deano-clawz/Games/Games"

type Capability string

const (
	CapabilityCatalog Capability = "catalog"
)

const CoverProviderIGDB = "igdb"

type CoverSpec struct {
	Slug string
	Name string
}

type Row struct {
	FolderAlias  string
	PlatformID   protocol.System
	LaunchSystem protocol.System
	Label        string
	Extensions   []string
	Capability   Capability
	CoverSlugs   map[string]CoverSpec
	// PlayedBy names another system whose cores play this one's games too,
	// if they take its file types or the host streams its discs. See Played.
	PlayedBy protocol.System
	// Tags classify the hardware ("cpu:z80", "vdp:tms9918-family") so
	// curated views can group systems across vendors.
	Tags []string
}

var table = []Row{
	{
		FolderAlias: "Genesis", PlatformID: protocol.SystemMegaDrive, LaunchSystem: protocol.SystemMegaDrive, Label: "Mega Drive",
		Tags:       []string{"cpu:m68k", "cpu:z80", "vdp:sega-315-5313", "vdp:tms9918-family", "audio:ym2612", "audio:sn76489"},
		Extensions: []string{".md", ".gen", ".bin"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "genesis-slash-megadrive", Name: "Sega Mega Drive/Genesis"}},
	},
	{
		FolderAlias: "SNES", PlatformID: protocol.SystemSNES, LaunchSystem: protocol.SystemSNES, Label: "SNES",
		Tags:       []string{"cpu:65c816", "ppu:s-ppu", "audio:spc700"},
		Extensions: []string{".sfc", ".smc", ".bin"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "snes", Name: "Super Nintendo Entertainment System"}},
	},
	{
		FolderAlias: "NES", PlatformID: protocol.SystemNES, LaunchSystem: protocol.SystemNES, Label: "NES",
		Tags:       []string{"cpu:6502", "ppu:rp2c02"},
		Extensions: []string{".nes"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "nes", Name: "Nintendo Entertainment System"}},
	},
	{
		FolderAlias: "gb", PlatformID: protocol.SystemGameBoy, LaunchSystem: protocol.SystemGameBoy, Label: "Game Boy",
		Tags:       []string{"cpu:sm83", "handheld"},
		Extensions: []string{".gb"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "gb", Name: "Game Boy"}},
	},
	{
		FolderAlias: "Game Boy Color", PlatformID: protocol.SystemGameBoyColor, LaunchSystem: protocol.SystemGameBoyColor, Label: "Game Boy Color",
		Tags:       []string{"cpu:sm83", "handheld"},
		Extensions: []string{".gbc"}, Capability: CapabilityCatalog, PlayedBy: protocol.SystemGameBoy,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "gbc", Name: "Game Boy Color"}},
	},
	{
		FolderAlias: "gba", PlatformID: protocol.SystemGBA, LaunchSystem: protocol.SystemGBA, Label: "Game Boy Advance",
		Tags:       []string{"cpu:arm7tdmi", "handheld"},
		Extensions: []string{".gba"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "gba", Name: "Game Boy Advance"}},
	},
	{
		PlatformID: protocol.SystemPong, LaunchSystem: protocol.SystemPong, Label: "Pong",
		Tags: []string{"discrete-logic"}, Capability: CapabilityCatalog,
	},
	{PlatformID: protocol.N64Platform, Label: "Nintendo 64", Extensions: []string{".n64", ".z64", ".v64"}, Capability: CapabilityCatalog},
	{FolderAlias: "PSX", PlatformID: protocol.PsxPlatform, Label: "PlayStation", Extensions: []string{".cue", ".chd", ".pbp", ".iso", ".img"}, Capability: CapabilityCatalog},
	{
		FolderAlias: "SMS", PlatformID: protocol.SystemSMS, LaunchSystem: protocol.SystemSMS, Label: "Sega Master System",
		Tags:       []string{"cpu:z80", "vdp:sega-315-5124", "vdp:tms9918-family", "audio:sn76489"},
		Extensions: []string{".sms"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "sms", Name: "Sega Master System/Mark III"}},
	},
	{
		FolderAlias: "gg", PlatformID: protocol.SystemGameGear, LaunchSystem: protocol.SystemGameGear, Label: "Game Gear",
		Tags:       []string{"cpu:z80", "vdp:sega-315-5124", "vdp:tms9918-family", "audio:sn76489", "handheld"},
		Extensions: []string{".gg"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "game-gear", Name: "Sega Game Gear"}},
	},
	{
		FolderAlias: "pce", PlatformID: protocol.SystemPCE, LaunchSystem: protocol.SystemPCE, Label: "PC Engine",
		Tags:       []string{"cpu:huc6280", "vdp:huc6270"},
		Extensions: []string{".pce"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "turbografx16--1", Name: "TurboGrafx-16/PC Engine"}},
	},
	{FolderAlias: "PC Engine CD", PlatformID: protocol.PceCDPlatform, Label: "PC Engine CD", Extensions: []string{".cue", ".chd", ".iso"}, Capability: CapabilityCatalog, PlayedBy: protocol.SystemPCE},
	{FolderAlias: "Sega CD", PlatformID: protocol.MegaCDPlatform, Label: "Sega CD", Extensions: []string{".cue", ".chd"}, Capability: CapabilityCatalog},
	{FolderAlias: "NeoGeo", PlatformID: protocol.NeoGeoPlatform, Label: "Neo Geo", Extensions: []string{".neo"}, Capability: CapabilityCatalog},
	{PlatformID: protocol.Sega32XPlatform, Label: "32X", Extensions: []string{".32x"}, Capability: CapabilityCatalog},
	{PlatformID: "saturn", Label: "Saturn", Extensions: []string{".cue", ".chd", ".iso"}, Capability: CapabilityCatalog},
	{FolderAlias: "Dreamcast", PlatformID: protocol.DreamcastPlatform, Label: "Dreamcast", Extensions: []string{".gdi", ".cdi", ".chd"}, Capability: CapabilityCatalog},
	{PlatformID: "psp", Label: "PSP", Extensions: []string{".iso", ".cso", ".pbp"}, Capability: CapabilityCatalog},
	{FolderAlias: "Nintendo DS", PlatformID: protocol.NDSPlatform, Label: "Nintendo DS", Extensions: []string{".nds"}, Capability: CapabilityCatalog},
	{PlatformID: protocol.ArcadePlatform, Label: "Arcade", Extensions: []string{".mra"}, Capability: CapabilityCatalog},
	{
		FolderAlias: "Model3", PlatformID: protocol.Model3Platform, Label: "Sega Model 3",
		Tags:       []string{"cpu:ppc603e", "cpu:m68k", "audio:scsp"},
		Extensions: []string{".zip"}, Capability: CapabilityCatalog,
	},
	{
		FolderAlias: "Atari2600", PlatformID: protocol.SystemAtari2600, LaunchSystem: protocol.SystemAtari2600, Label: "Atari 2600",
		Tags:       []string{"cpu:6507", "video:tia"},
		Extensions: []string{".a26", ".bin"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "atari2600", Name: "Atari 2600"}},
	},
	{
		FolderAlias: "ColecoVision", PlatformID: protocol.SystemColecoVision, LaunchSystem: protocol.SystemColecoVision, Label: "ColecoVision",
		Tags:       []string{"cpu:z80", "vdp:tms9918", "vdp:tms9918-family", "audio:sn76489"},
		Extensions: []string{".col", ".bin", ".rom"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "colecovision", Name: "ColecoVision"}},
	},
	{
		FolderAlias: "SG-1000", PlatformID: protocol.SystemSG1000, LaunchSystem: protocol.SystemSG1000, Label: "SG-1000",
		Tags:       []string{"cpu:z80", "vdp:tms9918", "vdp:tms9918-family", "audio:sn76489"},
		Extensions: []string{".sg"}, Capability: CapabilityCatalog, PlayedBy: protocol.SystemColecoVision,
	},
	{
		FolderAlias: "AtariLynx", PlatformID: protocol.SystemAtariLynx, LaunchSystem: protocol.SystemAtariLynx, Label: "Atari Lynx",
		Tags:       []string{"cpu:65c02", "handheld"},
		Extensions: []string{".lnx", ".lyx"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "lynx", Name: "Atari Lynx"}},
	},
	{PlatformID: "ngp", Label: "Neo Geo Pocket", Extensions: []string{".ngp", ".ngc"}, Capability: CapabilityCatalog},
	{
		FolderAlias: "WonderSwan", PlatformID: protocol.SystemWonderSwan, LaunchSystem: protocol.SystemWonderSwan, Label: "WonderSwan",
		Tags:       []string{"cpu:v30mz", "handheld"},
		Extensions: []string{".ws"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "wonderswan", Name: "WonderSwan"}},
	},
	{
		FolderAlias: "WonderSwan Color", PlatformID: protocol.SystemWonderSwanColor, LaunchSystem: protocol.SystemWonderSwanColor, Label: "WonderSwan Color",
		Tags:       []string{"cpu:v30mz", "handheld"},
		Extensions: []string{".wsc"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "wonderswan-color", Name: "WonderSwan Color"}},
	},
	{
		FolderAlias: "Atari7800", PlatformID: protocol.SystemAtari7800, LaunchSystem: protocol.SystemAtari7800, Label: "Atari 7800",
		Tags:       []string{"cpu:6502", "video:maria"},
		Extensions: []string{".a78", ".bin"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "atari7800", Name: "Atari 7800"}},
	},
	{
		FolderAlias: "Intellivision", PlatformID: protocol.SystemIntellivision, LaunchSystem: protocol.SystemIntellivision, Label: "Intellivision",
		Tags:       []string{"cpu:cp1610", "video:stic"},
		Extensions: []string{".rom", ".int", ".bin"}, Capability: CapabilityCatalog,
		CoverSlugs: map[string]CoverSpec{CoverProviderIGDB: {Slug: "intellivision", Name: "Intellivision"}},
	},
	{
		PlatformID: "zx81", Label: "Sinclair ZX81",
		Tags:       []string{"cpu:z80", "class:computer"},
		Extensions: []string{".p", ".o"}, Capability: CapabilityCatalog,
	},
	{
		PlatformID: "spectrum", Label: "ZX Spectrum",
		Tags:       []string{"cpu:z80", "class:computer"},
		Extensions: []string{".tzx", ".tap", ".pzx", ".csw", ".z80", ".sna", ".szx", ".dsk", ".trd", ".scl"}, Capability: CapabilityCatalog,
	},
	{
		PlatformID: "atari-st", Label: "Atari ST",
		Tags:       []string{"cpu:m68k", "class:computer"},
		Extensions: []string{".st", ".ipf"}, Capability: CapabilityCatalog,
	},
	{
		PlatformID: "c64", Label: "Commodore 64",
		Tags:       []string{"cpu:6510", "audio:sid", "class:computer"},
		Extensions: []string{".d64", ".tap"}, Capability: CapabilityCatalog,
	},
	{
		PlatformID: "amiga", Label: "Amiga",
		Tags:       []string{"cpu:m68k", "class:computer"},
		Extensions: []string{".adf", ".ipf", ".lha"}, Capability: CapabilityCatalog,
	},
	{
		// The CD32's cores belong to the Amiga's family.
		PlatformID: "amiga-cd32", Label: "Amiga CD32",
		Tags:       []string{"cpu:m68k", "class:console"},
		Extensions: []string{".cue", ".iso"}, Capability: CapabilityCatalog, PlayedBy: "amiga",
	},
	{
		PlatformID: "pcxt", Label: "PC/XT",
		Tags:       []string{"cpu:8088", "class:computer"},
		Extensions: []string{".img", ".ima"}, Capability: CapabilityCatalog,
	},
}

func Rows() []Row {
	rows := make([]Row, len(table))
	for index, row := range table {
		rows[index] = cloneRow(row)
	}
	return rows
}

func Lookup(id protocol.System) (Row, bool) {
	for _, row := range table {
		if row.PlatformID == id {
			return cloneRow(row), true
		}
	}
	return Row{}, false
}

// Played lists the systems whose games a core plays: its own, then each system
// that names it in PlayedBy and whose file types are all among extensions, the
// ones the core's catalog entry lists. A Game Boy core that takes .gbc files
// plays Game Boy Color games too. A disc the host streams is no file the core
// opens, so its types need not be listed: a PC Engine core plays PC Engine CD
// games too. A core that takes another system's files and
// none of its own system's plays only the other: a CD32 is an Amiga without a
// floppy drive.
func Played(system protocol.System, extensions []string) []protocol.System {
	if system == "" {
		return nil
	}
	played := []protocol.System{system}
	takes := normalizeExtensions(extensions)
	own := false
	for _, row := range table {
		if row.PlatformID == system {
			for ext := range normalizeExtensions(row.Extensions) {
				if _, ok := takes[ext]; ok {
					own = true
				}
			}
		}
		if row.PlayedBy != system || len(row.Extensions) == 0 {
			continue
		}
		if protocol.IsDirectCDPlatform(row.PlatformID) {
			played, own = append(played, row.PlatformID), true
			continue
		}
		all := true
		for ext := range normalizeExtensions(row.Extensions) {
			if _, ok := takes[ext]; !ok {
				all = false
			}
		}
		if all {
			played = append(played, row.PlatformID)
		}
	}
	if !own && len(played) > 1 {
		return played[1:]
	}
	return played
}

func Mapped(id protocol.System) bool {
	row, ok := Lookup(id)
	return ok && row.FolderAlias != ""
}

func SMBFolder(root string, id protocol.System) (string, bool) {
	row, ok := Lookup(id)
	if !ok || row.FolderAlias == "" {
		return "", false
	}
	return strings.TrimSuffix(root, "/") + "/" + path.Clean(row.FolderAlias), true
}

func cloneRow(row Row) Row {
	copy := row
	copy.Extensions = append([]string(nil), row.Extensions...)
	copy.CoverSlugs = make(map[string]CoverSpec, len(row.CoverSlugs))
	for provider, cover := range row.CoverSlugs {
		copy.CoverSlugs[provider] = cover
	}
	copy.Tags = append([]string(nil), row.Tags...)
	return copy
}
