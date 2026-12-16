package rooms

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func TestWelcomePublishesContinueAndSkip(t *testing.T) {
	r := newRoom(t, examplePack(t, "example.welcome"), Options{Setup: Setup{Step: 1, Steps: 2}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "WELCOME TO FES") })
	text := frameText(f)
	for _, want := range []string{"STEP 1 OF 2\n", "ON THIS KIT\n", "Next: your controller"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Welcome is missing %q:\n%s", want, text)
		}
	}
	if d := r.Destination(); d.Kind != KindAction || d.LauncherAction != "setup_continue" {
		t.Fatalf("Welcome opens on %+v", d)
	}
	r.Input("right")
	if d := r.Destination(); d.LauncherAction != "setup_skip" {
		t.Fatalf("right %+v", d)
	}
	f = stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Skip goes straight to Home.") })
	r.Input("left")
	if d := r.Destination(); d.LauncherAction != "setup_continue" {
		t.Fatalf("left %+v", d)
	}
}

func TestWelcomeOutsideSetupHasNoTracker(t *testing.T) {
	r := newRoom(t, examplePack(t, "example.welcome"), Options{})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "WELCOME TO FES") })
	if strings.Contains(frameText(f), "Step ") {
		t.Fatalf("tracker drawn outside setup:\n%s", frameText(f))
	}
}

// Welcome lists what is on this kit: machines per class, how many need
// firmware, and each machine by maker, but not machines the kit lacks.
func TestWelcomeListsWhatIsOnTheKit(t *testing.T) {
	svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{
		machineEntry("zx81", "fes.zx81", ""), machineEntry("c64", "fes.c64", "rom"),
	}}}
	svc.computers = []hostclient.ShelfComputer{computerEntry("zx81", "fes.zx81", "")}
	r := newRoom(t, examplePack(t, "example.welcome"), Options{Services: svc, Local: &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.c64", Needs: "firmware"}}}, ReleaseOnly: true, Released: testReleased, Setup: Setup{Step: 1, Steps: 4}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "Computers\n") && !strings.Contains(frameText(f), "Checking")
	})
	text := frameText(f)
	for _, want := range []string{"1 WELCOME\n", "ON THIS KIT\n", "Computers\n", "1 needs your firmware files.", "Firmware\n", "Ready\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Welcome is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "PC 386") {
		t.Fatalf("Welcome lists a machine the kit does not have:\n%s", text)
	}
}

// Keep cold draw, focus changes and a settled tick separate. A kit can
// spend most of its first callback waiting for storage, so bound the work
// here and use the frame trace for wall time on the actual device.
func TestWelcomeDrawWork(t *testing.T) {
	pack := examplePack(t, "example.welcome")
	opts := Options{Setup: Setup{Step: 1, Steps: 4}, KitName: func() string { return "CBL" }}
	r := newRoom(t, pack, opts)
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	r.work = &workMeter{}
	draw := func(maxMeasures int, maxInstructions uint64) Frame {
		t.Helper()
		before := r.measures
		f := r.Step(time.Now())
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		call := r.work.calls[len(r.work.calls)-1]
		n := r.measures - before
		t.Logf("Welcome draw: %d measurements, %d instructions, %d ops, %v", n, call.instructions, call.ops, r.LastStep().Draw)
		if call.kind != "draw" || n > maxMeasures || call.instructions > maxInstructions {
			t.Fatalf("draw exceeded %d measurements or %d instructions", maxMeasures, maxInstructions)
		}
		return f
	}
	// The cold frame measures only the families' marks: Load wrapped the
	// copy and measured the tabs and buttons. With no catalog icons stored,
	// every family draws its mark.
	cold := draw(12, 10000)
	if countKinds(cold)[OpImage] != 0 || len(cold.Hits) != 2 {
		t.Fatal("first frame needs the families' marks and both buttons")
	}
	// Readiness lands after the first frame; once it has, the kit is
	// settled and an unchanged draw reuses the frame.
	stepUntil(t, r, func(f Frame) bool { return !strings.Contains(frameText(f), "Checking") })
	first := draw(10, 10000)
	// A settled tick only asks each visible catalog icon whether a newer
	// one arrived (at most one wall of tiles).
	if settled := draw(0, 100); &settled.Ops[0] != &first.Ops[0] {
		t.Fatal("unchanged Welcome did not reuse its frame")
	}
	// A focus change copies the chrome, introduction and wall runs.
	r.Input("right")
	if !strings.Contains(frameText(draw(0, 2200)), "Skip goes straight to Home.") {
		t.Fatal("Skip hint did not follow focus")
	}
	r.Input("left")
	if !reflect.DeepEqual(first, draw(0, 2200)) {
		t.Fatal("returning focus changed the Continue frame")
	}
	r.Resize(800, 480)
	compact := draw(10, 10000)
	opts.Width, opts.Height = 800, 480
	fresh := newRoom(t, pack, opts)
	if err := fresh.Load(); err != nil {
		t.Fatal(err)
	}
	settledFresh := stepUntil(t, fresh, func(f Frame) bool { return !strings.Contains(frameText(f), "Checking") })
	if frameText(compact) != frameText(settledFresh) {
		t.Fatalf("resized Welcome differs from a fresh compact layout:\n%s\n---\n%s", frameText(compact), frameText(settledFresh))
	}
}

func TestReadyListsFamiliesAndPublishesFinishAndBack(t *testing.T) {
	svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{
		machineEntry("zx81", "fes.zx81", ""), titleEntry("zx81-a", "fes.zx81"),
		machineEntry("c64", "fes.c64", "rom"),
	}}}
	svc.computers = []hostclient.ShelfComputer{computerEntry("zx81", "fes.zx81", "")}
	r := newRoom(t, examplePack(t, "example.setup-ready"), Options{Services: svc, Local: &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.c64", Needs: "firmware"}}}, ReleaseOnly: true, Released: testReleased, Setup: Setup{Step: 2, Steps: 2, Skipped: []string{"folders"}}})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "1 game\n") })
	text := frameText(f)
	for _, want := range []string{"YOU CAN PLAY NOW\n", "STEP 2 OF 2\n", "No games yet  ·  needs your firmware files\n", "READY TO START\n", "NEED FIRMWARE\n", "Change any of this later in Settings.\n"} {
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
		Setup: Setup{Step: 2, Steps: 2},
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
	r := newRoom(t, examplePack(t, "example.setup-controllers"), Options{Setup: Setup{Step: 2, Steps: 3}})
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
	for _, want := range []string{"STEP 2 OF 3\n", "Listening on USB and Bluetooth…\n", "Continue with keyboard\n", "pairing button until the light flashes"} {
		if !strings.Contains(text, want) {
			t.Fatalf("waiting step is missing %q:\n%s", want, text)
		}
	}
	if d := r.Destination(); d.Kind != KindAction || d.LauncherAction != "setup_continue" {
		t.Fatalf("waiting step opens on %+v", d)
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
	if d := r.Destination(); d.LauncherAction != "controllers" {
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
		Setup:    Setup{Step: 3, Steps: 4},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "WHERE ARE YOUR GAMES?") })
	text := frameText(f)
	if !strings.Contains(text, "3 GAMES\n") || !strings.Contains(text, "Continue\n") {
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
		Setup:    Setup{Step: 3, Steps: 4},
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)

	f := stepUntil(t, r, func(f Frame) bool { return strings.Contains(frameText(f), "Scan 2 folders") })
	text := frameText(f)
	for _, want := range []string{
		"3 GAMES\n",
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
		Setup:    Setup{Step: 3, Steps: 4},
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
		Setup:    Setup{Step: 3, Steps: 4},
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
		Setup:    Setup{Step: 3, Steps: 4},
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
		Setup:    Setup{Step: 3, Steps: 4},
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
		Setup:    Setup{Step: 3, Steps: 4},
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
		Setup:    Setup{Step: 3, Steps: 4},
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
		Setup:    Setup{Step: 3, Steps: 4},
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
		Setup:             Setup{Step: 3, Steps: 4},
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
