// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestFESData3BIOSDir(t *testing.T) {
	fesDir, relDir, ok := FESData3BIOSDir("zx81")
	if !ok || fesDir != "fesdata3/games/zx81/BIOS" || relDir != "games/zx81/BIOS" {
		t.Fatalf("zx81 = (%q, %q, %v)", fesDir, relDir, ok)
	}
	for _, dcSys := range []protocol.System{protocol.DreamcastPlatform, "dreamcast"} {
		fesDir, relDir, ok = FESData3BIOSDir(dcSys)
		if !ok || fesDir != "fesdata3/games/dc/BIOS" || relDir != "games/dc/BIOS" {
			t.Fatalf("%s = (%q, %q, %v)", dcSys, fesDir, relDir, ok)
		}
	}
	fesDir, relDir, ok = FESData3BIOSDir("neogeo")
	if !ok || fesDir != "fesdata3/games/neogeo/BIOS" || relDir != "games/neogeo/BIOS" {
		t.Fatalf("neogeo = (%q, %q, %v)", fesDir, relDir, ok)
	}
	if _, _, ok := FESData3BIOSDir("../escape"); ok {
		t.Fatalf("invalid system accepted")
	}
}

func makeTestFirmwareZIP(t *testing.T, name string, size int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(bytes.Repeat([]byte{0x00}, size)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFESData3BIOSScanSizesAndSkipsBIOSSubdir(t *testing.T) {
	ctx := context.Background()
	tosZip := makeTestFirmwareZIP(t, "tos100.img", 192<<10)
	if len(tosZip) >= 192<<10 {
		t.Fatalf("expected compressed zip smaller than 192 KiB, got %d", len(tosZip))
	}
	fsys := fstest.MapFS{
		"games/atari-st/BIOS/tos100.zip": {Data: tosZip},
		"games/atari-st/BIOS/tos206.img": {Data: make([]byte, 256<<10)},
		"games/atari-st/BIOS/.hidden":    {Data: make([]byte, 1234)},
		"BIOS/neogeo/sp-s2.sp1":          {Data: make([]byte, 128<<10)},
		"games/BIOS/psx/scph1001.bin":    {Data: make([]byte, 512<<10)},
		"games/dc/BIOS/dc_boot.bin":      {Data: make([]byte, 2<<20)},
		"firmware/dc/dc_flash.bin":       {Data: make([]byte, 128<<10)},
		"games/dc/BIOS/fake.gdi":         {Data: []byte("1\n")},
		"games/dc/CrazyTaxi/disc.gdi":    {Data: []byte("1\n")},
	}
	sizes := ScanFESData3BIOSSizes(ctx, fsys)
	if !slices.Equal(sizes["atari-st"], []int64{192 << 10, 256 << 10}) {
		t.Fatalf("atari-st sizes = %v (want uncompressed zip member 192 KiB + 256 KiB)", sizes["atari-st"])
	}
	if !slices.Equal(sizes["neogeo"], []int64{128 << 10}) {
		t.Fatalf("neogeo sizes = %v", sizes["neogeo"])
	}
	if !slices.Equal(sizes["psx"], []int64{512 << 10}) {
		t.Fatalf("psx sizes = %v", sizes["psx"])
	}
	if !slices.Equal(sizes["dc"], []int64{2, 128 << 10, 2 << 20}) {
		t.Fatalf("dc sizes = %v", sizes["dc"])
	}
	if _, hasOldKey := sizes["dreamcast"]; hasOldKey {
		t.Fatalf("expected Dreamcast sizes under \"dc\", not \"dreamcast\": %v", sizes["dreamcast"])
	}

	// Verify ScanFESData3UserGames skips games/dc/BIOS/ so fake.gdi is never listed.
	mem := fstest.MapFS{}
	for k, v := range fsys {
		mem["fesdata3/"+k] = v
	}
	store, err := packagestore.New(mem, &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}})
	if err != nil {
		t.Fatal(err)
	}
	games, err := ScanFESData3UserGames(ctx, store)
	if err != nil {
		t.Fatalf("ScanFESData3UserGames: %v", err)
	}
	for _, g := range games {
		if g.Path == "fesdata3/games/dc/BIOS/fake.gdi" {
			t.Fatalf("BIOS subfolder file leaked into games list: %+v", g)
		}
	}
}

func TestFESData3BIOSDreamcastFirmwareResolution(t *testing.T) {
	ctx := context.Background()
	mem := fstest.MapFS{
		"fesdata3/firmware/dc/dc_boot.bin": {Data: make([]byte, 2<<20)},
	}
	store, err := packagestore.New(mem, &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := findDreamcastFirmwarePath(ctx, store, 2<<20, dreamcastBIOSPath)
	if err != nil || got != dreamcastBIOSPath {
		t.Fatalf("fallback path = (%q, %v), want %q", got, err, dreamcastBIOSPath)
	}

	mem["fesdata3/games/dc/BIOS/uploaded_boot.bin"] = &fstest.MapFile{Data: make([]byte, 2<<20)}
	store2, err := packagestore.New(mem, &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}})
	if err != nil {
		t.Fatal(err)
	}
	got, err = findDreamcastFirmwarePath(ctx, store2, 2<<20, dreamcastBIOSPath)
	if err != nil || got != "fesdata3/games/dc/BIOS/uploaded_boot.bin" {
		t.Fatalf("uploaded BIOS path = (%q, %v), want fesdata3/games/dc/BIOS/uploaded_boot.bin", got, err)
	}
}

func TestFESData3BIOSBackendHardwareAndLocalCores(t *testing.T) {
	pkgID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	b := &ProgramBackend{
		librarySettings: defaultProgramLibrarySettings(),
		wire:            map[string]any{"state": "idle"},
		entries: []ProgramEntry{{
			ID:     "atari-st",
			Title:  "Atari ST",
			System: "atari-st",
			Request: packagestore.Request{
				Path:      "fesdata3/core-library/archives/" + pkgID + ".fcore",
				PackageID: pkgID,
			},
		}},
	}
	b.SetBIOSSizes(map[string][]int64{"atari-st": {192 << 10, 256 << 10}})
	b.SetCoreDescriptors([]corepackage.Descriptor{{
		Core: corepackage.Core{ID: "fes.atari-st", Name: "Atari ST"},
		ROM:  &corepackage.ROM{ID: "machine-rom", Role: protocol.FirmwareRole, SourceSize: 192 << 10},
	}})

	hwReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/library/hardware", nil)
	hwResp, err := b.handleHardware(hwReq)
	if err != nil || hwResp.StatusCode != http.StatusOK {
		t.Fatalf("hardware = (%v, %v)", hwResp, err)
	}
	var hwDoc struct {
		BIOSSizes map[string][]int64 `json:"bios_sizes"`
	}
	if err := json.NewDecoder(hwResp.Body).Decode(&hwDoc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(hwDoc.BIOSSizes["atari-st"], []int64{192 << 10, 256 << 10}) {
		t.Fatalf("bios_sizes = %v", hwDoc.BIOSSizes)
	}

	lcReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/kit/local-cores", nil)
	lcResp, err := b.handleKitLocalCores(lcReq)
	if err != nil || lcResp.StatusCode != http.StatusOK {
		t.Fatalf("local-cores = (%v, %v)", lcResp, err)
	}
	var lcDoc struct {
		Cores []nativeLocalCore `json:"cores"`
	}
	if err := json.NewDecoder(lcResp.Body).Decode(&lcDoc); err != nil {
		t.Fatal(err)
	}
	if len(lcDoc.Cores) != 1 || lcDoc.Cores[0].FirmwareSize != 192<<10 {
		t.Fatalf("local-cores = %+v", lcDoc.Cores)
	}
}

func TestFESData3BIOSInspectInstalledDescriptors(t *testing.T) {
	manifest, err := os.ReadFile("../../../../sources/FogCast/corepackage/testdata/core-bundle-v3/manifests/valid-nano-8192.toml")
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	if err := tw.WriteHeader(&tar.Header{Name: "manifest.toml", Mode: 0o644, Size: int64(len(manifest)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(manifest); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "core.rbf", Mode: 0o644, Size: 12, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("0123456789ab")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	pkgID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	pkgPath := "fesdata3/core-library/archives/" + pkgID + ".fcore"
	mem := fstest.MapFS{
		pkgPath: {Data: archive.Bytes()},
	}
	store, err := packagestore.New(mem, &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}})
	if err != nil {
		t.Fatal(err)
	}
	descs := InspectInstalledDescriptors(context.Background(), store, []ProgramEntry{{
		ID:      "pong",
		Title:   "FES Pong",
		System:  "pong",
		Request: packagestore.Request{Path: pkgPath, PackageID: pkgID},
	}})
	if len(descs) != 1 || descs[0].Core.ID != "fes.pong" {
		t.Fatalf("descs = %+v", descs)
	}
	if sizes := CoreFirmwareSizes(descs); sizes["fes.pong"] != 8192 {
		t.Fatalf("CoreFirmwareSizes = %+v", sizes)
	}
}
