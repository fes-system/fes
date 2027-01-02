package protocol

import (
	"encoding/json"
	"github.com/fes-system/fes/sources/software/corepackage"
	"os"
	"testing"
)

func TestMediaStreamCapabilityFrozenBounds(t *testing.T) {
	for _, tc := range []struct {
		name            string
		min, max, chunk uint32
		valid           bool
	}{
		{"guaranteed", 1, 32768, 512, true},
		{"ceiling", 1, 33554432, 512, true},
		{"min two", 2, 32768, 512, false},
		{"legacy max", 1, 16384, 512, false},
		{"above ceiling", 1, 33554433, 512, false},
		{"small chunk", 1, 32768, 256, false},
		{"large chunk", 1, 32768, 513, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &MediaStreamCapability{Interface: MediaStreamInterface(), MinBytes: tc.min, MaxBytes: tc.max, ChunkBytes: tc.chunk}
			if c.Valid() != tc.valid {
				t.Fatalf("Valid(%+v) = %v", c, c.Valid())
			}
		})
	}
	var absent *MediaStreamCapability
	if absent.Valid() {
		t.Fatal("missing capability accepted")
	}
	c := &MediaStreamCapability{Interface: MediaStreamInterface(), MinBytes: 1, MaxBytes: 32768, ChunkBytes: 512}
	c.Interface.Minor++
	if c.Valid() {
		t.Fatal("unknown version accepted")
	}
}

func TestMediaStreamMaximumIsScopedToProgrammingProfile(t *testing.T) {
	for _, tc := range []struct {
		name, profile, core string
		ext                 string
		max                 uint32
		size                int64
		bound               bool
		want                bool
	}{
		{name: "standard declared maximum", profile: "fes-gp-v1", max: 32768, size: 32768, want: true},
		{name: "standard clamps larger runtime maximum", profile: "fes-gp-v1", max: 4 << 20, size: 32768, want: true},
		{name: "standard rejects beyond declared maximum", profile: "fes-gp-v1", max: 32 << 20, size: 32769, want: false},
		{name: "missing profile stays bounded", max: 4 << 20, size: 32769, want: false},
		{name: "PC Engine HuCard maximum", profile: "mister-pce-v1", max: 32 << 20, size: 1 << 20, want: true},
		{name: "PC Engine rejects above HuCard maximum", profile: "mister-pce-v1", max: 32 << 20, size: (1 << 20) + 1, want: false},
		{name: "PC Engine full disc", profile: "mister-pce-v1", max: uint32(PceCDMaxBytes), size: PceCDMaxBytes, bound: true, want: true},
		{name: "PC Engine disc requires a content binding", profile: "mister-pce-v1", max: uint32(PceCDMaxBytes), size: PceCDMaxBytes, want: false},
		{name: "PC Engine disc respects advertised maximum", profile: "mister-pce-v1", max: 1 << 20, size: (1 << 20) + 1, bound: true, want: false},
		{name: "DE25 PC Engine mixed disc", core: MisterFesPCECore, profile: MisterShellProfile, ext: "pcd", max: uint32(PceCDMaxBytes), size: PceCDMaxBytes, bound: true, want: true},
		{name: "DE25 PC Engine ISO", core: MisterFesPCECore, profile: MisterShellProfile, ext: "iso", max: uint32(PceCDMaxBytes), size: 20 + 256<<10 + 2048, bound: true, want: true},
		{name: "DE25 PC Engine ISO needs read-only drive", core: MisterFesPCECore, profile: MisterShellProfile, ext: "iso", max: 36 << 20, size: 20 + 256<<10 + 2048, bound: true, want: false},
		{name: "DE25 PC Engine mixed disc needs read-only drive", core: MisterFesPCECore, profile: MisterShellProfile, ext: "pcd", max: 36 << 20, size: 1 << 20, bound: true, want: false},
		{name: "DE25 PC Engine unbound disc", core: MisterFesPCECore, profile: MisterShellProfile, ext: "pcd", max: uint32(PceCDMaxBytes), size: 1 << 20, want: false},
		{name: "DE25 PC Engine HuCard on older kit", core: MisterFesPCECore, profile: MisterShellProfile, ext: "pce", max: 36 << 20, size: 1 << 20, bound: true, want: true},
		{name: "DE25 PC Engine disc capacity excludes HuCards", core: MisterFesPCECore, profile: MisterShellProfile, ext: "pce", max: uint32(PceCDMaxBytes), size: 37 << 20, bound: true, want: false},
		{name: "DE25 Sega CD bound disc", core: MisterMegaCDCore, profile: MisterShellProfile, max: uint32(PceCDMaxBytes), size: PceCDMaxBytes, bound: true, want: true},
		{name: "DE25 Sega CD always requires a binding", core: MisterMegaCDCore, profile: MisterShellProfile, max: uint32(PceCDMaxBytes), size: 16 << 10, want: false},
		{name: "Sega CD bound disc", profile: MegaCDProfile, max: uint32(PceCDMaxBytes), size: PceCDMaxBytes, bound: true, want: true},
		{name: "Sega CD requires a binding even for small media", profile: MegaCDProfile, max: uint32(PceCDMaxBytes), size: 16 << 10, want: false},
		{name: "Sega CD rejects oversized media", profile: MegaCDProfile, max: uint32(PceCDMaxBytes), size: PceCDMaxBytes + 1, bound: true, want: false},
		{name: "MiSTer shell file up to the stream limit", profile: MisterShellProfile, max: uint32(PceCDMaxBytes), size: MaxMediaStreamBytes, want: true},
		{name: "MiSTer shell unbound file stays within the stream limit", profile: MisterShellProfile, max: uint32(PceCDMaxBytes), size: MaxMediaStreamBytes + 1, want: false},
		{name: "MiSTer shell bound PSX disc", profile: MisterShellProfile, max: uint32(PceCDMaxBytes), size: PceCDMaxBytes, bound: true, want: true},
		{name: "MiSTer shell disc respects advertised maximum", profile: MisterShellProfile, max: uint32(MaxMediaStreamBytes), size: MaxMediaStreamBytes + 1, bound: true, want: false},
		{name: "MiSTer shell bound Neo Geo cartridge past 32 MiB", profile: MisterShellProfile, max: 128 << 20, size: 89 << 20, bound: true, want: true},
		{name: "MiSTer shell Neo Geo cartridge within its advertised 128 MiB", profile: MisterShellProfile, max: 128 << 20, size: 128<<20 + 1, bound: true, want: false},
		{name: "NES cartridge maximum", profile: "mister-nes-v1", max: 32 << 20, size: 16 + 40*1024, want: true},
		{name: "NES rejects above cartridge maximum", profile: "mister-nes-v1", max: 32 << 20, size: 17 + 40*1024, want: false},
		{name: "GBA volatile diagnostic", profile: "mister-gba-v1", max: GbaRetailROMBytes, size: GbaDiagnosticROMBytes, want: true},
		{name: "GBA bound retail SRAM", profile: "mister-gba-v1", max: GbaRetailROMBytes, size: GbaRetailROMBytes, bound: true, want: true},
		{name: "GBA bound 16 MiB Flash", profile: "mister-gba-v1", max: GbaFlashROMBytes, size: GbaFlashROMBytes, bound: true, want: true},
		{name: "GBA Flash requires a binding", profile: "mister-gba-v1", max: GbaFlashROMBytes, size: GbaFlashROMBytes, want: false},
		{name: "GBA Flash respects older runtime maximum", profile: "mister-gba-v1", max: GbaRetailROMBytes, size: GbaFlashROMBytes, bound: true, want: false},
		{name: "GBA retail requires a binding", profile: "mister-gba-v1", max: GbaRetailROMBytes, size: GbaRetailROMBytes, want: false},
		{name: "GBA rejects another retail size", profile: "mister-gba-v1", max: GbaRetailROMBytes, size: 4 << 20, bound: true, want: false},
		{name: "GBA respects the runtime capacity", profile: "mister-gba-v1", max: GbaDiagnosticROMBytes, size: GbaRetailROMBytes, bound: true, want: false},
		{name: "Mega Drive exception", profile: "mister-megadrive-v1", max: 32 << 20, size: 4 << 20, want: true},
		{name: "Mega Drive above exception", profile: "mister-megadrive-v1", max: 32 << 20, size: (4 << 20) + 1, want: false},
		{name: "Mega Drive respects smaller runtime maximum", profile: "mister-megadrive-v1", max: 32768, size: 32769, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const packageID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			p := &CorePackageStatus{
				PackageID:          packageID,
				Generation:         1,
				ProgrammingProfile: tc.profile,
				CoreID:             tc.core,
				ABI:                RuntimeContract{ID: "fes.simple-computer", Major: 1},
				ActiveInterfaces: []RuntimeInterface{
					{ID: "fes.media.blob", Major: 1},
					{ID: MediaStreamInterface().ID, Major: 1},
				},
				MediaStream: &MediaStreamCapability{Interface: MediaStreamInterface(), MinBytes: 1, MaxBytes: tc.max, ChunkBytes: 512},
			}
			status := Status{State: StateActive, Development: true, CorePackage: p}
			binding := DevelopmentMediaBinding{Stream: true, PackageID: packageID, Generation: 1, Extension: tc.ext}
			if tc.bound {
				binding.GameID, binding.BaseMediaID = "pcecd-disc", packageID
			}
			if !MediaStreamCapable(p) {
				t.Fatal("valid runtime stream capability rejected")
			}
			if got := binding.AcceptsSize(status, tc.size); got != tc.want {
				t.Fatalf("AcceptsSize(%d) with profile %q = %v, want %v", tc.size, tc.profile, got, tc.want)
			}
		})
	}
}

func TestDeclaredStreamRequiresBothExactRequiredInterfaces(t *testing.T) {
	for _, tc := range []struct {
		name           string
		legacy, stream bool
		major          uint16
		want           int64
	}{
		{"required pair", true, true, 1, 32768},
		{"optional legacy", false, true, 1, 16384},
		{"optional stream", true, false, 1, 16384},
		{"unknown stream", true, true, 2, 16384},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := corepackage.Descriptor{Core: corepackage.Core{ID: "example.not-sms"}, ABI: corepackage.Contract{ID: "fes.simple-computer", Major: 1}, Interfaces: []corepackage.Interface{
				{ID: "fes.media.blob", Major: 1, Required: tc.legacy},
				{ID: MediaStreamInterface().ID, Major: int64(tc.major), Required: tc.stream},
			}}
			got := DeclaredCoreMediaCapabilities(d)
			if len(got) != 1 || got[0].MaxBytes != tc.want {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestSharedStreamSizeVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/fes-media-stream-v1/exchanges.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Endpoint struct {
			Min   uint32
			Max   uint32
			Chunk uint32 `json:"chunk_max"`
		}
		Sizes []struct {
			Total  int64
			Accept bool `json:"sms_accept"`
		} `json:"size_vectors"`
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	c := &MediaStreamCapability{Interface: MediaStreamInterface(), MinBytes: fixture.Endpoint.Min, MaxBytes: fixture.Endpoint.Max, ChunkBytes: fixture.Endpoint.Chunk}
	if !c.Valid() {
		t.Fatal("canonical endpoint rejected")
	}
	if len(fixture.Sizes) == 0 {
		t.Fatal("no shared size vectors")
	}
	for _, v := range fixture.Sizes {
		accepted := v.Total >= int64(c.MinBytes) && v.Total <= MaxDeclaredMediaStreamBytes
		if accepted != v.Accept {
			t.Fatalf("size %d accepted=%v want=%v", v.Total, accepted, v.Accept)
		}
	}
}

func TestMisterShellPortsBindTheirGames(t *testing.T) {
	if !IsDirectCDPlatform(PsxPlatform) || IsDirectCDPlatform("saturn") {
		t.Fatal("direct CD platforms")
	}
	for _, test := range []struct {
		name string
		p    *CorePackageStatus
		want bool
	}{
		{"shell PSX", &CorePackageStatus{ProgrammingProfile: MisterShellProfile, CoreID: MisterPsxCore}, true},
		{"shell Neo Geo", &CorePackageStatus{ProgrammingProfile: MisterShellProfile, CoreID: MisterNeoGeoCore}, true},
		{"shell SNES", &CorePackageStatus{ProgrammingProfile: MisterShellProfile, CoreID: "mister.snes"}, true},
		{"PSX id on another profile", &CorePackageStatus{ProgrammingProfile: "mister-pce-v1", CoreID: MisterPsxCore}, false},
		{"no package", nil, false},
	} {
		if got := MisterShellActive(test.p); got != test.want {
			t.Errorf("%s: MisterShellActive = %v", test.name, got)
		}
	}
}

func TestMisterShellABIServesOlderPortMinors(t *testing.T) {
	for _, tc := range []struct {
		runtimeMinor, packageMinor int64
		want                       bool
	}{{6, 3, true}, {6, 6, true}, {4, 3, true}, {6, 2, false}, {5, 6, false}} {
		if MisterShellABIServes("fes.mister-shell", 1, tc.runtimeMinor, "fes.mister-shell", 1, tc.packageMinor) != tc.want {
			t.Fatalf("runtime 1.%d, package 1.%d", tc.runtimeMinor, tc.packageMinor)
		}
	}
	if MisterShellABIServes("fes.mister-shell", 1, 6, "fes.application", 1, 3) ||
		MisterShellABIServes("fes.mister-shell", 2, 6, "fes.mister-shell", 2, 3) {
		t.Fatal("another ABI or major matched")
	}
}
