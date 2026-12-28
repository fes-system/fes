// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
)

func machineOptionRecord(t *testing.T, dir, coreID, pkg string) corecatalog.CoreRecord {
	t.Helper()
	// A core with its own repository keeps a copy of its declaration in testdata.
	raw, err := os.ReadFile("testdata/" + dir + "-options.json")
	if os.IsNotExist(err) {
		raw, err = os.ReadFile("../../../../sources/misteross/cores/" + dir + "/fes/options.json")
	}
	if err != nil {
		t.Fatal(err)
	}
	var s coreoptions.Schema
	if err := json.Unmarshal(raw, &s); err != nil || !validMachineOptions(s) {
		t.Fatalf("invalid core-owned declaration: %v %+v", err, s)
	}
	return corecatalog.CoreRecord{PackageID: pkg, Core: corecatalog.CoreV2{
		CoreID: coreID, Label: dir, Options: &s,
		Artifact:      corecatalog.ArtifactV2{PackageID: pkg, Kind: corecatalog.ArtifactFCore},
		Compatibility: corecatalog.CompatibilityV2{RequiredInterfaces: []corecatalog.InterfaceContract{{ID: s.Layout, Major: 1}}},
	}}
}

func writeOptionProfiles(t *testing.T, p *ProgramPreferences, profiles coreoptions.Profiles) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"core_options": profiles})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.WritePreferences(raw); err != nil {
		t.Fatal(err)
	}
}

func pinOption(t *testing.T, profiles *coreoptions.Profiles, target coreoptions.Target, scope coreoptions.Scope, key, id string) {
	t.Helper()
	if err := profiles.Set(target, scope, coreoptions.Option{Key: key}, id); err != nil {
		t.Fatal(err)
	}
}

func TestCoreOptionTargetsAndProtectedWords(t *testing.T) {
	pkg, disk := strings.Repeat("a", 64), strings.Repeat("b", 64)
	record := machineOptionRecord(t, "fes-pc386", "fes.pc386", pkg)
	req := packagestore.Request{PackageID: pkg, Disk: packagestore.TapeRequest{
		Format: packagestore.AtaDiskFormat, Path: "games/Drive.img", SHA256: disk,
	}}
	b := &ProgramBackend{service: &ProgramService{state: &programService{}}, entries: []ProgramEntry{
		{ID: "one", Title: "Same name", Request: req},
		{ID: "two", Title: "Same name", Request: req},
		{ID: "other", Request: packagestore.Request{PackageID: disk}},
	}}
	b.SetCoreOptionRecords([]corecatalog.CoreRecord{record})
	targets := b.CoreOptionTargets()
	if len(targets) != 2 || targets[0].GameID != "one" || targets[1].GameID != "two" ||
		targets[0].DiskID != disk || targets[1].DiskName != "Drive.img" {
		t.Fatalf("wrong options targets: %+v", targets)
	}
	var profiles coreoptions.Profiles
	pinOption(t, &profiles, targets[0], coreoptions.Disk, "sb_base", "240h")
	pinOption(t, &profiles, targets[0], coreoptions.Game, "sb_irq", "irq5")
	stock := computer.Pc386MachineDefaults()
	stock[40] = 1234
	for i, target := range targets {
		s := launchSettings{target: target, profiles: profiles}
		w := s.machineWords(target.Schema.Layout, stock)
		if w[4] != 0x240 || w[5] != []uint16{5, 7}[i] || w[40] != 1234 || stock[4] != 0x220 {
			t.Fatalf("wrong overlay: %v", w)
		}
		w[40]++
		s.removeOverrides(w)
		if w[40] != 1235 || !slices.Equal(w[:8], stock[:8]) {
			t.Fatal("Stop contaminated machine settings or dropped a CMOS change")
		}
	}
	broken := slices.Clone(stock)
	broken[4] = 0xff
	settings := launchSettings{target: targets[0], profiles: profiles}
	if got := settings.machineWords(targets[0].Schema.Layout, broken); computer.ValidPc386Machine(got) {
		t.Fatal("an override hid a corrupt machine record")
	}
	b.service.state.optionLibrary.last, b.service.state.optionLibrary.lastPkg = targets[0], pkg
	b.entries[0].Request.Disk = packagestore.TapeRequest{}
	if got := b.CoreOptionTargets()[0]; got.DiskID != "" || got.DiskName != "" {
		t.Fatalf("stale disk after catalog change: %+v", got)
	}
	for name, mutate := range map[string]func(*corecatalog.CoreRecord){
		"other version": func(r *corecatalog.CoreRecord) { r.Core.Artifact.PackageID = disk },
		"CMOS":          func(r *corecatalog.CoreRecord) { r.Core.Options.Options[0].Word = 8 },
		"huge index":    func(r *corecatalog.CoreRecord) { r.Core.Options.Options[0].Word = 5000 },
		"invalid port":  func(r *corecatalog.CoreRecord) { r.Core.Options.Options[0].Choices[1].Value = 0x260 },
		"wrong layout":  func(r *corecatalog.CoreRecord) { r.Core.Options.Layout = "unknown" },
	} {
		r := machineOptionRecord(t, "fes-pc386", "fes.pc386", pkg)
		mutate(&r)
		b.SetCoreOptionRecords([]corecatalog.CoreRecord{r})
		if len(b.CoreOptionTargets()) != 0 {
			t.Errorf("offered %s", name)
		}
	}
}

// A family core's own options pick the model and memory size. The same title
// can be another model without touching its saved record.
func TestMachineModelOptions(t *testing.T) {
	schema := coreoptions.Schema{Layout: "fes.machine.model", Options: []coreoptions.Option{
		{Group: "Machine", Key: "model", Word: 0, Label: "Model", Help: "Which machine to be.", Default: "first",
			Choices: []coreoptions.Choice{{ID: "first", Label: "First", Value: 0}, {ID: "second", Label: "Second", Value: 1}}},
		{Group: "Machine", Key: "memory", Word: 1, Label: "Memory", Help: "How much memory it has.", Default: "small",
			Choices: []coreoptions.Choice{{ID: "small", Label: "Small", Value: 0}, {ID: "large", Label: "Large", Value: 1}}},
	}}
	if err := schema.Validate(); err != nil || !validMachineOptions(schema) {
		t.Fatalf("family options refused: %v", err)
	}
	target := coreoptions.Target{CoreID: "fes.zx81", GameID: "maze", Schema: schema}
	var profiles coreoptions.Profiles
	pinOption(t, &profiles, target, coreoptions.Core, "memory", "large")
	pinOption(t, &profiles, target, coreoptions.Game, "model", "second")
	for game, want := range map[string][]uint16{"maze": {1, 1, 0, 0}, "other": {0, 1, 0, 0}} {
		target.GameID = game
		s := launchSettings{target: target, profiles: profiles}
		words := s.machineWords(schema.Layout, computer.MachineModelDefaults())
		if !slices.Equal(words, want) {
			t.Fatalf("%s: words %v, want %v", game, words, want)
		}
		s.removeOverrides(words)
		if !slices.Equal(words, computer.MachineModelDefaults()) {
			t.Fatalf("%s: Stop kept the overrides: %v", game, words)
		}
	}
	for tape, want := range map[string]uint16{
		"": 1, "fesdata3/games/zx81/Maze.O": 1, "fesdata3/games/zx80/maze.p": 1, "fesdata3/games/zx81/maze.p": 0,
	} {
		s := launchSettings{target: target, profiles: profiles}
		s.target.GameID = "maze"
		saved := []uint16{2, 0, 0, 0}
		words := s.mediaModel(&selectedProgram{identity: fabricmodel.PackageIdentity{CoreID: "fes.zx81"}}, tape, s.machineWords(schema.Layout, saved))
		if !slices.Equal(words, []uint16{want, 1, 0, 0}) {
			t.Errorf("tape %q: words %v, want model %d", tape, words, want)
		}
		if s.removeOverrides(words); !slices.Equal(words, saved) {
			t.Errorf("tape %q: Stop kept %v", tape, words)
		}
	}
	snapshot := func(size int) []byte {
		data := make([]byte, size)
		data[24] = 0x80 // SP in RAM
		_, stream, err := computer.ConvertSpectrumSNA(data)
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	for _, tc := range []struct {
		path, format string
		data         []byte
		saved, want  uint16
	}{
		{"", "", nil, 1, 1},
		{"fesdata3/games/spectrum/a.tap", packagestore.SpectrumTapeFormat, nil, 1, 1},
		{"fesdata3/games/spectrum128/a.tap", packagestore.SpectrumTapeFormat, nil, 0, 1},
		{"fesdata3/games/pentagon/a.dsk", packagestore.SpectrumDiskFormat, nil, 0, 3},
		{"fesdata3/games/spectrum/a.dsk", packagestore.SpectrumDiskFormat, nil, 0, 2},
		{"fesdata3/games/spectrum/a.sna", packagestore.SpectrumSnapshotFormat, snapshot(49179), 0, 0},
		{"fesdata3/games/spectrum/b.sna", packagestore.SpectrumSnapshotFormat, snapshot(131103), 0, 1},
		{"fesdata3/games/spectrum/b.sna", packagestore.SpectrumSnapshotFormat, snapshot(131103), 3, 3},
	} {
		program := &selectedProgram{identity: fabricmodel.PackageIdentity{CoreID: "fes.spectrum"}, media0Format: tc.format, tape: tc.data}
		var s launchSettings
		saved := []uint16{tc.saved, 0, 0, 0}
		words := s.mediaModel(program, tc.path, saved)
		if words[0] != tc.want {
			t.Errorf("%q over model %d: model %d, want %d", tc.path, tc.saved, words[0], tc.want)
		}
		if s.removeOverrides(words); words[0] != tc.saved {
			t.Errorf("%q: Stop kept model %d", tc.path, words[0])
		}
	}
	for name, mutate := range map[string]func(*coreoptions.Schema){
		"reserved word":   func(s *coreoptions.Schema) { s.Options[1].Word = 2 },
		"value past 15":   func(s *coreoptions.Schema) { s.Options[0].Choices[1].Value = 16 },
		"nonzero default": func(s *coreoptions.Schema) { s.Options[0].Default = "second" },
	} {
		bad := schema
		bad.Options = slices.Clone(schema.Options)
		bad.Options[0].Choices = slices.Clone(schema.Options[0].Choices)
		mutate(&bad)
		if validMachineOptions(bad) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestPc386AutoGameport(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	record := machineOptionRecord(t, "fes-pc386", "fes.pc386", pkg)
	target := coreoptions.Target{CoreID: "fes.pc386", GameID: "tyrian", Schema: *record.Core.Options}
	stock := computer.Pc386MachineDefaults()

	// No schema (volatile/catalog-less launch) never overrides word 7.
	var noSchema launchSettings
	if got := noSchema.autoGameport(true, stock); got[7] != 0 || len(noSchema.originals) != 0 {
		t.Fatalf("no-schema+plugged: word7=%d originals=%v", got[7], noSchema.originals)
	}

	// Pre-change schema without word-7 gameport (old fes.pc386 or fes.pcp5)
	// never overrides word 7 even with a gamepad attached.
	oldSchema := *record.Core.Options
	oldSchema.Options = slices.DeleteFunc(slices.Clone(oldSchema.Options), func(o coreoptions.Option) bool {
		return o.Word == 7
	})
	oldSettings := launchSettings{target: coreoptions.Target{CoreID: "fes.pc386", GameID: "tyrian", Schema: oldSchema}}
	if got := oldSettings.autoGameport(true, stock); got[7] != 0 || len(oldSettings.originals) != 0 {
		t.Fatalf("old-schema+plugged: word7=%d originals=%v", got[7], oldSettings.originals)
	}

	// auto (0) with gameport schema and no gamepad stays 0.
	s := launchSettings{target: target}
	if got := s.autoGameport(false, stock); got[7] != 0 || len(s.originals) != 0 {
		t.Fatalf("auto+unplugged: word7=%d originals=%v", got[7], s.originals)
	}

	// auto (0) with gameport schema and gamepad transiently overrides to on (1) and Stop restores 0.
	got := s.autoGameport(true, stock)
	if got[7] != 1 || stock[7] != 0 {
		t.Fatalf("auto+plugged: got=%d stock=%d", got[7], stock[7])
	}
	s.removeOverrides(got)
	if got[7] != 0 {
		t.Fatalf("Stop kept override: word7=%d", got[7])
	}

	// Explicit off (2) with gamepad stays 2.
	var offProfiles coreoptions.Profiles
	pinOption(t, &offProfiles, target, coreoptions.Game, "gameport", "off")
	offSettings := launchSettings{target: target, profiles: offProfiles}
	offWords := offSettings.autoGameport(true, offSettings.machineWords(target.Schema.Layout, stock))
	if offWords[7] != 2 {
		t.Fatalf("off+plugged: word7=%d want 2", offWords[7])
	}
	offSettings.removeOverrides(offWords)
	if offWords[7] != 0 {
		t.Fatalf("Stop failed to restore original word7=%d", offWords[7])
	}

	// Explicit on (1) with no gamepad stays 1.
	var onProfiles coreoptions.Profiles
	pinOption(t, &onProfiles, target, coreoptions.Game, "gameport", "on")
	onSettings := launchSettings{target: target, profiles: onProfiles}
	onWords := onSettings.autoGameport(false, onSettings.machineWords(target.Schema.Layout, stock))
	if onWords[7] != 1 {
		t.Fatalf("on+unplugged: word7=%d want 1", onWords[7])
	}
	onSettings.removeOverrides(onWords)
	if onWords[7] != 0 {
		t.Fatalf("Stop failed to restore original word7=%d", onWords[7])
	}
}
