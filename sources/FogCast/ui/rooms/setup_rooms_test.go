package rooms

import (
	"context"
	"errors"
	"fmt"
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
	wantText(t, f, "1 CONTROLS\n", "2 NETWORK\n", "3 UPDATE\n", "4 GAMES\n", "5 SYSTEMS\n", "6 READY\n")
}

// On a screen too narrow for every tab's name the open step keeps its name
// and the others show their number: the Ready page reads 6 READY, not 6.
func TestSetupHeaderNamesTheOpenTabOnANarrowScreen(t *testing.T) {
	for _, th := range []theme.Theme{theme.Default(), theme.Paper(), theme.Arcade(), theme.Night(), theme.Retro()} {
		for _, size := range [][2]int{{640, 480}, {720, 576}, {768, 432}, {800, 600}, {1024, 768}, {1280, 720}, {1280, 1024}, {1920, 1080}} {
			r := newRoom(t, examplePack(t, "example.setup-ready"), Options{Width: size[0], Height: size[1], Theme: th,
				Setup: Setup{Step: 6, Steps: 6, ID: "ready"}})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "READY TO PLAY") || strings.Contains(frameText(f), "PLAY NOW") })
			if !strings.Contains(frameText(f), "6 READY\n") {
				t.Errorf("%s at %dx%d: the open tab has no name:\n%s", th.Name, size[0], size[1], frameText(f))
			}
		}
	}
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
	wantText(t, f, "4 GAMES\n", "GET ME PLAYING", "SET UP MYSELF")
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
	for _, want := range []string{"YOU CAN PLAY NOW\n", "6 READY\n", "No games yet  ·  needs your firmware files\n", "READY TO START\n", "NEED FIRMWARE\n", "Change any of this later in Settings.\n"} {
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

// Firmware in a system's BIOS folder counts: the host starts the machine
// with the first file there of its package's firmware size, so Ready does
// not ask for it. Another size, or another system's folder, still asks.
func TestReadyCountsFirmwareInTheBIOSFolder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sizes map[string][]int64
		asks  bool
	}{
		{"file of its size in c64/BIOS", map[string][]int64{"c64": {20480}}, false},
		{"another size only", map[string][]int64{"c64": {512}}, true},
		{"another system's folder", map[string][]int64{"zx81": {20480}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &homeServices{biosSizes: tc.sizes}
			local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.c64", Needs: "firmware", FirmwareSize: 20480}}}
			r := newRoom(t, examplePack(t, "example.setup-ready"), Options{
				Services: svc, Local: local, ReleaseOnly: true, Released: testReleased,
				Setup: Setup{Step: 6, Steps: 6, ID: "ready"},
			})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			f := stepUntil(t, r, func(f Frame) bool {
				text := frameText(f)
				return strings.Contains(text, "of 1 on this FES\n") && !strings.Contains(text, "Checking")
			})
			if got := strings.Contains(frameText(f), "needs your firmware files"); got != tc.asks {
				t.Fatalf("firmware ask = %v, want %v:\n%s", got, tc.asks, frameText(f))
			}
		})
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
		text := frameText(f)
		return strings.Contains(text, "Game Boy  3 games\n") && strings.Contains(text, "Pocket  3 games\n") && !strings.Contains(text, "Counting…")
	})
	if text := frameText(f); !strings.Contains(text, "3\nGAMES FOUND\n") {
		t.Fatalf("Ready's total:\n%s", text)
	}
}

// Games of a system no installed machine plays are in the total, so the page
// lists them with how to play them rather than leaving the count unexplained.
func TestReadyNamesGamesNoMachineHerePlays(t *testing.T) {
	local := &fakeLocalCores{cores: []localcores.Core{gameBoyCore}}
	home := &homeServices{}
	home.platforms = []hostclient.Platform{{ID: "gb", Label: "Game Boy", GameCount: 3}, {ID: "zx81", Label: "ZX81", GameCount: 1}, {ID: "fpga", Label: "FPGA cores", GameCount: 2}}
	r := newRoom(t, examplePack(t, "example.setup-ready"), Options{
		Services: readyTotalServices{homeServices: home, total: 4}, Local: local, CorePresentations: gameBoyPresentations,
		Setup: Setup{Step: 6, Steps: 6, ID: "ready"},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "in Get More\n") })
	text := frameText(f)
	if !strings.Contains(text, "ZX81  1 game  ·  install its core in Get More\n") || strings.Contains(text, "Game Boy  3 games  ·") || strings.Contains(text, "FPGA cores") {
		t.Fatalf("Ready's games by machine:\n%s", text)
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
			// The games step opens on its button row; Up moves onto a card.
			move := "right"
			if id == "folders" {
				move = "up"
			}
			r.Input(move)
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

// The bottom bar names what Enter does: the button the focus is on, not
// always the first one.
func TestSetupControllersBarFollowsTheFocusedButton(t *testing.T) {
	r := setupControllersRoom(t)
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Enter Continue with keyboard") })
	for i := 0; i < 3 && r.Destination().LauncherAction != "setup_skip"; i++ {
		r.Input("down")
		stepUntil(t, r, func(Frame) bool { return true })
	}
	if d := r.Destination(); d.LauncherAction != "setup_skip" {
		t.Fatalf("focus never reached Skip setup: %+v", d)
	}
	text := frameText(stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Enter Skip setup") }))
	if strings.Contains(text, "Enter Continue with keyboard") {
		t.Fatalf("the bar still offers Continue with keyboard:\n%s", text)
	}
}

// readScanServices is a host that reads its games folders: the library's
// total and the scan move while the page is open.
type readScanServices struct {
	fakeFolderServices
	total int
}

func (s *readScanServices) QueryWindow(_ context.Context, q GameWindowQuery) (GameWindowPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.Query.CoreEntryKind == "machine" {
		return GameWindowPage{}, nil
	}
	return GameWindowPage{Total: s.total}, nil
}

func (s *readScanServices) set(total int, scan hostclient.LibraryScanStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.total, s.scan = total, scan
}

// Setup can reach its last page while FES still lists and reads the games
// folder. "0 games found" would read as a failure, so the page says that FES
// still looks, with counts that rise, and gives the final count at the end.
func TestReadySaysFESStillLooksForGames(t *testing.T) {
	const still = "FES is still looking for games."
	nes := func(state string, checked, games int) []hostclient.LibraryScanRoot {
		return []hostclient.LibraryScanRoot{{RootID: "a", System: "nes", State: state, Checked: checked, Games: games}}
	}
	for _, size := range [][2]int{{640, 480}, {1280, 720}} {
		svc := &readScanServices{}
		svc.set(0, hostclient.LibraryScanStatus{Listing: true})
		r := newRoom(t, examplePack(t, "example.setup-ready"), Options{Width: size[0], Height: size[1], Services: svc,
			Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore}}, CorePresentations: gameBoyPresentations,
			Setup: Setup{Step: 6, Steps: 6, ID: "ready"}})
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Close)
		see := func(want ...string) string {
			t.Helper()
			f := stepUntil(t, r, func(f Frame) bool {
				for _, w := range want {
					if !strings.Contains(frameText(f), w) {
						return false
					}
				}
				return true
			})
			return frameText(f)
		}
		if text := see(still, "LOOKING FOR GAMES\n", "Still looking\n"); strings.Contains(text, "GAMES FOUND") {
			t.Fatalf("a count is shown before anything was read:\n%s", text)
		}
		svc.set(0, hostclient.LibraryScanStatus{Listing: true, ListingFiles: 27104})
		see(still, "LOOKING FOR GAMES\n", "27,104 files so far\n")
		svc.set(0, hostclient.LibraryScanStatus{Generation: 1, Running: true, Roots: nes("scanning", 500, 12)})
		// The files are listed first and read after that: the count stays.
		see(still, "12\nGAMES SO FAR\n", "27,104 files so far\n")
		svc.set(40, hostclient.LibraryScanStatus{Generation: 1, Running: true, Roots: nes("scanning", 900, 40)})
		see(still, "40\nGAMES SO FAR\n", "27,104 files so far\n")
		svc.set(55, hostclient.LibraryScanStatus{Generation: 1, Roots: nes("done", 1000, 55)})
		if text := see("55\nGAMES FOUND\n", "in your library\n"); strings.Contains(text, still) || strings.Contains(text, "so far") {
			t.Fatalf("the finished page still says FES looks:\n%s", text)
		}
	}
}

// slowCountServices is a host on a busy board: a count of the library takes
// a while, and the first ones after the scan run out of time.
type slowCountServices struct {
	readScanServices
	delay            time.Duration
	failures         int
	running, most, n int
}

func (s *slowCountServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	if !q.ByGame {
		return s.readScanServices.QueryWindow(ctx, q)
	}
	s.mu.Lock()
	s.running, s.n = s.running+1, s.n+1
	s.most = max(s.most, s.running)
	fail := !s.scan.Running && s.failures > 0
	if fail {
		s.failures--
	}
	s.mu.Unlock()
	time.Sleep(s.delay)
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
	if fail {
		return GameWindowPage{}, context.DeadlineExceeded
	}
	return s.readScanServices.QueryWindow(ctx, q)
}

func (s *slowCountServices) counts() (n, most int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n, s.most
}

// A count of 19,557 games took longer than the page waited before asking
// again: none ever ended, they slowed the scan down, and the page closed with
// "0 GAMES FOUND".
func TestReadyWaitsForASlowCount(t *testing.T) {
	roots := func(state string, checked, games int) []hostclient.LibraryScanRoot {
		return []hostclient.LibraryScanRoot{{RootID: "a", System: "nes", State: state, Checked: checked, Games: games}}
	}
	svc := &slowCountServices{delay: 300 * time.Millisecond, failures: 2}
	svc.set(0, hostclient.LibraryScanStatus{Generation: 1, Running: true, Roots: roots("scanning", 100, 10)})
	r := newRoom(t, examplePack(t, "example.setup-ready"), Options{Services: svc,
		Local: &fakeLocalCores{cores: []localcores.Core{gameBoyCore}}, CorePresentations: gameBoyPresentations,
		Setup: Setup{Step: 6, Steps: 6, ID: "ready"}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	for i := 1; i <= 5; i++ {
		svc.set(0, hostclient.LibraryScanStatus{Generation: 1, Running: true, LibraryRevision: int64(i), Roots: roots("scanning", 100*i, 10*i)})
		stepUntil(t, r, func(f Frame) bool {
			return strings.Contains(frameText(f), fmt.Sprintf("%d\nGAMES SO FAR\n", 10*i))
		})
	}
	if n, _ := svc.counts(); n > 2 {
		t.Fatalf("the library was counted %d times while the scan ran", n)
	}
	svc.set(19557, hostclient.LibraryScanStatus{Generation: 1, LibraryRevision: 9, Roots: roots("done", 27104, 19560)})
	stepUntil(t, r, func(f Frame) bool {
		text := frameText(f)
		if strings.Contains(text, "0\nGAMES FOUND\n") && !strings.Contains(text, "19560\n") {
			t.Fatalf("the page lost the games the scan found:\n%s", text)
		}
		return strings.Contains(text, "19557\nGAMES FOUND\n")
	})
	// A count that was still running when a scan ended is out of date.
	svc.set(19557, hostclient.LibraryScanStatus{Generation: 2, LibraryRevision: 10, Roots: roots("done", 27104, 19560)})
	before, _ := svc.counts()
	stepUntil(t, r, func(Frame) bool { n, _ := svc.counts(); return n > before })
	svc.set(20000, hostclient.LibraryScanStatus{Generation: 2, LibraryRevision: 11, Roots: roots("done", 28000, 20003)})
	stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "20000\nGAMES FOUND\n") })
	if _, most := svc.counts(); most > 1 {
		t.Fatalf("%d counts ran at once", most)
	}
}
