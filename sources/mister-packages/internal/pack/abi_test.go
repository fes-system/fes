package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadABIFesSimpleGameContract(t *testing.T) {
	root := repoRoot(t)
	abi, err := LoadABI(filepath.Join(root, "packages", "abi", "fes_simple_game.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if abi.ID != "fes.simple-game" || abi.Major != 1 || abi.Minor != 0 || abi.Tag != 1 {
		t.Fatalf("ABI = %#v", abi)
	}
	for name, want := range map[string]uint32{
		"FesGpSignature":      0xf5000000,
		"FesGpRequestMask":    0x80000000,
		"FesGpAckMask":        0x00800000,
		"FesGpErrorMask":      0x00400000,
		"FesGpIdentityMagic0": 0x4546,
		"FesGpIdentityMagic1": 0x3153,
		"FesGpOpcodeIdentity": 1,
		"FesGpOpcodeGameplay": 2,
		"FesGpOpcodeButtons":  3,
		"FesGpButtonUp":       0x01,
		"FesGpButtonDown":     0x02,
		"FesGpButtonLeft":     0x04,
		"FesGpButtonRight":    0x08,
		"FesGpButtonA":        0x10,
		"FesGpButtonB":        0x20,
		"FesGpButtonSelect":   0x40,
		"FesGpButtonStart":    0x80,
	} {
		got, ok := abi.Constant(name)
		if !ok || got != want {
			t.Errorf("constant %s = 0x%x, %t; want 0x%x", name, got, ok, want)
		}
	}
	if len(abi.Interfaces) != 4 {
		t.Fatalf("interfaces = %#v", abi.Interfaces)
	}
	if abi.Interfaces[0].ID != "fes.gamepad" || abi.Interfaces[0].CapabilityBit != 0 {
		t.Fatalf("gamepad interface = %#v", abi.Interfaces[0])
	}
	if abi.Interfaces[1].ID != "fes.video.fixed-720p60" || abi.Interfaces[1].CapabilityBit != 1 {
		t.Fatalf("video interface = %#v", abi.Interfaces[1])
	}
}

func TestLoadABIFesSimpleComputerContract(t *testing.T) {
	root := repoRoot(t)
	abi, err := LoadABI(filepath.Join(root, "packages", "abi", "fes_simple_computer.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if abi.ID != "fes.simple-computer" || abi.Major != 1 || abi.Minor != 0 || abi.Tag != 2 {
		t.Fatalf("ABI = %#v", abi)
	}
	for name, want := range map[string]uint32{
		"FesSimpleComputerSignature":          0xf5000000,
		"FesSimpleComputerRequestMask":        0x80000000,
		"FesSimpleComputerAckMask":            0x00800000,
		"FesSimpleComputerErrorMask":          0x00400000,
		"FesSimpleComputerIdentityMagic0":     0x4546,
		"FesSimpleComputerIdentityMagic1":     0x3153,
		"FesSimpleComputerAbiTag":             2,
		"FesSimpleComputerOpcodeIdentity":     1,
		"FesSimpleComputerOpcodeExecution":    2,
		"FesSimpleComputerOpcodeKeyboard":     3,
		"FesSimpleComputerOpcodeMediaBegin":   4,
		"FesSimpleComputerOpcodeMediaData":    5,
		"FesSimpleComputerOpcodeMediaCommit":  6,
		"FesSimpleComputerKeyboardRowCount":   8,
		"FesSimpleComputerKeyboardNeutralRow": 0x1f,
		"FesSimpleComputerMediaMaxBytes":      16384,
		"FesSimpleComputerErrorInvalidState":  4,
	} {
		got, ok := abi.Constant(name)
		if !ok || got != want {
			t.Errorf("constant %s = 0x%x, %t; want 0x%x", name, got, ok, want)
		}
	}
	if len(abi.Interfaces) != 7 {
		t.Fatalf("interfaces = %#v", abi.Interfaces)
	}
	if abi.Interfaces[0].ID != "fes.keyboard" || abi.Interfaces[0].CapabilityBit != 0 {
		t.Fatalf("keyboard interface = %#v", abi.Interfaces[0])
	}
	if abi.Interfaces[1].ID != "fes.video.fixed-720p60" || abi.Interfaces[1].CapabilityBit != 1 {
		t.Fatalf("video interface = %#v", abi.Interfaces[1])
	}
	if abi.Interfaces[2].ID != "fes.media.blob" || abi.Interfaces[2].CapabilityBit != 2 {
		t.Fatalf("media interface = %#v", abi.Interfaces[2])
	}
	if abi.Interfaces[3].ID != "fes.media.blob-stream" || abi.Interfaces[3].CapabilityBit != 3 {
		t.Fatalf("stream interface = %#v", abi.Interfaces[3])
	}
	audio := abi.Interfaces[4]
	if audio.ID != "fes.audio.pcm-s16-stereo-48k" || audio.Major != 1 || audio.Minor != 0 || audio.CapabilityBit != 4 {
		t.Fatalf("audio interface = %#v", audio)
	}
}

func TestLoadABIRejectsDuplicateAndUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invalid.yaml")
	contents := `schema: mister-packages.v1
kind: abi
id: fes.simple-game
major: 1
minor: 0
tag: 1
constants:
  - name: FesGpOne
    value: 1
  - name: FesGpOne
    value: 2
interfaces: []
unknown: rejected
`
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadABI(path)
	if err == nil || !strings.Contains(err.Error(), "field unknown") {
		t.Fatalf("LoadABI error = %v, want strict unknown-field error", err)
	}
}

func TestLoadABIRejectsDuplicateConstantsAndCapabilityRange(t *testing.T) {
	for name, contents := range map[string]string{
		"duplicate": `schema: mister-packages.v1
kind: abi
id: fes.simple-game
major: 1
minor: 0
constants:
  - name: FesGpOne
    value: 1
  - name: FesGpOne
    value: 2
interfaces: []
`,
		"capability-range": `schema: mister-packages.v1
kind: abi
id: fes.simple-game
major: 1
minor: 0
constants: []
interfaces:
  - id: fes.gamepad
    major: 1
    minor: 0
    capability_bit: 32
`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.yaml")
			if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadABI(path); err == nil {
				t.Fatal("LoadABI accepted an invalid ABI")
			}
		})
	}
}

func TestLoadABIRejectsInterfaceDuplicatesAndUint32Overflow(t *testing.T) {
	for name, contents := range map[string]string{
		"duplicate-interface-id": `schema: mister-packages.v1
kind: abi
id: fes.simple-game
major: 1
minor: 0
constants: []
interfaces:
  - id: fes.gamepad
    major: 1
    minor: 0
    capability_bit: 0
  - id: fes.gamepad
    major: 1
    minor: 0
    capability_bit: 1
`,
		"duplicate-capability-bit": `schema: mister-packages.v1
kind: abi
id: fes.simple-game
major: 1
minor: 0
constants: []
interfaces:
  - id: fes.gamepad
    major: 1
    minor: 0
    capability_bit: 0
  - id: fes.video.fixed-720p60
    major: 1
    minor: 0
    capability_bit: 0
`,
		"uint32-overflow": `schema: mister-packages.v1
kind: abi
id: fes.simple-game
major: 1
minor: 0
constants:
  - name: FesGpOverflow
    value: 0x100000000
interfaces: []
`,
		"major2-capability-range": `schema: mister-packages.v1
kind: abi
id: fes.core
major: 2
minor: 0
constants: []
interfaces:
  - id: fes.video.scanout
    major: 1
    minor: 0
    capability_bit: 64
`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.yaml")
			if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadABI(path); err == nil {
				t.Fatal("LoadABI accepted invalid interface or constant")
			}
		})
	}
}

func TestLoadABIRejectsSecondYAMLDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid.yaml")
	contents := `schema: mister-packages.v1
kind: abi
id: mister
major: 1
minor: 0
constants: []
interfaces: []
---
schema: mister-packages.v1
kind: abi
id: fes.simple-game
major: 1
minor: 0
constants: []
interfaces: []
`
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadABI(path); err == nil {
		t.Fatal("LoadABI accepted multiple YAML documents")
	}
}

func TestLoadProgrammingProfilesKeepsDiagnosticProfileUnpaired(t *testing.T) {
	profiles, err := LoadProgrammingProfiles(filepath.Join(repoRoot(t), "packages", "programming", "de10_nano.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if profiles.Platform != "de10_nano" || profiles.Device != "5CSEBA6U23I7" {
		t.Fatalf("registry target = %#v", profiles)
	}
	if len(profiles.Profiles) != 10 {
		t.Fatalf("profiles = %#v", profiles.Profiles)
	}
	for _, profile := range profiles.Profiles {
		switch profile.ID {
		case "fes-gp-v1":
			if profile.DiagnosticOnly || len(profile.ABIs) != 5 {
				t.Fatalf("FES GP profile = %#v", profile)
			}
			if profile.ABIs[0].ID != "fes.simple-game" || profile.ABIs[0].Major != 1 {
				t.Fatalf("FES GP Pong pairing = %#v", profile.ABIs[0])
			}
			if profile.ABIs[1].ID != "fes.simple-computer" || profile.ABIs[1].Major != 1 {
				t.Fatalf("FES GP computer pairing = %#v", profile.ABIs[1])
			}
			if profile.ABIs[2].ID != "fes.application" || profile.ABIs[2].Major != 1 {
				t.Fatalf("FES GP application pairing = %#v", profile.ABIs[2])
			}
			if profile.ABIs[3].ID != "fes.computer" || profile.ABIs[3].Major != 1 {
				t.Fatalf("FES GP home-computer pairing = %#v", profile.ABIs[3])
			}
			if profile.ABIs[4].ID != "fes.core" || profile.ABIs[4].Major != 2 {
				t.Fatalf("FES GP fes.core 2.0 pairing = %#v", profile.ABIs[4])
			}
		case "mister-megadrive-v1", "mister-sms-v1", "mister-gameboy-v1", "mister-snes-v1", "mister-nes-v1", "mister-pce-v1", "mister-megacd-v1", "mister-gba-v1":
			if profile.DiagnosticOnly || len(profile.ABIs) != 1 || profile.ABIs[0].ID != "fes.application" || profile.ABIs[0].Major != 1 {
				t.Fatalf("MiSTer cartridge application pairing = %#v", profile)
			}
		case "development-contained-v1":
			if !profile.DiagnosticOnly || len(profile.ABIs) != 0 {
				t.Fatalf("diagnostic profile = %#v", profile)
			}
		default:
			t.Fatalf("unexpected profile %#v", profile)
		}
	}
}

func TestLoadProgrammingProfilesRejectsDiagnosticABIPair(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid.yaml")
	contents := `schema: mister-packages.v1
kind: programming_profiles
id: de10_nano
platform: de10_nano
device: 5CSEBA6U23I7
profiles:
  - id: development-contained-v1
    diagnostic_only: true
    abis:
      - id: mister
        major: 1
`
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProgrammingProfiles(path); err == nil {
		t.Fatal("diagnostic profile accepted an ABI pairing")
	}
}

func TestLoadProgrammingProfilesRejectsDuplicateAndUnpairedRows(t *testing.T) {
	for name, contents := range map[string]string{
		"duplicate-profile-id": `schema: mister-packages.v1
kind: programming_profiles
id: de10_nano
platform: de10_nano
device: 5CSEBA6U23I7
profiles:
  - id: mister-v1
    diagnostic_only: false
    abis: [{id: mister, major: 1}]
  - id: mister-v1
    diagnostic_only: false
    abis: [{id: fes.simple-game, major: 1}]
`,
		"duplicate-abi-major-pair": `schema: mister-packages.v1
kind: programming_profiles
id: de10_nano
platform: de10_nano
device: 5CSEBA6U23I7
profiles:
  - id: fes-gp-v1
    diagnostic_only: false
    abis:
      - id: fes.simple-game
        major: 1
      - id: fes.simple-game
        major: 1
`,
		"unpaired-normal-profile": `schema: mister-packages.v1
kind: programming_profiles
id: de10_nano
platform: de10_nano
device: 5CSEBA6U23I7
profiles:
  - id: mister-v1
    diagnostic_only: false
    abis: []
`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.yaml")
			if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadProgrammingProfiles(path); err == nil {
				t.Fatal("LoadProgrammingProfiles accepted an invalid profile registry")
			}
		})
	}
}

func TestDe25ProfileMatchesRealBoard(t *testing.T) {
	root := repoRoot(t)
	profiles, err := LoadProgrammingProfiles(filepath.Join(root, "packages/programming/de25_nano.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	board, err := LoadBoard(filepath.Join(root, "packages/board/de25_nano.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if profiles.Platform != board.ID || profiles.Device != board.FPGADevice {
		t.Fatal("DE25 programming target differs from actual board definition")
	}
	want := []struct {
		profile, abi string
		major        uint16
	}{
		{"de25-hps-first-v1", "fes.computer", 1},
		{"de25-linux-menu-v1", "fes.application", 1},
		{"de25-linux-dreamcast-v1", "fes.application", 1},
		{"de25-linux-computer-v1", "fes.computer", 1},
		{"de25-linux-static-computer-v1", "fes.computer", 1},
		{"de25-mister-shell-v1", "fes.mister-shell", 1},
		{"de25-core-v2", "fes.core", 2},
	}
	if len(profiles.Profiles) != len(want) {
		t.Fatalf("got %d DE25 programming profiles, want %d", len(profiles.Profiles), len(want))
	}
	for i, expected := range want {
		profile := profiles.Profiles[i]
		if profile.ID != expected.profile || profile.DiagnosticOnly || len(profile.ABIs) != 1 ||
			profile.ABIs[0].ID != expected.abi || profile.ABIs[0].Major != expected.major {
			t.Errorf("DE25 programming pair %d: %+v, want %s and %s %d", i, profile, expected.profile, expected.abi, expected.major)
		}
	}
}

func TestFesMisterShellMatchesRuntimeOracle(t *testing.T) {
	root := repoRoot(t)
	abi, err := LoadABI(filepath.Join(root, "packages/abi/fes_mister_shell.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var oracle struct {
		Source struct {
			Repository        string
			RuntimeBaseCommit string `json:"runtime_base_commit"`
			HeaderSHA256      string `json:"header_sha256"`
		}
		Major     uint16 `json:"abi_major"`
		Minor     uint16 `json:"abi_minor"`
		Tag       uint16 `json:"abi_tag"`
		Constants map[string]uint32
	}
	data, err := os.ReadFile(filepath.Join(root, "testdata/oracles/fes-mister-shell.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &oracle); err != nil {
		t.Fatal(err)
	}
	if oracle.Source.Repository != "fes-system/fes" || len(oracle.Source.RuntimeBaseCommit) != 40 ||
		abi.ID != "fes.mister-shell" || abi.Major != oracle.Major || abi.Minor != oracle.Minor || abi.Tag != oracle.Tag {
		t.Fatalf("mister-shell oracle identity differs: abi=%#v oracle=%#v", abi, oracle)
	}
	for name, want := range oracle.Constants {
		if got, ok := abi.Constant(name); !ok || got != want {
			t.Errorf("%s=%x present=%t want=%x", name, got, ok, want)
		}
	}
	header, err := os.ReadFile(filepath.Join(root, "../libmister-runtime/src/native/generated/fes_mister_shell.hpp"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(header)
	if hex.EncodeToString(digest[:]) != oracle.Source.HeaderSHA256 {
		t.Fatal("reviewed runtime fes_mister_shell header differs")
	}
}

// Every register of the shell has its own word inside the block: two changes
// that each take the next free offset must not both keep it.
func TestFesMisterShellRegistersDoNotOverlap(t *testing.T) {
	abi, err := LoadABI(filepath.Join(repoRoot(t), "packages/abi/fes_mister_shell.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	span, _ := abi.Constant("FesMisterShellSpan")
	owners := map[uint32]string{}
	for _, constant := range abi.Constants {
		if !strings.HasSuffix(constant.Name, "Offset") || constant.Name == "FesMisterShellPeripheralOffset" {
			continue
		}
		offset := uint32(constant.Value)
		if offset%4 != 0 || offset >= span {
			t.Errorf("%s=%#x is not a word of the %#x byte block", constant.Name, offset, span)
		}
		if owner, taken := owners[offset]; taken {
			t.Errorf("%s and %s are both at %#x", owner, constant.Name, offset)
		}
		owners[offset] = constant.Name
	}
	if len(owners) == 0 {
		t.Fatal("no registers found")
	}
}
