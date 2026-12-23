// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
)

func machineOptionRecord(t *testing.T, dir, coreID, pkg string) corecatalog.CoreRecord {
	t.Helper()
	raw, err := os.ReadFile("../../../../sources/misteross/cores/" + dir + "/fes/options.json")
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
