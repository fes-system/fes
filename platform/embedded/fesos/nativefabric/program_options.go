// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/corepackage"
)

// The catalog describes controls, never hardware access. Only independent
// settings words of a known layout are writable. Test every encoding against
// the same validator used by RestoreData. Never expose CMOS or reserved words.
func validMachineOptions(s coreoptions.Schema) bool {
	if s.Validate() != nil {
		return false
	}
	var words []uint16
	var valid func([]uint16) bool
	var first, end int
	switch s.Layout {
	case cg.FesComputerInterfacePc386MachineID:
		words, valid = computer.Pc386MachineDefaults(), computer.ValidPc386Machine
		// Preset and frequency are interdependent. They're not scalar options.
		first, end = int(cg.FesComputerPc386CodeProfileIndex), int(cg.FesComputerPc386CmosStartIndex)
	case cg.FesComputerInterfacePcxtMachineID:
		words, valid = computer.PcxtMachineDefaults(), computer.ValidPcxtMachine
		end = int(cg.FesComputerPcxtReserved0Index)
	case cg.FesComputerInterfaceMachineModelID:
		words, valid = computer.MachineModelDefaults(), computer.ValidMachineModel
		end = int(cg.FesComputerMachineModelReserved0Index)
	default:
		return false
	}
	seen := make(map[int]bool)
	for _, o := range s.Options {
		if o.Word < first || o.Word >= end || seen[o.Word] {
			return false
		}
		seen[o.Word] = true
		initial := words[o.Word]
		for _, c := range o.Choices {
			words[o.Word] = c.Value
			if !valid(words) || c.ID == o.Default && c.Value != initial {
				return false
			}
		}
		words[o.Word] = initial
	}
	return true
}

// Catalog data and discovery results are immutable snapshots protected by
// programService.viewMu. The launch snapshot is private to operation.
type optionLibrary struct {
	machines map[string]coreoptions.Target // exact package ID
	ports    map[string]coreoptions.Target // unconditional menu from CONF_STR
	last     coreoptions.Target            // last launch, including host-only titles
	lastPkg  string
}

type launchSettings struct {
	target    coreoptions.Target
	profiles  coreoptions.Profiles
	originals map[int]uint16
}

// SetCoreOptionRecords replaces the available definitions atomically on
// startup, install and catalog refresh. Platform-only matches are ineligible.
func (b *ProgramBackend) SetCoreOptionRecords(records []corecatalog.CoreRecord) {
	machines := make(map[string]coreoptions.Target)
	for _, r := range records {
		c := r.Core
		if c.Options == nil || !nonzeroDigest(r.PackageID) || c.Artifact.PackageID != r.PackageID ||
			!validMachineOptions(*c.Options) {
			continue
		}
		machines[r.PackageID] = coreoptions.Target{CoreID: c.CoreID, CoreName: c.Label, Schema: *c.Options}
	}
	p := b.service.state
	p.viewMu.Lock()
	lib := &p.optionLibrary
	lib.machines = machines
	if lib.last.Schema.Layout != "fes.mister-shell" {
		if current, ok := machines[lib.lastPkg]; ok && current.CoreID == lib.last.CoreID {
			lib.last.Schema, lib.last.CoreName = current.Schema, current.CoreName
		} else {
			lib.last, lib.lastPkg = coreoptions.Target{}, ""
		}
	}
	p.viewMu.Unlock()
}

// CoreOptionTargets joins each catalog title to its package, never to its
// display name or path. It runs under the UI lock and must not touch storage.
func (b *ProgramBackend) CoreOptionTargets() []coreoptions.Target {
	b.viewMu.RLock()
	defer b.viewMu.RUnlock()
	p := b.service.state
	p.viewMu.Lock()
	defer p.viewMu.Unlock()
	lib := &p.optionLibrary
	var out []coreoptions.Target
	foundLast := false
	for _, e := range b.entries {
		pkg := e.Request.PackageID
		t, ok := lib.machines[pkg]
		if !ok {
			t = lib.ports[pkg]
		}
		if pkg == lib.lastPkg && e.ID == lib.last.GameID {
			t = lib.last
			foundLast = true
		}
		if len(t.Schema.Options) == 0 {
			continue
		}
		t.GameID, t.Title = e.ID, e.Title
		t.DiskID, t.DiskName = "", ""
		if d := e.Request.Disk; d.Format == packagestore.AtaDiskFormat && nonzeroDigest(d.SHA256) {
			t.DiskID, t.DiskName = d.SHA256, path.Base(d.Path)
		}
		out = append(out, t)
	}
	// A host-launched disk or cartridge may have no local catalog entry.
	if !foundLast && len(lib.last.Schema.Options) != 0 {
		out = append(out, lib.last)
	}
	return out
}

func (p *programService) prepareOptions(program *selectedProgram, gameID string) {
	p.settings = launchSettings{}
	if program == nil || p.skipPersistence || p.preferences == nil {
		return
	}
	id := program.identity
	var t coreoptions.Target
	if program.misterShell {
		t = coreoptions.Target{CoreID: id.CoreID, CoreName: program.descriptor.Core.Name}
	} else {
		p.viewMu.Lock()
		t = p.optionLibrary.machines[id.PackageID]
		p.viewMu.Unlock()
		if t.CoreID != id.CoreID || !slices.ContainsFunc(program.descriptor.Interfaces, func(i corepackage.Interface) bool {
			return i.Required && i.ID == t.Schema.Layout && i.Major == 1
		}) {
			return
		}
	}
	t.GameID, t.Title = gameID, gameID
	if program.misterShell && gameID == "" && nonzeroDigest(program.media0BaseSHA) {
		setCartridgeID(&t, program.media0BaseSHA)
	}
	if t.Title == "" {
		t.Title = t.CoreName
	}
	if d := program.media1Req; d.Format == packagestore.AtaDiskFormat {
		t.DiskID, t.DiskName = d.SHA256, path.Base(d.Path)
	}
	if p.launchOptions != nil && p.launchOptions.ATADisk != nil {
		t.DiskID = p.launchOptions.ATADisk.SHA256
		t.DiskName = path.Base(p.launchOptions.ATADisk.Path)
	}
	var snapshot struct {
		Profiles coreoptions.Profiles `json:"core_options"`
	}
	raw, err := p.preferences.ReadPreferences()
	if err == nil && json.Unmarshal(raw, &snapshot) == nil {
		p.settings = launchSettings{target: t, profiles: snapshot.Profiles}
	}
}

// Apply only explicit picks over the existing machine record. Retain their
// original values for Stop, even if the user edits next-launch settings mid-play.
func (s *launchSettings) machineWords(layout string, words []uint16) []uint16 {
	if s.target.Schema.Layout != layout || len(s.profiles) == 0 {
		return words
	}
	// Do not mask an invalid machine record with an otherwise valid pick.
	if (layout == cg.FesComputerInterfacePc386MachineID && !computer.ValidPc386Machine(words)) ||
		(layout == cg.FesComputerInterfacePcxtMachineID && !computer.ValidPcxtMachine(words)) ||
		(layout == cg.FesComputerInterfaceMachineModelID && !computer.ValidMachineModel(words)) {
		return words
	}
	for _, o := range s.target.Schema.Options {
		choice, scope := s.profiles.Resolve(s.target, coreoptions.Game, o)
		if scope == coreoptions.Factory {
			continue
		}
		if s.originals == nil {
			s.originals = make(map[int]uint16)
			words = slices.Clone(words)
		}
		s.originals[o.Word] = words[o.Word]
		words[o.Word] = choice.Value
	}
	return words
}

func (s *launchSettings) supportsGameportAuto() bool {
	if s.target.Schema.Layout != cg.FesComputerInterfacePc386MachineID {
		return false
	}
	for _, o := range s.target.Schema.Options {
		if o.Word == int(cg.FesComputerPc386GameportIndex) {
			return slices.ContainsFunc(o.Choices, func(c coreoptions.Choice) bool {
				return c.Value == uint16(cg.FesComputerPc386GameportOn)
			})
		}
	}
	return false
}

// autoGameport resolves gameport mode 0 (auto) to 1 (on) at launch when a
// gamepad is attached and the active package's PackageID-bound options schema
// declares word-7 gameport support, while keeping the original word for Stop.
// Pre-change fes.pc386 and fes.pcp5 packages and explicit on/off choices are
// left untouched.
func (s *launchSettings) autoGameport(gamepadAttached bool, words []uint16) []uint16 {
	index := int(cg.FesComputerPc386GameportIndex)
	if !gamepadAttached || !s.supportsGameportAuto() || len(words) != int(cg.FesComputerPc386MachineWordCount) ||
		words[index] != uint16(cg.FesComputerPc386GameportAuto) {
		return words
	}
	words = slices.Clone(words)
	if s.originals == nil {
		s.originals = make(map[int]uint16)
	}
	if _, kept := s.originals[index]; !kept {
		s.originals[index] = words[index]
	}
	words[index] = uint16(cg.FesComputerPc386GameportOn)
	return words
}

// mediaModel starts the machine that can load a title's medium. Stop puts the
// player's own model back.
func (s *launchSettings) mediaModel(program *selectedProgram, medium string, words []uint16) []uint16 {
	index := int(cg.FesComputerMachineModelModelIndex)
	model := words[index]
	if medium == "" {
		return words
	}
	switch program.identity.CoreID {
	case "fes.zx81":
		model = zx81MediaModel(medium, model)
	case "fes.spectrum":
		model = spectrumMediaModel(program, medium, model)
	}
	if model == words[index] {
		return words
	}
	words = slices.Clone(words)
	if s.originals == nil {
		s.originals = make(map[int]uint16)
	}
	if _, kept := s.originals[index]; !kept {
		s.originals[index] = words[index]
	}
	words[index] = model
	return words
}

// zx81MediaModel: a ZX80 program (a .o file, or anything in the zx80 folder)
// needs the ZX80, and a .p file any other model.
func zx81MediaModel(tape string, model uint16) uint16 {
	const zx80 = 1
	if strings.EqualFold(path.Ext(tape), ".o") || path.Dir(tape) == FESData3GamesRoot+"/zx80" {
		return zx80
	} else if model == zx80 {
		return 0
	}
	return model
}

// spectrumMediaModel: the spectrum128, spectrum-plus3 and pentagon folders name
// their machine. Elsewhere a .dsk needs the +3, and a snapshot at least the
// machine it was taken on.
func spectrumMediaModel(program *selectedProgram, medium string, model uint16) uint16 {
	const spectrum128, plus3, pentagon = 1, 2, 3
	switch strings.TrimPrefix(path.Dir(medium), FESData3GamesRoot+"/") {
	case "spectrum128":
		return spectrum128
	case "spectrum-plus3":
		return plus3
	case "pentagon":
		return pentagon
	}
	switch program.media0Format {
	case packagestore.SpectrumDiskFormat:
		return plus3
	case packagestore.SpectrumSnapshotFormat:
		if machine, _, err := computer.ConvertSpectrumSNA(program.tape); err == nil {
			if machine == computer.SpectrumMachinePlus3 {
				return plus3
			} else if machine == computer.SpectrumMachine128K && model == 0 {
				return spectrum128
			}
		}
	}
	return model
}

func (s *launchSettings) removeOverrides(words []uint16) {
	for index, original := range s.originals {
		words[index] = original
	}
}

// Use the same immutable identity for an anonymous retained cartridge and an
// anonymous stream. A bound stream uses its verified library game ID instead.
func setCartridgeID(t *coreoptions.Target, sum string) {
	t.GameID, t.Title = "media-"+sum, "Cartridge "+sum[:8]
}

// Use the exact same profile snapshot before and after the cartridge. The
// driver replaces the previous selection even if this game has no picks.
func (s *launchSettings) resolveMisterOptions(schema coreoptions.Schema) map[string]uint16 {
	s.target.Schema = schema
	values := make(map[string]uint16)
	for _, o := range schema.Options {
		if c, source := s.profiles.Resolve(s.target, coreoptions.Game, o); source != coreoptions.Factory {
			values[o.Key] = c.Value
		}
	}
	return values
}

// Before Start only unconditional fields are available. Refresh after FileIO
// for game-specific switches.
func (p *programService) applyMisterOptions(ctx context.Context, m *mistershell.Driver, pkg string, afterMedia bool) error {
	if p.settings.target.CoreID == "" {
		return nil
	}
	if err := m.ConfigureOptions(ctx, p.settings.resolveMisterOptions); err != nil {
		return err
	}
	if !afterMedia {
		t := p.settings.target
		p.viewMu.Lock()
		defer p.viewMu.Unlock()
		lib := &p.optionLibrary
		if lib.ports == nil || len(lib.ports) >= MaxProgramEntries {
			lib.ports = make(map[string]coreoptions.Target)
		}
		lib.ports[pkg] = coreoptions.Target{CoreID: t.CoreID, CoreName: t.CoreName, Schema: t.Schema}
	}
	return nil
}
