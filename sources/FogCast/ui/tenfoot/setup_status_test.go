package tenfoot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// The Update step brings the kit up to date one piece at a time: storage
// first, then kit software, the system image and what is installed.
func TestSetupNextUpdatesOnePieceAtATime(t *testing.T) {
	for _, tc := range []struct {
		name string
		st   rooms.SetupStatus
		want string
	}{
		{"storage still growing", rooms.SetupStatus{Storage: "growing", KitSoftware: "available"}, "wait"},
		{"kit software first", rooms.SetupStatus{Storage: "full", KitSoftware: "available", OSImage: "available", Cores: "available"}, "kit-software"},
		{"then the system image", rooms.SetupStatus{KitSoftware: "current", OSImage: "available", Cores: "available"}, "os-image"},
		{"a failed image is retried", rooms.SetupStatus{KitSoftware: "current", OSImage: "failed"}, "os-image"},
		{"a staged image restarts", rooms.SetupStatus{KitSoftware: "current", OSImage: "staged", Cores: "available"}, "restart"},
		{"then the installed cores", rooms.SetupStatus{KitSoftware: "current", OSImage: "current", Cores: "available"}, "cores"},
		{"kit software switching over", rooms.SetupStatus{KitSoftware: "pending", OSImage: "software-first", Cores: "current"}, ""},
		{"a download running", rooms.SetupStatus{KitSoftware: "busy", Cores: "available"}, "wait"},
		{"still checking", rooms.SetupStatus{KitSoftware: "checking", Cores: "current"}, "wait"},
		{"a failed check", rooms.SetupStatus{KitSoftware: "none", OSImage: "none", Cores: "failed"}, "check"},
		{"up to date", rooms.SetupStatus{Storage: "full", KitSoftware: "current", OSImage: "current", Cores: "current"}, ""},
		{"nothing managed", rooms.SetupStatus{Storage: "unknown", KitSoftware: "none", OSImage: "none", Cores: "none"}, ""},
	} {
		if got, _ := setupNext(tc.st); got != tc.want {
			t.Errorf("%s: next = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Setup grows the data partition as soon as it reads the card, without the
// confirm Settings asks for, and only once.
func TestSetupGrowsTheDataPartitionWithoutAsking(t *testing.T) {
	var expands atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"disk_total_bytes": int64(8) << 30,
				"data_partition": map[string]any{
					"available": true, "action": "expand", "can_expand": true,
					"current_bytes": uint64(8) << 30, "target_bytes": uint64(64) << 30,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/storage/expand":
			expands.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"action": "expand",
				"storage": map[string]any{
					"disk_total_bytes": int64(64) << 30,
					"data_partition":   map[string]any{"available": true, "action": "none", "current_bytes": uint64(64) << 30},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.mu.Lock()
	opened := app.openSetupStepLocked(0)
	app.mu.Unlock()
	if !opened {
		t.Fatal("setup did not open")
	}
	deadline := time.Now().Add(5 * time.Second)
	var st rooms.SetupStatus
	for now := time.Now(); now.Before(deadline); now = now.Add(setupStatusEvery) {
		app.Tick(now)
		st = app.shownSetupStatus()
		if st.Storage == "full" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st.Storage != "full" || st.StorageText != "The data partition fills the card (64.0 GiB)." {
		t.Fatalf("storage = %q %q", st.Storage, st.StorageText)
	}
	for range 5 {
		app.Tick(time.Now())
	}
	if n := expands.Load(); n != 1 {
		t.Fatalf("expands = %d, want 1", n)
	}
}

// An OS update that is waiting blocks growth; setup says it grows later
// and does not try.
func TestSetupStorageWaitsForAPendingUpdate(t *testing.T) {
	app := &App{client: NewClient("http://127.0.0.1:9", http.DefaultClient)}
	app.storage.loaded = true
	app.storage.usage.DataPartition = &hostclient.DataPartitionStatus{Available: true, BlockedReason: "os_update_pending"}
	if state, _ := app.setupStorageLocked(); state != "later" {
		t.Fatalf("storage = %q, want later", state)
	}
}

// fakeKitSoftware offers one kit software release until it is installed,
// then waits for the kit to switch over.
type fakeKitSoftware struct {
	installs atomic.Int32
}

func (f *fakeKitSoftware) Offer(context.Context, bool) (kitSoftwareView, error) {
	if f.installs.Load() > 0 {
		return kitSoftwareView{State: "pending", Version: "0.2.0", RunningVersion: "0.1.0"}, nil
	}
	return kitSoftwareView{State: "available", Version: "0.2.0", RunningVersion: "0.1.0"}, nil
}

func (f *fakeKitSoftware) Install(context.Context) error {
	f.installs.Add(1)
	return nil
}

type fakeOSImage struct{}

func (fakeOSImage) Offer(context.Context, bool) (OSImageView, error) {
	return OSImageView{State: "software-first", Version: "0.2.0", RunningVersion: "0.1.0"}, nil
}
func (fakeOSImage) Download(context.Context) error { return nil }
func (fakeOSImage) Apply(context.Context) error    { return nil }

// The Update step's update button installs kit software first, then says
// the system image waits for it, and Continue moves on.
func TestFirstRunUpdateStepInstallsKitSoftwareFirst(t *testing.T) {
	app := startFirstRun(t, t.TempDir(), 1280, 720)
	kit := &fakeKitSoftware{}
	app.mu.Lock()
	app.kitSoftware = kit
	app.mu.Unlock()
	app.SetOSImageService(fakeOSImage{})
	waitRoom(t, app, "example.setup-controllers")
	app.HandleCommand(CmdSelect, time.Now())
	snap := waitFor(t, app, "kit software offered", func(s Snapshot) bool {
		return s.Room.ID == "example.setup-update" && roomTextHas(s, "LET'S UPDATE YOUR FES") &&
			s.Room.Destination.LauncherAction == "setup_update" && s.Room.Destination.Label == "Update FES software"
	})
	assertSetupTextClearOfButtons(t, snap)
	writeHomeScreenshot(t, snap, "update-offered")
	app.HandleCommand(CmdSelect, time.Now())
	snap = waitFor(t, app, "kit software queued", func(s Snapshot) bool {
		return roomTextHas(s, "AN UPDATE IS ON ITS WAY") && s.Room.Destination.LauncherAction == "setup_continue"
	})
	writeHomeScreenshot(t, snap, "update-waiting")
	if n := kit.installs.Load(); n != 1 {
		t.Fatalf("installs = %d", n)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitRoom(t, app, "example.setup-start")
}

// A catalog source that failed hides every update, so setup reports the
// check as failed rather than up to date.
func TestSetupCoresReportsAFailedSourceCheck(t *testing.T) {
	app := &App{catalogSvc: &fakeUpdatesCatalogSvc{}, updatesHaveSnap: true}
	app.updatesSnap = rooms.CatalogSnapshot{Sources: []rooms.CatalogSourceItem{{ID: "official", Error: "offline"}}}
	if state, _ := app.setupCoresLocked(); state != "failed" {
		t.Fatalf("cores = %q, want failed", state)
	}
	if next, _ := setupNext(rooms.SetupStatus{KitSoftware: "none", OSImage: "none", Cores: "failed"}); next != "check" {
		t.Fatalf("next = %q, want check", next)
	}
}

// While downloads run, the Update step asks the catalog again, so it sees
// them finish.
func TestSetupUpdateStepFollowsRunningDownloads(t *testing.T) {
	svc := &fakeUpdatesCatalogSvc{snap: rooms.CatalogSnapshot{Jobs: []rooms.CatalogJobItem{{ID: "j", Kind: "core", TargetID: "fes.zx81", Phase: "downloading"}}}}
	app := newTestApp(nil, 1280, 720)
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetCatalogService(svc)
	app.mu.Lock()
	opened := app.openSetupStepLocked(setupStepIndex("update"))
	app.mu.Unlock()
	if !opened {
		t.Fatal("Update step did not open")
	}
	wait := func(want string) {
		t.Helper()
		now := time.Now()
		for deadline := now.Add(10 * time.Second); now.Before(deadline); now = now.Add(time.Second) {
			app.Tick(now)
			if st := app.shownSetupStatus(); st.Cores == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("cores never %q: %+v", want, app.shownSetupStatus())
	}
	wait("busy")
	svc.mu.Lock()
	svc.snap.Jobs[0].Phase = "done"
	svc.mu.Unlock()
	wait("current")
}

func openSetupSystems(t *testing.T, svc *fakeUpdatesCatalogSvc) *App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetTheme(theme.Retro())
	app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetCatalogService(svc)
	app.mu.Lock()
	opened := app.openSetupStepLocked(setupStepIndex("systems"))
	app.mu.Unlock()
	if !opened {
		t.Fatal("Pick your systems did not open")
	}
	return app
}

// Pick your systems lists the catalog a family a row and installs the
// ticked ones, then follows their jobs to the end.
func TestSetupSystemsStepInstallsFromTheCatalog(t *testing.T) {
	svc := &fakeUpdatesCatalogSvc{snap: rooms.CatalogSnapshot{
		Sources: []rooms.CatalogSourceItem{{ID: "official", Official: true}},
		Cores: []rooms.CatalogCoreItem{
			{SourceID: "official", CoreID: "mister.nes", System: "nes", FamilyID: "nes", Label: "NES", Status: "ready", Size: 900 << 10},
			{SourceID: "official", CoreID: "fes.spectrum-48k", System: "zx-spectrum", FamilyID: "zx-spectrum", Label: "ZX Spectrum", Status: "ready", Size: 2 << 20,
				Firmware: []rooms.CatalogFirmwareItem{{ID: "amstrad-spectrum-48k", Name: "Spectrum ROMs", Licence: "LicenseRef-Amstrad", LicenceName: "Amstrad permission"}}},
			{SourceID: "official", CoreID: "fes.pentagon", System: "zx-spectrum", FamilyID: "zx-spectrum", Label: "Pentagon", Status: "ready", FirmwareFile: "TR-DOS ROM"},
			{SourceID: "official", CoreID: "fes.atari-st", System: "atari-st", FamilyID: "atari-st", Label: "Atari ST", Status: "ready", Size: 3 << 20,
				Firmware: []rooms.CatalogFirmwareItem{{ID: "emutos-192us", Name: "EmuTOS 1.4", Licence: "GPL-2.0-or-later"}}},
			{SourceID: "official", CoreID: "fes.pcxt-dos", System: "pc-xt", FamilyID: "pc-xt", Label: "PC/XT", Status: "ready", Size: 2 << 20,
				Firmware: []rooms.CatalogFirmwareItem{{ID: "freedos-xt-360", Kind: "disk", Name: "FreeDOS disk", Licence: "GPL-2.0-only"}}},
			{SourceID: "official", CoreID: "fes.pc386", System: "pc386", FamilyID: "pc386", Label: "PC 386", Status: "ready", Size: 4 << 20,
				Firmware: []rooms.CatalogFirmwareItem{{ID: "timgm6mb", Kind: "soundfont", Name: "TimGM6mb GM SoundFont", Licence: "GPL-2.0-only"}}},
			{SourceID: "official", CoreID: "fes.c64", System: "c64", FamilyID: "c64", Label: "Commodore 64", Status: "ready", FirmwareFile: "KERNAL, BASIC and character ROMs"},
			{SourceID: "official", CoreID: "fes.zx81", System: "zx81", FamilyID: "zx81", Label: "ZX81", Status: "ready", Size: 1 << 20,
				Firmware: []rooms.CatalogFirmwareItem{{ID: "fes-open-zx81", Name: "FES Open ROM", Licence: "GPL-2.0-or-later"}}},
		},
	}}
	app := openSetupSystems(t, svc)
	snap := waitFor(t, app, "Systems listed", func(s Snapshot) bool {
		return roomTextHas(s, "Commodore 64") && roomTextHas(s, "Free TimGM6mb GM SoundFont included") && roomTextHas(s, "Install 6")
	})
	assertSetupTextClearOfButtons(t, snap)
	writeHomeScreenshot(t, snap, "setup-systems")
	app.HandleCommand(CmdSelect, time.Now())
	// The screen changes before the installs are queued.
	waitFor(t, app, "Installing", func(s Snapshot) bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return roomTextHas(s, "Carry on") && len(svc.installed) >= 6
	})
	svc.mu.Lock()
	if len(svc.installed) != 6 || slices.Contains(svc.installed, "core:official:fes.c64") || slices.Contains(svc.installed, "core:official:fes.pentagon") {
		t.Errorf("installed %v", svc.installed)
	}
	for i := range svc.snap.Jobs {
		svc.snap.Jobs[i].Phase = "ready"
	}
	svc.mu.Unlock()
	snap = waitFor(t, app, "Installed", func(s Snapshot) bool { return roomTextHas(s, "Installed") && roomTextHas(s, "Continue") })
	writeHomeScreenshot(t, snap, "setup-systems-done")
	if d := snap.Room.Destination; d.LauncherAction != "setup_continue" {
		t.Fatalf("done focuses %+v", d)
	}
}

func TestSetupC64NeedsFirmwareEvenWithANotebook(t *testing.T) {
	rom := rooms.CatalogFirmwareItem{ID: "fes-open-c64", Kind: "firmware", Name: "FES Open C64", Licence: "GPL-3.0-or-later"}
	notes := rooms.CatalogFirmwareItem{ID: "field-notes-64", Kind: "disk", Name: "Field Notes 64", Licence: "GPL-3.0-or-later"}
	for _, tc := range []struct {
		name  string
		files []rooms.CatalogFirmwareItem
		ready bool
	}{
		{"no files", nil, false},
		{"notebook only", []rooms.CatalogFirmwareItem{notes}, false},
		{"firmware only", []rooms.CatalogFirmwareItem{rom}, true},
		{"notebook first", []rooms.CatalogFirmwareItem{notes, rom}, true},
		{"firmware first", []rooms.CatalogFirmwareItem{rom, notes}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeUpdatesCatalogSvc{snap: rooms.CatalogSnapshot{
				Sources: []rooms.CatalogSourceItem{{ID: "official", Official: true}},
				Cores: []rooms.CatalogCoreItem{{SourceID: "official", CoreID: "fes.c64", System: "c64",
					FamilyID: "fes.c64", Label: "Commodore 64", Status: "ready", FirmwareFile: "C64 ROMs", Firmware: tc.files}},
			}}
			app := openSetupSystems(t, svc)
			snap := waitFor(t, app, "C64 catalog loaded", func(s Snapshot) bool {
				if tc.ready {
					return roomTextHas(s, "Commodore 64") && roomTextHas(s, "Free FES Open C64 included")
				}
				return roomTextHas(s, "Commodore 64") && roomTextHas(s, "Needs your ROM files")
			})
			if !tc.ready {
				writeHomeScreenshot(t, snap, "setup-systems-needs-rom")
			}
			for text, want := range map[string]bool{
				"Install 1":                  tc.ready,
				"Free FES Open C64 included": tc.ready,
				"Needs your ROM files":       !tc.ready,
			} {
				if got := roomTextHas(snap, text); got != want {
					t.Errorf("setup shows %q = %v, want %v", text, got, want)
				}
			}
		})
	}
}

// extendingBluetooth is a BluetoothController that can extend a window;
// setup's calls run off the frame, so it locks.
type extendingBluetooth struct {
	mu      sync.Mutex
	status  BluetoothStatus
	extends []time.Duration
	stops   int
}

func (f *extendingBluetooth) BluetoothStatus() BluetoothStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}
func (f *extendingBluetooth) StartBluetoothPairing(time.Duration) error { return nil }
func (f *extendingBluetooth) ForgetBluetoothDevice(string) error        { return nil }
func (f *extendingBluetooth) StopBluetoothPairing() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops++
	f.status.PairingActive = false
	return nil
}
func (f *extendingBluetooth) ExtendBluetoothPairing(d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.extends = append(f.extends, d)
	f.status.PairingActive = true
	f.status.PairingRemaining = d
	return nil
}
func (f *extendingBluetooth) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.extends), f.stops
}

func waitSetupPairingIdle(t *testing.T, app *App) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); app.setupPairingBusy.Load(); {
		if time.Now().After(deadline) {
			t.Fatal("setup pairing call never finished")
		}
		time.Sleep(time.Millisecond)
	}
}

// While setup shows, a Bluetooth pairing window stays open so a pad,
// keyboard or mouse in pairing mode just appears; it closes when setup
// leaves the screen.
func TestSetupKeepsABluetoothPairingWindowOpen(t *testing.T) {
	bt := &extendingBluetooth{status: BluetoothStatus{DongleConnected: true}}
	app := &App{bluetooth: bt}
	now := time.Unix(1_700_000_000, 0)
	app.keepSetupPairingLocked(now)
	waitSetupPairingIdle(t, app)
	if n, _ := bt.counts(); n != 1 || bt.extends[0] != setupPairingWindow {
		t.Fatalf("setup did not open a window: %v", bt.extends)
	}
	app.keepSetupPairingLocked(now.Add(setupPairingAskEvery / 2))
	app.keepSetupPairingLocked(now.Add(setupPairingAskEvery))
	waitSetupPairingIdle(t, app)
	if n, _ := bt.counts(); n != 1 {
		t.Fatalf("setup asked again while plenty of the window was left: %d", n)
	}
	bt.mu.Lock()
	bt.status.PairingRemaining = setupPairingRenewBelow - time.Second
	bt.mu.Unlock()
	app.keepSetupPairingLocked(now.Add(2 * setupPairingAskEvery))
	waitSetupPairingIdle(t, app)
	if n, _ := bt.counts(); n != 2 {
		t.Fatalf("setup did not extend a closing window: %d", n)
	}
	// Setup off screen (ended, or Settings over it): the window setup
	// opened closes, once, and is not reopened while Settings shows.
	app.setup.step = -1
	app.tickSetupLocked(now.Add(3 * setupPairingAskEvery))
	waitSetupPairingIdle(t, app)
	app.followSetupPairingLocked(now.Add(4*setupPairingAskEvery), false)
	waitSetupPairingIdle(t, app)
	if n, stops := bt.counts(); stops != 1 || n != 2 {
		t.Fatalf("stops = %d (want 1), extends = %d (want 2)", stops, n)
	}
	// Back on screen, setup opens its window again.
	app.followSetupPairingLocked(now.Add(5*setupPairingAskEvery), true)
	waitSetupPairingIdle(t, app)
	if n, _ := bt.counts(); n != 3 {
		t.Fatalf("setup did not reopen its window: %d", n)
	}

	// Without an adapter, or with a stack that cannot extend, setup leaves
	// Bluetooth alone.
	none := &extendingBluetooth{}
	app = &App{bluetooth: none}
	app.keepSetupPairingLocked(now)
	waitSetupPairingIdle(t, app)
	if n, _ := none.counts(); n != 0 || app.setup.pairing {
		t.Fatal("setup opened a window with no adapter")
	}
	plain := &fakeBluetoothController{status: BluetoothStatus{DongleConnected: true}}
	app = &App{bluetooth: plain}
	app.keepSetupPairingLocked(now)
	if len(plain.starts) != 0 || app.setup.pairing {
		t.Fatal("setup opened a window on a stack that cannot extend one")
	}
}
