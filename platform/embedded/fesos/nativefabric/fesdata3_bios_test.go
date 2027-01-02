// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	de25gen "github.com/fes-system/fes/platform/de25runtime/runtimeadmission/de25generated"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/sources/software/corepackage"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/hostclient"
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

func TestFESData3BIOSDreamcastFirmware(t *testing.T) {
	bios := func(version string) []byte {
		data := make([]byte, dc.BIOSSize)
		copy(data[0x7b0:], "SEGA SEGAKATANA  KABUTO Ver."+version)
		return data
	}
	read := func(files fstest.MapFS) ([]byte, error) {
		t.Helper()
		store, err := packagestore.New(files, &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}})
		if err != nil {
			t.Fatal(err)
		}
		return readDreamcastFirmware(context.Background(), store, dc.BIOSSize, dreamcastBIOSPath, dc.BIOSRank)
	}
	files := fstest.MapFS{}
	if _, err := read(files); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("no BIOS: %v", err)
	}
	legacy, japanese, other := bios("1.022"), bios("1.004"), bios("1.01d")
	files["fesdata3/firmware/dc/dc_boot.bin"] = &fstest.MapFile{Data: legacy}
	if got, err := read(files); err != nil || !bytes.Equal(got, legacy) {
		t.Fatalf("legacy BIOS: %v", err)
	}
	files["fesdata3/games/dc/BIOS/a.bin"] = &fstest.MapFile{Data: japanese}
	if got, err := read(files); err != nil || !bytes.Equal(got, japanese) {
		t.Fatalf("uploaded BIOS: %v", err)
	}
	var packed bytes.Buffer
	archive := zip.NewWriter(&packed)
	member, err := archive.Create("US/boot.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(other); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	files["fesdata3/BIOS/dc/b.zip"] = &fstest.MapFile{Data: packed.Bytes()}
	if got, err := read(files); err != nil || !bytes.Equal(got, other) {
		t.Fatalf("the BIOS in a ZIP: %v", err)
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
	b.firmwareSizes = CoreFirmwareSizes([]corepackage.Descriptor{{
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

func TestFESData3MissingBIOS(t *testing.T) {
	ctx := context.Background()
	check := func(t *testing.T, fsys fstest.MapFS, core string, wantMissing bool) {
		t.Helper()
		_, missing := ScanFESData3BIOSSizesAndMissing(ctx, fsys)
		if slices.Contains(missing, core) != wantMissing {
			t.Fatalf("missing = %v, want %s missing=%v", missing, core, wantMissing)
		}
	}

	// Empty volume: required systems are missing, PC Engine CD is exempt.
	empty := fstest.MapFS{}
	check(t, empty, protocol.MisterPsxCore, true)
	check(t, empty, "mister.neogeo", true)
	check(t, empty, protocol.MisterN64Core, true)
	check(t, empty, protocol.MisterMegaCDCore, true)
	check(t, empty, protocol.DreamcastCore, true)
	check(t, empty, protocol.NDSCore, true)
	check(t, empty, "mister.pce", false)
	check(t, empty, protocol.MisterFesPCECore, false)

	// Wrong-size PSX file is still missing; 512 KiB satisfies it.
	fsys := fstest.MapFS{
		"games/psx/BIOS/notes.bin": {Data: make([]byte, 100)},
	}
	check(t, fsys, protocol.MisterPsxCore, true)
	fsys["games/psx/BIOS/scph1001.bin"] = &fstest.MapFile{Data: make([]byte, 512<<10)}
	check(t, fsys, protocol.MisterPsxCore, false)

	// Neo Geo files share sizes; all three required names must be present in one folder.
	fsys["games/neogeo/BIOS/sp-s2.sp1"] = &fstest.MapFile{Data: make([]byte, 128<<10)}
	fsys["games/neogeo/BIOS/000-lo.lo"] = &fstest.MapFile{Data: make([]byte, 128<<10)}
	check(t, fsys, "mister.neogeo", true)
	fsys["BIOS/neogeo/sfix.sfix"] = &fstest.MapFile{Data: make([]byte, 128<<10)}
	check(t, fsys, "mister.neogeo", true)
	delete(fsys, "BIOS/neogeo/sfix.sfix")
	fsys["games/neogeo/BIOS/sfix.sfix"] = &fstest.MapFile{Data: make([]byte, 128<<10)}
	check(t, fsys, "mister.neogeo", false)

	// Case-insensitive match works for named parts.
	neoCase := fstest.MapFS{
		"BIOS/neogeo/SP-S2.SP1": {Data: make([]byte, 128<<10)},
		"BIOS/neogeo/000-lo.lo": {Data: make([]byte, 64<<10)},
		"BIOS/neogeo/sfix.sfx":  {Data: make([]byte, 128<<10)},
	}
	check(t, neoCase, "mister.neogeo", false)

	// Mega CD is exempt when a 32X games folder exists on the volume.
	check(t, fsys, protocol.MisterMegaCDCore, true)
	fsys["games/32x/sonic.32x"] = &fstest.MapFile{Data: []byte("32x")}
	check(t, fsys, protocol.MisterMegaCDCore, false)

	// handleHardware serves missing_bios and also honors librarySettings 32X roots.
	b := &ProgramBackend{
		librarySettings: defaultProgramLibrarySettings(),
		wire:            map[string]any{"state": "idle"},
	}
	b.SetMissingBIOS([]string{protocol.MisterPsxCore, protocol.MisterMegaCDCore})
	readMissing := func() []string {
		t.Helper()
		resp, err := b.handleHardware(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/library/hardware", nil))
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("hardware = (%v, %v)", resp, err)
		}
		var doc struct {
			MissingBIOS []string `json:"missing_bios"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
			t.Fatal(err)
		}
		return doc.MissingBIOS
	}
	if got := readMissing(); !slices.Equal(got, []string{protocol.MisterPsxCore, protocol.MisterMegaCDCore}) {
		t.Fatalf("missing_bios = %v, want [psx megacd]", got)
	}
	b.librarySettings.Libraries = []hostclient.LibraryRoot{{System: string(protocol.Sega32XPlatform), Root: "/games/32x"}}
	if got := readMissing(); !slices.Equal(got, []string{protocol.MisterPsxCore}) {
		t.Fatalf("missing_bios with 32x root = %v, want [psx]", got)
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

// The launch catalog intentionally omits media-only shells. Tenfoot still
// needs their actual core IDs, both on boot and after Get More changes them.
func TestSelectedConsoleBIOSInventory(t *testing.T) {
	ctx := t.Context()
	mem := fstest.MapFS{}
	store, err := packagestore.New(mem, &fesData3Lease{receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}})
	if err != nil {
		t.Fatal(err)
	}
	install := func(dir, id, revision string) string {
		t.Helper()
		payload := []byte(revision)
		manifest := fmtManifest(de25gen.De25NanoProgrammingPlatform, de25gen.De25NanoProgrammingDevice, len(payload), fmtSum256(payload))
		manifest = strings.Replace(manifest, "mister.nes", id, 1)
		d := t.TempDir()
		if err := os.WriteFile(d+"/manifest.toml", []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d+"/core.rbf", payload, 0600); err != nil {
			t.Fatal(err)
		}
		raw, err := corepackage.CanonicalArchive(d)
		if err != nil {
			t.Fatal(err)
		}
		archive, err := corepackage.RetainArchive(ctx, int64(len(raw)), bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		pkg := archive.Inspection().PackageID
		mem[dir+"/"+pkg+".fcore"] = &fstest.MapFile{Data: raw}
		return pkg
	}
	selectCores := func(file string, cores map[string]string) {
		t.Helper()
		var rows []map[string]string
		for core, pkg := range cores {
			rows = append(rows, map[string]string{"core_id": core, "package_id": pkg})
		}
		raw, err := json.Marshal(map[string]any{"version": 1, "selections": rows})
		if err != nil {
			t.Fatal(err)
		}
		mem[file] = &fstest.MapFile{Data: raw}
	}
	const psx, neo = protocol.MisterPsxCore, "mister.neogeo"
	p := install(FESData3CoreLibraryArchives, psx, "data")
	n := install(FATCorePackageArchives, neo, "neogeo")
	replacement := install(FATCorePackageArchives, psx, "new-psx")
	selectCores(FESData3CoreLibrarySelections, map[string]string{psx: p})
	selectCores(FATCorePackageSelections, map[string]string{neo: n, psx: n}) // Wrong header for PSX.
	b := new(ProgramBackend)
	check := func(want map[string]string) {
		t.Helper()
		if len(b.MachineEntries()) != 0 || !maps.Equal(b.InstalledCorePackages(), want) {
			t.Fatalf("standalone machines = %v, inventory = %v, want %v", b.MachineEntries(), b.InstalledCorePackages(), want)
		}
		descs := b.CoreDescriptors()
		if len(descs) != len(want) {
			t.Fatalf("got %d descriptors, want %v", len(descs), want)
		}
		for _, d := range descs {
			if want[d.Core.ID] == "" || d.Core.System != "" {
				t.Fatalf("wrong BIOS descriptor: %+v", d.Core)
			}
		}
		resp, err := b.handleKitLocalCores(httptest.NewRequest(http.MethodGet, "/api/v1/kit/local-cores", nil))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var list struct{ Cores []nativeLocalCore }
		if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
			t.Fatal(err)
		}
		got := make(map[string]string)
		for _, c := range list.Cores {
			if c.Launchable || c.Needs != "media" || c.ABI != runtimeadmission.DE25MisterShellABIID {
				t.Fatalf("unexpected launch permissions: %+v", c)
			}
			got[c.CoreID] = c.PackageID
		}
		if len(list.Cores) != len(want) || !maps.Equal(got, want) {
			t.Fatalf("got local cores %v, want %v", list.Cores, want)
		}
	}
	if err := b.RefreshCoreDescriptors(ctx, store); err != nil {
		t.Fatal(err)
	}
	check(map[string]string{psx: p, neo: n})
	selectCores(FATCorePackageSelections, map[string]string{psx: replacement, neo: n})
	if err := b.RefreshCorePackages(ctx, store); err != nil {
		t.Fatal(err)
	}
	check(map[string]string{psx: replacement, neo: n})
	delete(mem, FATCorePackageSelections)
	if err := b.RefreshCorePackages(ctx, store); err != nil {
		t.Fatal(err)
	}
	check(map[string]string{psx: p})
	delete(mem, FESData3CoreLibraryArchives+"/"+p+".fcore")
	if err := b.RefreshCoreDescriptors(ctx, store); err != nil {
		t.Fatal(err)
	}
	check(nil)
}
