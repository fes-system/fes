package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func loadCoreScreen(t *testing.T, svc Services, gameID, coreID string, opts Options) *Instance {
	t.Helper()
	if _, ok := svc.(HardwareServices); !ok {
		svc = c64ServicesWithEmptyHardware{Services: svc}
	}
	opts.Services, opts.InitialGameID, opts.InitialCoreID = svc, gameID, coreID
	if opts.Width == 0 {
		opts.Width, opts.Height = 1280, 720
	}
	r := newRoom(t, examplePack(t, "example.core"), opts)
	r.SetSessionState("idle")
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	return r
}

// A settled core screen has its games list, which the last paint stage adds.
func coreScreenSettled(f Frame) bool { return frameHas(f, "GAMES FOR THE ") }

func frameHasHit(f Frame, id string) bool {
	for _, h := range f.Hits {
		if h.ID == id {
			return true
		}
	}
	return false
}

func spectrumGames() []hostclient.Game {
	tape := preparedComputer("lunar", "Lunar Courier", "fes.spectrum")
	tape.CoreEntryKind, tape.PackageID = "title", strings.Repeat("a", 64)
	tape.Media = []hostclient.SlotMedia{{Unit: 0, Role: "cassette", MediaID: strings.Repeat("1", 64)}}
	second := preparedComputer("attic", "Attic Rally", "fes.spectrum")
	second.CoreEntryKind, second.PackageID = "title", strings.Repeat("a", 64)
	second.Media = []hostclient.SlotMedia{{Unit: 0, Role: "cassette", MediaID: strings.Repeat("2", 64)}}
	disk := preparedComputer("harbour", "Harbour Mail", "fes.spectrum-plus3")
	disk.CoreEntryKind, disk.PackageID = "title", strings.Repeat("c", 64)
	disk.Media = []hostclient.SlotMedia{{Unit: 1, Role: "disk", MediaID: strings.Repeat("3", 64)}}
	return []hostclient.Game{second, disk, tape}
}

func TestCoreScreenConsoleWithoutDisc(t *testing.T) {
	machine := preparedComputer("console", "Console", "test.console")
	machine.CoreEntryKind = "machine"
	opts := Options{CorePresentations: func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{
			CoreID: machine.CoreID, FamilyID: "console", Label: machine.Title, CoreClass: corecatalog.ClassConsole,
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Console", Model: "Console", Drive: "GD-ROM"},
		}}
	}}
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{machine}}, machine.ID, machine.CoreID, opts)
	text := frameText(stepUntil(t, r, coreScreenSettled))
	if !strings.Contains(text, "Start console") || strings.Contains(text, "Nothing chosen") || strings.Contains(text, "MEDIA") {
		t.Fatalf("unexpected console labels: %s", text)
	}
}

func TestCoreScreenShowsTheComputerItsDrivesAndItsGames(t *testing.T) {
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		games := spectrumGames()
		r := loadCoreScreen(t, &fakeServices{games: games}, "", "fes.spectrum", Options{Width: size[0], Height: size[1]})
		text := frameText(stepUntil(t, r, coreScreenSettled))
		for _, want := range []string{
			"ZX SPECTRUM\n", "48K\n", "128K/+2\n", "+2A/+3\n", "Pentagon\n",
			"ZX Spectrum 48K\n", "FES\n", "Ready\n", "Memory\n", "Pad 1 is Kempston,",
			"GAMES FOR THE 48K\n", "2 in your library\n", "Attic Rally\n", "Lunar Courier\n",
			"A Start this game\n", "Y Menu\n", "LB/RB Model\n", "B Back\n",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("%dx%d core screen is missing %q:\n%s", size[0], size[1], want, text)
			}
		}
		for _, gone := range []string{"Harbour Mail", "Expansions", "Next system", "Next machine", "MEDIA", "IN THE DRIVE NOW", "Nothing chosen"} {
			if strings.Contains(text, gone) {
				t.Fatalf("%dx%d core screen shows %q:\n%s", size[0], size[1], gone, text)
			}
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
	}
}

// fullWindowServices serves the library window over every fixture row, as
// the host does, instead of the 2,000-row fallback.
type fullWindowServices struct{ fakeServices }

func (*fullWindowServices) Hardware(context.Context) (hostclient.HardwareSnapshot, error) {
	return hostclient.HardwareSnapshot{}, nil
}

func (*fullWindowServices) SelectCoreEntryExpansion(context.Context, string, string, string, string) (hostclient.CoreEntryExpansion, error) {
	return hostclient.CoreEntryExpansion{}, nil
}

func (f *fullWindowServices) QueryWindow(ctx context.Context, q GameWindowQuery) (GameWindowPage, error) {
	return fallbackQueryWindow(ctx, &f.fakeServices, q, 1<<20)
}

// A model with more titles than one library read lists every one of them:
// the list reads a window at a time as it scrolls, the count is exact, and
// X jumps by letter.
func TestCoreScreenListsEveryTitleOfALargeLibrary(t *testing.T) {
	games := make([]hostclient.Game, 2500)
	for i := range games {
		// A hundred titles for each letter, A to Y.
		title := fmt.Sprintf("%c Library %04d", 'A'+i/100, i)
		game := preparedComputer(fmt.Sprintf("large-%04d", i), title, "fes.spectrum-plus3")
		game.CoreEntryKind = "title"
		games[i] = game
	}
	r := loadCoreScreen(t, &fullWindowServices{fakeServices{games: games}}, "", "fes.spectrum", Options{})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Set up the 48K") })
	r.Activate("model:fes.spectrum-plus3")
	stepUntil(t, r, func(f Frame) bool {
		return coreScreenSettled(f) && frameHas(f, "2500 in your library") && frameHas(f, "A Library 0000")
	})
	// From the model row to the list.
	r.Input("down")
	for i := 0; i < 2600; i++ {
		r.Input("down")
		r.Step(time.Now())
	}
	text := frameText(stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Y Library 2499") }))
	if strings.Contains(text, "A Library 0000") {
		t.Fatalf("the end of the list still shows its first title:\n%s", text)
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != "large-2499" {
		t.Fatalf("Confirm on the last title: %+v", acts)
	}
	// X jumps a letter at a time, wrapping from Y to A.
	r.Input("sort")
	r.Input("sort")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "B Library 0100") })
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].GameID != "large-0100" {
		t.Fatalf("two letter jumps from Y did not land on B: %+v", acts)
	}
}

// Opening the system view on a game finds it however deep it is in its
// letter: here the A bucket starts in the first window, already read, and
// runs for eight windows.
func TestCoreScreenOpensOnAGameDeepInItsLetter(t *testing.T) {
	var games []hostclient.Game
	add := func(title string) {
		game := preparedComputer(fmt.Sprintf("deep-%04d", len(games)), title, "fes.spectrum-plus3")
		game.CoreEntryKind = "title"
		games = append(games, game)
	}
	for i := 0; i < 20; i++ {
		add(fmt.Sprintf("1 Number %04d", i))
	}
	for i := 0; i < 380; i++ {
		add(fmt.Sprintf("A Title %04d", i))
	}
	for i := 0; i < 50; i++ {
		add(fmt.Sprintf("B Title %04d", i))
	}
	want := games[20+340]
	r := loadCoreScreen(t, &fullWindowServices{fakeServices{games: games}}, want.ID, "fes.spectrum-plus3", Options{})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, want.Title) })
	if frameHas(f, "no longer in your library") {
		t.Fatalf("the asked-for game was reported missing:\n%s", frameText(f))
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].GameID != want.ID {
		t.Fatalf("Confirm after opening on %s: %+v", want.ID, acts)
	}
}

func TestCoreScreenChoosesNTSCGameFromC64Family(t *testing.T) {
	pal := preparedComputer("pal", "PAL disk", "fes.c64")
	ntsc := preparedComputer("ntsc", "NTSC disk", "fes.c64-ntsc")
	pal.CoreEntryKind, ntsc.CoreEntryKind = "title", "title"
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{pal, ntsc}}, "", pal.CoreID, Options{})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "PAL disk") })
	r.Activate("model:fes.c64-ntsc")
	f := stepUntil(t, r, func(f Frame) bool {
		return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE C64 NTSC") && frameHas(f, "NTSC disk")
	})
	if frameHas(f, "PAL disk") {
		t.Fatalf("NTSC game list: %s", frameText(f))
	}
	r.Activate("game:1")
	if actions := r.TakeActions(); len(actions) != 1 || actions[0].Kind != ActionLaunch || actions[0].GameID != ntsc.ID {
		t.Fatalf("selected NTSC title: %+v", actions)
	}
}

func TestCoreScreenChoosesC64CGameFromC64Family(t *testing.T) {
	for _, tc := range []struct{ core, model string }{
		{"fes.c64-pal-n", "C64 PAL-N"},
		{"fes.c64-early-ntsc", "C64 early NTSC"},
		{"fes.c64c", "C64C PAL"},
		{"fes.c64c-ntsc", "C64C NTSC"},
	} {
		t.Run(tc.core, func(t *testing.T) {
			pal := preparedComputer("pal", "PAL disk", "fes.c64")
			c64c := preparedComputer("c64c", "C64C disk", tc.core)
			pal.CoreEntryKind, c64c.CoreEntryKind = "title", "title"
			r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{pal, c64c}}, "", pal.CoreID, Options{})
			stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "PAL disk") })
			r.Activate("model:" + tc.core)
			f := stepUntil(t, r, func(f Frame) bool {
				return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE "+strings.ToUpper(tc.model)) && frameHas(f, "C64C disk")
			})
			if frameHas(f, "PAL disk") {
				t.Fatalf("C64C game list: %s", frameText(f))
			}
			r.Activate("game:1")
			if actions := r.TakeActions(); len(actions) != 1 || actions[0].Kind != ActionLaunch || actions[0].GameID != c64c.ID {
				t.Fatalf("selected C64C title: %+v", actions)
			}
		})
	}
}

func TestCoreScreenGameRowStartsItsExactEntry(t *testing.T) {
	games := spectrumGames()
	r := loadCoreScreen(t, &fakeServices{games: games}, "", "fes.spectrum", Options{})
	stepUntil(t, r, coreScreenSettled)
	// Focus starts on the first game; Confirm starts it.
	r.Input("select")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != "attic" {
		t.Fatalf("first game launch %+v", acts)
	}
	r.Input("down")
	r.Input("select")
	acts = r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != "lunar" {
		t.Fatalf("second game launch %+v", acts)
	}
	// The menu's media choice belongs to the game last chosen in the list.
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Choose a cassette") || frameHas(f, "Choose a tape") })
	r.Activate("media:0")
	acts = r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionHardwareMedia || acts[0].GameID != "lunar" || acts[0].CoreID != "fes.spectrum" ||
		acts[0].PackageID != games[2].PackageID || acts[0].ExpectedMediaID != games[2].Media[0].MediaID {
		t.Fatalf("media binding %+v", acts)
	}
	r.Activate("game:1")
	acts = r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != "attic" {
		t.Fatalf("pointer launch %+v", acts)
	}
}

func TestCoreScreenModelChangeFollowsWithoutActing(t *testing.T) {
	games := spectrumGames()
	r := loadCoreScreen(t, &fakeServices{games: games}, "", "fes.spectrum", Options{})
	stepUntil(t, r, coreScreenSettled)
	r.TakeFirmwareInfo()
	// Games, up to the model, then two models on.
	for _, cmd := range []string{"up", "right", "right"} {
		r.Input(cmd)
	}
	text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE +2A/+3") }))
	for _, want := range []string{"ZX Spectrum +3\n", "Harbour Mail\n", "No drive B", "LB/RB Model\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("+3 screen is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Lunar Courier") {
		t.Fatalf("+3 lists a 48K game:\n%s", text)
	}
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("changing the model acted: %+v", acts)
	}
	r.Activate("model:fes.pentagon")
	text = frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE PENTAGON") }))
	if !strings.Contains(text, "No Pentagon games yet") || !strings.Contains(text, "Set up the Pentagon") {
		t.Fatalf("empty model does not offer setup:\n%s", text)
	}
	r.Activate("start")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionHardwareSetup || acts[0].CoreID != "fes.pentagon" {
		t.Fatalf("empty model setup %+v", acts)
	}
}

func TestCoreScreenNavigationFollowsTheDesign(t *testing.T) {
	r := loadCoreScreen(t, &fakeServices{games: spectrumGames()}, "", "fes.spectrum", Options{})
	stepUntil(t, r, coreScreenSettled)
	r.TakeFirmwareInfo()
	// A game starts from its own row, so the panel has nothing to move to.
	r.Input("left")
	r.Input("down")
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != "lunar" {
		t.Fatalf("Left left the games: %+v", acts)
	}
	// Up from the first game: the model row; LB/RB step models from
	// anywhere.
	r.Input("up")
	r.Input("up")
	r.Input("right")
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE 128K/+2") })
	r.Input("filter_prev")
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE 48K") })
	r.Input("filter_next")
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE 128K/+2") })
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("changing models acted: %+v", acts)
	}
	// Back belongs to the launcher unless the menu is open.
	if r.Input("back") {
		t.Fatal("the system view took Back with no menu open")
	}
}

// Y opens the menu, which takes Up, Down, Confirm, Back and Y until it
// closes; the launcher is told while it is open.
func TestCoreScreenMenuOpensAndClosesInPlace(t *testing.T) {
	r := loadCoreScreen(t, &fakeServices{games: spectrumGames()}, "", "fes.spectrum", Options{})
	stepUntil(t, r, coreScreenSettled)
	r.TakeFirmwareInfo()
	if !r.Input("details") || !r.Modal() {
		t.Fatal("Y did not open the menu")
	}
	stepUntil(t, r, func(f Frame) bool {
		return frameHas(f, "MENU") && frameHas(f, "About the 48K") && frameHas(f, "Firmware")
	})
	// About shows the machine's facts and where its core comes from.
	r.Input("select")
	text := frameText(stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Core") && frameHas(f, "fes.spectrum") }))
	if !strings.Contains(text, "Memory\n") {
		t.Fatalf("About is missing the facts:\n%s", text)
	}
	// Back returns from About to the menu, then closes it.
	r.Input("back")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "About the 48K") })
	r.Input("down")
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionFirmwareInfo || acts[0].FirstUse {
		t.Fatalf("menu Firmware: %+v", acts)
	}
	if r.Modal() {
		t.Fatal("the menu stayed open after Firmware")
	}
	r.Input("details")
	r.Input("back")
	if r.Modal() {
		t.Fatal("Back did not close the menu")
	}
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && !frameHas(f, "MENU") && frameHas(f, "Y Menu") })
	// A closed menu's entries do not answer.
	r.Activate("firmware")
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("a closed menu acted: %+v", acts)
	}
}

func TestCoreScreenListsEachEditionAsItsOwnRow(t *testing.T) {
	base := preparedComputer("salt", "Salt Road", "fes.spectrum-plus3")
	base.CoreEntryKind, base.PackageID, base.VariantCount = "title", strings.Repeat("a", 64), 2
	base.Media = []hostclient.SlotMedia{{Unit: 0, Role: "disk", MediaID: strings.Repeat("b", 64)}}
	edition := base
	edition.ID, edition.Region, edition.VariantCount = "salt-eu", "Europe", 0
	base.Variants = []hostclient.Game{edition}
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{base}}, edition.ID, base.CoreID, Options{})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Salt Road (Europe)") })
	// Opened for the edition, so it is the chosen row.
	r.Input("select")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != edition.ID {
		t.Fatalf("edition launch %+v", acts)
	}
}

// A scanned file's title often names its region already.
func TestCoreScreenNamesARegionOnce(t *testing.T) {
	var games []hostclient.Game
	for id, title := range map[string]string{"a": "Arctic (Europe)", "b": "Basalt (USA, Europe) (Disk 1)", "c": "Europe Racer"} {
		g := preparedComputer(id, title, "fes.spectrum-plus3")
		g.CoreEntryKind, g.Region = "title", "europe"
		games = append(games, g)
	}
	r := loadCoreScreen(t, &fakeServices{games: games}, "a", "fes.spectrum-plus3", Options{})
	text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Europe Racer (europe)") }))
	for _, want := range []string{"Arctic (Europe)\n", "Basalt (USA, Europe) (Disk 1)\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in\n%s", want, text)
		}
	}
}

// A running title past the windows the list has read still shows as
// running: the view reads it on its own.
func TestCoreScreenRunningTitleOutsideTheReadWindows(t *testing.T) {
	var games []hostclient.Game
	for i := 0; i < 200; i++ {
		g := preparedComputer(fmt.Sprintf("c64-%03d", i), fmt.Sprintf("Canyon %03d", i), "fes.c64")
		g.CoreEntryKind, g.PackageID = "title", strings.Repeat("ab", 32)
		g.Media = []hostclient.SlotMedia{{Unit: 0, Role: "disk", MediaID: strings.Repeat("c", 64)}}
		games = append(games, g)
	}
	host := &c64Host{fakeServices: fakeServices{games: games}}
	host.snap.Session = c64DiskSession("c64-180")
	r := loadCoreScreen(t, host, "", "fes.c64", Options{})
	r.SetSessionState("active")
	text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Return to play") }))
	if !strings.Contains(text, "Canyon 180 is running.") || strings.Contains(text, "Canyon 180\n") {
		t.Fatalf("the running title is not named, or its window was read:\n%s", text)
	}
}

func TestCoreScreenRunningGameOffersReturnStopAndLiveMedia(t *testing.T) {
	game := preparedComputer("c64-game", "Copper Canyon", "fes.c64")
	game.CoreEntryKind, game.PackageID = "title", strings.Repeat("ab", 32)
	game.Media = []hostclient.SlotMedia{{Unit: 0, Role: "disk", MediaID: strings.Repeat("c", 64)}}
	host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{game}}}
	host.snap.Session = c64DiskSession(game.ID)
	r := loadCoreScreen(t, host, game.ID, game.CoreID, Options{})
	r.SetSessionState("active")
	text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Return to play") }))
	for _, want := range []string{"Running\n", "Stop the C64 PAL\n", "IN THE DRIVE NOW\n", "Copper Canyon is running."} {
		if !strings.Contains(text, want) {
			t.Fatalf("running screen is missing %q:\n%s", want, text)
		}
	}
	r.Activate("drive")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionOpenTape || acts[0].SessionID != "c64-session" || acts[0].MediaBinding.Generation != 7 {
		t.Fatalf("live media binding %+v", acts)
	}
	r.Activate("start")
	if acts = r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionResumeSession {
		t.Fatalf("return to play %+v", acts)
	}
	r.Activate("game:1")
	if acts = r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionResumeSession {
		t.Fatalf("the running game's row did not return to it: %+v", acts)
	}
	r.Activate("stop")
	if acts = r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionStop {
		t.Fatalf("stop %+v", acts)
	}
}

// When a game ends, the Stop button can stay drawn for one more step after
// the session is gone; pressing it then must do nothing, not stop the room.
func TestCoreScreenStopAfterTheGameEndedDoesNothing(t *testing.T) {
	game := preparedComputer("c64-game", "Copper Canyon", "fes.c64")
	game.CoreEntryKind, game.PackageID = "title", strings.Repeat("ab", 32)
	game.Media = []hostclient.SlotMedia{{Unit: 0, Role: "disk", MediaID: strings.Repeat("c", 64)}}
	host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{game}}}
	host.snap.Session = c64DiskSession(game.ID)
	r := loadCoreScreen(t, host, game.ID, game.CoreID, Options{})
	r.SetSessionState("active")
	r.SetOverlay(true)
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Return to play") })
	r.SetSessionState("idle")
	r.SetOverlay(false)
	r.Step(time.Now())
	r.Activate("stop")
	if err := r.Err(); err != nil {
		t.Fatalf("stale Stop stopped the room: %v", err)
	}
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("stale Stop sent %+v", acts)
	}
}

func TestCoreScreenDoesNotStartOverARunningGame(t *testing.T) {
	running := preparedComputer("c64-running", "Copper Canyon", "fes.c64")
	other := preparedComputer("c64-other", "Amber Vale", "fes.c64")
	host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{other, running}}}
	host.snap.Session = c64DiskSession(running.ID)
	r := loadCoreScreen(t, host, other.ID, other.CoreID, Options{})
	r.SetSessionState("active")
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Return to play") })
	r.Activate("game:1")
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("a second game started over the running one: %+v", acts)
	}
	stepUntil(t, r, func(f Frame) bool {
		return frameHas(f, "Stop the running game before starting another.") || frameHas(f, "Copper Canyon is running.")
	})
	// The drive is the running game's, wherever the cursor is.
	r.Activate("drive")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionOpenTape || acts[0].SessionID != "c64-session" {
		t.Fatalf("the running game's drive: %+v", acts)
	}
}

func TestCoreScreenZX81KeepsItsWorkshopBehindExpansions(t *testing.T) {
	game := preparedComputer("zx81-setup", "ZX81", "fes.zx81")
	game.CoreEntryKind = "machine"
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{game}}, game.ID, game.CoreID, Options{})
	text := frameText(stepUntil(t, r, coreScreenSettled))
	for _, want := range []string{"Sinclair ZX81\n", "TS1500\n", "The computer on its own\n", "SAVE keeps your"} {
		if !strings.Contains(text, want) {
			t.Fatalf("ZX81 screen is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Expansions") {
		t.Fatalf("Expansions is on the main path:\n%s", text)
	}
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Expansions") })
	r.Activate("expansions")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionOpenRoom || acts[0].RoomID != "example.hardware" || acts[0].InitialCoreID != "fes.zx81" || acts[0].InitialGameID != game.ID {
		t.Fatalf("expansions %+v", acts)
	}
}

func TestCoreScreenAsksForItsFamilysFirmwareCard(t *testing.T) {
	games := spectrumGames()
	r := loadCoreScreen(t, &fakeServices{games: games}, "harbour", "fes.spectrum", Options{})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Harbour Mail") })
	req, ok := r.TakeFirmwareInfo()
	if !ok || !req.FirstUse || req.FamilyID != "spectrum" || req.CoreID != "fes.spectrum-plus3" ||
		strings.Join(req.CoreIDs, ",") != "fes.spectrum,fes.spectrum128,fes.spectrum-plus3,fes.pentagon" {
		t.Fatalf("first-use request %+v %v", req, ok)
	}
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Firmware") })
	r.Activate("firmware")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionFirmwareInfo || acts[0].FirstUse || acts[0].FamilyID != "spectrum" {
		t.Fatalf("menu Firmware %+v", acts)
	}
}

func TestCoreScreenLibraryErrorStaysVisible(t *testing.T) {
	svc := &fakeServices{games: spectrumGames()}
	r := loadCoreScreen(t, svc, "", "fes.spectrum", Options{})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Lunar Courier") })
	svc.mu.Lock()
	svc.err = context.DeadlineExceeded
	svc.mu.Unlock()
	r.Resume()
	text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, context.DeadlineExceeded.Error()) }))
	if strings.Contains(text, "Lunar Courier") {
		t.Fatalf("a failed read listed games:\n%s", text)
	}
	// The cursor is on the panel's button, which the next press uses.
	if frameHas(r.Frame(), "A Start this game") || !frameHas(r.Frame(), "A Set up the 48K") {
		t.Fatalf("the cursor stayed on the empty list:\n%s", text)
	}
}

func TestCoreScreenRemembersModelAndGameOnUnload(t *testing.T) {
	games := spectrumGames()
	path := filepath.Join(t.TempDir(), "room.json")
	r := loadCoreScreen(t, &fakeServices{games: games}, "harbour", "fes.spectrum", Options{StorePath: path})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Harbour Mail") })
	r.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Navigation struct {
			CoreID         string            `json:"core_id"`
			FamilyVariants map[string]string `json:"family_variants"`
			CoreChoices    map[string]struct {
				GameID string `json:"game_id"`
			} `json:"core_choices"`
		} `json:"navigation"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Navigation.CoreID != "fes.spectrum-plus3" || state.Navigation.FamilyVariants["spectrum"] != "fes.spectrum-plus3" ||
		state.Navigation.CoreChoices["fes.spectrum-plus3"].GameID != "harbour" {
		t.Fatalf("unload did not save the place: %s", data)
	}
	// The family tile names the family's first model; the screen returns to
	// the model last browsed.
	again := loadCoreScreen(t, &fakeServices{games: games}, "", "fes.spectrum", Options{StorePath: path})
	stepUntil(t, again, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE +2A/+3") })
}

// A model's own tile opens that model, with or without a machine entry,
// whichever model was browsed last.
func TestCoreScreenOpenedForOneModelStaysOnIt(t *testing.T) {
	machine := preparedComputer("spectrum", "ZX Spectrum 48K", "fes.spectrum")
	machine.CoreEntryKind = "machine"
	games := append(spectrumGames(), machine)
	for _, gameID := range []string{"", machine.ID} {
		path := filepath.Join(t.TempDir(), "room.json")
		r := loadCoreScreen(t, &fakeServices{games: games}, "harbour", "fes.spectrum", Options{StorePath: path})
		stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE +2A/+3") })
		r.Close()
		again := loadCoreScreen(t, &fakeServices{games: games}, gameID, "fes.spectrum", Options{StorePath: path, InitialModel: true})
		f := stepUntil(t, again, coreScreenSettled)
		if frameHas(f, "GAMES FOR THE +2A/+3") || !frameHas(f, "GAMES FOR THE 48K") {
			t.Fatalf("game %q opened another model:\n%s", gameID, frameText(f))
		}
	}
}

func TestCoreScreenDrawsOverARunningGame(t *testing.T) {
	r := loadCoreScreen(t, &fakeServices{games: spectrumGames()}, "", "fes.spectrum", Options{})
	stepUntil(t, r, coreScreenSettled)
	r.SetOverlay(true)
	// The light frame stays up while the parts are rebuilt, one per draw.
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && f.Clear.A != 255 })
	if f.Clear.A == 255 || f.Clear.A == 0 {
		t.Fatalf("overlay clear is not translucent: %+v", f.Clear)
	}
}

// Home opens a family with its machine entry's ID, not a game's.
func TestCoreScreenOpenedFromHomeStartsOnTheFirstGame(t *testing.T) {
	machine := preparedComputer("spectrum", "ZX Spectrum 48K", "fes.spectrum")
	machine.CoreEntryKind = "machine"
	games := []hostclient.Game{}
	for i := 0; i < 30; i++ {
		g := preparedComputer(fmt.Sprintf("title-%02d", i), fmt.Sprintf("Game %02d", i), "fes.spectrum")
		g.CoreEntryKind = "title"
		games = append(games, g)
	}
	// The machine entry sorts after the games in the library's title order.
	games = append(games, machine)
	path := filepath.Join(t.TempDir(), "room.json")
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		r := loadCoreScreen(t, &fakeServices{games: games}, machine.ID, machine.CoreID, Options{Width: size[0], Height: size[1]})
		text := frameText(stepUntil(t, r, coreScreenSettled))
		for _, want := range []string{"ZX Spectrum 48K\n", "The computer on its own\n", "Game 00\n", "Game 03\n", "30 in your library\n"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%dx%d screen from Home is missing %q:\n%s", size[0], size[1], want, text)
			}
		}
		r.Input("select")
		if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != "title-00" {
			t.Fatalf("focus did not start on the first game: %+v", acts)
		}
		// The computer on its own is the row above the first game.
		r.Input("up")
		r.Input("select")
		if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != machine.ID {
			t.Fatalf("the computer's own row did not start it: %+v", acts)
		}
		// Held Down reaches the last game with the list still full.
		for i := 0; i < 40; i++ {
			r.Input("down")
		}
		f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Game 29") })
		rows := 0
		for _, h := range f.Hits {
			if strings.HasPrefix(h.ID, "game:") {
				rows++
			}
		}
		if rows < 4 || !frameHas(f, "Game 26") {
			t.Fatalf("%dx%d list shows %d rows at its end:\n%s", size[0], size[1], rows, frameText(f))
		}
		r.Input("select")
		if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != "title-29" {
			t.Fatalf("last game launch %+v", acts)
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
	}
	// Home names the family's first model; the screen returns to the model
	// and game last browsed.
	plus3 := preparedComputer("harbour", "Harbour Mail", "fes.spectrum-plus3")
	plus3.CoreEntryKind = "title"
	games = append(games, plus3)
	r := loadCoreScreen(t, &fakeServices{games: games}, plus3.ID, plus3.CoreID, Options{StorePath: path})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Harbour Mail") })
	r.Close()
	again := loadCoreScreen(t, &fakeServices{games: games}, machine.ID, machine.CoreID, Options{StorePath: path})
	stepUntil(t, again, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE +2A/+3") })
	again.Input("select")
	if acts := again.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != plus3.ID {
		t.Fatalf("reopening from Home lost the last game: %+v", acts)
	}
}

// TestCoreScreenDrawWorkCeiling holds one draw callback under a fixed count
// of Lua instructions (#1770). On Kit B a 12,800-instruction repaint at
// session start missed the hard deadline while the core loaded and retired
// the room, so the picture is built in two parts on separate draws. The
// ceiling is about 1.25x the worst draw measured (7,046).
func TestCoreScreenDrawWorkCeiling(t *testing.T) {
	coreScreenDrawWork(t, "fes.spectrum", "model:fes.spectrum-plus3")
}

// The Atari ST's drive row carries one more button, "Your disks".
func TestCoreScreenDrawWorkCeilingWithADiskShelf(t *testing.T) {
	coreScreenDrawWork(t, "fes.atari-st", "")
}

// The running package's disk only reads, which draws the most: the drive tag,
// Next disk and the note. Both screen sizes are measured.
func coreScreenDrawWork(t *testing.T, coreID, otherModel string) {
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) { coreScreenDrawWorkAt(t, coreID, otherModel, size[0], size[1]) })
	}
}

func coreScreenDrawWorkAt(t *testing.T, coreID, otherModel string, width, height int) {
	const ceiling = 8800
	games := []hostclient.Game{}
	for i := 0; i < 30; i++ {
		g := preparedComputer(fmt.Sprintf("title-%02d", i), fmt.Sprintf("Game %02d", i), coreID)
		g.CoreEntryKind, g.PackageID = "title", strings.Repeat("a", 64)
		// Every game is a three-disk set: the row and the drive say so.
		g.Media = []hostclient.SlotMedia{{
			Unit: 0, Role: "disk", MediaID: strings.Repeat("1", 64), Name: "GAME1.D64",
			More: []hostclient.SetMedia{{MediaID: strings.Repeat("2", 64), MediaName: "GAME2.D64"}, {MediaID: strings.Repeat("3", 64), MediaName: "GAME3.D64"}},
		}}
		games = append(games, g)
	}
	host := &c64Host{fakeServices: fakeServices{games: games}}
	host.snap.Packages = []hostclient.ComputerPackage{{PackageID: strings.Repeat("a", 64),
		Media: []hostclient.ComputerMediaSaves{{Role: "disk", Saves: false}, {Role: "cassette", Saves: false}}}}
	w := &workMeter{}
	r := newRoom(t, examplePack(t, "example.core"), Options{
		Services: host,
		Width:    width, Height: height, InitialCoreID: coreID,
	})
	r.work = w
	r.SetSessionState("idle")
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	check := func(what string, shows ...string) {
		t.Helper()
		stepUntil(t, r, func(f Frame) bool {
			return coreScreenSettled(f) && !slices.ContainsFunc(shows, func(s string) bool { return !frameHas(f, s) })
		})
		for i := 0; i < 6; i++ {
			r.Step(time.Now())
		}
		for _, c := range w.calls {
			if c.kind == "draw" && c.instructions > ceiling {
				t.Errorf("%s: a draw ran %d instructions, over %d", what, c.instructions, ceiling)
			}
		}
		w.calls = w.calls[:0]
	}
	check("first picture")
	r.Input("down")
	check("a move in the list")
	r.Input("left")
	check("a move to the computer panel")
	// A session start changes both parts at once.
	session := c64DiskSession("title-00")
	session.CorePackage.PackageID = strings.Repeat("a", 64)
	session.CorePackage.MediaUnits[0].State = protocol.MediaUnitReady
	host.setHardwareSnapshot(hostclient.HardwareSnapshot{Session: session, Packages: host.snap.Packages})
	r.SetSessionState("active")
	check("session start", "Read only", "Next disk")
	if otherModel != "" {
		r.Activate(otherModel)
		check("a model change")
	}
}

func TestCoreScreenDrawWorkCeilingOnThePcxt(t *testing.T) {
	coreScreenDrawWork(t, "fes.pcxt-dos", "")
}

// A PC/XT with no disk of its own starts from the host's FreeDOS disk, and
// its row says so. Your disks opens the PC/XT shelf. The start disk is
// not the title's own, so there is no disk to add after it.
func TestCoreScreenPcxtStartsFromTheHostsFreeDOSDisk(t *testing.T) {
	pkg := strings.Repeat("d", 64)
	for _, withStart := range []bool{true, false} {
		pc := preparedComputer("pcxt-setup", "PC/XT", "fes.pcxt-dos")
		pc.CoreEntryKind, pc.PackageID, pc.Media = "machine", pkg, nil
		host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{pc}}}
		cp := hostclient.ComputerPackage{PackageID: pkg, Media: []hostclient.ComputerMediaSaves{{Role: "disk", Saves: true}}}
		if withStart {
			cp.StartDisk = "FreeDOS boot disk"
		}
		host.snap.Packages = []hostclient.ComputerPackage{cp}
		r := loadCoreScreen(t, host, pc.ID, pc.CoreID, Options{})
		landed := "The computer on its own"
		if withStart {
			landed = "FreeDOS boot disk"
		}
		stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, landed) })
		r.Input("details")
		menu := frameText(stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Your disks") }))
		if strings.Contains(menu, "to this game") {
			t.Fatalf("the built-in start disk offers another disk for the game:\n%s", menu)
		}
		r.Activate("disks")
		acts := r.TakeActions()
		if len(acts) != 1 || acts[0].Kind != ActionHardwareDisks || acts[0].CoreID != "fes.pcxt-dos" || acts[0].PackageID != pkg {
			t.Fatalf("Your disks: %+v", acts)
		}
	}
}

func TestCoreScreenAtariSTOpensItsDiskShelf(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	game := preparedComputer("st-game", "Dungeon", "fes.atari-st")
	game.CoreEntryKind, game.PackageID = "title", pkg
	game.Media = []hostclient.SlotMedia{{Unit: 0, Role: "disk", MediaID: strings.Repeat("1", 64)}}
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{game}}, "", "fes.atari-st", Options{})
	stepUntil(t, r, coreScreenSettled)
	r.Input("details")
	frame := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Your disks") })
	if !frameHasHit(frame, "disks") {
		t.Fatalf("the ST menu has no disk shelf entry:\n%s", frameText(frame))
	}
	// About, Firmware, then Your disks.
	r.Input("down")
	r.Input("down")
	r.Input("select")
	acts := r.TakeActions()
	if len(acts) != 1 || acts[0].Kind != ActionHardwareDisks || acts[0].CoreID != "fes.atari-st" || acts[0].PackageID != pkg {
		t.Fatalf("Your disks: %+v", acts)
	}
	// A family without a shelf has no such button.
	zx := preparedComputer("zx81-setup", "ZX81", "fes.zx81")
	zx.CoreEntryKind = "machine"
	other := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{zx}}, zx.ID, zx.CoreID, Options{})
	stepUntil(t, other, coreScreenSettled)
	other.Input("details")
	if f := stepUntil(t, other, func(f Frame) bool { return frameHas(f, "About the") }); frameHas(f, "Your disks") || frameHasHit(f, "disks") {
		t.Fatal("the ZX81 menu offers a disk shelf")
	}
}

// The drive row's saves tag and New disk follow what the host says each
// package's media keeps, not the core: the same room shows a C64 package
// that saves, and an ST package that only reads, the way it would show any
// other. A host from before the list says nothing, and nothing is tagged.
func TestCoreScreenDriveSavesFollowTheHostsPackageFacts(t *testing.T) {
	no, yes := false, true
	cases := []struct {
		name, core, role string
		facts            map[string]bool
		absent           bool
		bare             bool
		wantTag          string
		newDiskOff       bool
		shelf            bool
	}{
		{name: "C64 reads only", core: "fes.c64", role: "disk", facts: map[string]bool{"disk": no}, wantTag: "Read only", newDiskOff: true},
		{name: "C64 saves", core: "fes.c64", role: "disk", facts: map[string]bool{"disk": yes, "cassette": no}, wantTag: "Saves changes", shelf: true},
		{name: "ST saves", core: "fes.atari-st", role: "disk", facts: map[string]bool{"disk": yes}, wantTag: "Saves changes", shelf: true},
		{name: "ST reads only", core: "fes.atari-st", role: "disk", facts: map[string]bool{"disk": no}, wantTag: "Read only", newDiskOff: true},
		{name: "ST old host", core: "fes.atari-st", role: "disk", absent: true, shelf: true},
		{name: "+3 tape", core: "fes.spectrum-plus3", role: "cassette", facts: map[string]bool{"disk": no, "cassette": no}, wantTag: "Read only", newDiskOff: true},
		{name: "+3 role not listed", core: "fes.spectrum-plus3", role: "cassette", facts: map[string]bool{"disk": yes}, newDiskOff: false},
		// An empty drive is not tagged, but a disk that cannot write still
		// gets no blank disk.
		{name: "C64 bare computer", core: "fes.c64", facts: map[string]bool{"disk": no}, bare: true, newDiskOff: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pkg := strings.Repeat("d", 64)
			game := preparedComputer("saves-game", "Work Bench", tc.core)
			game.CoreEntryKind, game.PackageID = "machine", pkg
			if tc.role != "" {
				game.Media = []hostclient.SlotMedia{{Unit: 0, Role: tc.role, MediaID: strings.Repeat("1", 64)}}
			} else {
				game.Media = nil
			}
			host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{game}}}
			host.snap.Machines = []hostclient.HardwareMachine{{GameID: game.ID, MediaName: "Marker media"}}
			host.snap.Session = c64DiskSession(game.ID)
			host.snap.Session.CorePackage.PackageID = pkg
			if !tc.bare {
				host.snap.Session.CorePackage.MediaUnits[0].State = protocol.MediaUnitReady
			}
			if !tc.absent {
				media := []hostclient.ComputerMediaSaves{}
				for role, saves := range tc.facts {
					media = append(media, hostclient.ComputerMediaSaves{Role: role, Saves: saves})
				}
				host.snap.Packages = []hostclient.ComputerPackage{
					{PackageID: strings.Repeat("e", 64), Media: []hostclient.ComputerMediaSaves{{Role: tc.role, Saves: !tc.facts[tc.role]}}},
					{PackageID: pkg, Media: media},
				}
			}
			r := loadCoreScreen(t, host, "", tc.core, Options{})
			r.SetSessionState("active")
			landed := "Marker media"
			if tc.bare {
				landed = "can't write to them yet."
			}
			frame := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, landed) })
			text := frameText(frame)
			for _, tag := range []string{"Saves changes", "Read only"} {
				if got := strings.Contains(text, tag+"\n"); got != (tag == tc.wantTag) {
					t.Fatalf("tag %q shown=%v, want tag %q:\n%s", tag, got, tc.wantTag, text)
				}
			}
			note := strings.Contains(text, "can read disks but can't write to them yet.")
			if note != tc.newDiskOff {
				t.Fatalf("read-only note %v, want %v:\n%s", note, tc.newDiskOff, text)
			}
			r.Input("details")
			menu := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "About the") })
			if frameHas(menu, "Your disks") != tc.shelf {
				t.Fatalf("Your disks shown=%v, want %v:\n%s", frameHas(menu, "Your disks"), tc.shelf, frameText(menu))
			}
		})
	}
}

// A game on two disks says so in its row and on the drive, and while it
// runs, Next disk puts the other disk in by its ID and file name.
func TestCoreScreenShowsADiskSetAndChangesToTheNextDisk(t *testing.T) {
	disk1, disk2 := strings.Repeat("c", 64), strings.Repeat("d", 64)
	game := preparedComputer("c64-game", "Copper Canyon", "fes.c64")
	game.CoreEntryKind, game.PackageID = "title", strings.Repeat("ab", 32)
	game.Media = []hostclient.SlotMedia{{
		Unit: 0, Role: "disk", MediaID: disk1, Name: "CANYON1.D64",
		More: []hostclient.SetMedia{{MediaID: disk2, MediaName: "CANYON2.D64"}},
	}}
	host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{game}}}
	r := loadCoreScreen(t, host, game.ID, game.CoreID, Options{})
	text := frameText(stepUntil(t, r, coreScreenSettled))
	for _, want := range []string{"2 disks\n", "Copper Canyon\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("stopped set is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Next disk") {
		t.Fatalf("a stopped game offers Next disk:\n%s", text)
	}
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Add a disk to this game") })
	r.Activate("add_disk")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionHardwareAddDisk || acts[0].GameID != game.ID ||
		acts[0].PackageID != game.PackageID || acts[0].ExpectedMediaID != disk1 {
		t.Fatalf("add disk: %+v", acts)
	}
	for _, step := range []struct{ inDrive, want, nextID, nextName string }{
		{"", "(Disk 1 of 2)\n", disk2, "CANYON2.D64"},
		{"CANYON2.D64", "(Disk 2 of 2)\n", disk1, "CANYON1.D64"},
	} {
		host.snap.Session = c64DiskSession(game.ID)
		host.snap.Session.MediaName = step.inDrive
		host.snap.Session.CorePackage.MediaUnits[0].State = protocol.MediaUnitReady
		r := loadCoreScreen(t, host, game.ID, game.CoreID, Options{})
		w := &workMeter{}
		r.work = w
		r.SetSessionState("active")
		text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Next disk") }))
		for _, c := range w.calls {
			if c.kind == "draw" && c.instructions > 8800 {
				t.Fatalf("a running set's draw ran %d instructions", c.instructions)
			}
		}
		if !strings.Contains(text, step.want) || strings.Contains(text, "Add disk to game") {
			t.Fatalf("running set with %q in the drive: want %q and no Add disk:\n%s", step.inDrive, step.want, text)
		}
		r.Activate("next_disk")
		acts := r.TakeActions()
		if len(acts) != 1 || acts[0].Kind != ActionChangeDisk || acts[0].MediaID != step.nextID || acts[0].MediaName != step.nextName ||
			acts[0].SessionID != "c64-session" || acts[0].MediaBinding.Generation != 7 {
			t.Fatalf("next disk from %q: %+v", step.inDrive, acts)
		}
	}
}

// An Amiga game's disks read as disks, not as the drive they go in, and the
// drive's own disk ID says which one is in, since a floppy insert keeps no name.
func TestCoreScreenChangesAnAmigaGamesDisks(t *testing.T) {
	disk1, disk2 := strings.Repeat("c", 64), strings.Repeat("d", 64)
	game := preparedComputer("amiga-game", "Copper Canyon", "fes.amiga")
	game.CoreEntryKind, game.PackageID = "title", strings.Repeat("ab", 32)
	game.Media = []hostclient.SlotMedia{{
		Unit: 1, Role: "floppy", MediaID: disk1, Name: "Canyon1.adf",
		More: []hostclient.SetMedia{{MediaID: disk2, MediaName: "Canyon2.adf"}},
	}}
	host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{game}}}
	opts := Options{CorePresentations: amigaPresentations}
	r := loadCoreScreen(t, host, game.ID, game.CoreID, opts)
	text := frameText(stepUntil(t, r, coreScreenSettled))
	for _, want := range []string{"2 disks\n", "Copper Canyon\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("stopped set is missing %q:\n%s", want, text)
		}
	}
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Add a disk to this game") })
	r.Activate("add_disk")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionHardwareAddDisk || acts[0].ExpectedMediaID != disk1 {
		t.Fatalf("add disk: %+v", acts)
	}
	floppy, noSave := protocol.PcFloppyInterface(), false
	for _, step := range []struct{ inDrive, want, name, nextID, nextName string }{
		{disk1, "Disk 1 of 2", "Canyon1.adf", disk2, "Canyon2.adf"},
		{disk2, "Disk 2 of 2", "Canyon2.adf", disk1, "Canyon1.adf"},
	} {
		unit := func(n uint8) protocol.MediaUnitStatus {
			return protocol.MediaUnitStatus{Unit: n, Interface: floppy, MinBytes: uint32(protocol.AdfBytes),
				MaxBytes: uint32(protocol.AdfBytes), ChunkBytes: 512, State: protocol.MediaUnitEmpty, Saveable: &noSave}
		}
		units := []protocol.MediaUnitStatus{unit(1), unit(2)}
		units[0].State = protocol.MediaUnitReady
		units[0].Persistence = &protocol.MediaDataStatus{Mode: "persistent", GameID: game.ID, BaseMediaID: step.inDrive, Revision: "absent"}
		host.snap.Session = &hostclient.SessionResult{
			ID: "amiga-session", GameID: game.ID, State: "active", Target: "kit-a",
			CorePackage: &hostclient.SessionCorePackage{
				PackageID: game.PackageID, Generation: 4, ABI: hostclient.SessionCoreABI{ID: "fes.computer", Major: 1, Minor: 1},
				ActiveInterfaces: []hostclient.SessionCoreInterface{{ID: floppy.ID, Major: floppy.Major, Minor: floppy.Minor}},
				MediaUnits:       units,
			},
		}
		r := loadCoreScreen(t, host, game.ID, game.CoreID, opts)
		w := &workMeter{}
		r.work = w
		r.SetSessionState("active")
		text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Next disk") }))
		for _, c := range w.calls {
			if c.kind == "draw" && c.instructions > 8800 {
				t.Fatalf("a running set's draw ran %d instructions", c.instructions)
			}
		}
		if !strings.Contains(text, step.want) || !strings.Contains(text, step.name) {
			t.Fatalf("running set: want %q and %q:\n%s", step.want, step.name, text)
		}
		r.Activate("next_disk")
		acts := r.TakeActions()
		if len(acts) != 1 || acts[0].Kind != ActionChangeDisk || !acts[0].HasMediaUnit || acts[0].MediaUnit != 1 ||
			acts[0].MediaID != step.nextID || acts[0].MediaName != step.nextName {
			t.Fatalf("next disk from %s: %+v", step.want, acts)
		}
	}
}

// A core with no catalog presentation still gets a working system view:
// named by its core id, with its games, which start.
func TestCoreScreenServesACoreWithNoPresentation(t *testing.T) {
	game := preparedComputer("bare-game", "Bare Title", "fes.unlisted")
	game.CoreEntryKind = "title"
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{game}}, "", "fes.unlisted", Options{})
	text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Bare Title") }))
	for _, want := range []string{"FES.UNLISTED\n", "1 in your library\n", "A Start this game\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("bare core view is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Unsupported") {
		t.Fatalf("bare core view calls itself unsupported:\n%s", text)
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != game.ID {
		t.Fatalf("bare core launch %+v", acts)
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestCoreScreenSpectrumPlus3ShowsBothSlotsAndRoutesByUnit(t *testing.T) {
	tapeID := strings.Repeat("1", 64)
	disk1ID := strings.Repeat("2", 64)
	disk2ID := strings.Repeat("3", 64)
	pkg := strings.Repeat("a", 64)
	game := preparedComputer("plus3-combo", "Harbour Combo", "fes.spectrum-plus3")
	game.CoreEntryKind, game.PackageID = "title", pkg
	game.Media = []hostclient.SlotMedia{
		{Unit: protocol.SpectrumTapeUnit, Role: protocol.CassetteRole, MediaID: tapeID, Name: "COMBO.TZX"},
		{Unit: protocol.SpectrumDiskUnit, Role: protocol.DiskRole, MediaID: disk1ID, Name: "COMBO1.DSK",
			More: []hostclient.SetMedia{{MediaID: disk2ID, MediaName: "COMBO2.DSK"}}},
	}
	host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{game}}}
	r := loadCoreScreen(t, host, game.ID, game.CoreID, Options{})
	text := frameText(stepUntil(t, r, coreScreenSettled))
	for _, want := range []string{"tape + 2 disks\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("stopped +3 combo missing %q:\n%s", want, text)
		}
	}
	openMenu := func() {
		r.Input("details")
		stepUntil(t, r, func(f Frame) bool { return frameHasHit(f, "media:0") && frameHasHit(f, "media:1") })
	}
	openMenu()
	r.Activate("media:0")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionHardwareMedia || !acts[0].HasMediaUnit || acts[0].MediaUnit != 0 || acts[0].ExpectedMediaID != tapeID {
		t.Fatalf("unit 0 open_media = %+v", acts)
	}
	openMenu()
	r.Activate("media:1")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionHardwareMedia || !acts[0].HasMediaUnit || acts[0].MediaUnit != 1 || acts[0].ExpectedMediaID != disk1ID {
		t.Fatalf("unit 1 open_media = %+v", acts)
	}
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool {
		return frameHas(f, "Add a disk to this game") && frameHas(f, "Add a tape to this game")
	})
	r.Activate("add_disk:1")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionHardwareAddDisk || !acts[0].HasMediaUnit || acts[0].MediaUnit != 1 || acts[0].ExpectedMediaID != disk1ID {
		t.Fatalf("unit 1 add_disk = %+v", acts)
	}

	tape := protocol.SpectrumTapeInterface()
	disk := protocol.SpectrumDiskInterface()
	host.snap.Session = &hostclient.SessionResult{
		ID: "plus3-session", GameID: game.ID, State: "active", Target: "kit-a",
		MediaName: "COMBO.TZX", MediaNames: map[uint8]string{0: "COMBO.TZX", 1: "COMBO1.DSK"},
		CorePackage: &hostclient.SessionCorePackage{
			PackageID: pkg, Generation: 4, ABI: hostclient.SessionCoreABI{ID: "fes.computer", Major: 1},
			ActiveInterfaces: []hostclient.SessionCoreInterface{
				{ID: tape.ID, Major: tape.Major, Minor: tape.Minor},
				{ID: disk.ID, Major: disk.Major, Minor: disk.Minor},
			},
			MediaUnits: []protocol.MediaUnitStatus{
				{Unit: protocol.SpectrumTapeUnit, Interface: tape, MinBytes: uint32(protocol.SpectrumTapeMinBytes), MaxBytes: uint32(protocol.SpectrumTapeMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady},
				{Unit: protocol.SpectrumDiskUnit, Interface: disk, MinBytes: uint32(protocol.SpectrumDiskMinBytes), MaxBytes: uint32(protocol.SpectrumDiskMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady},
			},
		},
	}
	r = loadCoreScreen(t, host, game.ID, game.CoreID, Options{})
	r.SetSessionState("active")
	text = frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Next disk") }))
	for _, want := range []string{"Cassette\n", "COMBO.TZX", "Disk\n", "COMBO1.DSK"} {
		if !strings.Contains(text, want) {
			t.Fatalf("running +3 combo missing %q:\n%s", want, text)
		}
	}
	r.Activate("drive:1")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionOpenTape || !acts[0].HasMediaUnit || acts[0].MediaUnit != 1 {
		t.Fatalf("running unit 1 open_tape = %+v", acts)
	}
	r.Activate("next_disk:1")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionChangeDisk || !acts[0].HasMediaUnit || acts[0].MediaUnit != 1 || acts[0].MediaID != disk2ID || acts[0].MediaName != "COMBO2.DSK" {
		t.Fatalf("running unit 1 next_disk = %+v", acts)
	}
	// A ready unit with no confirmed live filename must not display the saved
	// next-start filename under IN THE DRIVE NOW.
	host.snap.Session.MediaNames = map[uint8]string{0: "COMBO.TZX"}
	r = loadCoreScreen(t, host, game.ID, game.CoreID, Options{})
	r.SetSessionState("active")
	text = frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Name unavailable") }))
	if strings.Contains(text, "COMBO1.DSK") {
		t.Fatalf("unconfirmed ready unit displayed next-start filename:\n%s", text)
	}
}

// portSource is a port's source record: a fork that follows upstream.
func portSource(upstream string) *corecatalog.SourceV2 {
	return &corecatalog.SourceV2{Repo: "https://github.com/fes-system/fork", UpstreamRepo: "https://github.com/" + upstream}
}

// spectrumWithPort is the Spectrum family plus a MiSTer port of the 48K in
// a family of its own: same system, another family.
func spectrumWithPort() []corecatalog.CoreV2 {
	var out []corecatalog.CoreV2
	for _, c := range coreinfotest.Cores() {
		if c.Presentation == nil {
			continue
		}
		out = append(out, c)
		if c.CoreID == "fes.spectrum" {
			port := c
			port.CoreID, port.FamilyID, port.Origin = "mister.spectrum", "mister-spectrum", corecatalog.OriginMiSTerPort
			port.Source = portSource("jotego/jtspectrum")
			p := *c.Presentation
			p.FamilyLabel, p.Model = "ZX Spectrum port", "48K"
			p.Facts = nil
			for i := 0; i < 12; i++ {
				p.Facts = append(p.Facts, corecatalog.FactV2{Label: fmt.Sprintf("Fact %d", i), Value: fmt.Sprintf("Value %d of the port's long fact list", i)})
			}
			port.Presentation = &p
			out = append(out, port)
		}
	}
	return out
}

// A port of the machine from another family joins the model row after the
// native models, tagged with the project it comes from. Choosing it keeps the row and its order, so
// LB returns to the native models.
func TestCoreScreenListsASameSystemPortAfterTheNativeModels(t *testing.T) {
	port := preparedComputer("port-game", "Port Title", "mister.spectrum")
	port.CoreEntryKind = "title"
	games := append(spectrumGames(), port)
	r := loadCoreScreen(t, &fakeServices{games: games}, "", "fes.spectrum", Options{CorePresentations: spectrumWithPort})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHasHit(f, "model:mister.spectrum") })
	// The FES model on the card is badged FES; the port's tab names its project.
	if !frameHas(f, "JTCORES") || !frameHas(f, "FES") || frameHas(f, "MiSTer") {
		t.Fatalf("the models do not name the projects they come from:\n%s", frameText(f))
	}
	for i := 0; i < 4; i++ {
		r.Input("filter_next")
	}
	f = stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Port Title") })
	if !strings.Contains(frameText(f), "ZX SPECTRUM\n") || frameHas(f, "ZX SPECTRUM PORT") || frameHas(f, "Lunar Courier") {
		t.Fatalf("choosing the port moved the view off its family:\n%s", frameText(f))
	}
	r.Input("filter_next")
	r.Input("filter_prev")
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "GAMES FOR THE PENTAGON") })
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionHardwareSetup || acts[0].CoreID != "fes.pentagon" {
		t.Fatalf("LB from the port did not return to the Pentagon: %+v", acts)
	}
}

// About lists every fact and catalog field; Down scrolls to the ones the
// panel cannot show at once.
func TestCoreScreenAboutScrollsToItsLastLine(t *testing.T) {
	port := preparedComputer("port-game", "Port Title", "mister.spectrum")
	port.CoreEntryKind = "title"
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{port}}, "", "mister.spectrum",
		Options{Width: 1024, Height: 600, CorePresentations: spectrumWithPort})
	stepUntil(t, r, coreScreenSettled)
	r.TakeFirmwareInfo()
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "About the 48K") })
	r.Input("select")
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Origin") })
	if frameHas(f, "Value 11 of the port's") {
		t.Fatalf("the fixture fits without scrolling:\n%s", frameText(f))
	}
	for i := 0; i < 60; i++ {
		r.Input("down")
	}
	f = stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Fact 11") })
	if frameHas(f, "Machine") {
		t.Fatalf("scrolling to the end still shows the first line:\n%s", frameText(f))
	}
	if !r.Modal() {
		t.Fatal("About closed while scrolling")
	}
}

// The ColecoVision opens the same view: its cartridges are its games and
// the drive row names the cartridge.
func TestCoreScreenListsColecoCartridges(t *testing.T) {
	cart := preparedComputer("coleco-cart", "Cosmic Crate", "fes.coleco")
	cart.CoreEntryKind, cart.PackageID = "title", strings.Repeat("c", 64)
	cart.Media = []hostclient.SlotMedia{{Unit: 0, Role: "cartridge", MediaID: strings.Repeat("5", 64)}}
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{cart}}, "", "fes.coleco", Options{})
	text := frameText(stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Cosmic Crate") }))
	for _, want := range []string{"cartridge\n", "1 in your library\n", "A Start this game\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Coleco view is missing %q:\n%s", want, text)
		}
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != cart.ID {
		t.Fatalf("cartridge launch %+v", acts)
	}
}

// A kit core that boots one cartridge image lists its system's scanned
// cartridges (the folders the kit reads), not core entries, names the media
// a cartridge, and starts the focused one on that model through the kit host.
func TestCoreScreenListsAndStartsACartridgeConsolesFolderGames(t *testing.T) {
	folder := func(id, title string) hostclient.Game {
		return hostclient.Game{ID: id, Title: title, System: "sms", RootOnline: true, State: "available"}
	}
	svc := &fakeServices{games: []hostclient.Game{folder("sms-bravo", "Bravo Bay"), folder("sms-alpha", "Alpha Rally")}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "fes.sms", Options{Local: local})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha Rally") })
	if !frameHas(f, "Bravo Bay") || frameHas(f, "Nothing chosen") || frameHas(f, "Can't start yet") {
		t.Fatalf("cartridge console view:\n%s", frameText(f))
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunchCartridge || acts[0].GameID != "sms-alpha" || acts[0].CoreID != "fes.sms" {
		t.Fatalf("Start on a cartridge = %+v", acts)
	}
}

// A folder game's file is what its drive takes at the start, so neither the
// page nor its menu offers a choice.
func TestCoreScreenOffersNoDiskChoiceForAFolderGame(t *testing.T) {
	svc := &fakeServices{games: []hostclient.Game{{ID: "zx81-alpha", Title: "Alpha Rally", System: "zx81", RootOnline: true, State: "available"}}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.zx81", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "fes.zx81", Options{Local: local})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha Rally") })
	r.Input("details")
	if f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "About the") }); frameHas(f, "Nothing chosen") || frameHas(f, "Choose a") {
		t.Fatalf("a folder game offers a choice:\n%s", frameText(f))
	}
}

// A ZX81 that starts the tapes in its games folder names its drive a
// cassette, as its catalog row says ("Cassette .p"), not a cartridge.
func TestCoreScreenNamesAFolderTapeMachinesDriveACassette(t *testing.T) {
	svc := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{{ID: "zx81-alpha", Title: "Alpha Rally", System: "zx81", RootOnline: true, State: "available"}}}}
	svc.snap.Session = c64DiskSession("zx81-alpha")
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.zx81", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "fes.zx81", Options{Local: local})
	r.SetSessionState("active")
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "IN THE DRIVE NOW") })
	if !frameHas(f, "Cassette") || frameHas(f, "Cartridge") {
		t.Fatalf("ZX81 view names its drive wrongly:\n%s", frameText(f))
	}
}

// A Spectrum that starts folder tapes names its empty drive for the tape its
// catalog row takes (live wording "Tape, snapshot or disk"), not a cartridge.
func TestCoreScreenNamesASpectrumsDriveATape(t *testing.T) {
	svc := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{{ID: "spectrum-alpha", Title: "Alpha Rally", System: "spectrum", RootOnline: true, State: "available"}}}}
	svc.snap.Session = c64DiskSession("spectrum-alpha")
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.spectrum", PackageID: coreZXID, Cartridge: true}}}
	live := func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{
			CoreID: "fes.spectrum", FamilyID: "spectrum", Label: "ZX Spectrum", System: "spectrum",
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".tzx", ".tap", ".z80", ".sna", ".dsk"}},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "ZX Spectrum", Media: "Tape, snapshot or disk"},
		}}
	}
	r := loadCoreScreen(t, svc, "", "fes.spectrum", Options{Local: local, CorePresentations: live})
	r.SetSessionState("active")
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "IN THE DRIVE NOW") })
	if !frameHas(f, "Tape") || frameHas(f, "Cartridge") {
		t.Fatalf("Spectrum view names its drive wrongly:\n%s", frameText(f))
	}
}

// The games list's heading stops short of a five-digit count.
func TestCoreScreenHeadingKeepsClearOfTheCount(t *testing.T) {
	games := make([]hostclient.Game, 20402)
	for i := range games {
		games[i] = hostclient.Game{ID: fmt.Sprintf("spectrum-%d", i), Title: "Alpha Rally", System: "spectrum", RootOnline: true, State: "available"}
	}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.spectrum", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, &fullWindowServices{fakeServices{games: games}}, "", "fes.spectrum", Options{Local: local, Theme: theme.Retro()})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "20402 in your library") })
	var heading, count Op
	for _, op := range f.Ops {
		if op.Kind == OpText && strings.HasPrefix(op.Text, "GAMES FOR THE ") {
			heading = op
		} else if op.Kind == OpText && strings.HasSuffix(op.Text, "in your library") {
			count = op
		}
	}
	end, start := int(heading.X)+heading.MaxW, int(count.X)-gfx.MeasureTextWeight(count.Text, count.Size, count.Face)
	if heading.MaxW <= 0 || end >= start {
		t.Fatalf("the heading may reach %d, the count starts at %d", end, start)
	}
}

// A PlayStation's games are discs, so its drive is not a cartridge slot.
func TestCoreScreenNamesADiscMachinesDriveADisc(t *testing.T) {
	svc := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{{ID: "psx-alpha", Title: "Alpha Rally", System: "psx", RootOnline: true, State: "available"}}}}
	svc.snap.Session = c64DiskSession("psx-alpha")
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "mister.psx", PackageID: coreZXID, Cartridge: true}}}
	live := func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: "mister.psx", FamilyID: "psx", Label: "Sony PlayStation", System: "psx",
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Sony PlayStation"}}}
	}
	r := loadCoreScreen(t, svc, "", "mister.psx", Options{Local: local, CorePresentations: live})
	r.SetSessionState("active")
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "IN THE DRIVE NOW") })
	if !frameHas(f, "Disc") || frameHas(f, "Cartridge") {
		t.Fatalf("PlayStation view names its drive wrongly:\n%s", frameText(f))
	}
}

// A Dreamcast's page, with the live catalog row, lists the discs of its games
// folder and starts one, and never calls the console a computer.
func TestCoreScreenListsAndStartsDreamcastDiscs(t *testing.T) {
	disc := hostclient.Game{ID: "dc-crazy-taxi", Title: "Crazy Taxi", System: "dc", RootOnline: true, State: "available", Launchable: true}
	dc := localcores.Core{CoreID: "fes.dreamcast", PackageID: coreZXID, Name: "Dreamcast", ABI: "fes.application", Needs: "none", Launchable: true, Cartridge: true}
	options := Options{Local: &fakeLocalCores{cores: []localcores.Core{dc}}, CorePresentations: func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: dc.CoreID, FamilyID: "dreamcast", Label: "Dreamcast", System: "dc", CoreClass: corecatalog.ClassConsole,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".gdi", ".chd"}},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Dreamcast", Mark: "DC", Model: "Dreamcast", Media: "GD-ROM", Drive: "GD-ROM"}}}
	}}
	r := loadCoreScreen(t, &fakeServices{games: []hostclient.Game{disc}}, "", dc.CoreID, options)
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Crazy Taxi") })
	if !frameHas(f, "Crazy Taxi") || !frameHas(f, "1 in your library") || strings.Contains(strings.ToLower(frameText(f)), "computer") {
		t.Fatalf("Dreamcast view:\n%s", frameText(f))
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != disc.ID {
		t.Fatalf("Start on a disc = %+v", acts)
	}

	// The entry that starts the console without a disc has no drive to fill:
	// discs start from the list.
	bare := hostclient.Game{ID: "fpga-dc", Title: "Dreamcast BIOS", System: "fpga", CoreID: dc.CoreID, PackageID: dc.PackageID, RootOnline: true, State: "available", Launchable: true}
	r = loadCoreScreen(t, &fakeServices{games: []hostclient.Game{bare}}, bare.ID, dc.CoreID, options)
	f = stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, bare.Title) })
	for _, key := range []string{"right", "up", "up", "up"} {
		r.Input(key)
		f = stepUntil(t, r, coreScreenSettled)
		if strings.Contains(frameText(f), "Choose a") {
			t.Fatalf("the Dreamcast offers to fill its drive:\n%s", frameText(f))
		}
	}
	r.Input("details")
	if f = stepUntil(t, r, func(f Frame) bool { return frameHas(f, "About the") }); frameHas(f, "Choose a") {
		t.Fatalf("the Dreamcast's menu offers to fill its drive:\n%s", frameText(f))
	}
}

// A PC 386 with an empty drive names it for the hard disk its
// catalog row takes ("Hard disk .img"), not a cassette.
func TestCoreScreenNamesAPC386sDriveAHardDisk(t *testing.T) {
	pc := preparedComputer("pc386", "PC 386", "fes.pc386")
	pc.CoreEntryKind = "machine"
	host := &c64Host{fakeServices: fakeServices{games: []hostclient.Game{pc}}}
	host.snap.Session = c64DiskSession(pc.ID)
	r := loadCoreScreen(t, host, pc.ID, pc.CoreID, Options{})
	r.SetSessionState("active")
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "IN THE DRIVE NOW") })
	if !frameHas(f, "Hard disk") || frameHas(f, "Cassette") {
		t.Fatalf("PC 386 view names its drive wrongly:\n%s", frameText(f))
	}
}

// A game set up for the model by hand is listed with the games of its
// folders, and starts from its own entry; the folder games start as files.
func TestCoreScreenListsSetUpGamesBesideFolderGames(t *testing.T) {
	entry := hostclient.Game{ID: "fpga-zx81-mine", Title: "Zed Set Up", System: "fpga", CoreID: "fes.zx81", PackageID: coreZXID, RootOnline: true, State: "available", Launchable: true,
		Media: []hostclient.SlotMedia{{Role: "cassette", MediaID: strings.Repeat("e", 64)}}}
	svc := &fakeServices{games: []hostclient.Game{{ID: "zx81-alpha", Title: "Alpha Rally", System: "zx81", RootOnline: true, State: "available"}, entry}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.zx81", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, entry.ID, "fes.zx81", Options{Local: local})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha Rally") })
	if !frameHas(f, entry.Title) || !frameHas(f, "2 in your library") || frameHas(f, "no longer in your library") {
		t.Fatalf("set-up game beside folder games:\n%s", frameText(f))
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != entry.ID {
		t.Fatalf("start = %+v", acts)
	}
}

// A Game Boy core that takes .gbc files lists both folders' games together.
func TestCoreScreenListsTheGamesOfEachSystemACorePlays(t *testing.T) {
	folder := func(id, title, system string) hostclient.Game {
		return hostclient.Game{ID: id, Title: title, System: system, RootOnline: true, State: "available"}
	}
	svc := &fakeServices{games: []hostclient.Game{
		folder("gbc-alpha", "Alpha Rally", "gbc"), folder("gb-bravo", "Bravo Bay", "gb"), folder("gba-delta", "Delta Dash", "gba"),
	}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "mister.gameboy", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "mister.gameboy", Options{Local: local, CorePresentations: gameBoyPresentations})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha Rally") })
	if !frameHas(f, "Bravo Bay") || frameHas(f, "Delta Dash") {
		t.Fatalf("Game Boy core's games:\n%s", frameText(f))
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunchCartridge || acts[0].GameID != "gbc-alpha" || acts[0].CoreID != "mister.gameboy" {
		t.Fatalf("Start on a Color cartridge = %+v", acts)
	}
}

// With no cartridges in its folder, a cartridge console opens its
// games folders rather than offering to set up a bare machine.
func TestCoreScreenCartridgeConsoleWithNoGamesAsksForGames(t *testing.T) {
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, &fakeServices{}, "", "fes.sms", Options{Local: local})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "No games yet") })
	if frameHas(f, "Set up the") || frameHas(f, "Not set up") {
		t.Fatalf("cartridge console with no games:\n%s", frameText(f))
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionGamesFolders || !slices.Equal(acts[0].Systems, []string{"sms"}) {
		t.Fatalf("Games folders with no games = %+v", acts)
	}
}

// A core that waits for the user's firmware file is set up here, as setup is
// where to choose it. One the host can start from a library entry just turns on.
func TestCoreScreenSetsUpACoreThatWaitsForFirmware(t *testing.T) {
	rom := localcores.Core{CoreID: "fes.atari-st", PackageID: coreZXID, Name: "Atari ST", ABI: "fes.computer", Needs: "firmware", Block: "Needs firmware"}
	for _, tc := range []struct {
		name    string
		core    localcores.Core
		hostErr error
		setUp   bool
		want    string
	}{
		{"firmware the user adds", rom, nil, true, "Needs its firmware files before it can start."},
		{"firmware, host down", rom, errors.New("host unreachable"), false, "Can't check this computer right now."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &homeServices{hardwareErr: tc.hostErr}
			r := loadCoreScreen(t, svc, "", tc.core.CoreID, Options{Local: &fakeLocalCores{cores: []localcores.Core{tc.core}}})
			f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, tc.want) })
			if tc.setUp && (frameHas(f, tc.core.Block) || !frameHas(f, "Set up the ")) {
				t.Fatalf("still blocked:\n%s", frameText(f))
			}
			r.Activate("start")
			acts := r.TakeActions()
			if tc.setUp && (len(acts) != 1 || acts[0].Kind != ActionHardwareSetup || acts[0].CoreID != tc.core.CoreID) {
				t.Fatalf("Set up = %+v", acts)
			}
			if !tc.setUp && len(acts) != 0 {
				t.Fatalf("a blocked core acted: %+v", acts)
			}
		})
	}
}

// A computer turns on without a game, whether its games folder holds games or
// not, and a game under the cursor does not start with it. A console has
// nothing to show without one.
func TestCoreScreenTurnsAComputerOnWithoutAGame(t *testing.T) {
	presented := func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: "fes.spectrum", FamilyID: "spectrum", Label: "ZX Spectrum", System: "spectrum", CoreClass: corecatalog.ClassComputer,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".tap"}},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "ZX Spectrum", Model: "48K, 128K, +3 and Pentagon", Media: "Tape, snapshot or disk"}}}
	}
	spectrum := localcores.Core{CoreID: "fes.spectrum", PackageID: coreZXID, ABI: "fes.computer", Needs: "firmware", Block: "Needs firmware", Cartridge: true}
	writable := localcores.Core{CoreID: "fes.spectrum", PackageID: coreZXID, ABI: "fes.computer", Needs: "unsupported", Block: "Needs host media delivery", Cartridge: true}
	game := hostclient.Game{ID: "spectrum-alpha", Title: "Alpha Rally", System: "spectrum", RootOnline: true, State: "available"}
	for _, tc := range []struct {
		name    string
		core    localcores.Core
		games   []hostclient.Game
		control string
	}{
		{"with games", spectrum, []hostclient.Game{game}, "power"},
		{"without games", spectrum, nil, "start"},
		{"media the host delivers", writable, nil, "start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &homeServices{fakeServices: fakeServices{games: tc.games}, builtIn: []string{"fes.spectrum"}}
			r := loadCoreScreen(t, svc, "", tc.core.CoreID, Options{Local: &fakeLocalCores{cores: []localcores.Core{tc.core}}, CorePresentations: presented})
			f := stepUntil(t, r, func(f Frame) bool {
				return coreScreenSettled(f) && frameHas(f, "Turn on") && frameHas(f, "Ready") && frameHas(f, "Alpha Rally") == (len(tc.games) > 0)
			})
			if !frameHas(f, "GAMES FOR THE ZX SPECTRUM") || frameHas(f, "Set up the") || frameHas(f, "A Start this game") != (len(tc.games) > 0) {
				t.Fatalf("computer page:\n%s", frameText(f))
			}
			r.Activate(tc.control)
			if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunchCore || acts[0].PackageID != coreZXID {
				t.Fatalf("Turn on = %+v", acts)
			}
			if len(tc.games) == 0 {
				r.Activate("folders")
				if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionGamesFolders {
					t.Fatalf("Games folders = %+v", acts)
				}
				return
			}
			// The pad reaches it from the list.
			r.Input("left")
			f = stepUntil(t, r, func(f Frame) bool { return frameHas(f, "A Turn on") })
			if !slices.ContainsFunc(f.Ops, func(op Op) bool { return op.Text == "▶" && op.X < 200 }) {
				t.Fatal("no cursor on Turn on")
			}
			r.Input("select")
			if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunchCore {
				t.Fatalf("Turn on from the pad = %+v", acts)
			}
		})
	}
}

// A machine with a hard disk says that it starts without one, and offers to
// choose it: in setup when nothing is set up, else for the machine's entry.
func TestCoreScreenOffersAHardDiskForAMachineWithout(t *testing.T) {
	presented := func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: "fes.amiga-next", FamilyID: "fes.amiga", Label: "Amiga Next", System: "amiga", CoreClass: corecatalog.ClassComputer,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".adf"}},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Amiga", Model: "Next", Media: "Disk .adf"}}}
	}
	core := localcores.Core{CoreID: "fes.amiga-next", PackageID: coreZXID, ABI: "fes.computer", Needs: "firmware", Block: "Needs firmware", Cartridge: true, HardDisk: true}
	empty := preparedComputer("next", "Amiga Next", core.CoreID)
	empty.CoreEntryKind, empty.PackageID, empty.Media = "machine", coreZXID, nil
	full := empty
	full.Media = []hostclient.SlotMedia{{Role: "hard-disk", MediaID: strings.Repeat("e", 64), Name: "aros.hdf"}}
	title := full
	title.ID, title.Title, title.CoreEntryKind = "next-work", "Work disk", "title"
	floppy := hostclient.Game{ID: "amiga-alpha", Title: "Alpha Rally", System: "amiga", RootOnline: true, State: "available"}
	open := func(games ...hostclient.Game) (*Instance, Frame) {
		t.Helper()
		svc := &homeServices{fakeServices: fakeServices{games: games}, builtIn: []string{core.CoreID}}
		r := loadCoreScreen(t, svc, "", core.CoreID, Options{Local: &fakeLocalCores{cores: []localcores.Core{core}}, CorePresentations: presented})
		return r, stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Turn on with no disk") })
	}
	for _, tc := range []struct {
		name  string
		games []hostclient.Game
		kind  ActionKind
	}{
		{"nothing set up", nil, ActionHardwareSetup},
		{"an entry with no disk", []hostclient.Game{empty}, ActionHardwareMedia},
		{"floppy games in its folder", []hostclient.Game{floppy}, ActionHardwareSetup},
	} {
		r, f := open(tc.games...)
		if !frameHas(f, "Choose a hard disk") || frameHas(f, "No hard disk") != (tc.kind == ActionHardwareMedia) {
			t.Fatalf("%s:\n%s", tc.name, frameText(f))
		}
		r.Activate("hard_disk")
		if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != tc.kind || acts[0].CoreID != core.CoreID {
			t.Fatalf("%s: Choose a hard disk = %+v", tc.name, acts)
		}
		// The pad reaches it above Turn on.
		r.Input("left")
		r.Input("down")
		r.Input("down")
		stepUntil(t, r, func(f Frame) bool { return frameHas(f, "A Turn on") })
		for i := 0; i < 2 && !frameHas(r.Frame(), "A Choose a hard disk"); i++ {
			r.Input("up")
			stepUntil(t, r, coreScreenSettled)
		}
		r.Input("select")
		if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != tc.kind {
			t.Fatalf("%s: from the pad = %+v", tc.name, acts)
		}
	}
	for _, set := range []hostclient.Game{full, title} {
		r, f := open(set)
		if frameHas(f, "Choose a hard disk") || frameHas(f, "No hard disk") {
			t.Fatalf("%s: a machine with its disk still asks for one:\n%s", set.Title, frameText(f))
		}
		r.Input("select")
		if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != set.ID {
			t.Fatalf("its row = %+v", acts)
		}
	}
}

// The button that asks for a hard disk goes once the machine has one. The
// cursor moves to the machine's row instead of staying on nothing.
func TestCoreScreenMovesTheCursorOffAButtonThatWent(t *testing.T) {
	core := localcores.Core{CoreID: "fes.amiga-next", PackageID: coreZXID, ABI: "fes.computer", Needs: "firmware", Block: "Needs firmware", Cartridge: true, HardDisk: true}
	svc := &homeServices{builtIn: []string{core.CoreID}}
	r := loadCoreScreen(t, svc, "", core.CoreID, Options{Local: &fakeLocalCores{cores: []localcores.Core{core}}, CorePresentations: func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: core.CoreID, FamilyID: "fes.amiga", Label: "Amiga Next", System: "amiga", CoreClass: corecatalog.ClassComputer,
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Amiga", Model: "Next", Media: "Disk .adf"}}}
	}})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Turn on with no disk") })
	r.Activate("hard_disk")
	r.TakeActions()
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "A Choose a hard disk") })
	set := preparedComputer("next", "Amiga Next", core.CoreID)
	set.CoreEntryKind, set.PackageID = "title", coreZXID
	set.Media = []hostclient.SlotMedia{{Role: "hard-disk", MediaID: strings.Repeat("e", 64), Name: "aros.hdf"}}
	svc.mu.Lock()
	svc.games = []hostclient.Game{set}
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && !frameHas(f, "Choose a hard disk") })
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunch || acts[0].GameID != set.ID {
		t.Fatalf("A after the disk was added = %+v\n%s", acts, frameText(r.Frame()))
	}
}

// A core with no model name of its own goes by its label, not by the letters
// its tile shows.
func TestCoreScreenNamesACoreWithoutAMark(t *testing.T) {
	r := loadCoreScreen(t, &homeServices{}, "", "mister.fes-pce", Options{Local: &fakeLocalCores{}, CorePresentations: func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: "mister.fes-pce", System: "pce", FamilyID: "pce", Label: "PC Engine", CoreClass: corecatalog.ClassConsole,
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "PC Engine"}}}
	}})
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "GAMES FOR") })
	if !frameHas(f, "GAMES FOR THE PC ENGINE") || !frameHas(f, "PCE") || frameHas(f, "FES-") {
		t.Fatalf("PC Engine page:\n%s", frameText(f))
	}
}

// The models of a family core are tabs on its page, and the chosen one is what
// Turn on and a folder game start.
func TestCoreScreenStartsTheChosenModelOfAFamilyCore(t *testing.T) {
	presented := func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: "fes.spectrum", FamilyID: "spectrum", Label: "ZX Spectrum", System: "spectrum", CoreClass: corecatalog.ClassComputer,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".tap"}},
			Options: &coreoptions.Schema{Layout: protocol.MachineModelInterface().ID, Options: []coreoptions.Option{{Key: "model", Label: "Model", Default: "48k",
				Choices: []coreoptions.Choice{{ID: "48k", Label: "ZX Spectrum 48K"}, {ID: "128k", Label: "ZX Spectrum 128K/+2", Value: 1}}}}},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "ZX Spectrum", Model: "48K and 128K", Media: "Tape, snapshot or disk",
				Facts: []corecatalog.FactV2{{Label: "Models", Value: "set for each game"}, {Label: "Sound", Value: "Beeper"}}}}}
	}
	spectrum := localcores.Core{CoreID: "fes.spectrum", PackageID: coreZXID, ABI: "fes.computer", Needs: "firmware", Block: "Needs firmware", Cartridge: true}
	game := hostclient.Game{ID: "spectrum-alpha", Title: "Alpha Rally", System: "spectrum", RootOnline: true, State: "available"}
	svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{game}}, builtIn: []string{"fes.spectrum"}}
	storePath := filepath.Join(t.TempDir(), "room.json")
	open := func(model string) *Instance {
		r := loadCoreScreen(t, svc, "", spectrum.CoreID, Options{StorePath: storePath, Local: &fakeLocalCores{cores: []localcores.Core{spectrum}}, CorePresentations: presented})
		f := stepUntil(t, r, func(f Frame) bool {
			return coreScreenSettled(f) && frameHas(f, "Turn on") && frameHas(f, "Alpha Rally") && frameHas(f, "GAMES FOR THE ZX SPECTRUM "+model)
		})
		if !frameHas(f, "LB/RB Model") || !frameHas(f, "Turn on the "+model) || !frameHas(f, "48K") || !frameHas(f, "128K/+2") || !frameHas(f, "Sound") || frameHas(f, "set for each game") {
			t.Fatalf("model tabs:\n%s", frameText(f))
		}
		return r
	}
	starts := func(r *Instance, want protocol.KitHostModel) {
		t.Helper()
		for control, kind := range map[string]ActionKind{"power": ActionLaunchCore, "game:1": ActionLaunchCartridge} {
			r.Activate(control)
			if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != kind || acts[0].Model != want {
				t.Fatalf("%s = %+v, want model %+v", control, acts, want)
			}
		}
	}
	r := open("48K")
	starts(r, protocol.KitHostModel{})
	r.Input("filter_next")
	stepUntil(t, r, func(f Frame) bool {
		return frameHas(f, "GAMES FOR THE ZX SPECTRUM 128K/+2") && frameHas(f, "Alpha Rally")
	})
	k128 := protocol.KitHostModel{Value: 1, Name: "ZX Spectrum 128K/+2"}
	starts(r, k128)
	r.Close()
	// The page opens on the model last chosen.
	starts(open("128K/+2"), k128)
}

// A family core keeps its settings per library entry, so the page offers them
// for an entry, not for a folder game: that one starts on the tab's model.
func TestCoreScreenOffersAFamilyCoresSettingsForAnEntry(t *testing.T) {
	presented := func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: "fes.spectrum", FamilyID: "spectrum", Label: "ZX Spectrum", System: "spectrum", CoreClass: corecatalog.ClassComputer,
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".tap"}},
			Options: &coreoptions.Schema{Layout: protocol.MachineModelInterface().ID, Options: []coreoptions.Option{{Key: "model", Label: "Model", Default: "48k",
				Choices: []coreoptions.Choice{{ID: "48k", Label: "ZX Spectrum 48K"}, {ID: "128k", Label: "ZX Spectrum 128K/+2", Value: 1}}}}},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "ZX Spectrum", Media: "Tape"}}}
	}
	spectrum := localcores.Core{CoreID: "fes.spectrum", PackageID: coreZXID, ABI: "fes.computer", Needs: "firmware", Block: "Needs firmware", Cartridge: true}
	folder := hostclient.Game{ID: "spectrum-alpha", Title: "Alpha Rally", System: "spectrum", RootOnline: true, State: "available"}
	for name, tc := range map[string]struct {
		game hostclient.Game
		want bool
	}{"folder game": {folder, false}, "entry": {spectrumGames()[2], true}} {
		t.Run(name, func(t *testing.T) {
			svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{tc.game}}, builtIn: []string{"fes.spectrum"}}
			r := loadCoreScreen(t, svc, "", spectrum.CoreID, Options{Local: &fakeLocalCores{cores: []localcores.Core{spectrum}}, CorePresentations: presented,
				CoreHasSettings: func(string) bool { return true }})
			stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, tc.game.Title) })
			r.TakeFirmwareInfo()
			r.Input("details")
			f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Firmware / BIOS") })
			if frameHas(f, "Core settings") != tc.want {
				t.Fatalf("Core settings offered: %v\n%s", !tc.want, frameText(f))
			}
		})
	}
}

// A computer whose own firmware file is in its system's BIOS folder is ready:
// the host takes the file at launch, so the page doesn't ask for it.
func TestCoreScreenTakesFirmwareFromTheBIOSFolder(t *testing.T) {
	c64 := localcores.Core{CoreID: "fes.c64", PackageID: coreZXID, Name: "C64", ABI: "fes.computer", Needs: "firmware", Block: "Needs firmware", FirmwareSize: 20480}
	presented := func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: "fes.c64", FamilyID: "c64", Label: "Commodore 64", System: "c64",
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".d64", ".prg"}},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Commodore 64", Media: "Disk .d64"}}}
	}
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
			r := loadCoreScreen(t, svc, "", c64.CoreID, Options{Local: &fakeLocalCores{cores: []localcores.Core{c64}}, CorePresentations: presented})
			f := stepUntil(t, r, coreScreenSettled)
			f = stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Needs its firmware files") == tc.asks })
			if frameHas(f, "Needs its firmware files") != tc.asks {
				t.Fatalf("firmware ask = %v:\n%s", !tc.asks, frameText(f))
			}
		})
	}
}

// A disc system whose BIOS is missing isn't called ready, on its own page or
// on Home. Its package looks startable, as the host reads the BIOS.
func TestASystemWithoutItsBIOSIsNotReady(t *testing.T) {
	psx := localcores.Core{CoreID: "mister.psx", PackageID: coreZXID, Name: "PlayStation", ABI: "mister.shell", Needs: "media", Launchable: true}
	presented := func() []corecatalog.CoreV2 {
		return []corecatalog.CoreV2{{CoreID: psx.CoreID, FamilyID: "psx", Label: "PlayStation", System: "psx", CoreClass: corecatalog.ClassConsole,
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "PlayStation", Media: "Disc"}}}
	}
	for _, missing := range [][]string{nil, {psx.CoreID}} {
		svc := &homeServices{missingBIOS: missing}
		word, other := "Ready", "Needs BIOS"
		if missing != nil {
			word, other = other, word
		}
		options := Options{Local: &fakeLocalCores{cores: []localcores.Core{psx}}, CorePresentations: presented}
		r := loadCoreScreen(t, svc, "", psx.CoreID, options)
		f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, word) })
		if !frameHas(f, word) || frameHas(f, other) {
			t.Fatalf("missing %v, system page:\n%s", missing, frameText(f))
		}

		options.Services, options.Width, options.Height = svc, 1280, 720
		options.StorePath = filepath.Join(t.TempDir(), "home.state.json")
		home := newRoom(t, examplePack(t, "example.home"), options)
		if err := home.Load(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(home.Close)
		home.Input("filter_next")
		stepUntil(t, home, func(f Frame) bool { return frameHas(f, "Consoles  1") })
		home.Hover("class:2")
		home.Input("right")
		stepUntil(t, home, func(Frame) bool {
			d := home.Destination()
			return d.CoreID == psx.CoreID && d.Availability != AvailChecking && (d.Status == "Add your PlayStation BIOS to play") == (missing != nil)
		})
	}
}

// A core whose firmware the host has needs no setup: Start launches it, and
// setup stays in the menu for a ROM of the player's own.
func TestCoreScreenStartsACoreWithBuiltInFirmware(t *testing.T) {
	st := localcores.Core{CoreID: "fes.atari-st", PackageID: coreZXID, Name: "Atari ST", ABI: "fes.computer", Needs: "firmware", Block: "Needs firmware"}
	svc := &homeServices{builtIn: []string{"fes.atari-st"}}
	r := loadCoreScreen(t, svc, "", st.CoreID, Options{Local: &fakeLocalCores{cores: []localcores.Core{st}}})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Ready") })
	if frameHas(f, "Set up the ") || frameHas(f, st.Block) {
		t.Fatalf("asks for setup:\n%s", frameText(f))
	}
	r.Activate("start")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunchCore || acts[0].PackageID != coreZXID {
		t.Fatalf("Start = %+v", acts)
	}
	r.Input("details")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Set up system") })
}

// A kit inventory read before the cartridge core was listed does not stick:
// returning to the view reads it again and lists the folder games.
func TestCoreScreenRereadsTheCartridgeInventoryOnResume(t *testing.T) {
	svc := &fakeServices{games: []hostclient.Game{{ID: "sms-alpha", Title: "Alpha Rally", System: "sms", RootOnline: true, State: "available"}}}
	local := &fakeLocalCores{}
	r := loadCoreScreen(t, svc, "", "fes.sms", Options{Local: local})
	f := stepUntil(t, r, coreScreenSettled)
	if frameHas(f, "Alpha Rally") {
		t.Fatalf("listed a cartridge before any cartridge core:\n%s", frameText(f))
	}
	local.mu.Lock()
	local.cores = []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true}}
	local.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha Rally") })
}

// An installed kit core that no library entry names (an arcade core with
// its game built in) starts from its package, as the old Arcade shelf did;
// one the kit can't start says why and offers no Start.
func TestCoreScreenStartsAnInstalledCoreWithNoLibraryEntry(t *testing.T) {
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Launchable: true}}}
	r := loadCoreScreen(t, &fakeServices{}, "", "fes.sms", Options{Local: local})
	f := stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Ready") })
	if frameHas(f, "Set up the") || frameHas(f, "No games yet") || !frameHas(f, "Start") {
		t.Fatalf("installed core with no library entry:\n%s", frameText(f))
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionLaunchCore || acts[0].PackageID != coreZXID || acts[0].FamilyLabel == "" {
		t.Fatalf("Start on an installed core = %+v", acts)
	}

	local = &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Block: "Needs its ROM set."}}}
	r = loadCoreScreen(t, &fakeServices{}, "", "fes.sms", Options{Local: local})
	f = stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Needs its ROM set.") })
	if frameHas(f, "Set up the") {
		t.Fatalf("blocked installed core:\n%s", frameText(f))
	}
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("Start on a blocked core = %+v", acts)
	}
}

// The local package action cannot supply the DS card or its backup size.
// Even with a reachable host the player needs to pick a game first.
func TestCoreScreenNDSRequiresCardSelection(t *testing.T) {
	d := corepackage.Descriptor{
		Format: 2, Core: corepackage.Core{ID: protocol.NDSCore, Name: "Nintendo DS"},
		Target: corepackage.Target{Platform: "de25_nano", ProgrammingProfile: protocol.NDSProfile},
		ABI:    corepackage.Contract{ID: protocol.ComputerABIID, Major: 1},
		Interfaces: []corepackage.Interface{
			{ID: protocol.NDSLoaderInterface, Major: 1, Required: true},
			{ID: "fes.memory.hps-ddr", Major: 1, Required: true},
			{ID: "fes.fabric.de25-hps-window", Major: 1, Required: true},
			{ID: "fes.capture.de25-native", Major: 1},
		},
	}
	if !protocol.DeclaresNDS(d) {
		t.Fatal("missing DS package contract")
	}
	core := localcores.FromInspection(corepackage.Inspection{PackageID: coreZXID, Descriptor: d}, "/installed/package")
	local := &fakeLocalCores{cores: []localcores.Core{core}}
	r := loadCoreScreen(t, &homeServices{}, "", protocol.NDSCore, Options{Local: local})
	f := stepUntil(t, r, coreScreenSettled)
	if core.Launchable || !frameHas(f, "paired launcher") || frameHas(f, "Ready") ||
		frameHas(f, "Cassette") || frameHas(f, "Set it up") {
		t.Errorf("DS package with no card: %+v\n%s", core, frameText(f))
	}
	r.Activate("start")
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("DS start without a card: %+v", acts)
	}
}

// gatedGames holds the reads of a list's titles while gate is set, as a slow
// host does when the list is read again.
type gatedGames struct {
	*fakeServices
	mu   sync.Mutex
	gate chan struct{}
}

// windowGates holds title windows by offset, when set, so they can arrive
// out of order.
type windowGates struct {
	c64ServicesWithEmptyHardware
	mu sync.Mutex
	at map[int]chan struct{}
}

func (g *windowGates) QueryWindow(ctx context.Context, wq GameWindowQuery) (GameWindowPage, error) {
	g.mu.Lock()
	gate := g.at[wq.Offset]
	g.mu.Unlock()
	if gate != nil && wq.Query.CoreEntryKind != "machine" {
		<-gate
	}
	return fallbackQueryWindow(ctx, g.Services, wq, 10000)
}

func (g *gatedGames) QueryGames(ctx context.Context, q hostclient.GameListQuery, max int) ([]hostclient.Game, bool, error) {
	g.mu.Lock()
	gate := g.gate
	g.mu.Unlock()
	if gate != nil && q.CoreEntryKind != "machine" {
		<-gate
	}
	return g.fakeServices.QueryGames(ctx, q, max)
}

// A start pressed while the list is being read again (back from Get More
// after an update) starts the game once its row is back, not on a second
// press.
func TestCoreScreenStartPressedWhileTheListRereadsStartsTheGame(t *testing.T) {
	// The machine's own row stays while the titles are read again, so the
	// cursor rests on a title row that is not back yet.
	svc := &gatedGames{fakeServices: &fakeServices{games: []hostclient.Game{
		machineEntry("gb-machine", "mister.gameboy", ""),
		{ID: "gb-alpha", Title: "Alpha Rally", System: "gb", RootOnline: true, State: "available"},
	}}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "mister.gameboy", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "mister.gameboy", Options{Local: local, CorePresentations: gameBoyPresentations})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha Rally") })
	gate := make(chan struct{})
	svc.mu.Lock()
	svc.gate = gate
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "Alpha Rally") })
	r.Input("select")
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("started before the row was back: %+v", acts)
	}
	svc.mu.Lock()
	svc.gate = nil
	svc.mu.Unlock()
	close(gate)
	var started []Action
	stepUntil(t, r, func(Frame) bool {
		for _, a := range r.TakeActions() {
			if a.Kind == ActionLaunchCartridge {
				started = append(started, a)
			}
		}
		return len(started) > 0
	})
	if started[0].GameID != "gb-alpha" {
		t.Fatalf("start after the reread = %+v", started)
	}
}

// A rescan that adds a title before the chosen game moves its row; the kept
// start still finds it by id.
func TestCoreScreenStartKeptForTheRereadFollowsTheGamesNewRow(t *testing.T) {
	svc := &gatedGames{fakeServices: &fakeServices{games: []hostclient.Game{
		machineEntry("gb-machine", "mister.gameboy", ""),
		{ID: "gb-alpha", Title: "Alpha Rally", System: "gb", RootOnline: true, State: "available"},
	}}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "mister.gameboy", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "mister.gameboy", Options{Local: local, CorePresentations: gameBoyPresentations})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha Rally") })
	gate := make(chan struct{})
	svc.mu.Lock()
	svc.gate = gate
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "Alpha Rally") })
	r.Input("select")
	svc.mu.Lock()
	svc.games = []hostclient.Game{
		machineEntry("gb-machine", "mister.gameboy", ""),
		{ID: "gb-aardvark", Title: "Aardvark", System: "gb", RootOnline: true, State: "available"},
		{ID: "gb-alpha", Title: "Alpha Rally", System: "gb", RootOnline: true, State: "available"},
	}
	svc.gate = nil
	svc.mu.Unlock()
	close(gate)
	var started []Action
	stepUntil(t, r, func(Frame) bool {
		for _, a := range r.TakeActions() {
			if a.Kind == ActionLaunchCartridge {
				started = append(started, a)
			}
		}
		return len(started) > 0
	})
	if started[0].GameID != "gb-alpha" {
		t.Fatalf("started %+v", started)
	}
}

// A press made after moving during the reread is for the row moved to, not
// the saved place the list was looking for.
func TestCoreScreenStartAfterAMoveDuringTheRereadIsForTheNewRow(t *testing.T) {
	svc := &gatedGames{fakeServices: &fakeServices{games: []hostclient.Game{
		machineEntry("gb-machine", "mister.gameboy", ""),
		{ID: "gb-alpha", Title: "Alpha Rally", System: "gb", RootOnline: true, State: "available"},
		{ID: "gb-beta", Title: "Beta Racer", System: "gb", RootOnline: true, State: "available"},
	}}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "mister.gameboy", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "mister.gameboy", Options{Local: local, CorePresentations: gameBoyPresentations})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Beta Racer") })
	r.Input("down")
	stepUntil(t, r, func(Frame) bool { return true })
	gate := make(chan struct{})
	svc.mu.Lock()
	svc.gate = gate
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "Beta Racer") })
	r.Input("up")
	r.Input("select")
	svc.mu.Lock()
	svc.gate = nil
	svc.mu.Unlock()
	close(gate)
	var started []Action
	stepUntil(t, r, func(Frame) bool {
		for _, a := range r.TakeActions() {
			if a.Kind == ActionLaunchCartridge || a.Kind == ActionLaunch {
				started = append(started, a)
			}
		}
		return len(started) > 0
	})
	if started[0].Kind != ActionLaunchCartridge || started[0].GameID != "gb-alpha" {
		t.Fatalf("started %+v", started)
	}
}

// A start kept for a row in a window that is still being read waits for that
// window, though another window arrives first.
func TestCoreScreenStartKeptForTheRereadWaitsForItsWindow(t *testing.T) {
	// Fifty A titles fill the first window; the B titles start the second.
	games := []hostclient.Game{machineEntry("gb-machine", "mister.gameboy", "")}
	for i := 1; i <= 60; i++ {
		id, title := fmt.Sprintf("gb-a%02d", i), fmt.Sprintf("Alpha %02d", i)
		if i > 50 {
			id, title = fmt.Sprintf("gb-b%02d", i-50), fmt.Sprintf("Bravo %02d", i-50)
		}
		games = append(games, hostclient.Game{ID: id, Title: title, System: "gb", RootOnline: true, State: "available"})
	}
	svc := &windowGates{c64ServicesWithEmptyHardware: c64ServicesWithEmptyHardware{Services: &fakeServices{games: games}}}
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "mister.gameboy", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "mister.gameboy", Options{Local: local, CorePresentations: gameBoyPresentations})
	stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha 01") })
	// The letter jump puts the cursor on Bravo 01, the second window's first row.
	r.Input("sort")
	stepUntil(t, r, func(f Frame) bool { return frameHas(f, "Bravo 01") })
	// Down and back up saves Bravo 01 as the place to reopen on.
	for _, cmd := range []string{"down", "up"} {
		r.Input(cmd)
		stepUntil(t, r, func(Frame) bool { return true })
	}
	first, second := make(chan struct{}), make(chan struct{})
	svc.mu.Lock()
	svc.at = map[int]chan struct{}{0: first, 50: second}
	svc.mu.Unlock()
	r.Resume()
	stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "Bravo 01") })
	r.Input("up")
	r.Input("select")
	svc.mu.Lock()
	svc.at = nil
	svc.mu.Unlock()
	close(second)
	frames := 0
	stepUntil(t, r, func(Frame) bool { frames++; return frames > 20 })
	if acts := r.TakeActions(); len(acts) != 0 {
		t.Fatalf("started before its window: %+v", acts)
	}
	close(first)
	var started []Action
	stepUntil(t, r, func(Frame) bool {
		for _, a := range r.TakeActions() {
			if a.Kind == ActionLaunchCartridge || a.Kind == ActionLaunch {
				started = append(started, a)
			}
		}
		return len(started) > 0
	})
	if started[0].Kind != ActionLaunchCartridge || started[0].GameID != "gb-a50" {
		t.Fatalf("started %+v", started)
	}
}

// A start kept for the reread is for that game: another title that takes its
// row (a rescan removed it) is not started, and a move cancels the start.
func TestCoreScreenStartKeptForTheRereadIsForThatGame(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after func(r *Instance, svc *gatedGames)
	}{
		{"game removed by a rescan", func(r *Instance, svc *gatedGames) {
			svc.mu.Lock()
			svc.games = []hostclient.Game{
				machineEntry("gb-machine", "mister.gameboy", ""),
				{ID: "gb-beta", Title: "Beta Racer", System: "gb", RootOnline: true, State: "available"},
			}
			svc.mu.Unlock()
		}},
		{"moved up to the machine row", func(r *Instance, _ *gatedGames) { r.Input("up") }},
		{"pointer on the machine row", func(r *Instance, _ *gatedGames) { r.Hover("game:1") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &gatedGames{fakeServices: &fakeServices{games: []hostclient.Game{
				machineEntry("gb-machine", "mister.gameboy", ""),
				{ID: "gb-alpha", Title: "Alpha Rally", System: "gb", RootOnline: true, State: "available"},
			}}}
			local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "mister.gameboy", PackageID: coreZXID, Cartridge: true}}}
			r := loadCoreScreen(t, svc, "", "mister.gameboy", Options{Local: local, CorePresentations: gameBoyPresentations})
			stepUntil(t, r, func(f Frame) bool { return coreScreenSettled(f) && frameHas(f, "Alpha Rally") })
			gate := make(chan struct{})
			svc.mu.Lock()
			svc.gate = gate
			svc.mu.Unlock()
			r.Resume()
			stepUntil(t, r, func(f Frame) bool { return !frameHas(f, "Alpha Rally") })
			r.Input("select")
			tc.after(r, svc)
			svc.mu.Lock()
			svc.gate = nil
			svc.mu.Unlock()
			close(gate)
			want := "Alpha Rally"
			if tc.name == "game removed by a rescan" {
				want = "Beta Racer"
			}
			stepUntil(t, r, func(f Frame) bool { return frameHas(f, want) })
			frames := 0
			stepUntil(t, r, func(Frame) bool {
				for _, a := range r.TakeActions() {
					if a.Kind == ActionLaunchCartridge || a.Kind == ActionLaunch {
						t.Fatalf("started %+v", a)
					}
				}
				frames++
				return frames > 30
			})
		})
	}
}

// Core settings is in the menu of a core that has any, for the chosen game.
func TestCoreScreenMenuOpensCoreSettings(t *testing.T) {
	for _, has := range []bool{true, false} {
		r := loadCoreScreen(t, &fakeServices{games: spectrumGames()}, "", "fes.spectrum",
			Options{CoreHasSettings: func(id string) bool { return has && id == "fes.spectrum" }})
		stepUntil(t, r, coreScreenSettled)
		r.TakeFirmwareInfo()
		r.Input("details")
		f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "About the 48K") })
		if frameHas(f, "Core settings") != has {
			t.Fatalf("has settings %v:\n%s", has, frameText(f))
		}
		if !has {
			continue
		}
		r.Input("down")
		r.Input("down")
		r.Input("select")
		if acts := r.TakeActions(); len(acts) != 1 || acts[0].Kind != ActionCoreSettings || acts[0].CoreID != "fes.spectrum" || acts[0].GameID == "" || acts[0].Title == "" {
			t.Fatalf("Core settings: %+v", acts)
		}
		if r.Modal() {
			t.Fatal("the menu stayed open")
		}
	}
}
