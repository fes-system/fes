package tenfoot

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// holdReply makes the host hold its replies to path while the returned gate is
// set, and count the requests that wait.
func holdReply(h *roomHost, path string) *atomic.Bool {
	held := &atomic.Bool{}
	rest := h.server.Config.Handler
	h.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for r.URL.Path == path && held.Load() && r.Context().Err() == nil {
			time.Sleep(2 * time.Millisecond)
		}
		rest.ServeHTTP(w, r)
	})
	return held
}

// admitComputer makes the host list a machine for one core, as it does for a
// computer the player has set up.
func admitComputer(h *roomHost, coreID string) {
	rest := h.server.Config.Handler
	h.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/library/hardware" {
			_, _ = fmt.Fprintf(w, `{"machines":[],"computers":[{"game_id":"machine","title":"Machine","core_id":%q,"ready":true}]}`, coreID)
			return
		}
		rest.ServeHTTP(w, r)
	})
}

func startOnSystems(t *testing.T, host *roomHost) *App {
	t.Helper()
	host.games = newHomeGames()
	host.noCovers = true
	app := startHomeLoungeOn(t, host, t.TempDir(), &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
	waitFor(t, app, "games shelf", func(s Snapshot) bool { return roomTextHas(s, "JETPAC") })
	app.HandleCommand(CmdFilterNext, time.Now())
	return app
}

func focusTile(t *testing.T, app *App, label string) Snapshot {
	t.Helper()
	for i := 0; i < 8; i++ {
		if s := app.Snapshot(); s.Room.Destination.Label == label {
			return s
		}
		app.HandleCommand(CmdDown, time.Now())
	}
	t.Fatalf("no tile %q", label)
	return Snapshot{}
}

// Deano, 2026-12-30: "clicking on Neo Geo, a system I hadn't been in recently
// was ignored until I did it again". Coming back to Home reads every system
// again, and a press or click meanwhile was dropped without a word.
func TestPressAfterComingBackToHomeIsCarriedOut(t *testing.T) {
	for _, click := range []bool{false, true} {
		t.Run(fmt.Sprintf("click=%v", click), func(t *testing.T) {
			host := newRoomHost(t)
			admitComputer(host, "fes.zx81")
			held := holdReply(host, "/api/v1/library/hardware")
			defer held.Store(false)
			app := startOnSystems(t, host)
			waitFor(t, app, "settled wall", func(s Snapshot) bool { return s.Room.Destination.Availability == rooms.AvailUnavailable })
			focusTile(t, app, "Sinclair ZX81")
			waitFor(t, app, "ready tile", func(s Snapshot) bool { return s.Room.Destination.Availability == rooms.AvailReady })
			app.HandleCommand(CmdSelect, time.Now())
			waitFor(t, app, "system view", func(s Snapshot) bool { return s.Room.ID == coreRoomID })
			held.Store(true)
			app.HandleCommand(CmdBack, time.Now())
			s := waitFor(t, app, "Home checking", func(s Snapshot) bool {
				return s.Room.ID == defaultHomeID && s.Room.Destination.Availability == rooms.AvailChecking
			})
			if click {
				clickRoomHit(t, app, s, tileOf(t, app, "Sinclair ZX81"))
			} else {
				app.HandleCommand(CmdSelect, time.Now())
			}
			if s := app.Snapshot(); s.Room.Answer == "" {
				t.Fatal("no answer to the press")
			}
			held.Store(false)
			waitFor(t, app, "the system opened by one press", func(s Snapshot) bool { return s.Room.ID == coreRoomID })
		})
	}
}

// tileOf is the hit region Home gives the tile in focus.
func tileOf(t *testing.T, app *App, label string) string {
	t.Helper()
	for i := 1; i < 20; i++ {
		id := fmt.Sprintf("tile:%d", i)
		app.mu.Lock()
		app.room.Hover(id)
		found := app.roomDestinationLocked().Label == label
		app.mu.Unlock()
		if found {
			return id
		}
	}
	t.Fatalf("no tile %q", label)
	return ""
}

// A press on a system that is still being checked is kept and carried out,
// and says so meanwhile.
func TestPressWhileCheckingIsCarriedOut(t *testing.T) {
	for _, move := range []bool{false, true} {
		t.Run(fmt.Sprintf("move=%v", move), func(t *testing.T) {
			host := newRoomHost(t)
			admitComputer(host, "fes.zx81")
			held := holdReply(host, "/api/v1/library/hardware")
			held.Store(true)
			defer held.Store(false)
			app := startOnSystems(t, host)
			focusTile(t, app, "Sinclair ZX81")
			app.HandleCommand(CmdSelect, time.Now())
			s := app.Snapshot()
			if s.Room.ID != defaultHomeID || s.Room.Answer == "" || !s.Room.WaitAck {
				t.Fatalf("no answer to the press: %q %+v", s.Room.Answer, s.Room.Destination)
			}
			writeHomeScreenshot(t, s, "press-checking")
			if move {
				app.HandleCommand(CmdUp, time.Now())
			}
			held.Store(false)
			if !move {
				waitFor(t, app, "the system opened by the first press", func(s Snapshot) bool { return s.Room.ID == coreRoomID })
				return
			}
			waitFor(t, app, "checked wall", func(s Snapshot) bool { return s.Room.Destination.Availability != rooms.AvailChecking })
			for i := 0; i < 10; i++ {
				app.Tick(time.Now())
			}
			if s := app.Snapshot(); s.Room.ID != defaultHomeID {
				t.Fatalf("a press the player left behind opened %s", s.Room.ID)
			}
		})
	}
}

// Any refusal a press leaves in the status line is on Home's screen too,
// until the next press.
func TestRefusedPressIsShownOnHome(t *testing.T) {
	app, _ := startNewHome(t, 1280, 720)
	waitFor(t, app, "games shelf", func(s Snapshot) bool { return roomTextHas(s, "JETPAC") })
	const reason = "Plug in a controller first."
	app.mu.Lock()
	app.pressRoomLocked(func() { app.status = reason })
	app.mu.Unlock()
	s := app.Snapshot()
	if s.Room.Answer != reason {
		t.Fatalf("answer %q", s.Room.Answer)
	}
	writeHomeScreenshot(t, s, "press-refused")
	app.HandleCommand(CmdRight, time.Now())
	if s := app.Snapshot(); s.Room.Answer != "" {
		t.Fatalf("answer stays after the next press: %q", s.Room.Answer)
	}
}

// An empty group of systems, or an empty filter, says so when A is pressed.
func TestPressOnAnEmptyListSaysSo(t *testing.T) {
	for _, tc := range []struct {
		name string
		to   []Command
		want string
	}{
		{"systems", []Command{CmdFilterNext, CmdLeft, CmdDown, CmdDown}, "Nothing here yet. Get More has systems to install."},
		{"games", []Command{CmdLeft, CmdDown, CmdDown, CmdDown, CmdDown, CmdDown}, "No games here yet."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := startNewHome(t, 1280, 720)
			waitFor(t, app, "games shelf", func(s Snapshot) bool { return roomTextHas(s, "JETPAC") && roomTextHas(s, "Ready") })
			for _, cmd := range tc.to {
				app.HandleCommand(cmd, time.Now())
				time.Sleep(20 * time.Millisecond)
				app.Tick(time.Now())
			}
			settle(app)
			app.HandleCommand(CmdSelect, time.Now())
			if s := app.Snapshot(); s.Room.Answer != tc.want {
				t.Fatalf("answer %q, want %q", s.Room.Answer, tc.want)
			}
		})
	}
}

// While a game is prepared the buttons wait, so the launch box is up from
// the press on, not only once the launch starts.
func TestPreparingAGameShowsTheLaunchBox(t *testing.T) {
	host := newRoomHost(t)
	held := holdReply(host, "/api/v1/library/local-core-entry")
	held.Store(true)
	defer held.Store(false)
	host.games = newHomeGames()
	host.noCovers = true
	app := startHomeLoungeOn(t, host, t.TempDir(), &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
	waitFor(t, app, "games shelf", func(s Snapshot) bool { return roomTextHas(s, "JETPAC") })
	app.mu.Lock()
	app.kitHost = true
	app.startKitHostEntryLocked([]string{strings.Repeat("a", 64)}, "manic-miner", "Manic Miner", false, false, protocol.KitHostModel{})
	app.mu.Unlock()
	s := app.Snapshot()
	if box := launchOverlayCopy(s); !box.Visible || box.Title != "Manic Miner" || box.Hint != "" {
		t.Fatalf("box %+v", box)
	}
	writeHomeScreenshot(t, s, "press-preparing")
	held.Store(false)
	waitFor(t, app, "preparation over", func(s Snapshot) bool { return s.Prepare.StartedAt.IsZero() })
}

var legendPart = regexp.MustCompile(`^(A|B|X|Y|LB/RB) \S`)

var legendCommands = map[string]Command{"A": CmdSelect, "B": CmdBack, "X": CmdSortCycle, "Y": CmdSearch, "LB/RB": CmdFilterNext}

// hintedButtons is the buttons the screen's legend names.
func hintedButtons(s Snapshot) []string {
	var texts []string
	if s.Detail.Open {
		texts = []string{s.Detail.Hint}
	} else {
		for _, op := range s.Room.Frame.Ops {
			texts = append(texts, op.Text)
		}
	}
	var out []string
	for _, text := range texts {
		if !legendPart.MatchString(text) {
			continue
		}
		for _, part := range strings.Split(text, "  ") {
			if part = strings.TrimSpace(part); legendPart.MatchString(part) {
				out = append(out, strings.Fields(part)[0])
			}
		}
	}
	return out
}

// onScreen is what a player can tell apart: the room, its words, what is
// selected, and what the launcher shows over it.
func onScreen(s Snapshot) string {
	var b strings.Builder
	fmt.Fprintln(&b, s.Room.ID, s.Room.Answer, s.GPUParked, s.Session.State, s.Launch.Phase, s.Settings.Open, s.Detail.Open, s.Detail.RemoveConfirm, s.Room.Choice.Open, s.FirmwareCard.Open, s.FirmwarePicker.Open, launchOverlayVisible(s), s.Room.Destination.Label, s.Room.Destination.Kind)
	for _, op := range s.Room.Frame.Ops {
		if op.Text != "" {
			fmt.Fprintln(&b, op.Text)
		}
	}
	return b.String()
}

// Every button a screen's legend names does something the player can see.
func TestEveryHintedButtonAnswers(t *testing.T) {
	press := func(cmds ...Command) func(*testing.T, *App) {
		return func(t *testing.T, app *App) {
			for _, cmd := range cmds {
				app.HandleCommand(cmd, time.Now())
				time.Sleep(20 * time.Millisecond)
				app.Tick(time.Now())
			}
		}
	}
	screens := []struct {
		name string
		to   func(*testing.T, *App)
		want string // buttons its legend must name
	}{
		{"game with two versions", press(), "A Y X LB/RB"},
		{"game with one version", press(CmdRight), "A Y X LB/RB"},
		{"game that can't start", press(CmdDown, CmdRight), "A Y X LB/RB"},
		{"filter", press(CmdLeft), "A X LB/RB"},
		{"empty filter", press(CmdLeft, CmdDown, CmdDown, CmdDown, CmdDown, CmdDown), "LB/RB"},
		{"search", press(CmdLeft, CmdUp), "A LB/RB"},
		{"continue", press(CmdUp), "A Y X LB/RB"},
		{"menu", press(CmdUp, CmdUp), "A LB/RB"},
		{"details", press(CmdRight, CmdSearch), "A B"},
		{"systems", press(CmdFilterNext), "A LB/RB"},
		{"system classes", press(CmdFilterNext, CmdLeft), "A LB/RB"},
		{"no system of a class", press(CmdFilterNext, CmdLeft, CmdDown, CmdDown), "LB/RB"},
		{"game info", press(CmdSelect), "A X Y B"},
		{"game info of a game that can't start", press(CmdDown, CmdRight, CmdSelect), "A X B"},
		{"system view", press(CmdFilterNext, CmdDown, CmdDown, CmdDown, CmdSelect, CmdBack), ""},
	}
	open := func(t *testing.T, to func(*testing.T, *App)) (*App, Snapshot) {
		host := newRoomHost(t)
		host.games = newHomeGames()
		host.noCovers = true
		host.recents = []hostclient.Game{host.games[0], host.games[2]}
		app := startHomeLoungeOn(t, host, t.TempDir(), &fakeLocalCores{cores: homeFixtureCores()}, 1280, 720, false)
		waitFor(t, app, "games shelf", func(s Snapshot) bool {
			return roomTextHas(s, "JETPAC") && roomTextHas(s, "Ready") && roomTextHas(s, "A Choose  Y Info")
		})
		for i := 0; i < 20; i++ {
			time.Sleep(5 * time.Millisecond)
			app.Tick(time.Now())
		}
		to(t, app)
		return app, settle(app)
	}
	for _, screen := range screens {
		t.Run(screen.name, func(t *testing.T) {
			t.Parallel()
			_, s := open(t, screen.to)
			writeHomeScreenshot(t, s, "legend-"+strings.ReplaceAll(screen.name, " ", "-"))
			buttons := hintedButtons(s)
			if got := strings.Join(buttons, " "); screen.want != "" && got != screen.want {
				t.Errorf("legend names %q, want %q", got, screen.want)
			}
			if len(buttons) == 0 {
				t.Fatal("no legend")
			}
			for _, button := range buttons {
				app, before := open(t, screen.to)
				app.HandleCommand(legendCommands[button], time.Now())
				if onScreen(settle(app)) == onScreen(before) {
					t.Errorf("%s does nothing", button)
				}
			}
		})
	}
}

// settle lets the room's reads come in.
func settle(app *App) Snapshot {
	for i := 0; i < 30; i++ {
		time.Sleep(5 * time.Millisecond)
		app.Tick(time.Now())
	}
	return app.Snapshot()
}
