// SPDX-License-Identifier: GPL-3.0-or-later

package tenfoot

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The package is installed, but has no firmware ROM slot. The host opens
// these games itself and reads the system BIOS from the games folder.
type consoleBIOSService struct {
	hostapi.ContentPageService
	spec protocol.SystemBIOS
	root string
}

func (s consoleBIOSService) LibrarySettings() fogcast.LibraryConfig {
	return fogcast.LibraryConfig{Libraries: []catalog.Root{{ID: "games", System: s.spec.System, Path: s.root}}}
}

func (s consoleBIOSService) CorePackages(context.Context) ([]fogcast.InstalledCorePackage, error) {
	var pkg fogcast.InstalledCorePackage
	pkg.Descriptor.Core.ID = s.spec.Cores[0]
	return []fogcast.InstalledCorePackage{pkg}, nil
}

func (s consoleBIOSService) BundledFirmware(context.Context) (protocol.BundledFirmwareList, error) {
	return protocol.BundledFirmwareList{}, nil
}

// Use the real loopback handler and file picker. In particular a player
// needn't wait for the next update of the browser's list of games systems.
func TestConsoleBIOSFromFirmwareMenuAndSettings(t *testing.T) {
	for _, system := range []protocol.System{protocol.PsxPlatform, protocol.NeoGeoPlatform} {
		t.Run(string(system), func(t *testing.T) {
			spec, _ := protocol.SystemBIOSFor(system)
			id := spec.Cores[0]
			games := t.TempDir()
			root := filepath.Join(games, string(system))
			if err := os.Mkdir(root, 0o755); err != nil {
				t.Fatal(err)
			}
			name := "my-bios.bin"
			data := bytes.Repeat([]byte{0x42}, 512<<10)
			if system == protocol.NeoGeoPlatform {
				name = "neogeo.zip"
				var buf bytes.Buffer
				z := zip.NewWriter(&buf)
				for _, part := range spec.Parts {
					out, err := z.Create("dump/" + part.Names[0])
					if err != nil {
						t.Fatal(err)
					}
					if _, err := out.Write(data[:part.Sizes[0]]); err != nil {
						t.Fatal(err)
					}
				}
				if err := z.Close(); err != nil {
					t.Fatal(err)
				}
				data = buf.Bytes()
			}
			if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
				t.Fatal(err)
			}

			page, err := hostapi.NewContentPage(t.Context(), consoleBIOSService{spec: spec, root: root}, games, "")
			if err != nil {
				t.Fatal(err)
			}
			page.SetSystems(nil)
			mux := http.NewServeMux()
			mux.Handle("/api/v1/library/bios", page.BIOSHandler())
			mux.HandleFunc("/api/v1/library/settings", func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(hostclient.LibrarySettings{Libraries: []hostclient.LibraryRoot{{ID: "games", Root: root, System: string(system)}}})
			})
			mux.Handle("/api/v1/library/firmware/bundled", &biosHost{})
			h := coreScreenHost(t, nil)
			mux.Handle("/", h.server.Config.Handler)
			server := httptest.NewServer(mux)
			t.Cleanup(server.Close)
			app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
			app.kitHost = true
			app.SetCoreRecords([]corecatalog.CoreRecord{{Core: corecatalog.CoreV2{
				CoreID: id, System: string(system), Label: spec.Name, CoreClass: corecatalog.ClassConsole, ReleaseScope: corecatalog.ReleaseV2,
				FamilyID: string(system), Presentation: &corecatalog.PresentationV2{FamilyLabel: spec.Name},
			}}})
			startHomeLoungeApp(t, app, t.TempDir(), &fakeLocalCores{cores: []localcores.Core{
				{CoreID: id, PackageID: strings.Repeat("a", 64), Name: spec.Name, Needs: "media"},
			}})
			press := func(cmd Command) { app.HandleCommand(cmd, time.Now()) }
			openKitHomeSystems(t, app)
			// A kit with only consoles opens Systems on an empty Computers
			// shelf. The highlighted category must take Down immediately.
			waitFor(t, app, "empty Computers", func(s Snapshot) bool {
				return roomTextHas(s, "No machines of this kind") && roomTextHas(s, "Consoles")
			})
			press(CmdDown)
			waitFor(t, app, "Consoles", func(s Snapshot) bool { return roomTextHas(s, spec.Name) })
			press(CmdRight)
			focusSystemsTile(t, app, spec.Name, func(Snapshot) bool { return true })
			press(CmdSelect)
			waitFor(t, app, "console", func(s Snapshot) bool { return s.Room.ID == coreRoomID && roomTextHas(s, "Y Menu") })
			press(CmdSearch)
			menu := waitFor(t, app, "Y Menu", func(s Snapshot) bool { return roomTextHas(s, "Firmware / BIOS") })
			if roomTextHas(menu, "Search games") {
				press(CmdDown)
			}
			press(CmdDown) // About → Firmware
			press(CmdSelect)
			s := waitFor(t, app, "Add a file", func(s Snapshot) bool {
				return s.FirmwareCard.Open && s.FirmwareCard.Content.AddFirst && strings.Contains(s.FirmwareCard.Content.Title, "needs your BIOS")
			})
			if len(s.FirmwareCard.Content.Body) != len(spec.Parts) {
				t.Fatalf("missing parts: %+v", s.FirmwareCard.Content)
			}
			saveSettingsShot(t, s, "console-"+string(system)+"-missing")
			press(CmdSelect)
			s = waitFor(t, app, "games folder", func(s Snapshot) bool {
				return s.CoreLibrary.Open && slices.ContainsFunc(s.CoreLibrary.Rows, func(r FirmwarePickerRow) bool { return r.Path == root })
			})
			i := slices.IndexFunc(s.CoreLibrary.Rows, func(r FirmwarePickerRow) bool { return r.Path == root })
			pickRow(t, app, s.CoreLibrary.Rows[i].Name)
			press(CmdSelect)
			waitSnapshot(t, app, func(s Snapshot) bool { return s.CoreLibrary.Path == root })
			pickRow(t, app, name)
			press(CmdSelect)
			waitSnapshot(t, app, func(s Snapshot) bool {
				return !s.CoreLibrary.Open || !s.CoreLibrary.Busy
			})
			if picker := app.Snapshot().CoreLibrary; picker.Open {
				t.Fatalf("import failed: %s", picker.Status)
			}
			ready := "The " + spec.Name + " BIOS is ready"
			waitSnapshot(t, app, func(s Snapshot) bool { return s.FirmwareCard.Content.Title == ready })
			for _, part := range spec.Parts {
				if file := fogcast.FindSystemBIOSPart(filepath.Join(root, "BIOS"), part); file == "" {
					t.Errorf("launcher cannot find %s", part.ID)
				}
			}
			press(CmdBack)
			openFirmwareSection(t, app)
			row := settingsSystemBIOSRowPrefix + string(system)
			waitSnapshot(t, app, func(Snapshot) bool { return strings.HasPrefix(settingsRowByID(t, app, row).Value, "Ready") })
			focusSettingsRow(t, app, row, time.Now())
			press(CmdSelect)
			if c := app.Snapshot().FirmwareCard; !c.Open || c.Content.Title != ready || c.Content.Secondary != firmwareAddFile {
				t.Fatalf("Settings › Firmware: %+v", c)
			}
			saveSettingsShot(t, app.Snapshot(), "console-"+string(system)+"-ready")
		})
	}
}

func TestFirmwareTileReportsConsoleBIOSState(t *testing.T) {
	a := NewApp(nil, 1280, 720)
	a.kitHost = true
	a.settingsFirmware.Known = true
	a.localInstalled = map[string]string{"mister.psx": "one", "mister.neogeo": "two"}
	files := []hostclient.BIOSFile{
		{CoreID: "mister.psx", System: "psx", Auto: true},
		{CoreID: "mister.neogeo", System: "neogeo", Auto: true},
	}
	a.biosFiles = biosFilesState{Known: true, List: hostclient.BIOSFiles{Files: files}}
	tile := func(want string, alert bool) {
		t.Helper()
		for _, row := range a.settingsSectionListRowsLocked() {
			if row.ID == settingsSectionRowPrefix+settingsSectionFirmware {
				if row.Badge != want || row.Alert != alert {
					t.Errorf("Firmware %q gives %q, alert %t, want %q, %t", row.Value, row.Badge, row.Alert, want, alert)
				}
				return
			}
		}
		t.Fatal("no Firmware tile")
	}
	tile("Add BIOS", true)
	files[0].Files = []string{"my-bios.bin"}
	tile("Add BIOS", true)
	files[1].Files = []string{"sp-s2.sp1"}
	tile("Ready", false)
}

func TestSystemBIOSBeforeCatalogAndDuringLookup(t *testing.T) {
	a := &App{kitHost: true, localInstalled: map[string]string{protocol.MisterPsxCore: "installed"}}
	rows := a.settingsFirmwareRowsLocked()
	if len(rows) != 1 || rows[0].ID != "system-bios-psx" {
		t.Fatalf("installed PlayStation without a catalog record: %+v", rows)
	}
	spec, _ := protocol.SystemBIOSFor(protocol.PsxPlatform)
	for _, status := range []biosFilesState{{}, {Known: true, Err: true}} {
		a.biosFiles = status
		c := a.systemBIOSCardLocked(spec)
		if c.buttons()[c.firstFocus()] != firmwareAddFile || strings.Contains(c.Title, "ready") {
			t.Errorf("picker while inventory is unavailable: %+v", c)
		}
	}
	// A catalog that also describes the file must not add a second,
	// package-based row which could claim the firmware is built in.
	a.SetCoreRecords([]corecatalog.CoreRecord{{Core: corecatalog.CoreV2{
		CoreID: protocol.MisterPsxCore, FamilyID: "psx", System: "psx", Label: spec.Name, ReleaseScope: corecatalog.ReleaseV2,
		Presentation: &corecatalog.PresentationV2{FamilyLabel: spec.Name}, MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "BIOS"},
	}}})
	if rows := a.settingsFirmwareRowsLocked(); len(rows) != 1 || rows[0].ID != "system-bios-psx" {
		t.Fatalf("duplicate rows: %+v", rows)
	}
}
