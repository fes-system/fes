package hostapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The TV hands the host a file for a system, and the host finds out which of
// its BIOS files that is.
func TestBIOSHandlerKeepsAPickedFileAsTheRightPart(t *testing.T) {
	pkg := func(id, name string, rom int64) fogcast.InstalledCorePackage {
		p := fogcast.InstalledCorePackage{}
		p.Descriptor.Core = corepackage.Core{ID: id, Name: name}
		if rom > 0 {
			p.Descriptor.ROM = &corepackage.ROM{ID: "machine-rom", Role: protocol.FirmwareRole, SourceSize: rom}
		}
		return p
	}
	games := t.TempDir()
	dirs := map[string]string{}
	var roots []catalog.Root
	for _, system := range []string{"n64", "neogeo", "amiga"} {
		dirs[system] = filepath.Join(games, system)
		if err := os.MkdirAll(dirs[system], 0o755); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, catalog.Root{ID: system, System: protocol.System(system), Path: dirs[system]})
	}
	fake := &contentBIOSFake{contentFake: &contentFake{libraries: roots}, packages: []fogcast.InstalledCorePackage{
		pkg(protocol.MisterN64Core, "N64", 0), pkg("mister.neogeo", "Neo Geo", 0),
		pkg("fes.amiga-600", "Amiga 600", 512<<10), pkg("fes.amiga-1200", "Amiga 1200", 512<<10)}}
	page, err := NewContentPage(t.Context(), fake, games, "")
	if err != nil {
		t.Fatal(err)
	}
	page.SetSystems([]protocol.System{"n64", "neogeo", "amiga"})
	page.coreSystems = map[string]protocol.System{protocol.MisterN64Core: "n64", "mister.neogeo": "neogeo", "fes.amiga-600": "amiga", "fes.amiga-1200": "amiga"}
	put := func(name string, body []byte, cores ...string) (int, string) {
		t.Helper()
		query := url.Values{"core": cores, "name": {name}}
		recorder := httptest.NewRecorder()
		page.BIOSHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/v1/library/bios?"+query.Encode(), bytes.NewReader(body)))
		return recorder.Code, recorder.Body.String()
	}
	kept := func(system string) []string {
		entries, _ := os.ReadDir(filepath.Join(dirs[system], "BIOS"))
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}

	// A dump under another name: the one required file still missing.
	if code, body := put("pifdata.bin", make([]byte, 2048), protocol.MisterN64Core); code != http.StatusOK || !slices.Equal(kept("n64"), []string{"boot.rom"}) {
		t.Fatalf("pifdata = %d %s, kept %v", code, body, kept("n64"))
	}
	// Its name says which one it is.
	if code, body := put("PIF_PAL.bin", make([]byte, 2048), protocol.MisterN64Core); code != http.StatusOK || !slices.Equal(kept("n64"), []string{"boot.rom", "boot1.rom"}) {
		t.Fatalf("pal = %d %s, kept %v", code, body, kept("n64"))
	}
	// Three Neo Geo files take 128 KiB: FES asks rather than guesses.
	if code, body := put("dump.bin", make([]byte, 128<<10), "mister.neogeo"); code != http.StatusBadRequest || !strings.Contains(body, "000-lo.lo") {
		t.Fatalf("unknown Neo Geo file = %d %s", code, body)
	}
	if code, body := put("SP-S2.SP1", make([]byte, 128<<10), "mister.neogeo"); code != http.StatusOK || !slices.Equal(kept("neogeo"), []string{"sp-s2.sp1"}) {
		t.Fatalf("sp-s2 = %d %s, kept %v", code, body, kept("neogeo"))
	}
	// A wrong size names what is needed, and keeps nothing.
	if code, body := put("kick.rom", make([]byte, 1000), "fes.amiga-600", "fes.amiga-1200"); code != http.StatusBadRequest || !strings.Contains(body, "512 KiB") || len(kept("amiga")) != 0 {
		t.Fatalf("wrong size = %d %s, kept %v", code, body, kept("amiga"))
	}
	// Both Amigas take it from the one folder. A ZIP of one file is that file.
	if code, body := put("Kickstart 3.1.zip", zipHolding(t, "kick31.rom", 512<<10), "fes.amiga-600", "fes.amiga-1200"); code != http.StatusOK || !slices.Equal(kept("amiga"), []string{"kick31.rom"}) {
		t.Fatalf("kickstart = %d %s, kept %v", code, body, kept("amiga"))
	}
	if code, _ := put("../x.rom", make([]byte, 2048), protocol.MisterN64Core); code != http.StatusBadRequest {
		t.Fatalf("path in name = %d", code)
	}
	if code, _ := put("boot.rom", make([]byte, 2048), "mister.nes"); code != http.StatusBadRequest {
		t.Fatalf("core that is not installed = %d", code)
	}

	recorder := httptest.NewRecorder()
	page.BIOSHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/library/bios", nil))
	var list struct {
		BIOS []contentBIOS `json:"bios"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	have := map[string]int{}
	for _, item := range list.BIOS {
		have[item.CoreID+"/"+item.ROMID] = len(item.Files)
	}
	for key, want := range map[string]int{protocol.MisterN64Core + "/ntsc": 1, protocol.MisterN64Core + "/pal": 1, "mister.neogeo/system": 1, "mister.neogeo/lo": 0, "fes.amiga-1200/machine-rom": 1} {
		if have[key] != want {
			t.Errorf("%s has %d files, want %d (all: %v)", key, have[key], want, have)
		}
	}
}
