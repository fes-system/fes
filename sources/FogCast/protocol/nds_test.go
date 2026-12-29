// SPDX-License-Identifier: GPL-3.0-or-later
package protocol

import (
	"net/http"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestDeclaresNDS(t *testing.T) {
	var d corepackage.Descriptor
	d.Format, d.Core.ID = 2, "fes.nds"
	d.Target.Platform, d.Target.ProgrammingProfile = "de25_nano", "de25-linux-computer-v1"
	d.ABI = corepackage.Contract{ID: "fes.computer", Major: 1}
	for _, id := range []string{"fes.fabric.de25-nds-loader", "fes.memory.hps-ddr", "fes.fabric.de25-hps-window"} {
		d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: id, Major: 1, Required: true})
	}
	if DeclaresNDS(d) {
		t.Fatal("missing capture contract")
	}
	d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: "fes.capture.de25-native", Major: 1})
	if !DeclaresNDS(d) {
		t.Fatal("DS binding rejected")
	}
	for i, original := range d.Interfaces {
		d.Interfaces[i].Required = !original.Required
		if DeclaresNDS(d) {
			t.Errorf("wrong requirement for %s accepted", original.ID)
		}
		d.Interfaces[i] = original
		d.Interfaces[i].Minor++
		if DeclaresNDS(d) {
			t.Errorf("unsupported %s minor accepted", original.ID)
		}
		d.Interfaces[i] = original
	}
	d.Target.ProgrammingProfile = "de25-linux-menu-v1"
	if DeclaresNDS(d) {
		t.Fatal("menu profile accepted")
	}
	d.Target.ProgrammingProfile = "de25-linux-computer-v1"
	d.Core.ID = "org.custom-nds"
	if !DeclaresNDS(d) {
		t.Fatal("alternate core ID with DS interfaces rejected")
	}
	d.Core.ID = ""
	if DeclaresNDS(d) {
		t.Fatal("empty core ID accepted")
	}
}

func TestNDSCardBinding(t *testing.T) {
	if !AdmitNDSCardSize(512) || !AdmitNDSCardSize(512<<20) || AdmitNDSCardSize(511) || AdmitNDSCardSize(512<<20+1) {
		t.Fatal("DS size bounds")
	}
	sha := strings.Repeat("e", 64)
	input := LibraryMachineBinding{GameID: "touch-1", NDSCard: &NDSCard{SHA256: sha, SaveBytes: 8192}}
	h := make(http.Header)
	input.SetHeaders(h)
	got, ok := LibraryMachineHeaders(h)
	if !input.Valid() || !ok || got == nil || got.NDSCard == nil || *got.NDSCard != *input.NDSCard || got.GameID != input.GameID || len(h) != 2 {
		t.Fatal("DS binding", h)
	}
	input.NDSCard.System = NDSSystem{BIOS7: strings.Repeat("a", 64), BIOS9: strings.Repeat("b", 64), Firmware: strings.Repeat("c", 64)}
	input.SetHeaders(h)
	got, ok = LibraryMachineHeaders(h)
	if !ok || got == nil || got.NDSCard == nil || *got.NDSCard != *input.NDSCard {
		t.Fatal("DS system binding", h)
	}
	full := h.Get(NDSCardHeader)
	for _, value := range []string{full + ":", full[:len(full)-1], sha + ":8192:::", sha + ":8192:" + sha, sha + ":8192:" + sha + ":" + sha, sha + ":8192:" + sha + "::" + sha, "", sha, sha + ":0", sha + ":0512", sha + ":513", sha + ":4294967808", "/tmp/game:512"} {
		bad := h.Clone()
		bad.Set(NDSCardHeader, value)
		if _, ok := LibraryMachineHeaders(bad); ok {
			t.Errorf("accepted %q", value)
		}
	}
	for _, header := range []string{LibraryGameHeader, NDSCardHeader, DiskImageHeader, DiskGeometryHeader, Model3ImageHeader, DreamcastImageHeader, CDImageHeader, FloppyImageHeader, MidiEnabledHeader, SoundFontHeader} {
		bad := h.Clone()
		bad.Add(header, sha)
		if _, ok := LibraryMachineHeaders(bad); ok {
			t.Error("accepted mixed binding", header)
		}
	}
}
