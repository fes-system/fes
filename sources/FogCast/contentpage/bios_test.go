// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"archive/zip"
	"bytes"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func buildTestZip(t *testing.T, files map[string]int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, size := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bytes.Repeat([]byte{0x5a}, size)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestComputeBIOSNeeds(t *testing.T) {
	st := corepackage.Descriptor{
		Core: corepackage.Core{ID: "fes.atari-st", Name: "Atari ST"},
		ROM:  &corepackage.ROM{ID: "machine-rom", Role: protocol.FirmwareRole, SourceSize: 8192},
	}
	neo := corepackage.Descriptor{
		Core: corepackage.Core{ID: "mister.neogeo", Name: "MiSTer Neo Geo"},
		ROM:  &corepackage.ROM{ID: "ignored-fw", Role: protocol.FirmwareRole, SourceSize: 4096},
	}
	nes := corepackage.Descriptor{
		Core: corepackage.Core{ID: "mister.nes", Name: "NES"},
	}
	gba := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "mister.gba", Name: "GBA"},
		Firmware: &corepackage.FirmwareDeclaration{
			Slots: []corepackage.FirmwareSlotDescriptor{
				{
					ID:       "gba_bios",
					Delivery: "mister-ioctl",
					Required: false,
					Files: []corepackage.FirmwareFileDescriptor{
						{Role: "bios", Sizes: []int64{16 << 10}},
					},
				},
			},
		},
	}
	offered := map[protocol.System]bool{
		"atari-st": true,
		"neogeo":   true,
		"nes":      true,
		"gba":      true,
	}
	coreSystems := map[string]protocol.System{
		"fes.atari-st":  "atari-st",
		"mister.neogeo": "neogeo",
		"mister.nes":    "nes",
		"mister.gba":    "gba",
	}

	needs := ComputeBIOSNeeds([]corepackage.Descriptor{st, neo, neo, nes, gba}, offered, coreSystems)
	var keys []string
	for _, n := range needs {
		keys = append(keys, n.CoreID+"/"+n.ROMID)
	}
	want := []string{
		"fes.atari-st/machine-rom",
		"mister.gba/gba_bios",
		"mister.nes/nes_fds_bios",
		"mister.neogeo/system",
		"mister.neogeo/lo",
		"mister.neogeo/sfix",
	}
	if !slices.Equal(keys, want) {
		t.Fatalf("needs = %v, want %v", keys, want)
	}
	if _, ok := FindBIOSNeed(needs, "mister.neogeo", "ignored-fw"); ok {
		t.Fatalf("host-opened core must not include package firmware ROM")
	}
	neoSys, ok := FindBIOSNeed(needs, "mister.neogeo", "system")
	if !ok || neoSys.Part == nil || !strings.Contains(neoSys.Hint, "neogeo.zip") {
		t.Fatalf("neo system need = %+v (ok=%v)", neoSys, ok)
	}
	if gbaNeed, ok := FindBIOSNeed(needs, "mister.gba", "gba_bios"); !ok || gbaNeed.Part == nil || gbaNeed.Part.Label != "GBA BIOS" {
		t.Fatalf("gba need = %+v (ok=%v)", gbaNeed, ok)
	}
}

func TestFindSystemBIOSPartFS(t *testing.T) {
	fsys := fstest.MapFS{
		"BIOS/SP-S2.SP1":   {Data: make([]byte, 128<<10)},
		"BIOS/.hidden.bin": {Data: make([]byte, 4096)},
		"BIOS/Z_bios.bin":  {Data: make([]byte, 4096)},
		"BIOS/a_bios.bin":  {Data: make([]byte, 4096)},
		"BIOS/wrong.bin":   {Data: make([]byte, 1024)},
		"BIOS/sub":         {Mode: 0o755 | 1<<31},
	}

	named := protocol.SystemBIOSPart{Names: []string{"sp-s2.sp1", "neo-epo.sp1"}, Sizes: []int64{128 << 10}}
	if got := FindSystemBIOSPartFS(fsys, "BIOS", named); got != "BIOS/SP-S2.SP1" {
		t.Fatalf("named match = %q, want BIOS/SP-S2.SP1", got)
	}
	wrongSize := protocol.SystemBIOSPart{Names: []string{"sp-s2.sp1"}, Sizes: []int64{64 << 10}}
	if got := FindSystemBIOSPartFS(fsys, "BIOS", wrongSize); got != "" {
		t.Fatalf("wrong size match = %q, want empty", got)
	}
	unnamed := protocol.SystemBIOSPart{Sizes: []int64{4096}}
	if got := FindSystemBIOSPartFS(fsys, "BIOS", unnamed); got != "BIOS/a_bios.bin" {
		t.Fatalf("unnamed match = %q, want BIOS/a_bios.bin", got)
	}
	if got := FindSystemBIOSPartFS(fsys, "missing", unnamed); got != "" {
		t.Fatalf("missing dir = %q, want empty", got)
	}
}

func TestValidateBIOSFilenameAndFirmwareSize(t *testing.T) {
	for _, okName := range []string{"tos100.img", "SP-S2.SP1", "bios.zip"} {
		if !ValidateBIOSFilename(okName) {
			t.Errorf("ValidateBIOSFilename(%q) = false", okName)
		}
	}
	for _, badName := range []string{"", ".hidden", "../x", "a/b", "a\\b", " pad ", "nul\x00.bin", strings.Repeat("a", 201)} {
		if ValidateBIOSFilename(badName) {
			t.Errorf("ValidateBIOSFilename(%q) = true", badName)
		}
	}

	need := BIOSNeed{Core: "Atari ST", Sizes: []int64{196608, 262144}}
	if err := ValidateFirmwareUploadSize(need, "tos.img", 262144); err != nil {
		t.Fatalf("valid plain size rejected: %v", err)
	}
	if err := ValidateFirmwareUploadSize(need, "tos.zip", 100); err != nil {
		t.Fatalf("zip should defer size check: %v", err)
	}
	err := ValidateFirmwareUploadSize(need, "tos.img", 100)
	if err == nil || err.Status != http.StatusBadRequest || err.Code != "WRONG_SIZE" || !strings.Contains(err.Message, "192 KiB or 256 KiB") {
		t.Fatalf("wrong size err = %+v", err)
	}
}

func TestPrepareSystemBIOSUpload(t *testing.T) {
	neo := corepackage.Descriptor{Core: corepackage.Core{ID: "mister.neogeo", Name: "MiSTer Neo Geo"}}
	needs := ComputeBIOSNeeds([]corepackage.Descriptor{neo}, map[protocol.System]bool{"neogeo": true}, map[string]protocol.System{"mister.neogeo": "neogeo"})
	sysNeed, ok := FindBIOSNeed(needs, "mister.neogeo", "system")
	if !ok {
		t.Fatal("missing neogeo system need")
	}

	// Too large
	if _, err := PrepareSystemBIOSUpload(*sysNeed, needs, "neogeo.zip", bytes.NewReader(nil), SystemBIOSMaxBytes+1); err == nil || err.Status != http.StatusRequestEntityTooLarge || err.Code != "TOO_LARGE" {
		t.Fatalf("too large err = %+v", err)
	}
	// Wrong plain size
	if _, err := PrepareSystemBIOSUpload(*sysNeed, needs, "sp-s2.sp1", bytes.NewReader(make([]byte, 16)), 16); err == nil || err.Code != "WRONG_SIZE" {
		t.Fatalf("wrong plain size err = %+v", err)
	}
	// Wrong plain name
	if _, err := PrepareSystemBIOSUpload(*sysNeed, needs, "wrong.rom", bytes.NewReader(make([]byte, 128<<10)), 128<<10); err == nil || err.Code != "WRONG_NAME" {
		t.Fatalf("wrong plain name err = %+v", err)
	}
	// Valid plain case-insensitive name
	files, bioErr := PrepareSystemBIOSUpload(*sysNeed, needs, "SP-S2.SP1", bytes.NewReader(make([]byte, 128<<10)), 128<<10)
	if bioErr != nil || len(files) != 1 || files[0].Name != "sp-s2.sp1" || len(files[0].Data) != 128<<10 {
		t.Fatalf("plain valid = (%+v, %+v)", files, bioErr)
	}
	// Multi-part Neo Geo ZIP
	rawZip := buildTestZip(t, map[string]int{
		"sp-s2.sp1": 128 << 10,
		"000-lo.lo": 128 << 10,
		"SFIX.SFIX": 128 << 10,
		"extra.bin": 128 << 10,
	})
	files, bioErr = PrepareSystemBIOSUpload(*sysNeed, needs, "neogeo.zip", bytes.NewReader(rawZip), int64(len(rawZip)))
	if bioErr != nil {
		t.Fatalf("neogeo zip err = %+v", bioErr)
	}
	var gotNames []string
	for _, f := range files {
		gotNames = append(gotNames, f.Name)
	}
	if !slices.Equal(gotNames, []string{"sp-s2.sp1", "000-lo.lo", "sfix.sfix"}) {
		t.Fatalf("zip names = %v", gotNames)
	}
	// Bad ZIP
	if _, err := PrepareSystemBIOSUpload(*sysNeed, needs, "neogeo.zip", bytes.NewReader([]byte("not a zip")), 9); err == nil || err.Code != "BAD_ZIP" {
		t.Fatalf("bad zip err = %+v", err)
	}
	// Non-matching ZIP
	otherZip := buildTestZip(t, map[string]int{"other.bin": 512})
	if _, err := PrepareSystemBIOSUpload(*sysNeed, needs, "other.zip", bytes.NewReader(otherZip), int64(len(otherZip))); err == nil || err.Code != "WRONG_ZIP" {
		t.Fatalf("wrong zip err = %+v", err)
	}
}
