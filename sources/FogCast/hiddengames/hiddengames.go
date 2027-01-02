// SPDX-License-Identifier: GPL-3.0-or-later

// Package hiddengames holds the pure-Go per-model game-hiding rules shared
// between Linux FogCast and bare-metal DE25 FesOS (ADR 0019 / #2004).
package hiddengames

import (
	"path"
	"slices"
	"strings"
)

// AmigaSystem is the canonical system ID for Amiga models.
const AmigaSystem = "amiga"

// WHDLoadExtensions lists lowercase file extensions (without leading dots) for
// WHDLoad packages. Matches whdload.ArchiveExtensions plus "zip".
var WHDLoadExtensions = []string{"zip", "lha", "lzh"}

// GameCopy identifies one exact game file copy by base name, byte size, and IEEE CRC-32.
type GameCopy struct {
	Name  string
	Size  int64
	CRC32 uint32
}

// KnownFailure records a copy that was tested and fails on one or more core IDs.
type KnownFailure struct {
	GameCopy
	CoreIDs []string
	Why     string
}

// KnownFailures have their test in cores/fes-amiga/docs/tested-software.md of
// fes-system/fes-amiga. Entries name exact files so working alternate copies
// remain visible.
var KnownFailures = []KnownFailure{
	{GameCopy{Name: "ikplus.adf", Size: 901120, CRC32: 0x8fb02905}, []string{"fes.amiga-ntsc"}, "This copy of IK+ needs a PAL Amiga."},
	{GameCopy{Name: "ABreed-1.adf", Size: 901120, CRC32: 0xb9e0905b}, []string{"fes.amiga-ntsc"}, "This copy of Alien Breed needs a PAL Amiga."},
	{GameCopy{Name: "sensi1.adf", Size: 901120, CRC32: 0x9a2bc183}, []string{"fes.amiga-ntsc"}, "This copy of Sensible Soccer needs a PAL Amiga."},
	{GameCopy{Name: "worms-1.adf", Size: 901120, CRC32: 0xacf5524b}, []string{"fes.amiga", "fes.amiga-ntsc", "fes.amiga-600", "fes.amiga-600-ntsc"}, "This copy of Worms needs an Amiga 1200."},
	{GameCopy{Name: "3D_Pool.adf", Size: 901120, CRC32: 0x2c2a7144}, []string{"fes.amiga-1200", "fes.amiga-1200-ntsc", "fes.amiga-4000-fast", "fes.amiga-4000-fast-ntsc"}, "This copy of 3D Pool crashes here. It works on an Amiga 500."},
	{GameCopy{Name: "3D Pool (Europe).ipf", Size: 1049304, CRC32: 0x662b9574}, []string{"fes.amiga-1200", "fes.amiga-1200-ntsc", "fes.amiga-4000-fast", "fes.amiga-4000-fast-ntsc"}, "The copy protection of 3D Pool crashes here. It works on an Amiga 500."},
	{GameCopy{Name: "newzealandstory.adf", Size: 901120, CRC32: 0x295401bf}, []string{"fes.amiga"}, "This copy of The New Zealand Story crashes. Another copy may work."},
	{GameCopy{Name: "Xenophobe (Europe) (Disk 1).ipf", Size: 556138, CRC32: 0xdba796f8}, []string{"fes.amiga"}, "This copy of Xenophobe stops after disk 2 goes in."},
	{GameCopy{Name: "Super Skidmarks v2.2 (1995)(Acid Software)(Track 1 of 4)[!][GH 1 10 AUG 95].iso", Size: 31033344, CRC32: 0xcc58a9a3}, []string{"fes.amiga-cd32-ntsc"}, "Super Skidmarks 2 needs a PAL CD32. The picture is garbled on this one."},
}

// WHDLoadFailsOn reports whether coreID is an Amiga model that cannot run WHDLoad games.
func WHDLoadFailsOn(coreID string) bool {
	return strings.TrimSuffix(coreID, "-ntsc") == "fes.amiga"
}

// IsWHDLoadFile reports whether system and fileName denote a WHDLoad package.
func IsWHDLoadFile(system, fileName string) bool {
	if system != AmigaSystem {
		return false
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(fileName), "."))
	return slices.Contains(WHDLoadExtensions, ext)
}

// Candidate describes one catalog entry checked against a CoreHides policy.
type Candidate struct {
	ID           string
	System       string
	FileName     string
	Size         int64
	CRC32        uint32
	ResolveCRC32 func() (uint32, bool)
}

// CoreHides holds the resolved hide rules and player overrides for one core ID.
type CoreHides struct {
	WHDLoad  bool
	Failures []KnownFailure
	Chosen   map[string]bool
}

// ForCore builds the CoreHides policy for coreID with optional player overrides.
func ForCore(coreID string, chosen map[string]bool) CoreHides {
	return ForCoreWithFailures(coreID, KnownFailures, chosen)
}

// ForCoreWithFailures builds a CoreHides policy against an explicit failure list.
func ForCoreWithFailures(coreID string, failures []KnownFailure, chosen map[string]bool) CoreHides {
	h := CoreHides{
		WHDLoad: WHDLoadFailsOn(coreID),
		Chosen:  chosen,
	}
	for _, failure := range failures {
		if slices.Contains(failure.CoreIDs, coreID) {
			h.Failures = append(h.Failures, failure)
		}
	}
	return h
}

// Why returns the player-facing reason c is hidden on this core, or "" when shown.
func (h CoreHides) Why(c Candidate) string {
	if hidden, chosen := h.Chosen[c.ID]; chosen {
		if hidden {
			return "You hid this game here."
		}
		return ""
	}
	if h.WHDLoad && IsWHDLoadFile(c.System, c.FileName) {
		return "WHDLoad games can't start on this Amiga."
	}
	base := path.Base(c.FileName)
	var (
		resolved bool
		crc      = c.CRC32
	)
	for _, failure := range h.Failures {
		if !strings.EqualFold(base, failure.Name) || c.Size != failure.Size {
			continue
		}
		if crc == 0 && !resolved && c.ResolveCRC32 != nil {
			resolved = true
			if got, ok := c.ResolveCRC32(); ok {
				crc = got
			}
		}
		if crc == failure.CRC32 {
			return failure.Why
		}
	}
	return ""
}
