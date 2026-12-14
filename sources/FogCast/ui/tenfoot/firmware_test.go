package tenfoot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestListFirmwarePickerDirMarksDeclaredBIOS(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bios := filepath.Join(dir, "coleco.bios")
	other := filepath.Join(dir, "cart.col")
	hidden := filepath.Join(dir, ".hidden")
	sub := filepath.Join(dir, "usb")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bios, bytes.Repeat([]byte{0x55}, int(protocol.FirmwareBytes)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("too-small"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hidden, bytes.Repeat([]byte{0xaa}, int(protocol.FirmwareBytes)), 0o644); err != nil {
		t.Fatal(err)
	}
	rows, err := listFirmwarePickerDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{firmwarePickerGame: hostclient.Game{ROMID: "coleco-bios", ROMRole: protocol.FirmwareRole, ROMSourceSize: protocol.FirmwareBytes}}
	app.markFirmwarePickerRowsLocked(rows)
	var names []string
	var biosRow FirmwarePickerRow
	for _, row := range rows {
		names = append(names, row.Name)
		if row.Name == "coleco.bios" {
			biosRow = row
		}
		if row.Name == "cart.col" && row.Selectable {
			t.Fatal("wrong-size file must not be selectable")
		}
		if strings.HasPrefix(row.Name, ".") && row.Kind != firmwarePickerKindParent {
			t.Fatalf("hidden file listed: %+v", row)
		}
	}
	if !biosRow.Selectable || biosRow.Size != protocol.FirmwareBytes {
		t.Fatalf("bios row %+v names=%v", biosRow, names)
	}
	if !strings.Contains(strings.Join(names, ","), "usb/") {
		t.Fatalf("directory missing: %v", names)
	}
	app.firmwarePickerGame = hostclient.Game{}
	app.markFirmwarePickerRowsLocked(rows)
	for _, row := range rows {
		if row.Kind == firmwarePickerKindFile && row.Selectable {
			t.Fatal("file is selectable without a named firmware requirement")
		}
	}
}

func TestOpenColecoBIOSFileRejectsWrongSize(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "short.bin")
	if err := os.WriteFile(path, []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := importAndSelectCoreFirmwareROM(context.Background(), NewClient("", nil), hostclient.Game{ID: "frogger", ROMID: "coleco-bios", ROMRole: "firmware", ROMSourceSize: 8192}, path, nil); err == nil || !strings.Contains(err.Error(), "8192") {
		t.Fatalf("wrong size err = %v", err)
	}
	if err := importAndSelectCoreFirmwareROM(context.Background(), NewClient("", nil), hostclient.Game{ID: "frogger", ROMID: "coleco-bios", ROMRole: "firmware", ROMSourceSize: 8192}, dir, nil); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("directory err = %v", err)
	}
}

func TestZX81FirmwarePickerUsesDeclaredROMSizeAndClearsAfterBinding(t *testing.T) {
	game := hostclient.Game{
		ID: "fpga-zx81-test", Title: "ZX81 BASIC", System: "fpga", State: "available", RootOnline: true,
		Launchable: true, FirmwareRequired: true, FirmwareReady: false, ROMID: "zx81-machine-rom",
		ROMRole: protocol.FirmwareRole, ROMSourceSize: 1024,
	}
	if game.LaunchBlock() != hostclient.LaunchMissingFirmware {
		t.Fatalf("unbound ZX81 firmware block %s", game.LaunchBlock())
	}
	app := &App{prefsPath: filepath.Join(t.TempDir(), "tenfoot.json")}
	app.mu.Lock()
	app.openFirmwarePickerLocked(game)
	if got := app.firmwarePickerSnapshotLocked().Title; got != "Import package firmware" {
		app.mu.Unlock()
		t.Fatalf("picker title %q", got)
	}
	dir := t.TempDir()
	for name, size := range map[string]int{"zx81.rom": 1024, "wrong.rom": int(protocol.FirmwareBytes)} {
		if err := os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte{0x5a}, size), 0o600); err != nil {
			app.mu.Unlock()
			t.Fatal(err)
		}
	}
	app.showFirmwarePickerDirLocked(dir, "")
	selectable := map[string]bool{}
	for _, row := range app.firmwarePickerRows {
		if row.Kind == firmwarePickerKindFile {
			selectable[row.Name] = row.Selectable
		}
	}
	app.mu.Unlock()
	if !selectable["zx81.rom"] || selectable["wrong.rom"] {
		t.Fatalf("firmware picker size filter: %+v", selectable)
	}

	const packageID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	attached := false
	var bound struct {
		PackageID string `json:"package_id"`
		ROMID     string `json:"rom_id"`
		Expected  string `json:"expected_media_id"`
		MediaID   string `json:"media_id"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/core-media":
			data, _ := io.ReadAll(r.Body)
			if len(data) != 1024 {
				http.Error(w, "wrong size", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/core-entries/"+game.ID:
			_ = json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: game.ID, CoreID: "fes.zx81", PackageID: packageID})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/library/core-entries/"+game.ID+"/rom":
			_ = json.NewDecoder(r.Body).Decode(&bound)
			if bound.PackageID != packageID || bound.ROMID != game.ROMID || bound.Expected != game.ROMMediaID || bound.MediaID == "" {
				http.Error(w, "wrong binding", http.StatusBadRequest)
				return
			}
			attached = true
			_ = json.NewEncoder(w).Encode(hostclient.CoreEntryROMSelection{GameID: game.ID, PackageID: packageID, ROMID: game.ROMID, MediaID: bound.MediaID})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/games/"+game.ID:
			updated := game
			updated.FirmwareReady = attached
			updated.ROMMediaID = bound.MediaID
			_ = json.NewEncoder(w).Encode(updated)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	romPath := filepath.Join(t.TempDir(), "zx81.rom")
	if err := os.WriteFile(romPath, bytes.Repeat([]byte{0x5a}, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	client := NewClient(server.URL, server.Client())
	if err := importAndSelectCoreFirmwareROM(context.Background(), client, game, romPath, nil); err != nil {
		t.Fatal(err)
	}
	updated, err := client.Game(context.Background(), game.ID)
	if err != nil || !attached || !updated.FirmwareReady || updated.LaunchBlock() != "" || updated.ROMMediaID == "" {
		t.Fatalf("bound firmware did not clear launch state: game=%+v attached=%v err=%v", updated, attached, err)
	}
}

func TestAppMissingFirmwareOpensPickerAndBecomesReady(t *testing.T) {
	dir := t.TempDir()
	bios := filepath.Join(dir, "coleco.bios")
	payload := bytes.Repeat([]byte{0x55, 0xaa}, int(protocol.FirmwareBytes/2))
	if err := os.WriteFile(bios, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("not bios"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newFirmwareHost(t)
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 20)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "frogger catalog", func(s Snapshot) bool {
		return len(s.Games) == 1 && !s.Loading
	})
	app.mu.Lock()
	app.hostSettings.Libraries = []hostclient.LibraryRoot{{ID: "usb", System: "coleco", Root: dir}}
	focusBefore := app.grid.Focus
	app.mu.Unlock()

	now := time.Now()
	app.HandleCommand(CmdSelect, now)
	snap := app.Snapshot()
	if !snap.FirmwarePicker.Open || h.launchCount() != 0 {
		t.Fatalf("picker=%v launches=%d status=%q", snap.FirmwarePicker.Open, h.launchCount(), snap.Status)
	}
	if snap.Grid.Focus != focusBefore {
		t.Fatalf("focus moved %d → %d", focusBefore, snap.Grid.Focus)
	}

	selectLibraryRoot(t, app, dir)
	selectNamedRow(t, app, "readme.txt")
	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if !snap.FirmwarePicker.Open || h.importCount() != 0 {
		t.Fatalf("wrong-size imported picker=%v imports=%d status=%q", snap.FirmwarePicker.Open, h.importCount(), snap.FirmwarePicker.Status)
	}
	if !strings.Contains(snap.FirmwarePicker.Status, "8192") {
		t.Fatalf("wrong-size status %q", snap.FirmwarePicker.Status)
	}

	selectNamedRow(t, app, "coleco.bios")
	app.HandleCommand(CmdSelect, time.Now())
	snap = waitFor(t, app, "bios imported", func(s Snapshot) bool {
		return !s.FirmwarePicker.Open && !s.Loading && len(s.Games) == 1 && s.Games[0].FirmwareReady
	})
	if h.importCount() != 1 || h.selectCount() != 1 || h.launchCount() != 0 {
		t.Fatalf("import=%d select=%d launches=%d", h.importCount(), h.selectCount(), h.launchCount())
	}
	if snap.Games[0].LaunchBlock() != "" {
		t.Fatalf("ready catalog %+v status=%q", snap.Games[0], snap.Status)
	}

	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "launch after BIOS", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	if h.launchCount() != 1 {
		t.Fatalf("launches %d", h.launchCount())
	}
}

func TestBusyKitPreservesFirmwareImportAndCatalogBlocks(t *testing.T) {
	h := newFirmwareHost(t)
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 20)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "frogger catalog", func(s Snapshot) bool {
		return len(s.Games) == 1 && !s.Loading
	})
	now := time.Now()
	app.HandleCommand(CmdDetails, now)
	if !app.Snapshot().Detail.Open {
		t.Fatal("detail did not open")
	}
	app.mu.Lock()
	app.healthHave = true
	app.health.Connection = hostclient.TargetConnection{State: "busy", Owner: "other-shell"}
	app.mu.Unlock()

	app.HandleCommand(CmdSelect, now)
	snap := app.Snapshot()
	if !snap.FirmwarePicker.Open || snap.Detail.Open || snap.Launch.Phase == "error" || strings.Contains(snap.Launch.Message, "in use") || h.launchCount() != 0 {
		t.Fatalf("detail confirm while busy: picker=%v detail=%v launch=%+v launches=%d", snap.FirmwarePicker.Open, snap.Detail.Open, snap.Launch, h.launchCount())
	}
	app.HandleCommand(CmdBack, now)
	if app.Snapshot().FirmwarePicker.Open {
		t.Fatal("picker stayed open after Back")
	}

	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if !snap.FirmwarePicker.Open || strings.Contains(snap.Launch.Message, "in use") || h.launchCount() != 0 {
		t.Fatalf("library confirm while busy: picker=%v launch=%+v launches=%d", snap.FirmwarePicker.Open, snap.Launch, h.launchCount())
	}
	app.HandleCommand(CmdBack, now)

	app.mu.Lock()
	blocked := availableGame("snes-bad", "Bad", "snes")
	blocked.State = "invalid"
	app.games = []hostclient.Game{blocked}
	app.grid.SetCount(1)
	app.grid.Focus = 0
	app.launch = LaunchSnapshot{}
	app.startLaunchGameLocked(blocked)
	phase, message := app.launch.Phase, app.launch.Message
	picker := app.firmwarePickerOpen
	app.mu.Unlock()
	if picker || phase != "error" || message != "This ROM can't be read." || h.launchCount() != 0 {
		t.Fatalf("catalog block while busy phase=%s message=%q picker=%v launches=%d", phase, message, picker, h.launchCount())
	}

	app.mu.Lock()
	ready := availableGame("snes-mario", "Mario", "snes")
	app.games = []hostclient.Game{ready}
	app.grid.SetCount(1)
	app.launch = LaunchSnapshot{}
	app.startLaunchGameLocked(ready)
	phase, message = app.launch.Phase, app.launch.Message
	app.mu.Unlock()
	if phase != "error" || message != localInUseCopy || h.launchCount() != 0 {
		t.Fatalf("ready FPGA while busy phase=%s message=%q launches=%d", phase, message, h.launchCount())
	}
}

func TestRoomConfirmImportBIOSKeepsLocation(t *testing.T) {
	dir := t.TempDir()
	bios := filepath.Join(dir, "coleco.bios")
	payload := bytes.Repeat([]byte{0x55, 0xaa}, int(protocol.FirmwareBytes/2))
	if err := os.WriteFile(bios, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	h := newFirmwareHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "coleco", `
function load()
  library.query({ q = "Frogger" }, function(games, err)
    destination.set{ kind = "game", label = "Frogger", query = "Frogger", platform = "fpga", matches = games }
  end)
end
function draw() gfx.rect(0,0,10,10,'#fff') end
`),
	})
	app := newRoomApp(t, h.asRoomHost(), index, true)
	app.mu.Lock()
	app.hostSettings.Libraries = []hostclient.LibraryRoot{{ID: "usb", System: "coleco", Root: dir}}
	app.mu.Unlock()
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	focusHomeRow(t, app, HomeKindRoom, "coleco")
	app.HandleCommand(CmdSelect, now)
	snap := waitFor(t, app, "frogger unavailable", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Confirm() == rooms.ConfirmImportFirmware
	})
	label := snap.Room.Destination.Label
	if snap.Room.Destination.Action != "Import firmware." {
		t.Fatalf("action %q", snap.Room.Destination.Action)
	}

	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if !snap.FirmwarePicker.Open || !snap.Room.Open {
		t.Fatalf("picker overlay %+v room=%v", snap.FirmwarePicker, snap.Room.Open)
	}

	app.HandleCommand(CmdBack, now)
	snap = app.Snapshot()
	if snap.FirmwarePicker.Open || !snap.Room.Open || snap.Room.Destination.Label != label {
		t.Fatalf("back stole focus picker=%v dest=%+v", snap.FirmwarePicker.Open, snap.Room.Destination)
	}

	app.HandleCommand(CmdSelect, now)
	selectLibraryRoot(t, app, dir)
	selectNamedRow(t, app, "coleco.bios")
	app.HandleCommand(CmdSelect, now)
	snap = waitFor(t, app, "frogger ready", func(s Snapshot) bool {
		return s.Room.Open && !s.FirmwarePicker.Open && s.Room.Destination.Availability == rooms.AvailReady
	})
	if snap.Room.Destination.Action != "Play" || snap.Room.Destination.Label != label {
		t.Fatalf("ready dest %+v", snap.Room.Destination)
	}
	if h.launchCount() != 0 {
		t.Fatalf("import launched: %d", h.launchCount())
	}
}

func TestSuspendedRoomRefreshesFirmwareBeforeResume(t *testing.T) {
	dir := t.TempDir()
	bios := filepath.Join(dir, "coleco.bios")
	payload := bytes.Repeat([]byte{0x55, 0xaa}, int(protocol.FirmwareBytes/2))
	if err := os.WriteFile(bios, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	h := newFirmwareHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "coleco", `
function load()
  library.query({ q = "Frogger" }, function(games, err)
    held = games
    destination.set{ kind = "game", label = "Frogger", query = "Frogger", platform = "fpga", matches = games }
  end)
end
function on_resume()
  if held then
    destination.set{ kind = "game", label = "Frogger", query = "Frogger", platform = "fpga", matches = held }
  end
end
function draw() gfx.rect(0,0,10,10,'#fff') end
`),
	})
	app := newRoomApp(t, h.asRoomHost(), index, true)
	app.mu.Lock()
	app.hostSettings.Libraries = []hostclient.LibraryRoot{{ID: "usb", System: "coleco", Root: dir}}
	app.mu.Unlock()
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	focusHomeRow(t, app, HomeKindRoom, "coleco")
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "frogger unavailable", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Confirm() == rooms.ConfirmImportFirmware
	})

	app.mu.Lock()
	app.suspendRoomsForLibraryLocked()
	app.mu.Unlock()
	if app.Snapshot().Room.Open {
		t.Fatal("Library did not suspend the room")
	}

	waitFor(t, app, "library catalog after room suspend", func(s Snapshot) bool {
		return !s.Loading && len(s.Games) == 1
	})
	app.HandleCommand(CmdSelect, now)
	if !app.Snapshot().FirmwarePicker.Open {
		t.Fatal("selecting the focused library title did not open the BIOS picker")
	}
	selectLibraryRoot(t, app, dir)
	selectNamedRow(t, app, "coleco.bios")
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "bios imported", func(s Snapshot) bool {
		return !s.FirmwarePicker.Open && len(s.Games) == 1 && s.Games[0].FirmwareReady
	})
	app.mu.Lock()
	suspended := app.libraryReturn
	var before rooms.Destination
	if suspended != nil && suspended.room != nil {
		before = suspended.room.Destination()
	}
	app.mu.Unlock()
	if suspended == nil || before.Availability != rooms.AvailReady || before.Confirm() != rooms.ConfirmLaunch {
		t.Fatalf("suspended room was not refreshed: origin=%v dest=%+v", suspended != nil, before)
	}

	app.HandleCommand(CmdBack, now)
	snap := waitFor(t, app, "resumed ready", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady
	})
	if snap.Room.Destination.Confirm() != rooms.ConfirmLaunch || snap.Room.Destination.Label != "Frogger" {
		t.Fatalf("resume republished the stale BIOS block: %+v", snap.Room.Destination)
	}
}

func TestDismissedFirmwarePickerStillRefreshes(t *testing.T) {
	dir := t.TempDir()
	bios := filepath.Join(dir, "coleco.bios")
	payload := bytes.Repeat([]byte{0x55, 0xaa}, int(protocol.FirmwareBytes/2))
	if err := os.WriteFile(bios, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	h := newFirmwareHost(t)
	h.importStarted = make(chan struct{}, 1)
	h.importRelease = make(chan struct{})
	app := newTestApp(NewClient(h.server.URL, h.server.Client()), 1280, 720, 20)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	waitFor(t, app, "frogger catalog", func(s Snapshot) bool {
		return len(s.Games) == 1 && !s.Loading
	})
	app.mu.Lock()
	app.hostSettings.Libraries = []hostclient.LibraryRoot{{ID: "usb", System: "coleco", Root: dir}}
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "BIOS picker", func(s Snapshot) bool { return s.FirmwarePicker.Open })
	selectLibraryRoot(t, app, dir)
	selectNamedRow(t, app, "coleco.bios")
	app.HandleCommand(CmdSelect, time.Now())
	select {
	case <-h.importStarted:
	case <-time.After(testwait.Timeout):
		t.Fatal("BIOS import did not start")
	}
	app.HandleCommand(CmdHome, time.Now())
	if app.Snapshot().FirmwarePicker.Open {
		t.Fatal("Home did not dismiss the BIOS picker")
	}
	close(h.importRelease)
	snap := waitFor(t, app, "dismissed picker refresh", func(s Snapshot) bool {
		return len(s.Games) == 1 && s.Games[0].FirmwareReady && !s.FirmwarePicker.Open
	})
	if h.importCount() != 1 || h.selectCount() != 1 || snap.Games[0].LaunchBlock() != "" {
		t.Fatalf("dismissed import did not refresh: games=%+v imports=%d selects=%d", snap.Games, h.importCount(), h.selectCount())
	}
}

type firmwareHost struct {
	mu            sync.Mutex
	launches      []string
	imports       int
	selects       int
	ready         bool
	session       string
	server        *httptest.Server
	importStarted chan struct{}
	importRelease chan struct{}
}

func newFirmwareHost(t *testing.T) *firmwareHost {
	t.Helper()
	h := &firmwareHost{session: `{"state":"idle"}`}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/games":
			_ = json.NewEncoder(w).Encode(map[string]any{"games": []hostclient.Game{h.frogger()}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/games/fpga-frogger":
			_ = json.NewEncoder(w).Encode(h.frogger())
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/platforms":
			_ = json.NewEncoder(w).Encode(map[string]any{"platforms": []hostclient.Platform{{ID: "fpga", Label: "FPGA"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/collections":
			_ = json.NewEncoder(w).Encode(map[string]any{"collections": []hostclient.Collection{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/edition-preferences":
			_ = json.NewEncoder(w).Encode(map[string]any{"preferences": []hostclient.EditionPreference{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
			h.mu.Lock()
			body := h.session
			h.mu.Unlock()
			_, _ = io.WriteString(w, body)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/core-media":
			if h.importStarted != nil {
				select {
				case h.importStarted <- struct{}{}:
				default:
				}
			}
			if h.importRelease != nil {
				<-h.importRelease
			}
			body, _ := io.ReadAll(r.Body)
			if int64(len(body)) != protocol.FirmwareBytes {
				http.Error(w, `{"error":{"code":"BAD_REQUEST","message":"size"}}`, http.StatusBadRequest)
				return
			}
			h.mu.Lock()
			h.imports++
			h.mu.Unlock()
			id := fmt.Sprintf("%x", sha256.Sum256(body))
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(hostclient.CoreMedia{MediaID: id, Size: int64(len(body))})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/core-entries/fpga-frogger":
			_ = json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "fpga-frogger", PackageID: strings.Repeat("a", 64)})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/library/core-entries/fpga-frogger/rom":
			var req struct {
				PackageID string `json:"package_id"`
				ROMID     string `json:"rom_id"`
				Expected  string `json:"expected_media_id"`
				MediaID   string `json:"media_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.PackageID != strings.Repeat("a", 64) || req.ROMID != "coleco-bios" || req.Expected != "" || req.MediaID == "" {
				http.Error(w, `{"error":{"code":"BAD_REQUEST","message":"ROM"}}`, http.StatusBadRequest)
				return
			}
			h.mu.Lock()
			h.selects++
			h.ready = true
			h.mu.Unlock()
			_ = json.NewEncoder(w).Encode(hostclient.CoreEntryROMSelection{GameID: "fpga-frogger", PackageID: req.PackageID, ROMID: req.ROMID, MediaID: req.MediaID})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/launch":
			var body struct {
				GameID string `json:"game_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			h.mu.Lock()
			ready := h.ready
			if ready {
				h.launches = append(h.launches, body.GameID)
				h.session = `{"state":"active","game_id":"` + body.GameID + `"}`
			}
			session := h.session
			h.mu.Unlock()
			if !ready {
				http.Error(w, `{"error":{"code":"BAD_REQUEST","message":"firmware"}}`, http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, session)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.server.Close)
	return h
}

func (h *firmwareHost) frogger() hostclient.Game {
	h.mu.Lock()
	defer h.mu.Unlock()
	g := hostclient.Game{ID: "fpga-frogger", Title: "Frogger", System: "fpga", State: "available", RootOnline: true, Launchable: true, FirmwareRequired: true, ROMID: "coleco-bios", ROMRole: "firmware", ROMSourceSize: protocol.FirmwareBytes}
	g.FirmwareReady = h.ready
	return g
}

func (h *firmwareHost) launchCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.launches)
}

func (h *firmwareHost) importCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.imports
}

func (h *firmwareHost) selectCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.selects
}

func (h *firmwareHost) asRoomHost() *roomHost {
	return &roomHost{server: h.server, launches: h.launches, prefs: map[string]hostclient.EditionPreference{}}
}

func selectLibraryRoot(t *testing.T, app *App, dir string) {
	t.Helper()
	now := time.Now()
	for i := 0; i < 12; i++ {
		snap := app.Snapshot()
		if !snap.FirmwarePicker.Open || len(snap.FirmwarePicker.Rows) == 0 {
			t.Fatalf("picker closed while choosing root: %+v", snap.FirmwarePicker)
		}
		row := snap.FirmwarePicker.Rows[snap.FirmwarePicker.Index]
		if row.Kind == firmwarePickerKindRoot && row.Path == dir {
			app.HandleCommand(CmdSelect, now)
			return
		}
		app.HandleCommand(CmdDown, now)
	}
	t.Fatalf("library root %s not listed: %+v", dir, app.Snapshot().FirmwarePicker.Rows)
}

func selectNamedRow(t *testing.T, app *App, name string) {
	t.Helper()
	now := time.Now()
	for i := 0; i < 16; i++ {
		snap := app.Snapshot()
		if !snap.FirmwarePicker.Open || len(snap.FirmwarePicker.Rows) == 0 {
			t.Fatalf("picker closed while choosing %s", name)
		}
		row := snap.FirmwarePicker.Rows[snap.FirmwarePicker.Index]
		if row.Name == name {
			return
		}
		app.HandleCommand(CmdDown, now)
	}
	t.Fatalf("row %s not listed: %+v", name, app.Snapshot().FirmwarePicker.Rows)
}
