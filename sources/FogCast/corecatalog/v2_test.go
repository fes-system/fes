package corecatalog

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func sampleRBFBytes() ([]byte, string) {
	rbf := bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, 256)
	sum := sha256.Sum256(rbf)
	return rbf, hex.EncodeToString(sum[:])
}

func sampleIndexV2JSON(t *testing.T) ([]byte, []byte) {
	t.Helper()
	rbf, rbfSum := sampleRBFBytes()
	pkgSum := sha256.Sum256([]byte("fcore-archive"))
	pkgID := hex.EncodeToString(pkgSum[:])
	iconSum := sha256.Sum256([]byte("icon-bytes"))
	roomSum := sha256.Sum256([]byte("room-zip"))
	themeSum := sha256.Sum256([]byte("theme-toml"))
	swSum := sha256.Sum256([]byte("bundle-tar"))
	osSum := sha256.Sum256([]byte("os-img"))

	idx := IndexV2{
		SchemaVersion: 2,
		PublisherID:   "org.fes.official",
		Channel:       "stable",
		PublishedAt:   "2026-11-29T22:00:00Z",
		Cores: []CoreV2{
			{
				CoreID:      "mister.gameboy",
				System:      "gb",
				FamilyID:    "gb",
				Label:       "Game Boy",
				Description: "DE10-Nano upstream cartridge compatibility trial",
				CoreClass:   ClassHandheld,
				Origin:      OriginMiSTerRBF,
				Standing:    StandingSupported,
				Version:     "2026.6.3",
				License:     "GPL-2.0-or-later",
				Homepage:    "https://github.com/MiSTer-devel/Gameboy_MiSTer",
				Icon: &BlobRef{
					URL:    "blobs/sha256/ab/ab12",
					SHA256: hex.EncodeToString(iconSum[:]),
					Size:   128,
				},
					Compatibility: CompatibilityV2{
						Platform:           "de10_nano",
						ProgrammingProfile: "mister-gameboy-v1",
						ABI:                ABIContract{ID: "fes.application", Major: 1, Minor: 0},
						RequiredInterfaces: []InterfaceContract{
							{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1, Minor: 0},
							{ID: "fes.gamepad", Major: 1, Minor: 0},
							{ID: "fes.media.blob", Major: 1, Minor: 0},
							{ID: "fes.media.blob-stream", Major: 1, Minor: 0},
							{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0},
						},
					},
				MediaProfile: MediaProfileV2{
					Extensions:       []string{".gb", ".gbc"},
					RequiresMedia:    true,
					SupportsSaves:    true,
					SuggestedFolders: []string{"games/Gameboy", "games/gb"},
				},
				Artifact: ArtifactV2{
					Kind:            ArtifactMiSTerRBFRecipe,
					UpstreamURL:     "https://raw.githubusercontent.com/MiSTer-devel/Distribution_MiSTer/main/releases/Gameboy_20260603.rbf",
					RBFSHA256:       rbfSum,
					RBFSize:         int64(len(rbf)),
					TargetDevice:    "5CSEBA6U23I7",
					BuildRepository: "https://github.com/MiSTer-devel/Gameboy_MiSTer",
					BuildRevision:   "fcc79c8772bb5d29996f6ebf6947b1809acd4732",
					Toolchain:       "upstream published RBF 2026.6.3",
				},
			},
			{
				CoreID:    "mister.saturn",
				System:    "saturn",
				FamilyID:  "saturn",
				Label:     "Sega Saturn",
				CoreClass: ClassConsole,
				Origin:    OriginMiSTerRBF,
				Standing:  StandingExperimental,
				Version:   "2026.11.0",
				License:   "GPL-2.0-or-later",
					Compatibility: CompatibilityV2{
						Platform:           "de10_nano",
						ProgrammingProfile: "mister-saturn-v1",
						ABI:                ABIContract{ID: "fes.application", Major: 1, Minor: 0},
						RequiredInterfaces: []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
					},
				MediaProfile: MediaProfileV2{
					Extensions:       []string{".chd", ".cue"},
					RequiresMedia:    false,
					SystemMenuLabel:  "Saturn System Menu",
					SupportsSaves:    true,
					FirmwareRequired: []string{"saturn_bios.bin"},
					SuggestedFolders: []string{"games/Saturn"},
				},
				Artifact: ArtifactV2{
					Kind:         ArtifactMiSTerRBFRecipe,
					UpstreamURL:  "https://raw.githubusercontent.com/MiSTer-devel/Distribution_MiSTer/main/releases/Saturn_20261101.rbf",
					RBFSHA256:    strings.Repeat("a", 64),
					RBFSize:      1024,
					TargetDevice: "5CSEBA6U23I7",
				},
			},
			{
				CoreID:    "fes.zx81",
				System:    "zx81",
				FamilyID:  "zx81",
				Label:     "Sinclair ZX81",
				CoreClass: ClassComputer,
				Origin:    OriginFESNative,
				Standing:  StandingTier1,
				Version:   "1.2.0",
				License:   "GPL-3.0-only",
					Compatibility: CompatibilityV2{
						Platform:           "de25_nano",
						ProgrammingProfile: "fes-de25-v1",
						ABI:                ABIContract{ID: "fes.computer", Major: 1, Minor: 0},
						RequiredInterfaces: []InterfaceContract{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}},
					},
				MediaProfile: MediaProfileV2{
					Extensions:       []string{".p"},
					RequiresMedia:    false,
					SupportsSaves:    true,
					SuggestedFolders: []string{"games/ZX81"},
				},
				Artifact: ArtifactV2{
					Kind:      ArtifactFCore,
					URL:       "blobs/sha256/01/0123",
					SHA256:    pkgID,
					Size:      4096,
					PackageID: pkgID,
				},
			},
			{
				CoreID:      "community.arcade-galaga",
				System:      "arcade",
				FamilyID:    "arcade",
				Label:       "Galaga",
				CoreClass:   ClassArcade,
				SystemGroup: "arcade",
				Origin:      OriginCommunity,
				Standing:    StandingExperimental,
				Version:     "0.9.1",
				License:     "GPL-2.0-only",
					Compatibility: CompatibilityV2{
						Platform:           "de10_nano",
						ProgrammingProfile: "mister-arcade-v1",
						ABI:                ABIContract{ID: "fes.application", Major: 2, Minor: 0},
						RequiredInterfaces: []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
					},
				MediaProfile: MediaProfileV2{
					Extensions:    []string{".mra"},
					RequiresMedia: true,
				},
				Artifact: ArtifactV2{
					Kind:      ArtifactFCore,
					URL:       "https://dl.example.org/blobs/galaga.fcore",
					SHA256:    pkgID,
					Size:      2048,
					PackageID: pkgID,
				},
			},
		},
		Rooms: []RoomV2{{
			ID:          "example.console",
			Title:       "Console Shelf",
			Author:      "FogCast",
			Version:     "1.0.0",
			MinUIAPI:    1,
			Description: "Game-first console shelf",
			URL:         "blobs/sha256/cd/cd12",
			SHA256:      hex.EncodeToString(roomSum[:]),
			Size:        8192,
		}},
		Themes: []ThemeV2{{
			ID:          "paper-light",
			Title:       "Paper Light",
			Author:      "FogCast",
			Version:     "1.0.0",
			MinUIAPI:    1,
			Description: "Warm paper FES skin",
			URL:         "blobs/sha256/ef/ef12",
			SHA256:      hex.EncodeToString(themeSum[:]),
			Size:        1024,
		}},
		KitSoftware: []SoftwareV2{{
			ID:            "fes-sw-2026-12",
			Version:       "2026.12.0",
			Platform:      "de10_nano",
			PublishedAt:   "2026-11-29T22:00:00Z",
			AddedProfiles: []string{"mister-saturn-v1"},
			URL:           "blobs/sha256/11/1122",
			SHA256:        hex.EncodeToString(swSum[:]),
			Size:          16 << 20,
		}},
		OSImages: []OSImageV2{{
			ID:          "fes-os-de10-v1",
			Version:     "1.0.0",
			Platform:    "de10_nano",
			PublishedAt: "2026-11-29T22:00:00Z",
			URL:         "blobs/sha256/22/2233",
			SHA256:      hex.EncodeToString(osSum[:]),
			Size:        128 << 20,
		}},
	}

	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return raw, rbf
}

func TestDecodeAndLoadIndexV2(t *testing.T) {
	raw, _ := sampleIndexV2JSON(t)
	idx, err := DecodeIndexV2(raw)
	if err != nil {
		t.Fatalf("DecodeIndexV2: %v", err)
	}
	if len(idx.Cores) != 4 || idx.Cores[1].MediaProfile.SystemMenuLabel != "Saturn System Menu" {
		t.Fatalf("unexpected decoded cores: %#v", idx.Cores)
	}

	path := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadIndexV2(path)
	if err != nil || len(loaded.Cores) != 4 {
		t.Fatalf("LoadIndexV2 = %d, %v", len(loaded.Cores), err)
	}
}

func TestDecodeIndexV2RejectsInvalidDocuments(t *testing.T) {
	raw, _ := sampleIndexV2JSON(t)
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{
			name:   "unknown-field",
			mutate: func(m map[string]any) { m["extra"] = true },
		},
		{
			name:   "bad-schema-version",
			mutate: func(m map[string]any) { m["schema_version"] = 1 },
		},
		{
			name: "bad-release-scope",
			mutate: func(m map[string]any) {
				cores := m["cores"].([]any)
				cores[0].(map[string]any)["release_scope"] = "v3"
			},
		},
		{
			name: "bad-core-namespace",
			mutate: func(m map[string]any) {
				cores := m["cores"].([]any)
				cores[0].(map[string]any)["core_id"] = "other.gameboy"
			},
		},
		{
			name: "mixed-artifact-fields",
			mutate: func(m map[string]any) {
				cores := m["cores"].([]any)
				art := cores[0].(map[string]any)["artifact"].(map[string]any)
				art["package_id"] = strings.Repeat("b", 64)
			},
		},
		{
			name: "insecure-http-url",
			mutate: func(m map[string]any) {
				cores := m["cores"].([]any)
				art := cores[0].(map[string]any)["artifact"].(map[string]any)
				art["upstream_url"] = "http://example.com/gb.rbf"
			},
		},
		{
			name: "duplicate-core-platform",
			mutate: func(m map[string]any) {
				cores := m["cores"].([]any)
				c1 := cores[1].(map[string]any)
				c1["core_id"] = "mister.gameboy"
			},
		},
		{
			name: "bad-interface-major",
			mutate: func(m map[string]any) {
				cores := m["cores"].([]any)
				compat := cores[1].(map[string]any)["compatibility"].(map[string]any)
				ifaces := compat["required_interfaces"].([]any)
				ifaces[0].(map[string]any)["major"] = 0
			},
		},
		{
			name: "bad-interface-minor",
			mutate: func(m map[string]any) {
				cores := m["cores"].([]any)
				compat := cores[1].(map[string]any)["compatibility"].(map[string]any)
				ifaces := compat["required_interfaces"].([]any)
				ifaces[0].(map[string]any)["minor"] = -1
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			tc.mutate(doc)
			mutated, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeIndexV2(mutated); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestSignAndVerifyIndexV2(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := sampleIndexV2JSON(t)
	sig, err := SignIndexV2(raw, priv)
	if err != nil {
		t.Fatalf("SignIndexV2: %v", err)
	}

	// Re-formatted compact JSON must verify against the exact same canonical signature.
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		t.Fatal(err)
	}
	idx, err := VerifyIndexV2(compact.Bytes(), sig, pub)
	if err != nil {
		t.Fatalf("VerifyIndexV2(compact): %v", err)
	}
	if idx.PublisherID != "org.fes.official" {
		t.Fatalf("unexpected publisher: %q", idx.PublisherID)
	}

	// Wrong public key must fail.
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := VerifyIndexV2(raw, sig, otherPub); err == nil {
		t.Fatal("expected verification failure with wrong public key")
	}

	// Tampered content must fail.
	tampered := bytes.Replace(raw, []byte(`"Game Boy"`), []byte(`"Game Toy"`), 1)
	if _, err := VerifyIndexV2(tampered, sig, pub); err == nil {
		t.Fatal("expected verification failure on tampered index")
	}

	// Malformed signature must fail.
	if _, err := VerifyIndexV2(raw, "not-base64!!!", pub); err == nil {
		t.Fatal("expected verification failure on malformed signature")
	}
}

func TestCompatibilityFiltering(t *testing.T) {
	raw, _ := sampleIndexV2JSON(t)
	idx, err := DecodeIndexV2(raw)
	if err != nil {
		t.Fatal(err)
	}
	caps := RuntimeCapabilities{
		Platform:            "de10_nano",
		ProgrammingProfiles: []string{"mister-gameboy-v1"},
		ABIs: []RuntimeABI{{
			ID:    "fes.application",
			Major: 1,
			Minor: 0,
			Interfaces: []InterfaceContract{
				{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1, Minor: 0},
				{ID: "fes.gamepad", Major: 1, Minor: 0},
				{ID: "fes.media.blob", Major: 1, Minor: 0},
				{ID: "fes.media.blob-stream", Major: 1, Minor: 0},
				{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0},
			},
		}},
	}

	filtered := FilterCoresForRuntime(idx, caps, false)
	if len(filtered) != 3 {
		t.Fatalf("got %d cores for de10_nano, want 3", len(filtered))
	}
	byID := map[string]CoreCompatibility{}
	for _, c := range filtered {
		byID[c.Core.CoreID] = c
	}
	if byID["mister.gameboy"].Status != CompatReady {
		t.Fatalf("gameboy status = %+v", byID["mister.gameboy"])
	}
	saturn := byID["mister.saturn"]
	if saturn.Status != CompatNeedsSoftwareUpdate || saturn.RequiredSoftware == nil || saturn.RequiredSoftware.ID != "fes-sw-2026-12" {
		t.Fatalf("saturn status = %+v", saturn)
	}
	if byID["community.arcade-galaga"].Status != CompatIncompatibleRuntime {
		t.Fatalf("arcade status = %+v", byID["community.arcade-galaga"])
	}

	all := FilterCoresForRuntime(idx, caps, true)
	if len(all) != 4 {
		t.Fatalf("got %d cores with other boards, want 4", len(all))
	}
	var zx81 CoreCompatibility
	for _, c := range all {
		if c.Core.CoreID == "fes.zx81" {
			zx81 = c
		}
	}
	if zx81.Status != CompatUnsupportedBoard {
		t.Fatalf("zx81 status = %+v", zx81)
	}
}

func TestWrapMiSTerRBFAndMatchLocalRBF(t *testing.T) {
	raw, rbf := sampleIndexV2JSON(t)
	idx, err := DecodeIndexV2(raw)
	if err != nil {
		t.Fatal(err)
	}

	matched, ok := MatchLocalRBF(idx, "de10_nano", rbf)
	if !ok || matched.CoreID != "mister.gameboy" {
		t.Fatalf("MatchLocalRBF = %v, %+v", ok, matched)
	}
	if _, ok := MatchLocalRBF(idx, "de25_nano", rbf); ok {
		t.Fatal("unexpected match for wrong platform")
	}

	archive, ins, err := WrapMiSTerRBF(matched, rbf)
	if err != nil {
		t.Fatalf("WrapMiSTerRBF: %v", err)
	}
	if ins.Descriptor.Core.ID != "mister.gameboy" || ins.Descriptor.Core.System != "gb" {
		t.Fatalf("unexpected wrapped inspection: %+v", ins.Descriptor.Core)
	}

	if _, err := corepackage.PrepareImport(context.Background(), int64(len(archive)), bytes.NewReader(archive)); err != nil {
		t.Fatalf("PrepareImport(wrapped): %v", err)
	}
	retained, err := corepackage.RetainArchive(context.Background(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("RetainArchive(wrapped): %v", err)
	}
	if retained.Inspection().PackageID != ins.PackageID {
		t.Fatalf("package ID mismatch: %s vs %s", retained.Inspection().PackageID, ins.PackageID)
	}

	// Wrong size or digest must fail.
	if _, _, err := WrapMiSTerRBF(matched, rbf[:len(rbf)-1]); err == nil {
		t.Fatal("expected size mismatch error")
	}
	badRBF := bytes.Clone(rbf)
	badRBF[0] ^= 0xff
	if _, _, err := WrapMiSTerRBF(matched, badRBF); err == nil {
		t.Fatal("expected sha256 mismatch error")
	}
}

func TestEmptyInterfacesRejectsRequiredInterfaces(t *testing.T) {
	raw, _ := sampleIndexV2JSON(t)
	idx, err := DecodeIndexV2(raw)
	if err != nil {
		t.Fatal(err)
	}
	caps := RuntimeCapabilities{
		Platform:            "de10_nano",
		ProgrammingProfiles: []string{"mister-gameboy-v1", "mister-arcade-v1"},
		ABIs:                []RuntimeABI{{ID: "fes.application", Major: 1, Minor: 0}},
	}
	byID := map[string]CoreCompatibility{}
	for _, c := range FilterCoresForRuntime(idx, caps, false) {
		byID[c.Core.CoreID] = c
	}
	if byID["mister.gameboy"].Status != CompatIncompatibleRuntime {
		t.Fatalf("gameboy with empty interfaces = %+v, want CompatIncompatibleRuntime", byID["mister.gameboy"])
	}
}

func TestABIMinorRulesAndPerABIInterfaceScoping(t *testing.T) {
	mkCore := func(id string, abi ABIContract, ifaces []InterfaceContract) CoreV2 {
		return CoreV2{
			CoreID: id, System: "sys", FamilyID: "sys", Label: id, CoreClass: ClassConsole,
			Origin: OriginFESNative, Standing: StandingTier1, Version: "1.0.0", License: "MIT",
			Compatibility: CompatibilityV2{
				Platform:           "de10_nano",
				ProgrammingProfile: "fes-gp-v1",
				ABI:                abi,
				RequiredInterfaces: ifaces,
			},
		}
	}

	idx := IndexV2{
		Cores: []CoreV2{
			mkCore("app.v1_0", ABIContract{ID: "fes.application", Major: 1, Minor: 0}, []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}}),
			mkCore("app.v1_1", ABIContract{ID: "fes.application", Major: 1, Minor: 1}, []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}}),
			mkCore("app.iface_v2_0", ABIContract{ID: "fes.application", Major: 1, Minor: 1}, []InterfaceContract{{ID: "fes.gamepad", Major: 2, Minor: 0}}),
			mkCore("app.iface_v1_1", ABIContract{ID: "fes.application", Major: 1, Minor: 1}, []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 1}}),
			mkCore("app.cross_iface", ABIContract{ID: "fes.application", Major: 1, Minor: 1}, []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}, {ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}}),
			mkCore("comp.v1_0", ABIContract{ID: "fes.computer", Major: 1, Minor: 0}, []InterfaceContract{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}}),
			mkCore("comp.v1_1", ABIContract{ID: "fes.computer", Major: 1, Minor: 1}, []InterfaceContract{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}}),
			mkCore("comp.v1_2", ABIContract{ID: "fes.computer", Major: 1, Minor: 2}, nil),
		},
	}

	caps := RuntimeCapabilities{
		Platform:            "de10_nano",
		ProgrammingProfiles: []string{"fes-gp-v1"},
		ABIs: []RuntimeABI{
			{ID: "fes.application", Major: 1, Minor: 1, Interfaces: []InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}}},
			{ID: "fes.computer", Major: 1, Minor: 1, Interfaces: []InterfaceContract{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}}},
		},
	}

	got := map[string]CompatibilityStatus{}
	for _, c := range EvaluateCoreCompatibility(idx, caps) {
		got[c.Core.CoreID] = c.Status
	}

	want := map[string]CompatibilityStatus{
		"app.v1_0":        CompatIncompatibleRuntime, // non-computer ABI requires exact minor match
		"app.v1_1":        CompatReady,
		"app.iface_v2_0":  CompatIncompatibleRuntime, // interface major mismatch (2.0 vs 1.0)
		"app.iface_v1_1":  CompatIncompatibleRuntime, // interface minor mismatch (1.1 vs 1.0)
		"app.cross_iface": CompatIncompatibleRuntime, // fes.video.fixed-720p60 is only on fes.computer
		"comp.v1_0":       CompatReady,               // fes.computer accepts older supported minor
		"comp.v1_1":       CompatReady,
		"comp.v1_2":       CompatIncompatibleRuntime, // newer computer minor unsupported
	}
	for id, wantStatus := range want {
		if got[id] != wantStatus {
			t.Errorf("%s status = %q, want %q", id, got[id], wantStatus)
		}
	}
}

func TestDecodeIndexV2ReadsReleaseScope(t *testing.T) {
	raw, _ := sampleIndexV2JSON(t)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	cores := m["cores"].([]any)
	cores[0].(map[string]any)["release_scope"] = "v1"
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := DecodeIndexV2(data)
	if err != nil {
		t.Fatal(err)
	}
	if idx.Cores[0].ReleaseScope != ReleaseV1 || idx.Cores[1].ReleaseScope != "" {
		t.Fatalf("release scopes = %q, %q", idx.Cores[0].ReleaseScope, idx.Cores[1].ReleaseScope)
	}
}

// The catalog keeps a port built for an older fes.mister-shell minor (1.3 up)
// installable on a kit whose runtime reports a newer one.
func TestMatchingRuntimeABIServesOlderMisterShellMinors(t *testing.T) {
	abis := []RuntimeABI{{ID: "fes.mister-shell", Major: 1, Minor: 6}}
	for _, tc := range []struct {
		required ABIContract
		want     bool
	}{
		{ABIContract{ID: "fes.mister-shell", Major: 1, Minor: 3}, true},
		{ABIContract{ID: "fes.mister-shell", Major: 1, Minor: 6}, true},
		{ABIContract{ID: "fes.mister-shell", Major: 1, Minor: 2}, false},
		{ABIContract{ID: "fes.mister-shell", Major: 1, Minor: 7}, false},
		{ABIContract{ID: "fes.application", Major: 1, Minor: 3}, false},
	} {
		if (matchingRuntimeABI(abis, tc.required) != nil) != tc.want {
			t.Fatalf("required %+v", tc.required)
		}
	}
}
