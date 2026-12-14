package tenfoot

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestCommandFromLogical(t *testing.T) {
	t.Parallel()
	a, _ := remoteinput.NormalizeGamepad("a", true)
	if CommandFromLogical(a) != CmdSelect {
		t.Fatalf("A %s", CommandFromLogical(a))
	}
	if LogicalFromButton(ButtonSouth) != remoteinput.ButtonA || ButtonFromLogical(remoteinput.ButtonA) != ButtonSouth {
		t.Fatal("south/A roundtrip")
	}
	b, _ := remoteinput.NormalizeGamepad("b", true)
	if CommandFromLogical(b) != CmdBack {
		t.Fatalf("B %s", CommandFromLogical(b))
	}
	start, _ := remoteinput.NormalizeGamepad("start", true)
	if CommandFromLogical(start) != CmdQuit {
		t.Fatal("start")
	}
	selectPress, _ := remoteinput.NormalizeGamepad("select", true)
	if CommandFromLogical(selectPress) != CmdLayoutCycle {
		t.Fatal("select")
	}
}

func TestCommandFromGamepadButtons(t *testing.T) {
	t.Parallel()
	cases := map[Button]Command{
		ButtonDPadUp:        CmdUp,
		ButtonDPadDown:      CmdDown,
		ButtonDPadLeft:      CmdLeft,
		ButtonDPadRight:     CmdRight,
		ButtonSouth:         CmdSelect,
		ButtonEast:          CmdBack,
		ButtonStart:         CmdQuit,
		ButtonBack:          CmdLayoutCycle,
		ButtonWest:          CmdSortCycle,
		ButtonNorth:         CmdSearch,
		ButtonLeftShoulder:  CmdFilterPrev,
		ButtonRightShoulder: CmdFilterNext,
	}
	for button, want := range cases {
		if got := CommandFromButton(button); got != want {
			t.Fatalf("button %d = %s want %s", button, got, want)
		}
	}
}

// Essential room actions (docs/rooms-experience.md §3) must have a tap or
// key route. Long-press may add a shortcut; it must not be the only route.
// See docs/rooms-controller-bindings.md.
func TestEssentialRoomActionsHaveTapRoutes(t *testing.T) {
	t.Parallel()
	if CommandFromButton(ButtonDPadUp) != CmdUp || CommandFromButton(ButtonDPadDown) != CmdDown ||
		CommandFromButton(ButtonDPadLeft) != CmdLeft || CommandFromButton(ButtonDPadRight) != CmdRight {
		t.Fatal("direction d-pad")
	}
	if CommandFromButton(ButtonSouth) != CmdSelect {
		t.Fatal("confirm south/A")
	}
	if CommandFromButton(ButtonEast) != CmdBack {
		t.Fatal("back east/B")
	}
	if CommandFromKey("up") != CmdUp || CommandFromKey("down") != CmdDown ||
		CommandFromKey("left") != CmdLeft || CommandFromKey("right") != CmdRight {
		t.Fatal("direction arrows")
	}
	if CommandFromKey("return") != CmdSelect || CommandFromKey("space") != CmdSelect {
		t.Fatal("confirm keyboard")
	}
	if CommandFromKey("escape") != CmdBack || CommandFromKey("backspace") != CmdBack {
		t.Fatal("back keyboard")
	}
	if CommandFromKey("o") != CmdSettings {
		t.Fatal("system menu keyboard (SDL GUIDE maps to CmdSettings in sdl.go)")
	}
	if longPressCommand(CmdSelect) == CmdSelect || longPressCommand(CmdBack) == CmdBack {
		t.Fatal("long-press must not replace the tap essential action")
	}
	if longPressCommand(CmdSettings) != CmdNone || longPressCommand(CmdUp) != CmdNone {
		t.Fatal("system menu and direction must not be long-press gated")
	}
	if longPressCommand(CmdBack) != CmdHome {
		t.Fatal("hold B remains a Home shortcut, not the only Home route")
	}
}

func TestCommandFromKeyAndStick(t *testing.T) {
	t.Parallel()
	if CommandFromKey("right") != CmdRight || CommandFromKey("return") != CmdSelect {
		t.Fatal("keyboard mapping")
	}
	if CommandFromKey("tab") != CmdTab || CommandFromKey("shift-tab") != CmdTabPrev {
		t.Fatal("tab keyboard mapping")
	}
	if CommandFromKey("s") != CmdStop || CommandFromKey("down") != CmdDown || CommandFromKey("backspace") != CmdBack {
		t.Fatal("stop keyboard mapping")
	}
	if CommandFromKey("[") != CmdFilterPrev || CommandFromKey("]") != CmdFilterNext || CommandFromKey("x") != CmdSortCycle || CommandFromKey("/") != CmdSearch {
		t.Fatal("browse keyboard mapping")
	}
	if CommandFromKey("c") != CmdViewNext || CommandFromKey("v") != CmdFavorite || CommandFromKey("*") != CmdFavorite {
		t.Fatal("collection keyboard mapping")
	}
	if CommandFromKey("-") != CmdSafeAreaOut || CommandFromKey("=") != CmdSafeAreaIn || CommandFromKey("plus") != CmdSafeAreaIn {
		t.Fatal("safe-area keyboard mapping")
	}
	if CommandFromKey("l") != CmdLayoutCycle {
		t.Fatal("layout keyboard mapping")
	}
	if CommandFromKey("o") != CmdSettings {
		t.Fatal("settings keyboard mapping")
	}
	if CommandFromKey("g") != CmdFilters {
		t.Fatal("filters keyboard mapping")
	}
	if CommandFromStick(20000, 0) != CmdRight || CommandFromStick(0, -20000) != CmdUp {
		t.Fatal("stick mapping")
	}
	if CommandFromStick(100, 100) != CmdNone {
		t.Fatal("stick deadzone")
	}
	// Near-diagonal noise must not flip a latched axis.
	if CommandFromStickHeld(20000, 19900, CmdRight) != CmdRight {
		t.Fatal("stick hysteresis hold")
	}
	if CommandFromStickHeld(19900, -20000, CmdUp) != CmdUp {
		t.Fatal("stick hysteresis vertical hold")
	}
	if CommandFromStickHeld(20000, 20000+stickHysteresis, CmdRight) != CmdDown {
		t.Fatal("stick hysteresis switch")
	}
	if CommandFromStickHeld(100, 100, CmdRight) != CmdNone {
		t.Fatal("stick recenter")
	}
	// Latched axis below stickGate must not hand focus to the other axis.
	if CommandFromStickHeld(12000, 17000, CmdRight) != CmdRight {
		t.Fatal("stick latch holds right below gate")
	}
	if CommandFromStickHeld(-12000, 17000, CmdLeft) != CmdLeft {
		t.Fatal("stick latch holds left below gate")
	}
	if CommandFromStickHeld(17000, 12000, CmdDown) != CmdDown {
		t.Fatal("stick latch holds down below gate")
	}
	if CommandFromStickHeld(17000, -12000, CmdUp) != CmdUp {
		t.Fatal("stick latch holds up below gate")
	}
	if CommandFromStickHeld(12000, 12000+stickHysteresis, CmdRight) != CmdDown {
		t.Fatal("stick latch still switches on hysteresis")
	}
}

func TestRepeaterFiresAfterDelay(t *testing.T) {
	t.Parallel()
	var r Repeater
	now := time.Unix(0, 0)
	if got := r.Down(CmdRight, now); got != CmdRight {
		t.Fatalf("down = %s", got)
	}
	if got := r.Tick(now.Add(100 * time.Millisecond)); got != CmdNone {
		t.Fatalf("early tick = %s", got)
	}
	if got := r.Tick(now.Add(repeatDelay + time.Millisecond)); got != CmdRight {
		t.Fatalf("repeat = %s", got)
	}
	r.Up(CmdRight)
	if got := r.Tick(now.Add(2 * time.Second)); got != CmdNone {
		t.Fatalf("after up = %s", got)
	}
}

func TestKitHostControllerStartDoesNotQuit(t *testing.T) {
	for _, state := range []string{"idle", "launching", "active", "stopping", "failed"} {
		t.Run(state, func(t *testing.T) {
			app := catalogApp(20)
			app.mu.Lock()
			app.kitHost = true
			app.session.State = state
			app.mu.Unlock()
			held := map[Command]bool{}
			now := time.Unix(100, 0)
			start := CommandFromButton(ButtonStart)
			if applyPressed(app, map[Command]bool{start: true}, held, now) {
				t.Fatal("Start exited the supervised kit launcher")
			}
			if !held[start] {
				t.Fatal("suppressed Start was not tracked until release")
			}
			if applyPressed(app, map[Command]bool{start: true}, held, now.Add(time.Second)) {
				t.Fatal("held Start exited the launcher")
			}
			if applyPressed(app, map[Command]bool{}, held, now.Add(2*time.Second)) || held[start] {
				t.Fatal("Start release did not clear the suppressed command")
			}
		})
	}
	app := catalogApp(20)
	if !applyPressed(app, map[Command]bool{CommandFromButton(ButtonStart): true}, map[Command]bool{}, time.Now()) {
		t.Fatal("desktop Start no longer quits")
	}
}

func TestKitHostMenuChordDoesNotQuitForeignSession(t *testing.T) {
	app := catalogApp(2)
	app.mu.Lock()
	app.kitHost = true
	app.session.State = "active"
	app.healthHave = true
	app.health.Connection.State = "busy"
	app.health.Connection.Owner = "another-host"
	app.mu.Unlock()
	now := time.Unix(100, 0)
	selectCmd, startCmd := CommandFromButton(ButtonBack), CommandFromButton(ButtonStart)
	held := map[Command]bool{}
	if applyPressed(app, map[Command]bool{selectCmd: true}, held, now) ||
		applyPressed(app, map[Command]bool{selectCmd: true, startCmd: true}, held, now.Add(time.Millisecond)) ||
		applyPressed(app, map[Command]bool{selectCmd: true, startCmd: true}, held, now.Add(time.Second)) ||
		applyPressed(app, map[Command]bool{}, held, now.Add(2*time.Second)) {
		t.Fatal("Select+Start exited while another host owned the session")
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.session.State != "active" || app.health.Connection.Owner != "another-host" || app.stopPhase == "stopping" {
		t.Fatalf("foreign session changed: state=%s owner=%s stop=%s", app.session.State, app.health.Connection.Owner, app.stopPhase)
	}
}

func TestKitHostForeignSessionPadChordDoesNotStop(t *testing.T) {
	stopPosts := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/session/stop" {
			stopPosts <- struct{}{}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	app, _ := kitDisplayApp(t, server)

	app.mu.Lock()
	app.kitHost = true
	app.healthHave = true
	app.health.Ready, app.health.TargetReachable = true, true
	app.health.Connection = hostclient.TargetConnection{
		State: "busy", Owner: "fogcast@another-host", TargetID: app.session.TargetID,
		LeaseOwned: false,
	}
	app.kitLeaseHave = true
	app.kitLease = KitLeaseStatus{State: "held", Owner: "fogcast@another-host"}
	if !app.playHIDFailClosedLocked() {
		app.mu.Unlock()
		t.Fatal("busy foreign lease must retain its existing input fence")
	}
	app.mu.Unlock()

	now := time.Unix(200, 0)
	if !app.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now) ||
		!app.HandleLocalPad(padButton(remoteinput.ButtonStart, true), now.Add(time.Millisecond)) {
		t.Fatal("kit did not consume the Select+Start chord")
	}
	app.Tick(now.Add(sessionStopChordHold + time.Millisecond))

	app.mu.Lock()
	phase, fired := app.stopPhase, app.playPadChordFired
	app.mu.Unlock()
	if phase != "idle" {
		t.Fatalf("foreign-session chord state: stop=%q chord_fired=%v", phase, fired)
	}
	select {
	case <-stopPosts:
		t.Fatal("foreign-session chord posted Stop")
	default:
	}
}

func TestKitHostOwnedSessionPadChordStops(t *testing.T) {
	stopPosts := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/stop" {
			http.NotFound(w, r)
			return
		}
		stopPosts <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"idle"}`))
	}))
	t.Cleanup(server.Close)
	app, _ := kitDisplayApp(t, server)
	app.mu.Lock()
	app.kitHost = true
	ownedLocalKeyboardForTest(app)
	app.mu.Unlock()

	now := time.Now()
	app.mu.Lock()
	app.healthObservedAt = now
	app.sessionObservedAt = now
	app.mu.Unlock()
	if !app.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now) ||
		!app.HandleLocalPad(padButton(remoteinput.ButtonStart, true), now.Add(time.Millisecond)) {
		t.Fatal("kit did not consume the Select+Start chord")
	}
	app.Tick(now.Add(sessionStopChordHold + time.Millisecond))
	select {
	case <-stopPosts:
	case <-time.After(3 * time.Second):
		t.Fatal("owned-session chord did not post Stop")
	}
	waitFor(t, app, "owned-session chord stop", func(s Snapshot) bool { return s.Session.State == "idle" })
}

func TestApplyPressedRearmsRemainingDirection(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)

	// Hold Right, also Down, release Down: Right is re-armed without an extra step.
	app := catalogApp(20)
	held := map[Command]bool{}
	if applyPressed(app, map[Command]bool{CmdRight: true}, held, now) {
		t.Fatal("quit")
	}
	now = now.Add(10 * time.Millisecond)
	if applyPressed(app, map[Command]bool{CmdRight: true, CmdDown: true}, held, now) {
		t.Fatal("quit")
	}
	focusAfterBoth := app.Snapshot().Grid.Focus
	if focusAfterBoth <= 1 {
		t.Fatalf("expected right+down focus > 1, got %d", focusAfterBoth)
	}
	now = now.Add(10 * time.Millisecond)
	if applyPressed(app, map[Command]bool{CmdRight: true}, held, now) {
		t.Fatal("quit")
	}
	if app.repeat.Held() != CmdRight {
		t.Fatalf("after release down: held = %s want right", app.repeat.Held())
	}
	if got := app.Snapshot().Grid.Focus; got != focusAfterBoth {
		t.Fatalf("re-arm moved focus %d -> %d", focusAfterBoth, got)
	}
	if got := app.Tick(now.Add(repeatDelay + time.Millisecond)); got != CmdRight {
		t.Fatalf("right repeat = %s", got)
	}

	// Hold Right, also Down, release Right: Down is still held and must keep repeating.
	app = catalogApp(20)
	held = map[Command]bool{}
	now = time.Unix(0, 0)
	if applyPressed(app, map[Command]bool{CmdRight: true}, held, now) {
		t.Fatal("quit")
	}
	now = now.Add(10 * time.Millisecond)
	if applyPressed(app, map[Command]bool{CmdRight: true, CmdDown: true}, held, now) {
		t.Fatal("quit")
	}
	focusAfterBoth = app.Snapshot().Grid.Focus
	now = now.Add(10 * time.Millisecond)
	if applyPressed(app, map[Command]bool{CmdDown: true}, held, now) {
		t.Fatal("quit")
	}
	if app.repeat.Held() != CmdDown {
		t.Fatalf("after release right: held = %s want down", app.repeat.Held())
	}
	if got := app.Snapshot().Grid.Focus; got != focusAfterBoth {
		t.Fatalf("re-arm moved focus %d -> %d", focusAfterBoth, got)
	}
	if got := app.Tick(now.Add(repeatDelay + time.Millisecond)); got != CmdDown {
		t.Fatalf("down repeat = %s", got)
	}
}

func TestApplyPressedSelectWhileHeldDoesNotWalkFocus(t *testing.T) {
	t.Parallel()
	app := catalogApp(20)
	held := map[Command]bool{}
	now := time.Unix(0, 0)
	if applyPressed(app, map[Command]bool{CmdRight: true}, held, now) {
		t.Fatal("quit")
	}
	focus := app.Snapshot().Grid.Focus
	if focus != 1 {
		t.Fatalf("focus after right = %d", focus)
	}
	now = now.Add(10 * time.Millisecond)
	if applyPressed(app, map[Command]bool{CmdRight: true, CmdSelect: true}, held, now) {
		t.Fatal("quit")
	}
	if got := app.Snapshot().Grid.Focus; got != focus {
		t.Fatalf("select while held moved focus %d -> %d", focus, got)
	}
	if app.repeat.Held() != CmdRight {
		t.Fatalf("held after select = %s want right", app.repeat.Held())
	}
	if got := app.Tick(now.Add(50 * time.Millisecond)); got != CmdNone {
		t.Fatalf("select must not restart repeat immediately: %s", got)
	}
	if got := app.Tick(time.Unix(0, 0).Add(repeatDelay + time.Millisecond)); got != CmdRight {
		t.Fatalf("select restarted repeat delay: %s", got)
	}
}

func TestHoldGateSelectShortAndLongPress(t *testing.T) {
	t.Parallel()
	app := catalogApp(5)
	held := map[Command]bool{}
	now := time.Unix(0, 0)
	if applyPressed(app, map[Command]bool{CmdSelect: true}, held, now) {
		t.Fatal("quit")
	}
	if app.Snapshot().ViewPicker {
		t.Fatal("picker opened on down")
	}
	if app.Snapshot().Launch.Phase != "idle" {
		t.Fatalf("select fired on down: %#v", app.Snapshot().Launch)
	}
	now = now.Add(40 * time.Millisecond)
	if applyPressed(app, map[Command]bool{}, held, now) {
		t.Fatal("quit")
	}
	if app.Snapshot().Launch.Phase != "error" {
		t.Fatalf("short select should confirm, launch = %#v", app.Snapshot().Launch)
	}

	app = catalogApp(5)
	held = map[Command]bool{}
	now = time.Unix(0, 0)
	if applyPressed(app, map[Command]bool{CmdSelect: true}, held, now) {
		t.Fatal("quit")
	}
	if got := app.Tick(now.Add(longPressMin + time.Millisecond)); got != CmdViewPicker {
		t.Fatalf("long = %s", got)
	}
	if !app.Snapshot().ViewPicker {
		t.Fatal("picker should open")
	}
	if applyPressed(app, map[Command]bool{}, held, now.Add(longPressMin+2*time.Millisecond)) {
		t.Fatal("quit")
	}
	if app.Snapshot().Launch.Phase != "idle" {
		t.Fatalf("long select launched: %#v", app.Snapshot().Launch)
	}
	if !app.Snapshot().ViewPicker {
		t.Fatal("release should keep picker open")
	}
}

func TestHoldGateNorthLongPressFavorites(t *testing.T) {
	t.Parallel()
	var g HoldGate
	now := time.Unix(0, 0)
	if !g.Begin(CmdSearch, now, true) {
		t.Fatal("begin")
	}
	if got := g.Tick(now.Add(100 * time.Millisecond)); got != CmdNone {
		t.Fatalf("early = %s", got)
	}
	if got := g.Tick(now.Add(longPressMin + time.Millisecond)); got != CmdFavorite {
		t.Fatalf("long = %s", got)
	}
	if got := g.Release(CmdSearch, now.Add(longPressMin+time.Millisecond)); got != CmdNone {
		t.Fatalf("release after long = %s", got)
	}
	if !g.Begin(CmdSearch, now, true) {
		t.Fatal("begin short")
	}
	if got := g.Release(CmdSearch, now.Add(40*time.Millisecond)); got != CmdSearch {
		t.Fatalf("short release = %s", got)
	}
}

func TestHoldBeginNotesActivitySoAttractDoesNotStart(t *testing.T) {
	t.Parallel()
	app := catalogApp(3)
	app.attractIdle = 20 * time.Millisecond
	app.attractIdleReady = true
	app.lastInput = time.Unix(0, 0)
	held := map[Command]bool{}
	now := time.Unix(1, 0)
	if applyPressed(app, map[Command]bool{CmdSelect: true}, held, now) {
		t.Fatal("quit")
	}
	if app.lastInput != now {
		t.Fatalf("lastInput = %s want %s", app.lastInput, now)
	}
	app.hold.mu.Lock()
	n := len(app.hold.pending)
	app.hold.mu.Unlock()
	if n != 1 {
		t.Fatalf("pending = %d", n)
	}
}

func TestHoldGateClearConcurrentWithBeginTick(t *testing.T) {
	t.Parallel()
	var g HoldGate
	now := time.Unix(0, 0)
	const n = 8000
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			g.Begin(CmdSelect, now, true)
			_ = g.Tick(now.Add(time.Millisecond))
			g.Cancel(CmdSelect)
			_ = g.Release(CmdSearch, now)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			g.Clear()
			g.Begin(CmdSearch, now, true)
			_ = g.Tick(now.Add(longPressMin + time.Millisecond))
			_ = g.Release(CmdSelect, now)
		}
	}()
	wg.Wait()
}

func TestHoldGateReleaseOnLongPressThresholdDoesNotSelect(t *testing.T) {
	t.Parallel()
	app := catalogApp(5)
	held := map[Command]bool{}
	now := time.Unix(0, 0)
	if applyPressed(app, map[Command]bool{CmdSelect: true}, held, now) {
		t.Fatal("quit")
	}
	if applyPressed(app, map[Command]bool{}, held, now.Add(longPressMin)) {
		t.Fatal("quit")
	}
	if !app.Snapshot().ViewPicker {
		t.Fatal("picker should open on threshold release")
	}
	if app.Snapshot().Launch.Phase != "idle" {
		t.Fatalf("threshold release launched: %#v", app.Snapshot().Launch)
	}
}

func catalogApp(n int) *App {
	app := newTestApp(nil, 1280, 720, n)
	app.games = make([]hostclient.Game, n)
	for i := 0; i < n; i++ {
		app.games[i] = hostclient.Game{ID: "g" + strconv.Itoa(i), Title: "Game"}
	}
	app.grid.SetCount(n)
	return app
}

func TestRepeaterClearConcurrentWithInputAndTick(t *testing.T) {
	var r Repeater
	now := time.Unix(0, 0)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, work := range []func(){
		func() { r.Down(CmdRight, now); r.Arm(CmdDown, now); r.Up(CmdRight) },
		func() { r.Clear() },
		func() { r.Held(); r.Tick(now.Add(time.Second)) },
	} {
		wg.Add(1)
		go func(work func()) {
			defer wg.Done()
			<-start
			for i := 0; i < 8000; i++ {
				work()
			}
		}(work)
	}
	close(start)
	wg.Wait()
	r.Clear()
	if got := r.Tick(now.Add(time.Second)); got != CmdNone {
		t.Fatalf("repeat after clear: %v", got)
	}
}
