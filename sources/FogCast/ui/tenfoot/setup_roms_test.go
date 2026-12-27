package tenfoot

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/internal/testwait"
)

// The Atari ST's setup on its own FES: EmuTOS is chosen already and readable
// on the page, and the firmware page offers it and the player's zipped TOS
// with no path to type.
func TestKitHostSetupOffersBuiltInAndUploadedFirmware(t *testing.T) {
	const size = 196608
	pkg, builtIn, own := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	games := t.TempDir()
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create("TOS v1.00.img")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(bytes.Repeat([]byte{9}, size)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(games, "TOS v1.00.zip"), archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	desc := map[string]any{"format": 3,
		"rom":  map[string]any{"id": "atari-st-firmware", "role": "firmware", "source_size": size, "file": "rom-map.json", "size": 178, "sha256": strings.Repeat("5", 64)},
		"core": map[string]string{"id": "fes.atari-st", "name": "Atari 520ST", "version": "1.0.0"},
		"abi":  map[string]any{"id": "fes.computer", "major": 1}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reply any
		switch r.URL.Path {
		case "/api/v1/library/core-entries":
			reply = map[string]any{"entries": []any{}}
		case "/api/v1/core-packages":
			reply = map[string]any{"packages": []any{map[string]any{"package_id": pkg, "descriptor": desc}}}
		case "/api/v1/core-packages/" + pkg:
			reply = map[string]any{"package_id": pkg, "descriptor": desc}
		case "/api/v1/core-packages/" + pkg + "/media-capabilities":
			reply = map[string]any{"package_id": pkg, "media": []any{}}
		case "/api/v1/library/firmware/bundled":
			reply = map[string]any{"firmware": []any{map[string]any{"id": "emutos-192us", "name": "EmuTOS", "version": "1.4", "core_id": "fes.atari-st", "rom_id": "atari-st-firmware", "size": size, "media_id": builtIn, "fits_installed": true}}}
		case "/api/v1/library/settings":
			reply = map[string]any{"libraries": []any{map[string]any{"id": "st", "system": "atari-st", "root": games}, map[string]any{"id": "nes", "system": "nes", "root": t.TempDir()}}}
		case "/api/v1/core-media":
			data, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(data, bytes.Repeat([]byte{9}, size)) {
				t.Errorf("imported %d bytes, %v; want the ROM out of its zip", len(data), err)
			}
			reply = map[string]any{"media_id": own, "size": size}
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	app := renderApp(t, 1280, 720)
	app.client = NewClient(server.URL, server.Client())
	app.kitHost = true
	app.ctx = t.Context()
	var records []corecatalog.CoreRecord
	for _, core := range coreinfotest.Cores() {
		records = append(records, corecatalog.CoreRecord{SourceID: corecatalog.OfficialSourceID, Core: core})
	}
	app.SetCoreRecords(records)
	names := func() (out []string) {
		app.mu.Lock()
		defer app.mu.Unlock()
		for _, r := range app.coreLibraryRowsLocked() {
			out = append(out, r.Name)
		}
		return out
	}
	choose := func(name string) {
		t.Helper()
		i := slices.Index(names(), name)
		if i < 0 {
			t.Fatalf("no row %q in %q", name, names())
		}
		app.mu.Lock()
		app.coreLibrary.Index = i
		app.handleCoreLibraryLocked(CmdSelect)
		app.mu.Unlock()
		waitCoreLibrary(t, app)
	}
	wait := func(name string) {
		t.Helper()
		deadline := time.Now().Add(testwait.Timeout)
		for !slices.ContainsFunc(names(), func(n string) bool { return strings.HasPrefix(n, name) }) {
			if time.Now().After(deadline) {
				t.Fatalf("no row %q in %q", name, names())
			}
			time.Sleep(time.Millisecond)
		}
	}
	app.mu.Lock()
	app.openInstalledCoreSetupLocked("fes.atari-st")
	app.mu.Unlock()
	waitCoreLibrary(t, app)
	// The one installed version is the last row; choosing it opens its setup.
	versions := names()
	choose(versions[len(versions)-1])
	rows := names()
	if rows[0] != "Firmware · EmuTOS (built in)" {
		t.Fatalf("setup rows %q", rows)
	}
	app.mu.Lock()
	focused := app.coreLibraryRowsLocked()[app.coreLibrary.Index]
	app.mu.Unlock()
	if focused.Kind != "create" {
		t.Fatalf("focus on %+v with nothing left to choose", focused)
	}
	choose(rows[0])
	wait("TOS v1.00.zip")
	rows = names()
	if rows[0] != "EmuTOS (built in)" || !strings.HasPrefix(rows[1], "TOS v1.00.zip") || slices.ContainsFunc(rows, func(n string) bool { return strings.Contains(n, "path") }) {
		t.Fatalf("firmware page %q", rows)
	}
	choose(rows[1])
	app.mu.Lock()
	got, status := app.coreLibrary.ROMs["atari-st-firmware"], app.coreLibrary.Status
	app.mu.Unlock()
	if got != own || names()[0] != "Firmware · TOS v1.00.zip" {
		t.Fatalf("chose %q, rows %q, status %q", got, names(), status)
	}
	choose("Firmware · TOS v1.00.zip")
	choose("EmuTOS (built in)")
	app.mu.Lock()
	got = app.coreLibrary.ROMs["atari-st-firmware"]
	app.mu.Unlock()
	if got != builtIn || names()[0] != "Firmware · EmuTOS (built in)" {
		t.Fatalf("back to built in: %q, rows %q", got, names())
	}
}
