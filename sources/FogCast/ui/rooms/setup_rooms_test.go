package rooms

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// setupStatusFeed is a room.setup_status() a test can change.
type setupStatusFeed struct {
	mu sync.Mutex
	st SetupStatus
}

func (f *setupStatusFeed) set(st SetupStatus) {
	f.mu.Lock()
	f.st = st
	f.mu.Unlock()
}

func (f *setupStatusFeed) get() SetupStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st
}

func setupRoom(t *testing.T, id, step string, feed *setupStatusFeed) *Instance {
	t.Helper()
	opts := Options{Setup: Setup{Step: 1, Steps: 6, ID: step}}
	if feed != nil {
		opts.SetupStatus = feed.get
	}
	r := newRoom(t, examplePack(t, id), opts)
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func wantText(t *testing.T, f Frame, wants ...string) {
	t.Helper()
	text := frameText(f)
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}
}

// The header names the five steps and puts the guided path's steps under
// START.
func TestSetupHeaderTabsFollowTheStepID(t *testing.T) {
	r := setupRoom(t, "example.setup-folders", "folders", nil)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "WHERE ARE YOUR GAMES?") })
	wantText(t, f, "1 CONTROLS\n", "2 NETWORK\n", "3 UPDATE\n", "4 START\n", "5 READY\n")
}

// Network waits for an address, offers Continue offline until one
// arrives, then Continue.
func TestSetupNetworkWaitsThenContinues(t *testing.T) {
	feed := &setupStatusFeed{st: SetupStatus{Network: "down"}}
	r := setupRoom(t, "example.setup-network", "network", feed)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PLUG IN A NETWORK CABLE") })
	wantText(t, f, "NOT CONNECTED", "NO NETWORK?", "Continue offline")
	if d := r.Destination(); d.LauncherAction != "setup_offline" {
		t.Fatalf("network down publishes %+v", d)
	}
	feed.set(SetupStatus{Network: "connected", Address: "192.0.2.7"})
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "YOU'RE CONNECTED") })
	wantText(t, f, "Wired  ·  192.0.2.7")
	if d := r.Destination(); d.LauncherAction != "setup_continue" {
		t.Fatalf("connected publishes %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_back" {
		t.Fatalf("right %+v", d)
	}
}

// Where the kit can take a static address, Network offers it between
// Continue offline and Back.
func TestSetupNetworkOffersAStaticAddress(t *testing.T) {
	feed := &setupStatusFeed{st: SetupStatus{Network: "waiting"}}
	r := setupRoom(t, "example.setup-network", "network", feed)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "WAITING FOR AN ADDRESS") })
	if strings.Contains(frameText(f), "Set a static address") {
		t.Fatal("static address offered by a kit that cannot take one")
	}
	feed.set(SetupStatus{Network: "waiting", StaticAddress: true})
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Set a static address") })
	wantText(t, f, "Continue offline")
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_static" {
		t.Fatalf("right %+v", d)
	}
}

// Update lists storage and each piece, focuses the next update while there
// is one, and offers the lane and Continue.
func TestSetupUpdateFollowsTheNextUpdate(t *testing.T) {
	feed := &setupStatusFeed{st: SetupStatus{
		Network: "connected", Channel: "stable",
		Storage: "full", StorageText: "The data partition fills the card (29.7 GB).",
		KitSoftware: "available", KitSoftwareText: "FES software 9 is ready to install.",
		OSImage: "current", OSImageText: "System image 3 is up to date.",
		Cores: "current", CoresText: "Everything installed is up to date.",
		Next: "kit-software", NextLabel: "Update FES software",
	}}
	r := setupRoom(t, "example.setup-update", "update", feed)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "LET'S UPDATE YOUR FES") })
	wantText(t, f, "3 UPDATE\n", "Storage  ·  The data partition fills the card (29.7 GB).", "FES software  ·  FES software 9", "Lane: Stable")
	if d := r.Destination(); d.LauncherAction != "setup_update" || d.Label != "Update FES software" {
		t.Fatalf("update step publishes %+v", d)
	}
	r.Input("right")
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_channel" {
		t.Fatalf("right twice %+v", d)
	}
	st := feed.get()
	st.KitSoftware, st.KitSoftwareText, st.Next, st.NextLabel, st.Channel = "current", "FES software 9 is up to date.", "", "Up to date", "nightly"
	feed.set(st)
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "YOUR FES IS UP TO DATE") })
	wantText(t, f, "Lane: Nightly")
	if d := r.Destination(); d.LauncherAction != "setup_continue" {
		t.Fatalf("up to date publishes %+v", d)
	}
}

// Start offers the guided path first and setting up by hand second.
func TestSetupStartOffersBothPaths(t *testing.T) {
	r := setupRoom(t, "example.setup-start", "start", nil)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "HOW DO YOU WANT TO START?") })
	wantText(t, f, "4 START\n", "GET ME PLAYING", "SET UP MYSELF")
	if d := r.Destination(); d.LauncherAction != "setup_guided" {
		t.Fatalf("start opens on %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_manual" {
		t.Fatalf("right %+v", d)
	}
	r.Activate("choice:1")
	if d := r.Destination(); d.LauncherAction != "setup_guided" {
		t.Fatalf("activating the guided panel %+v", d)
	}
}

func TestReadyListsFamiliesAndPublishesFinishAndBack(t *testing.T) {
	svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{
		machineEntry("zx81", "fes.zx81", ""), titleEntry("zx81-a", "fes.zx81"),
		machineEntry("c64", "fes.c64", "rom"),
	}}}
	svc.computers = []hostclient.ShelfComputer{computerEntry("zx81", "fes.zx81", "")}
	r := newRoom(t, examplePack(t, "example.setup-ready"), Options{Services: svc, Local: &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.c64", Needs: "firmware"}}}, ReleaseOnly: true, Released: testReleased, Setup: Setup{Step: 6, Steps: 6, ID: "ready", Skipped: []string{"folders"}}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "1 game\n") })
	text := frameText(f)
	for _, want := range []string{"YOU CAN PLAY NOW\n", "5 READY\n", "No games yet  ·  needs your firmware files\n", "READY TO START\n", "NEED FIRMWARE\n", "Change any of this later in Settings.\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Ready is missing %q:\n%s", want, text)
		}
	}
	if d := r.Destination(); d.LauncherAction != "setup_finish" {
		t.Fatalf("Ready opens on %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_back" {
		t.Fatalf("right %+v", d)
	}
}

// readyTotalServices answers Home's by-game window with a fixed library
// total, as a host whose folders hold games no machine title counts.
type readyTotalServices struct {
	*homeServices
	total, machines int
}

func (s readyTotalServices) QueryWindow(_ context.Context, q GameWindowQuery) (GameWindowPage, error) {
	if q.Query.CoreEntryKind == "machine" {
		return GameWindowPage{Total: s.machines}, nil
	}
	return GameWindowPage{Total: s.total}, nil
}

func TestReadyCountsBuiltInFirmwareAndFolderGames(t *testing.T) {
	svc := &homeServices{builtIn: []string{"fes.c64"}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.c64", Needs: "firmware"}}}
	r := newRoom(t, examplePack(t, "example.setup-ready"), Options{
		Services: readyTotalServices{homeServices: svc, total: 3, machines: 1}, Local: local, ReleaseOnly: true, Released: testReleased,
		Setup: Setup{Step: 6, Steps: 6, ID: "ready"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "GAMES FOUND\n") && strings.Contains(frameText(f), "2\n") })
	text := frameText(f)
	if strings.Contains(text, "needs your firmware files") || strings.Contains(text, "see below") {
		t.Fatalf("Ready asks for firmware the host fills itself:\n%s", text)
	}
	if !strings.Contains(text, "of 1 on this FES\n") {
		t.Fatalf("Ready does not count the C64 as on this kit:\n%s", text)
	}
}

// Two machines that start the same scanned games each show them; the total
// counts them once.
func TestReadyCountsGamesTwoMachinesPlayOnce(t *testing.T) {
	presented := func() []corecatalog.CoreV2 {
		second := gameBoyPresentations()[0]
		second.CoreID, second.FamilyID, second.Label = "community.gameboy", "community-gameboy", "Pocket"
		second.Presentation = &corecatalog.PresentationV2{FamilyLabel: "Pocket", Media: "Cartridge"}
		return append(gameBoyPresentations(), second)
	}
	local := &fakeLocalCores{cores: []localcores.Core{gameBoyCore, {PackageID: corePongID, CoreID: "community.gameboy", Needs: "none", Launchable: true, Cartridge: true}}}
	r := newRoom(t, examplePack(t, "example.setup-ready"), Options{
		Services: readyTotalServices{homeServices: &homeServices{}, total: 3}, Local: local, CorePresentations: presented,
		Setup: Setup{Step: 6, Steps: 6, ID: "ready"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "Game Boy  3 games\n") && strings.Contains(frameText(f), "Pocket  3 games\n")
	})
	if text := frameText(f); !strings.Contains(text, "3\nGAMES FOUND\n") {
		t.Fatalf("Ready's total:\n%s", text)
	}
}

func TestReadyFailedRefreshClearsStaleFamilyGames(t *testing.T) {
	svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{
		machineEntry("zx81", "fes.zx81", ""),
		titleEntry("old-title-a", "fes.zx81"),
		titleEntry("old-title-b", "fes.zx81"),
	}}}
	local := &fakeLocalCores{cores: []localcores.Core{{
		PackageID: coreZXID, CoreID: "fes.zx81", Name: "ZX81", Needs: "none", Launchable: true,
	}}}
	r := newRoom(t, examplePack(t, "example.setup-ready"), Options{
		Services: svc, Local: local, ReleaseOnly: true, Released: testReleased,
		Setup: Setup{Step: 6, Steps: 6, ID: "ready"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "2 games\n") })
	if !strings.Contains(frameText(f), "2 games\n") {
		t.Fatalf("Ready did not show the initial library count:\n%s", frameText(f))
	}

	svc.setLibraryError(errors.New("host unreachable"))
	r.Resume()
	f = stepUntil(t, r, func(f Frame) bool {
		text := frameText(f)
		return strings.Contains(text, "Library not reachable\n") && !strings.Contains(text, "2 games\n")
	})
	if strings.Contains(frameText(f), "2 games\n") {
		t.Fatalf("Ready kept the stale library count after refresh failed:\n%s", frameText(f))
	}
}

// focusFolderRow moves Games folders focus to the row for library system.
func focusFolderRow(t *testing.T, r *Instance, system string) {
	t.Helper()
	for _, dir := range []string{"up", "down"} {
		for i := 0; i < 32; i++ {
			r.Input(dir)
			if d := r.Destination(); d.LauncherAction == "games_folders" && d.System == system {
				return
			}
		}
	}
	t.Fatalf("no Games folders row for %q (last %+v)", system, r.Destination())
}

// focusFolderButtons moves Games folders focus from the rows to the first
// button.
func focusFolderButtons(t *testing.T, r *Instance) {
	t.Helper()
	for i := 0; i < 32; i++ {
		if d := r.Destination(); !(d.LauncherAction == "games_folders" && d.System != "") {
			return
		}
		r.Input("down")
	}
	t.Fatal("Games folders focus never reached the buttons")
}

func setupControllersRoom(t *testing.T) *Instance {
	t.Helper()
	r := newRoom(t, examplePack(t, "example.setup-controllers"), Options{Setup: Setup{Step: 1, Steps: 6, ID: "controllers"}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func xboxPad(player int) Pad {
	return Pad{
		Player: player, Name: "Xbox 360 Controller", Family: "xbox", Recognised: true,
		Glyphs: map[string]string{"south": "Ⓐ", "east": "Ⓑ", "west": "Ⓧ", "north": "Ⓨ", "l": "LB", "r": "RB", "select": "VIEW", "start": "MENU", "dpad": "✚"},
		Sends:  map[string]string{"south": "A", "east": "B", "west": "X", "north": "Y", "l": "L", "r": "R", "select": "Select", "start": "Start"},
	}
}

func TestSetupControllersWaitsForAPad(t *testing.T) {
	r := setupControllersRoom(t)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PICK UP A CONTROLLER") })
	text := frameText(f)
	for _, want := range []string{"1 CONTROLS\n", "Listening on USB and Bluetooth…\n", "Continue with keyboard\n", "Hold the pairing button of a Bluetooth pad, keyboard or mouse"} {
		if !strings.Contains(text, want) {
			t.Fatalf("waiting step is missing %q:\n%s", want, text)
		}
	}
	if d := r.Destination(); d.Kind != KindAction || d.LauncherAction != "setup_continue" {
		t.Fatalf("waiting step opens on %+v", d)
	}
}

// The waiting heading must show whole in every theme and at every usual
// picture size: the retro theme's pixel face cut it to "PICK UP A CO...".
func TestSetupControllersHeadingFits(t *testing.T) {
	const heading = "PICK UP A CONTROLLER"
	for _, th := range []theme.Theme{theme.Default(), theme.Paper(), theme.Arcade(), theme.Night(), theme.Retro()} {
		for _, size := range [][2]int{{640, 480}, {768, 432}, {1024, 600}, {1280, 720}, {1920, 1080}} {
			r := newRoom(t, examplePack(t, "example.setup-controllers"), Options{Width: size[0], Height: size[1], Theme: th, Setup: Setup{Step: 1, Steps: 6, ID: "controllers"}})
			t.Cleanup(r.Close)
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), heading) })
			for _, op := range f.Ops {
				if op.Text != heading {
					continue
				}
				if w := gfx.MeasureTextWeight(op.Text, op.Size, op.Face); w > op.MaxW {
					t.Errorf("%s at %dx%d: heading is %d px wide but has %d", th.Name, size[0], size[1], w, op.MaxW)
				}
			}
		}
	}
}

func TestSetupControllersShowsPlayersAndPresses(t *testing.T) {
	r := setupControllersRoom(t)
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PICK UP A CONTROLLER") })
	r.SetPads(1, []Pad{xboxPad(1)})
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PLAYER 1 IS READY") })
	text := frameText(f)
	for _, want := range []string{"Xbox 360 Controller\n", "Wired  ·  Xbox layout  ·  buttons as printed\n", "Add Player 2\n", "Keyboard\n", "Press any button\n", "Swap A / B\n", "Controller settings\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("found step is missing %q:\n%s", want, text)
		}
	}

	// A held button lights up and is named; with Swap A / B on, the chip
	// says what FES reads instead.
	pad := xboxPad(1)
	pad.Pressed = []string{"south"}
	pad.SwapAB = true
	pad.Sends["south"], pad.Sends["east"] = "B", "A"
	r.SetPads(2, []Pad{pad})
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Ⓐ pressed") })
	text = frameText(f)
	for _, want := range []string{"Ⓐ pressed  ·  FES reads B\n", "A and B swapped\n", "Swap A / B: on\n", "Ⓑ\nChoose\nⒶ\nBack\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("pressed step is missing %q:\n%s", want, text)
		}
	}

	if d := r.Destination(); d.LauncherAction != "setup_continue" {
		t.Fatalf("found step opens on %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_swap_ab" {
		t.Fatalf("right %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "controllers" {
		t.Fatalf("right twice %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_skip" {
		t.Fatalf("right three times %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_skip" {
		t.Fatalf("right past the end %+v", d)
	}
}

func TestSetupControllersTwoPlayersAndAnUnknownPad(t *testing.T) {
	r := setupControllersRoom(t)
	unknown := xboxPad(2)
	unknown.Name, unknown.Family, unknown.Recognised, unknown.Bluetooth = "Wireless pad", "generic", false, true
	unknown.Pressed = []string{"up"}
	r.SetPads(1, []Pad{xboxPad(1), unknown})
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PLAYERS 1 AND 2 ARE READY") })
	text := frameText(f)
	for _, want := range []string{"Bluetooth  ·  Standard layout  ·  not in FES's pad list\n", "TRY YOUR BUTTONS  P2\n", "✚ up\n", "FES doesn't know this pad yet"} {
		if !strings.Contains(text, want) {
			t.Fatalf("two-player step is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Add Player 2") {
		t.Fatalf("Add Player 2 shown with two players:\n%s", text)
	}
}

// A pad that stays Player 2 after Player 1's pad leaves offers Player 1.
func TestSetupControllersOffersTheMissingPlayer(t *testing.T) {
	r := setupControllersRoom(t)
	r.SetPads(1, []Pad{xboxPad(2)})
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PLAYER 2 IS READY") })
	text := frameText(f)
	if !strings.Contains(text, "Add Player 1\n") || strings.Contains(text, "Add Player 2") {
		t.Fatalf("lone Player 2 step:\n%s", text)
	}
}

func TestSetupControllersShowsTestedBadge(t *testing.T) {
	r := setupControllersRoom(t)
	r.SetPads(1, []Pad{xboxPad(1)})
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PLAYER 1 IS READY") })
	if strings.Contains(frameText(f), "TESTED") {
		t.Fatalf("untested pad showed Tested badge:\n%s", frameText(f))
	}

	tested := xboxPad(1)
	tested.Name, tested.Family, tested.Tested = "Super Famicom Controller", "generic", true
	untested := xboxPad(2)
	r.SetPads(2, []Pad{tested, untested})
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PLAYERS 1 AND 2 ARE READY") })
	text := frameText(f)
	if !strings.Contains(text, "Super Famicom Controller\n") {
		t.Fatalf("missing tested pad name:\n%s", text)
	}
	if got := strings.Count(text, "TESTED\n"); got != 1 {
		t.Fatalf("Tested badge count = %d, want 1:\n%s", got, text)
	}

	// A long controller name must truncate before pushing the Tested badge out of the left column.
	longPad := tested
	longPad.Name = "Super Famicom USB Gamepad With An Extraordinarily Long Name"
	r.SetPads(3, []Pad{longPad})
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "PLAYER 1 IS READY") })
	// The left column ends at logical 12 + 46% of the 616 content width, at 2x.
	leftColRight := float32((12 + 283) * 2)
	var badgeX float32 = -1
	for _, op := range f.Ops {
		if op.Kind == OpText && op.Text == "TESTED" {
			badgeX = op.X
		}
	}
	if badgeX < 0 || badgeX >= leftColRight {
		t.Fatalf("Tested badge X = %v, want inside left column (< %v)", badgeX, leftColRight)
	}
}

func TestSetupFoldersFallbackContinueWithoutFolderService(t *testing.T) {
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: &fakeServices{},
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "WHERE ARE YOUR GAMES?") })
	text := frameText(f)
	if !strings.Contains(text, "4 START\n") || !strings.Contains(text, "Continue\n") {
		t.Fatalf("unexpected setup-folders frame:\n%s", text)
	}
	if d := r.Destination(); d.Kind != KindAction || d.LauncherAction != "setup_continue" {
		t.Fatalf("fallback destination = %+v, want setup_continue", d)
	}
}

func TestSetupFoldersSuggestionsScanAndResults(t *testing.T) {
	svc := &fakeFolderServices{
		settings: hostclient.LibrarySettings{
			Libraries: []hostclient.LibraryRoot{
				{ID: "snes-main", System: "snes", Root: "/games/snes"},
			},
		},
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB drive / games/Spectrum", Path: "/media/fat/games/Spectrum", RelPath: "games/Spectrum", GameCount: 18},
			{System: "c64", Label: "SD card / games/C64", Path: "/media/fat/games/C64", RelPath: "games/C64", GameCount: 1},
		},
		startScan: &hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    true,
			Roots: []hostclient.LibraryScanRoot{
				{System: "spectrum", State: "scanning", Checked: 42, Games: 18, Unrecognised: 0},
				{System: "c64", State: "waiting", Checked: 0, Games: 0},
			},
		},
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: svc,
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 2 folders") })
	text := frameText(f)
	for _, want := range []string{
		"4 START\n",
		"WHERE ARE YOUR GAMES?\n",
		"Suggested\n",
		"USB drive / games/Spectrum  ·  18 games\n",
		"SD card / games/C64  ·  1 game\n",
		"No likely folder found\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q:\n%s", want, text)
		}
	}

	// Up moves to rows; X skips a suggested family and decrements scan count.
	focusFolderRow(t, r, "c64")
	if d := r.Destination(); d.Kind != KindAction || d.LauncherAction != "games_folders" {
		t.Fatalf("focused row destination = %+v, want games_folders", d)
	}
	if !r.Input("sort") {
		t.Fatal("expected sort (X) to skip C64 row")
	}
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 1 folder\n") })
	if !strings.Contains(frameText(f), "Skipped: add a folder any time in Settings\n") {
		t.Fatalf("expected C64 skipped copy:\n%s", frameText(f))
	}
	// Unskip C64 back so we test both folders.
	r.Input("sort")
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 2 folders\n") })

	// Down returns to buttons ("Scan 2 folders"); Select starts save + scan.
	focusFolderButtons(t, r)
	if d := r.Destination(); d.Set() {
		t.Fatalf("Scan 2 folders button should clear destination for local handling, got %+v", d)
	}
	if !r.Input("select") {
		t.Fatal("expected select on Scan 2 folders to start scan")
	}

	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "42 files checked") })
	scanText := frameText(f)
	if strings.Contains(scanText, "%") {
		t.Fatalf("scanning view must not show percentages:\n%s", scanText)
	}
	for _, want := range []string{"Scanning\n", "42 files checked\n", "Waiting\n", "Skipped\n"} {
		if !strings.Contains(scanText, want) {
			t.Fatalf("scanning view missing %q:\n%s", want, scanText)
		}
	}
	// Saved roots preserved the pre-existing snes root and added spectrum + c64.
	if len(svc.savedRoots) != 1 || len(svc.savedRoots[0]) != 3 {
		t.Fatalf("savedRoots = %+v, want 3 roots preserving snes", svc.savedRoots)
	}

	// Mark scan completed with unrecognised files and advance simulated time so update(dt) polls.
	svc.mu.Lock()
	svc.scan = hostclient.LibraryScanStatus{
		Generation: 1,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "spectrum", State: "done", Checked: 54, Games: 18, Unrecognised: 12},
			{System: "c64", State: "done", Checked: 1, Games: 1, Unrecognised: 0},
		},
	}
	svc.mu.Unlock()

	now := time.Now().Add(time.Minute)
	var resultsFrame Frame
	for i := 0; i < 20; i++ {
		now = now.Add(300 * time.Millisecond)
		resultsFrame = r.Step(now)
		if strings.Contains(frameText(resultsFrame), "SCAN RESULTS") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	resText := frameText(resultsFrame)
	for _, want := range []string{"SCAN RESULTS\n", "18 games\n", "1 game\n", "12 files not recognised\n", "Change a folder\n", "Scan again\n"} {
		if !strings.Contains(resText, want) {
			t.Fatalf("results view missing %q:\n%s", want, resText)
		}
	}
	if d := r.Destination(); d.Kind != KindAction || d.LauncherAction != "setup_continue" {
		t.Fatalf("results default focus = %+v, want setup_continue", d)
	}

	// Resuming after returning from Settings › Games folders reloads state.
	svc.mu.Lock()
	svc.settings.Libraries = append(svc.settings.Libraries, hostclient.LibraryRoot{ID: "zx81-1", System: "zx81", Root: "/usb/ZX81"})
	svc.mu.Unlock()
	r.Resume()
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "/usb/ZX81\n") })
	if !strings.Contains(frameText(f), "/usb/ZX81\n") {
		t.Fatalf("on_resume did not reload configured root:\n%s", frameText(f))
	}
}

func TestSetupFoldersOfflineAndFailedScanSurfaceError(t *testing.T) {
	svc := &fakeFolderServices{
		settings: hostclient.LibrarySettings{
			Libraries: []hostclient.LibraryRoot{
				{ID: "zx81-usb", System: "zx81", Root: "/usb/ZX81"},
			},
		},
		startScan: &hostclient.LibraryScanStatus{
			Generation: 3,
			Running:    false,
			Error:      "USB share disconnected",
			Roots: []hostclient.LibraryScanRoot{
				{System: "zx81", State: "offline", Offline: true, Reason: "root unavailable"},
			},
		},
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: svc,
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 1 folder\n") })
	if !r.Input("select") {
		t.Fatal("expected select on Scan 1 folder")
	}
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Offline\n") })
	text := frameText(f)
	for _, want := range []string{"SCAN RESULTS\n", "USB share disconnected\n", "Offline\n", "root unavailable\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("failed scan view missing %q:\n%s", want, text)
		}
	}
}

func TestSetupFoldersPreservesConfiguredRootsWhenSkipping(t *testing.T) {
	svc := &fakeFolderServices{
		settings: hostclient.LibrarySettings{
			Libraries: []hostclient.LibraryRoot{
				{ID: "zx81-1", System: "zx81", Root: "/usb/ZX81"},
			},
		},
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB / games/Spectrum", Path: "/usb/Spectrum", GameCount: 9},
			{System: "c64", Label: "USB / games/C64", Path: "/usb/C64", GameCount: 4},
		},
		startScan: &hostclient.LibraryScanStatus{
			Generation: 2,
			Running:    false,
			Roots: []hostclient.LibraryScanRoot{
				{System: "zx81", State: "done", Checked: 3, Games: 2},
			},
		},
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: svc,
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 3 folders\n") })
	// Pressing X on the already-configured ZX81 row must leave it untouched.
	focusFolderRow(t, r, "zx81")
	if r.Input("sort") {
		t.Fatal("sort (X) on already-configured family should not skip/delete it")
	}
	// Skip the unconfigured Spectrum suggestion (leaving zx81 + c64).
	focusFolderButtons(t, r)
	focusFolderRow(t, r, "spectrum")
	if !r.Input("sort") {
		t.Fatal("expected sort (X) to skip Spectrum suggestion")
	}
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 2 folders\n") })
	focusFolderButtons(t, r)
	if !r.Input("select") {
		t.Fatal("expected select on Scan 2 folders")
	}
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "SCAN RESULTS\n") })
	if len(svc.savedRoots) != 1 || len(svc.savedRoots[0]) != 2 || svc.savedRoots[0][0].Root != "/usb/ZX81" || svc.savedRoots[0][1].Root != "/usb/C64" {
		t.Fatalf("savedRoots = %+v, want configured /usb/ZX81 preserved alongside /usb/C64", svc.savedRoots)
	}
}

func TestSetupFoldersClearsSkipOnConfigureAndConsumesPatchScan(t *testing.T) {
	svc := &fakeFolderServices{
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB / Spectrum", Path: "/usb/Spectrum", GameCount: 7},
		},
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: svc,
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 1 folder\n") })
	// Focus the Spectrum row and skip it with X.
	focusFolderRow(t, r, "spectrum")
	if !r.Input("sort") {
		t.Fatal("expected sort (X) to skip Spectrum")
	}
	stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "Skipped: add a folder any time in Settings\n")
	})

	// Simulated Games folders pick + resume: configured root arrives and clears the skip.
	svc.mu.Lock()
	svc.settings.Libraries = []hostclient.LibraryRoot{
		{ID: "spec-1", System: "spectrum", Root: "/usb/CustomSpectrum"},
	}
	svc.mu.Unlock()
	r.Resume()
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "/usb/CustomSpectrum\n") })
	if strings.Contains(frameText(f), "Skipped: add a folder any time in Settings") {
		t.Fatalf("skip flag remained after configuring family:\n%s", frameText(f))
	}
	_ = f

	// Now add another suggestion and scan when SaveLibraryRoots itself bumped scan generation.
	svc.mu.Lock()
	svc.suggestions = []hostclient.LibraryFolderSuggestion{
		{System: "c64", Label: "USB / C64", Path: "/usb/C64", GameCount: 4},
	}
	svc.saveScan = &hostclient.LibraryScanStatus{
		Generation: 5,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "spectrum", State: "done", Games: 7},
			{System: "c64", State: "done", Games: 4},
		},
	}
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 2 folders\n") })
	focusFolderButtons(t, r)
	if !r.Input("select") {
		t.Fatal("expected select on Scan 2 folders")
	}
	res := stepUntil(t, r, func(f Frame) bool {
		text := frameText(f)
		return strings.Contains(text, "SCAN RESULTS\n") && strings.Contains(text, "4 games\n")
	})
	if !strings.Contains(frameText(res), "7 games\n") {
		t.Fatalf("missing spectrum count:\n%s", frameText(res))
	}
	if svc.startCalls != 0 {
		t.Fatalf("startCalls = %d, want 0 when save_folders already produced newer scan generation", svc.startCalls)
	}
}

func TestSetupFoldersOnResumeShowsNewlyCompletedScanResults(t *testing.T) {
	svc := &fakeFolderServices{
		settings: hostclient.LibrarySettings{
			Libraries: []hostclient.LibraryRoot{
				{ID: "zx81-1", System: "zx81", Root: "/usb/ZX81"},
			},
		},
		scan: hostclient.LibraryScanStatus{Generation: 1, Running: false},
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: svc,
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "/usb/ZX81\n") })

	// Returning from Settings › Games folders where PATCH already scanned a new root
	// bumps generation and completes synchronously; on_resume must show results directly.
	svc.mu.Lock()
	svc.settings.Libraries = append(svc.settings.Libraries,
		hostclient.LibraryRoot{ID: "spec-1", System: "spectrum", Root: "/usb/Spectrum"},
	)
	svc.scan = hostclient.LibraryScanStatus{
		Generation: 2,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "zx81", State: "done", Checked: 2, Games: 2},
			{System: "spectrum", State: "done", Checked: 12, Games: 11, Unrecognised: 1},
		},
	}
	svc.mu.Unlock()
	r.Resume()
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "SCAN RESULTS\n") })
	text := frameText(f)
	for _, want := range []string{"11 games\n", "1 file not recognised\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("on_resume results missing %q:\n%s", want, text)
		}
	}
	if d := r.Destination(); d.Kind != KindAction || d.LauncherAction != "setup_continue" {
		t.Fatalf("on_resume results focus = %+v, want setup_continue", d)
	}
}

type saveThenFailFolderServices struct {
	*fakeFolderServices
}

func (s *saveThenFailFolderServices) SaveLibraryRoots(_ context.Context, roots []hostclient.LibraryRoot) (hostclient.LibrarySettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := append([]hostclient.LibraryRoot(nil), roots...)
	s.savedRoots = append(s.savedRoots, cp)
	s.settings.Libraries = cp
	if s.saveScan != nil {
		s.scan = *s.saveScan
	}
	return hostclient.LibrarySettings{}, s.saveErr
}

func TestSetupFoldersSaveErrorRefetchesPersistedRoots(t *testing.T) {
	base := &fakeFolderServices{
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB drive / games/Spectrum", Path: "/media/fat/games/Spectrum", GameCount: 12},
		},
		saveErr: errors.New("usb drive offline"),
		saveScan: &hostclient.LibraryScanStatus{
			Generation: 1,
			Running:    false,
			Error:      "usb drive offline",
			Roots: []hostclient.LibraryScanRoot{
				{System: "spectrum", State: "offline", Offline: true, Reason: "usb drive offline"},
			},
		},
	}
	svc := &saveThenFailFolderServices{fakeFolderServices: base}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: svc,
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	stepUntil(t, r, func(f Frame) bool {
		text := frameText(f)
		return strings.Contains(text, "Suggested") && strings.Contains(text, "Scan 1 folder\n")
	})

	if !r.Input("select") {
		t.Fatal("expected select on Scan 1 folder")
	}

	f := stepUntil(t, r, func(f Frame) bool {
		text := frameText(f)
		return strings.Contains(text, "usb drive offline") &&
			strings.Contains(text, "/media/fat/games/Spectrum") &&
			!strings.Contains(text, "Suggested")
	})
	_ = f
}

func TestSetupFoldersOnResumeAcceptsRestartedHostLowerGeneration(t *testing.T) {
	svc := &fakeFolderServices{
		settings: hostclient.LibrarySettings{
			Libraries: []hostclient.LibraryRoot{
				{ID: "zx81-1", System: "zx81", Root: "/usb/ZX81"},
			},
		},
		scan: hostclient.LibraryScanStatus{
			Generation:  5,
			Running:     false,
			StartedAt:   "2026-12-03T10:00:00Z",
			CompletedAt: "2026-12-03T10:00:01Z",
		},
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: svc,
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "/usb/ZX81\n") })

	// Host restarts while parked behind Games folders, resetting scan generation to 1.
	svc.mu.Lock()
	svc.settings.Libraries = append(svc.settings.Libraries,
		hostclient.LibraryRoot{ID: "spec-1", System: "spectrum", Root: "/usb/Spectrum"},
	)
	svc.scan = hostclient.LibraryScanStatus{
		Generation:  1,
		Running:     false,
		StartedAt:   "2026-12-03T10:05:00Z",
		CompletedAt: "2026-12-03T10:05:01Z",
		Roots: []hostclient.LibraryScanRoot{
			{System: "spectrum", State: "done", Checked: 14, Games: 14},
		},
	}
	svc.mu.Unlock()
	r.Resume()

	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "SCAN RESULTS\n") })
	if !strings.Contains(frameText(f), "14 games\n") {
		t.Fatalf("on_resume results missing restarted host count:\n%s", frameText(f))
	}
	if d := r.Destination(); d.Kind != KindAction || d.LauncherAction != "setup_continue" {
		t.Fatalf("on_resume results focus = %+v, want setup_continue", d)
	}
}

type blockingSaveFolderServices struct {
	*fakeFolderServices
	saveEntered chan struct{}
	releaseSave chan struct{}
}

func (b *blockingSaveFolderServices) SaveLibraryRoots(ctx context.Context, roots []hostclient.LibraryRoot) (hostclient.LibrarySettings, error) {
	b.mu.Lock()
	b.scan = hostclient.LibraryScanStatus{
		Generation: 1,
		Running:    true,
		Roots: []hostclient.LibraryScanRoot{
			{System: "spectrum", State: "scanning", Checked: 37},
		},
	}
	b.mu.Unlock()
	close(b.saveEntered)
	<-b.releaseSave
	return b.fakeFolderServices.SaveLibraryRoots(ctx, roots)
}

func TestSetupFoldersShowsScanningProgressWhileSaveFoldersRuns(t *testing.T) {
	base := &fakeFolderServices{
		suggestions: []hostclient.LibraryFolderSuggestion{
			{System: "spectrum", Label: "USB / Spectrum", Path: "/usb/Spectrum", GameCount: 16},
		},
		scan: hostclient.LibraryScanStatus{Generation: 0, Running: false},
	}
	svc := &blockingSaveFolderServices{
		fakeFolderServices: base,
		saveEntered:        make(chan struct{}),
		releaseSave:        make(chan struct{}),
	}
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Services: svc,
		Setup:    Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 1 folder\n") })
	if !r.Input("select") {
		t.Fatal("expected select on Scan 1 folder")
	}
	<-svc.saveEntered

	// While save_folders is still blocked in flight, room must already show scanning progress.
	stepUntil(t, r, func(f Frame) bool {
		text := frameText(f)
		return strings.Contains(text, "Scanning…") && strings.Contains(text, "37 files checked\n")
	})

	base.mu.Lock()
	base.scan = hostclient.LibraryScanStatus{
		Generation: 1,
		Running:    false,
		Roots: []hostclient.LibraryScanRoot{
			{System: "spectrum", State: "done", Checked: 40, Games: 16},
		},
	}
	base.mu.Unlock()
	close(svc.releaseSave)

	res := stepUntil(t, r, func(f Frame) bool {
		text := frameText(f)
		return strings.Contains(text, "SCAN RESULTS\n") && strings.Contains(text, "16 games\n")
	})
	_ = res
}

// More systems than fit stay reachable on the results: Up and Down scroll
// the list once there is no row focus.
func TestSetupFoldersResultsScroll(t *testing.T) {
	ids := []string{"a2600", "gb", "gba", "gg", "nes", "pce", "sms", "snes"}
	svc := &fakeFolderServices{}
	done := hostclient.LibraryScanStatus{Generation: 1}
	for i, id := range ids {
		svc.settings.Libraries = append(svc.settings.Libraries, hostclient.LibraryRoot{ID: id, System: id, Root: "/games/" + id})
		done.Roots = append(done.Roots, hostclient.LibraryScanRoot{System: id, State: "done", Checked: i + 1, Games: i + 1})
	}
	svc.startScan = &done
	r := newRoom(t, examplePack(t, "example.setup-folders"), Options{
		Width: 1024, Height: 600,
		Services: svc,
		// No presentations: the rows are the systems the host has folders for.
		CorePresentations: func() []corecatalog.CoreV2 { return nil },
		Setup:             Setup{Step: 5, Steps: 6, ID: "folders"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 8 folders") })
	focusFolderButtons(t, r)
	if !r.Input("select") {
		t.Fatal("Scan 8 folders did not start a scan")
	}
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "SCAN RESULTS") })
	if strings.Contains(frameText(f), "SNES\n") || !strings.Contains(frameText(f), "more ▼") {
		t.Fatalf("results should start at the top with more below:\n%s", frameText(f))
	}
	for i := 0; i < len(ids); i++ {
		if !r.Input("down") {
			t.Fatal("down not handled on the results")
		}
	}
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "SNES\n") })
	if strings.Contains(frameText(f), "more ▼") {
		t.Fatalf("scrolled to the end but still shows more below:\n%s", frameText(f))
	}
	if d := r.Destination(); d.LauncherAction != "setup_continue" {
		t.Fatalf("scrolling moved the button focus: %+v", d)
	}
}

// A setup screen that has not changed keeps the frame already presented. A
// DE25 retired the Controls screen for missing the frame budget on every
// redraw of the same picture.
func TestSetupScreensReuseAnUnchangedFrame(t *testing.T) {
	for _, id := range []string{"controllers", "network", "update", "start", "folders", "ready"} {
		t.Run(id, func(t *testing.T) {
			opts := Options{Setup: Setup{Step: 1, Steps: 6, ID: id}, ReducedMotion: true, KitName: func() string { return "J8G" }}
			r := newRoom(t, examplePack(t, "example.setup-"+id), opts)
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			r.work = &workMeter{}
			draw := func() (Frame, callWork) {
				t.Helper()
				f := r.Step(time.Now())
				if err := r.Err(); err != nil {
					t.Fatal(err)
				}
				return f, r.work.calls[len(r.work.calls)-1]
			}
			first, _ := draw()
			settled, call := draw()
			for i := 0; i < 2 && &settled.Ops[0] != &first.Ops[0]; i++ {
				// A page that lays itself out from its first draw may draw
				// once more.
				first = settled
				settled, call = draw()
			}
			if call.kind != "draw" || call.instructions > 2000 || &settled.Ops[0] != &first.Ops[0] {
				t.Fatalf("unchanged %s screen drew again (%d instructions)", id, call.instructions)
			}
			r.Input("right")
			if moved, _ := draw(); reflect.DeepEqual(moved.Ops, first.Ops) {
				t.Fatalf("%s screen kept its frame after focus moved", id)
			}
			if id != "controllers" {
				return
			}
			r.SetPads(1, []Pad{xboxPad(1)})
			if found, _ := draw(); !strings.Contains(frameText(found), "PLAYER 1 IS READY") {
				t.Fatal("a new pad did not redraw the Controls screen")
			}
			pad := xboxPad(1)
			pad.Pressed = []string{"south"}
			r.SetPads(2, []Pad{pad})
			if pressed, _ := draw(); !strings.Contains(frameText(pressed), "Ⓐ pressed") {
				t.Fatal("a press did not redraw the Controls screen")
			}
			if _, call := draw(); call.instructions > 2000 {
				t.Fatalf("held press drew again (%d instructions)", call.instructions)
			}
		})
	}
}

// A kit with no machines has nothing to count, which is not an unreachable
// library.
func TestReadyWithNoMachinesIsNotUnreachable(t *testing.T) {
	r := newRoom(t, examplePack(t, "example.setup-ready"), Options{Services: &homeServices{}, ReleaseOnly: true, Released: testReleased, Setup: Setup{Step: 6, Steps: 6, ID: "ready"}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "GAMES FOUND") && !strings.Contains(frameText(f), "…") })
	text := frameText(f)
	if strings.Contains(text, "Library not reachable") || !strings.Contains(text, "Add systems from Get More\n") {
		t.Fatalf("Ready with no machines:\n%s", text)
	}
}

// A computer whose tape the kit cannot write on its own (the DE25 ZX81)
// starts through the host, so with the host answering Ready counts it as
// ready to start; without the host it stays blocked.
func TestReadyCountsComputersTheHostDelivers(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"host answers", nil, "1\nREADY TO START\n"},
		{"host down", errors.New("host unreachable"), "0\nREADY TO START\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &homeServices{hardwareErr: tc.err}
			local := &fakeLocalCores{cores: []localcores.Core{{
				PackageID: coreZXID, CoreID: "fes.zx81", Name: "ZX81", ABI: "fes.computer", Needs: "unsupported", Block: "Needs host media delivery",
			}}}
			r := newRoom(t, examplePack(t, "example.setup-ready"), Options{
				Services: svc, Local: local, ReleaseOnly: true, Released: testReleased,
				Setup: Setup{Step: 6, Steps: 6, ID: "ready"},
			})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "READY TO START\n") && !strings.Contains(frameText(f), "…\nREADY TO START") })
			if !strings.Contains(frameText(f), tc.want) {
				t.Fatalf("want %q in:\n%s", tc.want, frameText(f))
			}
		})
	}
}
