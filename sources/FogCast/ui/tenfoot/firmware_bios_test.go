package tenfoot

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// biosHost is an FES with a Neo Geo and an N64 that keeps the BIOS files it
// is given.
type biosHost struct {
	mu      sync.Mutex
	files   []hostclient.BIOSFile
	reading bool
	added   []string
	folders []hostclient.BIOSFolder
}

func (h *biosHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/library/settings":
		_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "kit", "targets": []map[string]any{{"name": "kit"}}})
	case "GET /api/v1/library/network-shares":
		_, _ = io.WriteString(w, `{"supported":true,"shares":[{"id":"7d044195452cdb0f","server":"192.168.10.5","share":"Games","path":"/run/fogcast/shares/7d044195452cdb0f","mounted":true}]}`)
	case "GET /api/v1/library/firmware/bundled":
		_ = json.NewEncoder(w).Encode(map[string]any{"firmware": []any{}})
	case "GET /api/v1/library/bios":
		_ = json.NewEncoder(w).Encode(hostclient.BIOSFiles{Files: h.files, Reading: h.reading})
	case "GET /api/v1/library/bios/folders":
		_ = json.NewEncoder(w).Encode(hostclient.BIOSFolders{Folders: append([]hostclient.BIOSFolder{}, h.folders...), Offers: []hostclient.BIOSShareOffer{}})
	case "PUT /api/v1/library/bios":
		name := r.URL.Query().Get("name")
		data, _ := io.ReadAll(r.Body)
		if len(data) != 2048 {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "WRONG_FILE", "message": "this file is the wrong size"}})
			return
		}
		h.added = append(h.added, strings.Join(r.URL.Query()["core"], ",")+":"+name)
		for i := range h.files {
			if h.files[i].ROMID == "ntsc" {
				h.files[i].Files = []string{"boot.rom"}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"names": []string{"boot.rom"}})
	default:
		http.NotFound(w, r)
	}
}

func biosApp(t *testing.T, host *biosHost) *App {
	t.Helper()
	host.files = []hostclient.BIOSFile{
		{CoreID: "mister.neogeo", Core: "Neo Geo", System: "neogeo", ROMID: "system", Label: "System ROM (MVS or AES)", Names: []string{"sp-s2.sp1", "neo-epo.sp1"}, Files: []string{"sp-s2.sp1"}, Auto: true},
		{CoreID: "mister.neogeo", Core: "Neo Geo", System: "neogeo", ROMID: "lo", Label: "LO ROM", Names: []string{"000-lo.lo"}, Files: []string{"000-lo.lo"}, Auto: true},
		{CoreID: "mister.neogeo", Core: "Neo Geo", System: "neogeo", ROMID: "sfix", Label: "SFIX ROM", Names: []string{"sfix.sfix"}, Files: []string{"sfix.sfix"}, Auto: true},
		{CoreID: "mister.n64", Core: "N64", System: "n64", ROMID: "ntsc", Label: "NTSC boot ROM", Names: []string{"boot.rom", "pif.ntsc.rom"}, Files: []string{}, Auto: true},
		{CoreID: "mister.n64", Core: "N64", System: "n64", ROMID: "pal", Label: "PAL boot ROM, for PAL games", Names: []string{"boot1.rom", "pif.pal.rom"}, Files: []string{}, Auto: true, Optional: true},
	}
	server := httptest.NewServer(host)
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-native")
	app.kitHost = true
	app.coreInfo = coreinfo.FromRecords([]corecatalog.CoreRecord{
		{Core: corecatalog.CoreV2{CoreID: "mister.neogeo", System: "neogeo", Label: "Neo Geo", ReleaseScope: corecatalog.ReleaseV2}},
		{Core: corecatalog.CoreV2{CoreID: "mister.n64", System: "n64", Label: "N64", ReleaseScope: corecatalog.ReleaseV2}},
	})
	app.ctx = t.Context()
	return app
}

func openFirmwareSection(t *testing.T, app *App) {
	t.Helper()
	app.mu.Lock()
	defer app.mu.Unlock()
	app.openSettingsLocked()
	app.openSettingsSectionLocked(settingsSectionFirmware)
}

func pickRow(t *testing.T, app *App, name string) {
	t.Helper()
	app.mu.Lock()
	defer app.mu.Unlock()
	i := slices.IndexFunc(app.coreLibrary.Files, func(r FirmwarePickerRow) bool { return r.Name == name })
	if i < 0 {
		t.Fatalf("no %q in %+v", name, app.coreLibrary.Files)
	}
	app.coreLibrary.Index = i
}

// The N64 row opens, says what is missing, and takes a file picked with the
// pad alone; the card then shows it.
func TestSettingsFirmwareAddsAMissingBIOSFile(t *testing.T) {
	host := &biosHost{}
	app := biosApp(t, host)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "BIOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"pifdata.bin": 2048, "readme.txt": 5} {
		if err := os.WriteFile(filepath.Join(root, "BIOS", name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	openFirmwareSection(t, app)
	waitSnapshot(t, app, func(Snapshot) bool {
		return settingsRowByID(t, app, "system-bios-neogeo").Value == "Ready  ·  your own BIOS" && settingsRowByID(t, app, "system-bios-n64").Value == "Needs your files"
	})
	saveSettingsShot(t, app.Snapshot(), "firmware-page")

	focusSettingsRow(t, app, "system-bios-neogeo", now)
	app.HandleCommand(CmdSelect, now)
	card := app.Snapshot().FirmwareCard
	if !card.Open || card.Content.Title != "The Neo Geo BIOS is ready" || card.Focus != 0 {
		t.Fatalf("Neo Geo card = %+v", card)
	}
	saveSettingsShot(t, app.Snapshot(), "firmware-neogeo-ready")
	app.HandleCommand(CmdSelect, now)
	if snap := app.Snapshot(); snap.FirmwareCard.Open || !snap.Settings.Open {
		t.Fatal("Close must return to Settings")
	}

	focusSettingsRow(t, app, "system-bios-n64", now)
	app.HandleCommand(CmdSelect, now)
	card = app.Snapshot().FirmwareCard
	if body := strings.Join(card.Content.Body, "\n"); !strings.Contains(body, "NTSC boot ROM: missing (boot.rom or pif.ntsc.rom)") || !strings.Contains(body, "optional") {
		t.Fatalf("N64 card = %q", body)
	}
	if card.Content.buttons()[card.Focus] != firmwareAddFile {
		t.Fatalf("a missing file must start on Add a file: %+v", card)
	}
	saveSettingsShot(t, app.Snapshot(), "firmware-n64-missing")
	app.HandleCommand(CmdSelect, now)
	if snap := app.Snapshot(); !snap.CoreLibrary.Open || !strings.Contains(snap.CoreLibrary.Title, "N64") {
		t.Fatalf("picker = %+v", snap.CoreLibrary)
	}
	app.mu.Lock()
	app.coreLibraryDirLocked(root)
	app.mu.Unlock()
	waitSnapshot(t, app, func(s Snapshot) bool { return s.CoreLibrary.Path == root })
	// The folder opens on its BIOS folder.
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.CoreLibrary.Path == filepath.Join(root, "BIOS") })
	saveSettingsShot(t, app.Snapshot(), "firmware-pick-file")

	// A refused file says why and stays on the list.
	pickRow(t, app, "readme.txt")
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return s.CoreLibrary.Status == "This file is the wrong size" })
	pickRow(t, app, "pifdata.bin")
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return !s.CoreLibrary.Open && s.FirmwareCard.Open && s.FirmwareCard.Content.Title == "The N64 BIOS is ready"
	})
	host.mu.Lock()
	added := host.added
	host.mu.Unlock()
	if !slices.Equal(added, []string{"mister.n64:pifdata.bin"}) {
		t.Fatalf("added %v", added)
	}
	app.HandleCommand(CmdBack, now)
	if snap := app.Snapshot(); snap.FirmwareCard.Open || !snap.Settings.Open || settingsRowByID(t, app, "system-bios-n64").Value != "Ready  ·  your own BIOS" {
		t.Fatalf("after adding: %+v", settingsRowByID(t, app, "system-bios-n64"))
	}
}

// A share is mounted at a folder named by a code. The places to pick a file
// from, and the path shown above the files, say the share's name instead.
func TestBIOSPickerNamesTheNetworkShare(t *testing.T) {
	const mount = kitShareMountDir + "/7d044195452cdb0f"
	app := biosApp(t, &biosHost{})
	app.mu.Lock()
	app.settingsOpen = true
	app.hostSettings.Libraries = []hostclient.LibraryRoot{{ID: "a", System: "nes", Root: mount + "/Games/NES"}, {ID: "b", System: "snes", Root: mount + "/Games/SNES"}}
	app.firmwareCard = firmwareCardState{Open: true, FamilyLabel: "N64", CoreIDs: []string{"mister.n64"}}
	app.openBIOSFilePickerLocked()
	first := app.coreLibrary.Files[0]
	app.mu.Unlock()
	if first.Name != "Network share" || first.Path != mount {
		t.Fatalf("before the host answers: %+v", first)
	}
	waitSnapshot(t, app, func(s Snapshot) bool { return s.CoreLibrary.Rows[0].Name == "Games on 192.168.10.5" })
	app.mu.Lock()
	defer app.mu.Unlock()
	if n := len(slices.DeleteFunc(slices.Clone(app.coreLibrary.Files), func(r FirmwarePickerRow) bool { return r.Path != mount })); n != 1 {
		t.Fatalf("the share is listed %d times", n)
	}
	for path, want := range map[string]string{
		mount:                         "Games on 192.168.10.5",
		mount + "/BIOS/N64":           "Games on 192.168.10.5 /BIOS/N64",
		kitUSBGamesDir + "/1234/BIOS": "USB drive /BIOS",
		"/media/fat/games":            "/media/fat/games",
	} {
		if got := app.pickerDisplayPathLocked(path); got != want {
			t.Errorf("path %q is shown as %q, want %q", path, got, want)
		}
	}
}

// While FES still reads a slow share, a BIOS is not called missing.
// Back, and "..", at the top folder lead to the list of places, and Back there
// to the card.
func TestBIOSPickerLeavesTheTopFolder(t *testing.T) {
	for _, cmd := range []Command{CmdBack, CmdSelect} {
		app := biosApp(t, &biosHost{})
		app.mu.Lock()
		app.firmwareCard = firmwareCardState{Open: true, FamilyLabel: "N64", CoreIDs: []string{"mister.n64"}}
		app.openBIOSFilePickerLocked()
		app.coreLibraryDirLocked("/")
		app.mu.Unlock()
		waitSnapshot(t, app, func(s Snapshot) bool {
			return len(s.CoreLibrary.Rows) > 0 && s.CoreLibrary.Rows[0].Name == ".." && !s.CoreLibrary.Busy
		})
		app.mu.Lock()
		app.coreLibrary.Index = 0
		app.handleCoreLibraryLocked(cmd)
		if app.coreLibrary.Path != "" || app.coreLibrary.Busy || app.coreLibrary.Files[0].Kind == firmwarePickerKindParent {
			t.Errorf("command %v stays in %q", cmd, app.coreLibrary.Path)
		}
		app.handleCoreLibraryLocked(CmdBack)
		if app.coreLibrary.Open {
			t.Error("Back in the list of places keeps the picker open")
		}
		app.mu.Unlock()
	}
}

func TestSettingsFirmwareSaysItIsStillLooking(t *testing.T) {
	host := &biosHost{reading: true}
	app := biosApp(t, host)
	now := time.Now()
	openFirmwareSection(t, app)
	waitSnapshot(t, app, func(Snapshot) bool {
		return settingsRowByID(t, app, "system-bios-n64").Value == "Looking in your folders…"
	})
	focusSettingsRow(t, app, "system-bios-n64", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool { return strings.HasPrefix(s.FirmwareCard.Content.Title, "Looking for your N64") })
}

// A file that came while Settings was open shows when the page opens again.
func TestSettingsFirmwareReadsTheFilesAgain(t *testing.T) {
	host := &biosHost{}
	app := biosApp(t, host)
	openFirmwareSection(t, app)
	value := func(want string) {
		t.Helper()
		waitSnapshot(t, app, func(Snapshot) bool { return strings.HasPrefix(settingsRowByID(t, app, "system-bios-n64").Value, want) })
	}
	value("Needs your files")
	host.mu.Lock()
	host.files[3].Files = []string{"boot.rom"}
	host.mu.Unlock()
	app.HandleCommand(CmdBack, time.Now())
	app.mu.Lock()
	app.openSettingsSectionLocked(settingsSectionFirmware)
	app.mu.Unlock()
	value("Ready")
}

// Every button of the card works with the d-pad and A, and with a click.
func TestFirmwareCardButtonsAreAllReachable(t *testing.T) {
	app := biosApp(t, &biosHost{})
	now := time.Now()
	open := func() {
		app.mu.Lock()
		defer app.mu.Unlock()
		app.coreLibrary.Open = false
		app.firmwareCard = firmwareCardState{Open: true, Family: "amiga", FamilyLabel: "Amiga", CoreID: "fes.amiga", CoreIDs: []string{"fes.amiga"},
			Content: firmwareCardContent{Title: "The Amiga needs your firmware", Primary: "Close", Secondary: firmwareAddFile, Extra: "Set up system"}}
	}
	open()
	saveSettingsShot(t, app.Snapshot(), "firmware-amiga")
	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	if snap := app.Snapshot(); !snap.CoreLibrary.Open || !strings.Contains(snap.CoreLibrary.Title, "Amiga") {
		t.Fatalf("Right, A did not add a file: %+v", snap.CoreLibrary)
	}
	app.HandleCommand(CmdBack, now)
	if snap := app.Snapshot(); snap.CoreLibrary.Open || !snap.FirmwareCard.Open {
		t.Fatal("B on the list of places must return to the card")
	}
	for i := range 3 {
		open()
		// The pointer moves first, which switches the prompts to the mouse's.
		app.PointerMove(app.screen.Width/2, app.screen.Height/2, now)
		r := firmwareCardButtonRects(app.Snapshot())[i]
		app.PointerClick(r.X+r.W/2, r.Y+r.H/2, now)
		app.mu.Lock()
		card, library, mode := app.firmwareCard.Open, app.coreLibrary.Open, app.coreLibrary.HardwareMode
		app.mu.Unlock()
		if card != (i == 1) || library != (i > 0) || library && (mode == biosFileMode) != (i == 1) {
			t.Fatalf("click on button %d: card %v, library %v %q", i, card, library, mode)
		}
	}
}

// A family is Ready only when every installed model has its file.
func TestSettingsFirmwareCountsTheModelsThatHaveAFile(t *testing.T) {
	file := func(core string, names ...string) hostclient.BIOSFile {
		return hostclient.BIOSFile{CoreID: core, Files: names}
	}
	a := &App{settingsFirmware: settingsFirmware{Known: true}}
	a.biosFiles.List.Files = []hostclient.BIOSFile{file("fes.amiga-600", "a600.rom"), file("fes.amiga-1200")}
	cores := []string{"fes.amiga-600", "fes.amiga-1200", "fes.amiga-4000"} // the last isn't installed
	if got := a.settingsFirmwareValueLocked(cores); got != "Ready for 1 of 2 models" {
		t.Errorf("one of two = %q", got)
	}
	a.biosFiles.List.Files[1] = file("fes.amiga-1200", "a1200.rom")
	if got := a.settingsFirmwareValueLocked(cores); got != "Ready  ·  your own files" {
		t.Errorf("both = %q", got)
	}
}

// A core with its ROM in the bitstream takes no file: its row says so, and
// opens a card that says the same.
func TestSettingsFirmwareRowOfACoreThatTakesNoFile(t *testing.T) {
	app := biosApp(t, &biosHost{})
	app.coreInfo = coreinfo.FromRecords([]corecatalog.CoreRecord{
		{Core: corecatalog.CoreV2{CoreID: "fes.zx80", Label: "ZX80", FamilyID: "zx81", ReleaseScope: corecatalog.ReleaseV2, MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 4 KiB ZX80 ROM"},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Sinclair ZX81"}}},
		{Core: corecatalog.CoreV2{CoreID: "fes.zx81", Label: "ZX81", FamilyID: "zx81", ReleaseScope: corecatalog.ReleaseV2, MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "an 8 KiB ZX81 BASIC ROM"},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Sinclair ZX81"}}},
	})
	app.localCores = &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.zx80", Needs: "unsupported"}}}
	now := time.Now()
	openFirmwareSection(t, app)
	waitSnapshot(t, app, func(Snapshot) bool { return settingsRowByID(t, app, "firmware-0").Value == "Built in" })
	focusSettingsRow(t, app, "firmware-0", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(s Snapshot) bool {
		return s.FirmwareCard.Open && strings.Contains(strings.Join(s.FirmwareCard.Content.Body, " "), "nothing to add")
	})
	app.HandleCommand(CmdSelect, now)
	if s := app.Snapshot(); s.FirmwareCard.Open || !s.Settings.Open {
		t.Fatal("Close must return to Settings")
	}
}

// Only a package known to take no file counts as built in.
func TestTakesNoFirmware(t *testing.T) {
	for _, tc := range []struct {
		core localcores.Core
		want bool
	}{
		{localcores.Core{Needs: "unsupported"}, true},
		{localcores.Core{}, true},
		{localcores.Core{Needs: "firmware", FirmwareSize: 8192}, false},
		{localcores.Core{Needs: "unsupported", FirmwareSize: 8192}, false},
		{localcores.Core{Needs: "parts"}, false}, // may hide a firmware need
		{localcores.Core{Needs: "unavailable"}, false},
	} {
		if got := takesNoFirmware(tc.core); got != tc.want {
			t.Errorf("%+v: %v", tc.core, got)
		}
	}
}

// A removed core's catalog entry stays saved, but its row goes. Until the
// installed cores are known, the entry alone keeps the row.
func TestSettingsFirmwareDropsRemovedCores(t *testing.T) {
	rows := func(cores *fakeLocalCores) func() string {
		host := &biosHost{}
		app := biosApp(t, host)
		host.files = nil // the host lists files for installed cores only
		app.coreInfo = coreinfo.FromRecords([]corecatalog.CoreRecord{
			{Core: corecatalog.CoreV2{CoreID: "mister.n64", System: "n64", Label: "N64", ReleaseScope: corecatalog.ReleaseV2}},
			{Core: corecatalog.CoreV2{CoreID: "fes.zx81", Label: "ZX81", ReleaseScope: corecatalog.ReleaseV2, MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "an 8 KiB ZX81 BASIC ROM"}, Presentation: &corecatalog.PresentationV2{}}},
			{Core: corecatalog.CoreV2{CoreID: "fes.c64", Label: "Commodore 64", ReleaseScope: corecatalog.ReleaseV2, MediaProfile: corecatalog.MediaProfileV2{FirmwareFile: "a 20 KiB file"}, Presentation: &corecatalog.PresentationV2{}}},
		})
		app.localCores = cores
		openFirmwareSection(t, app)
		waitSnapshot(t, app, func(Snapshot) bool {
			app.mu.Lock()
			defer app.mu.Unlock()
			return app.settingsFirmware.Known
		})
		return func() string {
			app.mu.Lock()
			defer app.mu.Unlock()
			var labels []string
			for _, row := range app.settingsFirmwareRowsLocked() {
				labels = append(labels, row.Label)
			}
			return strings.Join(labels, ", ")
		}
	}
	for _, tc := range []struct {
		name  string
		cores *fakeLocalCores
		want  string
	}{
		{"one left", &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.c64", Needs: "firmware", FirmwareSize: 20480}}}, "BIOS folders, Commodore 64"},
		{"none left", &fakeLocalCores{}, "BIOS folders, Firmware files"},
		{"not readable", &fakeLocalCores{listErr: errors.New("offline")}, "BIOS folders, Commodore 64, ZX81, N64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := rows(tc.cores)(); got != tc.want {
				t.Fatalf("rows %q, want %q", got, tc.want)
			}
		})
	}
}

// A new card has no core installed. The page still opens, says that nothing
// needs a file, and leaves with Back.
func TestSettingsFirmwarePageWithNoCores(t *testing.T) {
	const none = "No systems need firmware files"
	for _, tc := range []struct {
		name string
		app  func() *App
	}{
		{"host", func() *App {
			host := &biosHost{}
			app := biosApp(t, host)
			host.files = nil
			return app
		}},
		{"FesOS", func() *App {
			app := newTestApp(nil, 1280, 720)
			app.nativeLocalOnly = true
			return app
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := tc.app()
			app.coreInfo = coreinfo.FromRecords(nil)
			app.localCores = &fakeLocalCores{}
			openFirmwareSection(t, app)
			waitSnapshot(t, app, func(s Snapshot) bool {
				rows := s.Settings.Rows
				return len(rows) > 0 && len(rows) <= 2 && rows[len(rows)-1].Value == none
			})
			now := time.Now()
			app.HandleCommand(CmdDown, now)
			app.HandleCommand(CmdSelect, now)
			s := app.Snapshot()
			if _, drawn := settingsControlPanelLayout(s); !drawn || s.Settings.Section != settingsSectionFirmware || s.FirmwareCard.Open {
				t.Fatalf("drawn %v, section %q, card %v", drawn, s.Settings.Section, s.FirmwareCard.Open)
			}
			app.HandleCommand(CmdBack, now)
			if s := app.Snapshot(); !s.Settings.Open || s.Settings.Section != settingsSectionList {
				t.Fatalf("Back must return to Settings, got %q", s.Settings.Section)
			}
		})
	}
}

// The BIOS folders row opens the games screen as a BIOS folder picker, and
// leaving it comes back to the Firmware page with what FES reads then.
func TestSettingsFirmwarePicksABIOSFolder(t *testing.T) {
	host := &biosHost{}
	app := biosApp(t, host)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: homeFixtureCores()}, &fakePadFeed{})
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "Home", func(s Snapshot) bool { return s.Room.ID == defaultHomeID })
	row := func(want string) {
		t.Helper()
		waitFor(t, app, want, func(s Snapshot) bool {
			return s.Settings.Open && s.Settings.Section == settingsSectionFirmware && len(s.Settings.Rows) > 0 &&
				s.Settings.Rows[0].ID == settingsBIOSFoldersRow && s.Settings.Rows[0].Value == want
		})
	}
	openFirmwareSection(t, app)
	row("None found  ·  add one")
	for _, leave := range []string{"B", "Done"} {
		focusSettingsRow(t, app, settingsBIOSFoldersRow, time.Now())
		app.HandleCommand(CmdSelect, time.Now())
		waitFor(t, app, "the BIOS folder picker", func(s Snapshot) bool {
			return !s.Settings.Open && s.Room.ID == gamesPlacesRoomID && roomTextHas(s, "BIOS FILES") && roomTextHas(s, "Pick a folder")
		})
		saveSettingsShot(t, app.Snapshot(), "firmware-bios-folders")
		host.mu.Lock()
		host.folders = []hostclient.BIOSFolder{{Path: kitShareMountDir + "/7d044195452cdb0f/BIOS", Chosen: true, State: "reading"}}
		host.mu.Unlock()
		if leave == "B" {
			app.HandleCommand(CmdBack, time.Now())
		} else {
			app.mu.Lock()
			app.runLauncherActionLocked("games_places_done")
			app.mu.Unlock()
		}
		row("Reading  ·  Games on 192.168.10.5 /BIOS")
		if s := app.Snapshot(); s.Settings.Index != 0 || s.Room.ID != defaultHomeID {
			t.Fatalf("%s: index %d, room %q", leave, s.Settings.Index, s.Room.ID)
		}
		if st := app.shownSetupStatus(); st.Pick != "" {
			t.Fatalf("%s: the games screen would still pick a BIOS folder", leave)
		}
	}
	saveSettingsShot(t, app.Snapshot(), "firmware-page-folder")
	// No system waits for a file here; the row still follows the folder.
	host.mu.Lock()
	host.folders = []hostclient.BIOSFolder{{Path: kitShareMountDir + "/7d044195452cdb0f/BIOS", Chosen: true, State: "read"}}
	host.mu.Unlock()
	row("Games on 192.168.10.5 /BIOS")
}
