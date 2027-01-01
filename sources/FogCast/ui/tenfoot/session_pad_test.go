package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

// kitSelectFixture is a kit with a running machine that counts how often its
// controls open and close. The answers to the first lost requests get lost.
func kitSelectFixture(t *testing.T, lost int32) (app *App, feed *transitionPadFeed, opens, closes *atomic.Int32) {
	t.Helper()
	opens, closes = new(atomic.Int32), new(atomic.Int32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/display" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Visible bool `json:"visible"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Visible {
			opens.Add(1)
		} else {
			closes.Add(1)
		}
		if opens.Load()+closes.Load() <= lost {
			http.Error(w, "lost", http.StatusBadGateway)
			return
		}
		writeKitDisplaySession(w, kitDisplaySession())
	}))
	t.Cleanup(server.Close)
	app, feed = kitDisplayApp(t, server)
	return app, feed, opens, closes
}

func TestKitSelectPressReachesTheMachine(t *testing.T) {
	app, feed, opens, _ := kitSelectFixture(t, 0)
	now := time.Now()
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now)
	if feed.count(remoteinput.ButtonSelect, remoteinput.ActionPress) != 1 {
		t.Fatal("the machine did not get Select at once")
	}
	app.Tick(now.Add(sessionSetupHold - time.Millisecond))
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, false), now.Add(sessionSetupHold-time.Millisecond))
	app.Tick(now.Add(3 * sessionSetupHold))
	if feed.count(remoteinput.ButtonSelect, remoteinput.ActionRelease) != 1 || opens.Load() != 0 || app.Snapshot().Session.ControlsOpen {
		t.Fatalf("a short Select opened the controls %d times; the machine got %+v", opens.Load(), feed.snapshot())
	}
}

func TestKitHoldingSelectOpensTheControls(t *testing.T) {
	app, feed, opens, closes := kitSelectFixture(t, 0)
	if word := hardwareRoomWord(app.Snapshot().Session, InputGamepad); word != "hold SELECT" {
		t.Fatalf("hint during play = %q", word)
	}
	now := time.Now()
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now)
	app.Tick(now.Add(sessionSetupHold))
	snap := waitFor(t, app, "controls after the hold", func(s Snapshot) bool { return s.Session.ControlsOpen })
	if opens.Load() != 1 || feed.closes.Load() == 0 {
		t.Fatalf("opened %d times, let go of the machine's input %d times", opens.Load(), feed.closes.Load())
	}
	if word := hardwareRoomWord(snap.Session, InputGamepad); word != "SELECT" {
		t.Fatalf("hint in the controls = %q", word)
	}
	// Letting go of the button that opened them leaves the controls open.
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, false), now.Add(2*sessionSetupHold))
	app.Tick(now.Add(3 * sessionSetupHold))
	if !app.Snapshot().Session.ControlsOpen || closes.Load() != 0 {
		t.Fatal("releasing the held Select closed the controls")
	}
	sent := len(feed.snapshot())
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now.Add(4*sessionSetupHold))
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, false), now.Add(4*sessionSetupHold+time.Millisecond))
	waitFor(t, app, "a fresh Select returns to play", func(s Snapshot) bool { return !s.Session.ControlsOpen && closes.Load() == 1 })
	if got := len(feed.snapshot()); got != sent {
		t.Fatalf("the Select that closed the controls reached the machine: %+v", feed.snapshot()[sent:])
	}
}

func TestKitSelectInACombinationStaysWithTheMachine(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pads  []remoteinput.Event
		opens bool
	}{
		{"a button first", []remoteinput.Event{padButton(remoteinput.ButtonA, true), padButton(remoteinput.ButtonSelect, true)}, false},
		{"a button after", []remoteinput.Event{padButton(remoteinput.ButtonSelect, true), padButton(remoteinput.ButtonDPadUp, true)}, false},
		{"a button after, let go", []remoteinput.Event{padButton(remoteinput.ButtonSelect, true), padButton(remoteinput.ButtonA, true), padButton(remoteinput.ButtonA, false)}, false},
		{"the other pad's button", []remoteinput.Event{padButtonFor(1, remoteinput.ButtonA, true), padButton(remoteinput.ButtonSelect, true)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, feed, opens, _ := kitSelectFixture(t, 0)
			now := time.Now()
			for _, e := range tc.pads {
				app.HandleLocalPad(e, now)
			}
			if got := feed.snapshot(); len(got) != len(tc.pads) {
				t.Fatalf("the machine got %+v", got)
			}
			app.Tick(now.Add(2 * sessionSetupHold))
			if tc.opens {
				waitFor(t, app, "controls", func(s Snapshot) bool { return s.Session.ControlsOpen })
				return
			}
			if app.Snapshot().Session.ControlsOpen || opens.Load() != 0 {
				t.Fatal("a combination with Select opened the controls")
			}
		})
	}
}

// A pad that is unplugged while it holds Select opens nothing later.
func TestKitUnpluggedPadForgetsItsHeldSelect(t *testing.T) {
	app, _, opens, _ := kitSelectFixture(t, 0)
	now := time.Now()
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now)
	app.mu.Lock()
	app.forgetPadLocked(0, now)
	app.mu.Unlock()
	app.Tick(now.Add(2 * sessionSetupHold))
	if app.Snapshot().Session.ControlsOpen || opens.Load() != 0 {
		t.Fatal("an unplugged pad opened the controls")
	}
}

// After a lost answer the display may be on either side, so the machine is not
// given Select: one press asks for the controls again.
func TestKitSelectRetriesControlsAfterALostAnswer(t *testing.T) {
	app, feed, opens, _ := kitSelectFixture(t, 1)
	now := time.Now()
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now)
	app.Tick(now.Add(sessionSetupHold))
	waitFor(t, app, "a lost answer", func(Snapshot) bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.sessionDisplayUncertain && !app.sessionDisplayBusy
	})
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, false), now.Add(2*sessionSetupHold))
	if opens.Load() != 1 {
		t.Fatal("letting go of the held Select asked again")
	}
	sent := len(feed.snapshot())
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, true), now.Add(3*sessionSetupHold))
	app.HandleLocalPad(padButton(remoteinput.ButtonSelect, false), now.Add(3*sessionSetupHold+time.Millisecond))
	waitFor(t, app, "controls after the retry", func(s Snapshot) bool { return s.Session.ControlsOpen })
	if opens.Load() != 2 || len(feed.snapshot()) != sent {
		t.Fatalf("asked %d times; the machine got %+v", opens.Load(), feed.snapshot()[sent:])
	}
}

func TestAmigaPadShouldersShareMouseState(t *testing.T) {
	a, feed, _, _ := kitSelectFixture(t, 0)
	a.mu.Lock()
	a.session.CoreMouse = true
	a.session.CorePackage.CoreID = "fes.amiga-600"
	ownedLocalKeyboardForTest(a)
	a.mu.Unlock()
	now := time.Now()
	press := func(c remoteinput.Code, down bool) { a.HandleLocalPad(padButton(c, down), now) }
	press(remoteinput.ButtonL, true)
	press(remoteinput.ButtonR, true)
	press(remoteinput.ButtonL, false)
	a.HandlePlayMouseButton(4, 1, true)
	press(remoteinput.ButtonR, false)
	press(remoteinput.ButtonR, true)
	a.mu.Lock()
	a.forgetPadLocked(0, now)
	a.mu.Unlock()
	a.HandlePlayMouseButton(4, 1, false)
	a.mu.Lock()
	tail := a.playHIDTail
	a.mu.Unlock()
	select {
	case <-tail:
	case <-time.After(testwait.Timeout):
		t.Fatal("mouse reports did not drain")
	}
	got := feed.snapshot()
	want := []uint8{1, 3, 2, 3, 1, 3, 1, 0}
	if len(got) != len(want) {
		t.Fatalf("unexpected input: %+v", got)
	}
	for i, mask := range want {
		if got[i] != remoteinput.MouseEvent(0, 0, mask) {
			t.Fatalf("mouse report %d = %+v, want buttons %d", i, got[i], mask)
		}
	}
}

func TestAmigaPadShouldersStayScoped(t *testing.T) {
	a, feed, _, _ := kitSelectFixture(t, 0)
	now := time.Now()
	a.session.CorePackage.CoreID = "fes.amiga-600"
	left := padButton(remoteinput.ButtonL, true)
	a.HandleLocalPad(left, now) // No mouse interface.
	a.session.CoreMouse = true
	p2 := left
	p2.Player = 1
	a.HandleLocalPad(p2, now)
	fire := padButton(remoteinput.ButtonA, true)
	a.HandleLocalPad(fire, now)
	a.session.CorePackage.CoreID = "fes.pc386"
	right := padButton(remoteinput.ButtonR, true)
	a.HandleLocalPad(right, now)
	a.session.CorePackage.CoreID = "fes.amiga"
	a.roomDuringPlay = true
	if a.HandleLocalPad(right, now) {
		t.Fatal("launcher lost its shoulder control")
	}
	if got := feed.snapshot(); !slices.Equal(got, []remoteinput.Event{left, p2, fire, right}) {
		t.Fatalf("guest pad input %+v", got)
	}
}
