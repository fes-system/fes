package corepackage

import "testing"

func TestTakesCartridge(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    Descriptor
		want bool
	}{
		{"cartridge rom", Descriptor{ROM: &ROM{Role: "cartridge"}}, true},
		{"firmware rom", Descriptor{ROM: &ROM{Role: "firmware"}}, false},
		{"required blob", Descriptor{Interfaces: []Interface{{ID: "fes.media.blob", Major: 1, Required: true}}}, true},
		{"optional blob", Descriptor{Interfaces: []Interface{{ID: "fes.media.blob", Major: 1}}}, false},
		{"bios and cartridge list", Descriptor{Format: 4, ROMs: []ROMRequirement{{Role: "bios"}, {Role: "cartridge"}}}, false},
		{"tape machine", Descriptor{ROM: &ROM{Role: "firmware"}, Interfaces: []Interface{{ID: "fes.media.zx81-tape", Major: 1, Required: true}}}, false},
		{"neither", Descriptor{}, false},
	} {
		if got := TakesCartridge(tc.d); got != tc.want {
			t.Errorf("%s: TakesCartridge = %v", tc.name, got)
		}
	}
}
