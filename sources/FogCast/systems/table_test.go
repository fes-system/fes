package systems

import (
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestSMBFolderUsesMappedAlias(t *testing.T) {
	snes, ok := SMBFolder(DefaultSMBShareRoot, protocol.SystemSNES)
	if !ok || snes != "//deano-clawz/Games/Games/SNES" {
		t.Fatalf("SNES folder = %q, %v", snes, ok)
	}
	mega, ok := SMBFolder(DefaultSMBShareRoot+"/", protocol.SystemMegaDrive)
	if !ok || mega != "//deano-clawz/Games/Games/Genesis" {
		t.Fatalf("Mega Drive folder = %q, %v", mega, ok)
	}
	nes, ok := SMBFolder(DefaultSMBShareRoot, protocol.SystemNES)
	if !ok || nes != "//deano-clawz/Games/Games/NES" {
		t.Fatalf("NES folder = %q, %v", nes, ok)
	}
	sms, ok := SMBFolder(DefaultSMBShareRoot, protocol.SystemSMS)
	if !ok || sms != "//deano-clawz/Games/Games/SMS" {
		t.Fatalf("SMS folder = %q, %v", sms, ok)
	}
	for _, test := range []struct {
		system protocol.System
		alias  string
	}{
		{protocol.SystemGameBoy, "gb"},
		{protocol.SystemGBA, "gba"},
		{protocol.NDSPlatform, "Nintendo DS"},
		{protocol.SystemPCE, "pce"},
		{protocol.SystemGameGear, "gg"},
		{protocol.SystemGameBoyColor, "Game Boy Color"},
		{protocol.SystemAtari2600, "Atari2600"},
		{protocol.SystemColecoVision, "ColecoVision"},
		{protocol.SystemAtariLynx, "AtariLynx"},
		{protocol.SystemWonderSwan, "WonderSwan"},
		{protocol.SystemWonderSwanColor, "WonderSwan Color"},
		{protocol.SystemAtari7800, "Atari7800"},
		{protocol.SystemIntellivision, "Intellivision"},
	} {
		folder, ok := SMBFolder(DefaultSMBShareRoot, test.system)
		want := DefaultSMBShareRoot + "/" + test.alias
		if !ok || folder != want {
			t.Fatalf("%s folder = %q, %v; want %q", test.system, folder, ok, want)
		}
	}
}

func TestSMSDisplayLabel(t *testing.T) {
	row, ok := Lookup(protocol.SystemSMS)
	if !ok || row.Label != "Sega Master System" || row.PlatformID != protocol.SystemSMS {
		t.Fatalf("sms = %+v %v", row, ok)
	}
}

func TestPlayedFollowsTheCoresFileTypes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		system     protocol.System
		extensions []string
		want       []protocol.System
	}{
		{"takes both types", protocol.SystemGameBoy, []string{".GBC", "gb", ".bin"}, []protocol.System{protocol.SystemGameBoy, protocol.SystemGameBoyColor}},
		{"plain Game Boy only", protocol.SystemGameBoy, []string{".gb"}, []protocol.System{protocol.SystemGameBoy}},
		{"SG-1000 in a ColecoVision", protocol.SystemColecoVision, []string{".col", ".bin", ".rom", ".sg"}, []protocol.System{protocol.SystemColecoVision, protocol.SystemSG1000}},
		{"a PC Engine and its CD", protocol.SystemPCE, []string{".pce", ".sgx"}, []protocol.System{protocol.SystemPCE, protocol.PceCDPlatform}},
		{"a PC Engine that lists no types", protocol.SystemPCE, nil, []protocol.System{protocol.SystemPCE, protocol.PceCDPlatform}},
		{"an Amiga with floppies", "amiga", []string{".adf", ".hdf"}, []protocol.System{"amiga"}},
		{"a CD32", "amiga", []string{".iso", ".cue"}, []protocol.System{protocol.AmigaCD32Platform}},
		{"an Amiga with a hard disk only", "amiga", []string{".hdf"}, []protocol.System{"amiga"}},
		{"no types listed", protocol.SystemGameBoy, nil, []protocol.System{protocol.SystemGameBoy}},
		{"another machine", protocol.SystemNES, []string{".nes", ".gbc"}, []protocol.System{protocol.SystemNES}},
		{"no system", "", []string{".gbc"}, nil},
	} {
		if got := Played(tc.system, tc.extensions); !slices.Equal(got, tc.want) {
			t.Errorf("%s: Played = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestTagsAreClassifiedAndCopied(t *testing.T) {
	row, ok := Lookup(protocol.SystemColecoVision)
	if !ok {
		t.Fatal("colecovision missing")
	}
	want := map[string]bool{"cpu:z80": true, "vdp:tms9918": true, "vdp:tms9918-family": true}
	for _, tag := range row.Tags {
		delete(want, tag)
	}
	if len(want) != 0 {
		t.Fatalf("colecovision missing tags %v (have %v)", want, row.Tags)
	}
	row.Tags[0] = "mutated"
	again, _ := Lookup(protocol.SystemColecoVision)
	if again.Tags[0] == "mutated" {
		t.Fatal("Lookup must return a defensive copy of Tags")
	}
	for _, r := range Rows() {
		for _, tag := range r.Tags {
			if !strings.Contains(tag, ":") && tag != "handheld" && tag != "discrete-logic" {
				t.Errorf("%s: tag %q should be namespaced", r.PlatformID, tag)
			}
		}
	}
}

func TestCatalogRowsHaveNoImplicitFPGALaunch(t *testing.T) {
	for _, row := range Rows() {
		if row.Capability != CapabilityCatalog {
			t.Fatalf("unexpected capability for %s: %s", row.PlatformID, row.Capability)
		}
	}
	for _, id := range ComputerFamilies() {
		row, ok := Lookup(id)
		if !ok {
			t.Fatalf("computer family %q missing from system table", id)
		}
		if row.LaunchSystem != "" {
			t.Fatalf("computer family %q has LaunchSystem %q, want empty", id, row.LaunchSystem)
		}
		if Mapped(id) {
			t.Fatalf("computer family %q must not have FolderAlias/Mapped=true", id)
		}
		if len(row.Extensions) == 0 {
			t.Fatalf("computer family %q missing Extensions", id)
		}
	}
}
