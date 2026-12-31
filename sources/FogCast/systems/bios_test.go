package systems

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestSortBIOSFolderKnowsWhoseBIOSEachFolderHolds(t *testing.T) {
	root := filesTree(t, "PSX/scph5501.bin", "Neo Geo/sp-s2.sp1", "Sinclair/ZX81/zx81.rom", "C64/C64 Forever/kernal.rom",
		"PC Engine CD/syscard3.pce", "Genesis/32x_m_bios.bin", "NES/disksys.rom", "FDS/disksys.rom", "MAME devices/qsound.zip", "Unheard Of/x.bin", ".hidden/PSX/x.bin", "loose.bin")
	got, err := SortBIOSFolder(root, os.ReadDir)
	if err != nil {
		t.Fatal(err)
	}
	for system, want := range map[protocol.System][]string{
		protocol.PsxPlatform:     {"PSX"},
		protocol.NeoGeoPlatform:  {"Neo Geo"},
		"zx81":                   {"Sinclair/ZX81"},
		"c64":                    {"C64", "C64/C64 Forever"},
		protocol.PceCDPlatform:   {"PC Engine CD"},
		protocol.SystemMegaDrive: {"Genesis"},
		protocol.SystemNES:       {"FDS", "NES"},
		protocol.ArcadePlatform:  {"MAME devices"},
	} {
		for i := range want {
			want[i] = filepath.Join(root, want[i])
		}
		if !slices.Equal(got[system], want) {
			t.Errorf("%s = %v, want %v", system, got[system], want)
		}
	}
	for system, dirs := range got {
		if slices.ContainsFunc(dirs, func(dir string) bool {
			return filepath.Base(dir) == "Unheard Of" || filepath.Base(filepath.Dir(dir)) == ".hidden"
		}) {
			t.Errorf("%s has %v", system, dirs)
		}
	}
	for name, want := range map[string]bool{"BIOS": true, "bios": true, "BIOSes": true, "Bios Dumps": false} {
		if IsBIOSFolderName(name) != want {
			t.Errorf("IsBIOSFolderName(%q) = %v", name, !want)
		}
	}
}
