//go:build linux

package tenfoot

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
	"golang.org/x/sys/unix"
)

// choiceInputs opens pipe pads named pad-<serial>-<n>. A pad without a serial
// is a "nameless" one.
func choiceInputs(t *testing.T, dir string, app *App) *nativeInputs {
	t.Helper()
	inputs, err := openNativeInputsDir("auto", "menu-display", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inputs.close)
	inputs.kindOf = pipeKind
	paths := map[int]string{}
	inputs.openFile = func(path string) (int, error) {
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		paths[fd] = path
		return fd, err
	}
	inputs.padID = func(fd int) (uint16, uint16) {
		if strings.HasPrefix(filepath.Base(paths[fd]), "fixture") {
			return 0x081f, 0xe401
		}
		return 0x054c, 0x0ce6
	}
	inputs.padSerial = func(fd int) string { return strings.TrimPrefix(filepath.Base(paths[fd]), "pad-") }
	inputs.usePlayerChoices(app.padPlayer)
	return inputs
}

func choicePrefsApp(path string) *App {
	app := runningLocalCoreApp(&localPadRecorder{})
	app.SetPrefsPath(path)
	return app
}

func plug(t *testing.T, app *App, inputs *nativeInputs, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := inputs.openPath(app, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func unplug(app *App, inputs *nativeInputs, name string) {
	for _, in := range inputs.devices {
		if filepath.Base(in.path) == name {
			inputs.drop(app, in)
			return
		}
	}
}

func wantPorts(t *testing.T, inputs *nativeInputs, when string, want map[string]int8) {
	t.Helper()
	if got := padPorts(inputs); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: ports = %v, want %v", when, got, want)
	}
}

// A chosen player survives a restart, whatever order the pads come up in,
// and a pad that drops out and comes back.
func TestChosenPlayersSurviveRestartAndReconnect(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"pad-a", "pad-b", "pad-c", "fixture-f"} {
		pipePad(t, dir, name)
	}
	prefs := filepath.Join(t.TempDir(), "tenfoot.json")
	app := choicePrefsApp(prefs)
	inputs := choiceInputs(t, dir, app)
	if err := app.SetPlayerPortController(&inputs.ports); err != nil {
		t.Fatal(err)
	}
	plug(t, app, inputs, dir, "pad-a", "pad-b")
	// Real pads publish themselves; a pipe pad has no GUID to do it with.
	for _, in := range inputs.devices {
		in.info.GUID, in.info.Name = "same-model", filepath.Base(in.path)
	}
	inputs.publishPads(app)

	second := inputs.devices[1]
	app.mu.Lock()
	app.assignPadPlayerLocked(second.fd, 1)
	status := app.controllers.status
	app.mu.Unlock()
	if !strings.Contains(status, "now Player 1, swapped with pad-a") || strings.Contains(status, "saved") {
		t.Fatalf("status = %q", status)
	}
	wantPorts(t, inputs, "before the input loop", map[string]int8{"pad-a": 0, "pad-b": 1})
	inputs.applyPlayerPorts(app)
	wantPorts(t, inputs, "after the swap", map[string]int8{"pad-a": 1, "pad-b": 0})
	app.mu.Lock()
	player := app.pads[second.fd].Player
	app.mu.Unlock()
	if player != 1 {
		t.Fatalf("published player = %d", player)
	}

	unplug(app, inputs, "pad-b")
	wantPorts(t, inputs, "player 1 dropped out", map[string]int8{"pad-a": 1})
	plug(t, app, inputs, dir, "pad-b")
	wantPorts(t, inputs, "player 1 came back", map[string]int8{"pad-a": 1, "pad-b": 0})

	for _, order := range [][]string{{"pad-a", "pad-b"}, {"pad-b", "pad-a"}} {
		app := choicePrefsApp(prefs)
		inputs := choiceInputs(t, dir, app)
		plug(t, app, inputs, dir, order...)
		wantPorts(t, inputs, "restart", map[string]int8{"pad-a": 1, "pad-b": 0})
	}

	// The input layer opens the pads there at startup before it can ask.
	app = choicePrefsApp(prefs)
	inputs = choiceInputs(t, dir, app)
	inputs.padPlayer = nil
	plug(t, nil, inputs, dir, "pad-a", "pad-b")
	inputs.usePlayerChoices(app.padPlayer)
	wantPorts(t, inputs, "startup", map[string]int8{"pad-a": 1, "pad-b": 0})
}

// The pad chosen as player 2 is player 1 while it is alone, and other pads
// fit around the chosen ones.
func TestChosenPlayersAmongOtherPads(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"pad-a", "pad-b", "pad-c", "pad-d", "fixture-f"} {
		pipePad(t, dir, name)
	}
	none := int8(noLocalPlayer)
	for _, tc := range []struct {
		name  string
		plugs []string
		want  map[string]int8
	}{
		{"player 2 alone", []string{"pad-b"}, map[string]int8{"pad-b": 0}},
		{"player 2, then player 1", []string{"pad-b", "pad-a"}, map[string]int8{"pad-a": 0, "pad-b": 1}},
		{"player 2, then a guest", []string{"pad-b", "pad-c"}, map[string]int8{"pad-b": 1, "pad-c": 0}},
		{"player 2, then the fixture", []string{"pad-b", "fixture-f"}, map[string]int8{"pad-b": 1, "fixture-f": 0}},
		{"two guests, then player 1", []string{"pad-c", "pad-d", "pad-a"}, map[string]int8{"pad-a": 0, "pad-c": none, "pad-d": 1}},
		{"two guests, then player 2", []string{"pad-c", "pad-d", "pad-b"}, map[string]int8{"pad-b": 1, "pad-c": 0, "pad-d": none}},
		{"guest and fixture, then player 1", []string{"pad-c", "fixture-f", "pad-a"}, map[string]int8{"pad-a": 0, "pad-c": 1, "fixture-f": none}},
		{"both chosen, then a guest", []string{"pad-a", "pad-b", "pad-c"}, map[string]int8{"pad-a": 0, "pad-b": 1, "pad-c": none}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(nil, 1280, 720)
			inputs := choiceInputs(t, dir, app)
			inputs.padPlayer = func(id string) int {
				return map[string]int{"054c:0ce6:a": 1, "054c:0ce6:b": 2}[id]
			}
			plug(t, app, inputs, dir, tc.plugs...)
			wantPorts(t, inputs, tc.name, tc.want)
		})
	}
}

// Confirming the player a pad already is keeps it, and takes that player from
// a pad chosen for it before.
func TestConfirmingAPlayerKeepsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenfoot.json")
	app := choicePrefsApp(path)
	if err := app.SetPlayerPortController(&padPortRequests{}); err != nil {
		t.Fatal(err)
	}
	app.SetPadInfo(7, PadInfo{Name: "First", GUID: "g", ID: "first", Player: 1})
	app.mu.Lock()
	app.padProfilesLocked()
	app.padPlayers = map[string]int{"first": 2, "gone": 1}
	app.assignPadPlayerLocked(7, 1)
	status := app.controllers.status
	app.mu.Unlock()
	if status != "First is already Player 1." {
		t.Fatalf("status = %q", status)
	}
	app = choicePrefsApp(path)
	if first, gone := app.padPlayer("first"), app.padPlayer("gone"); first != 1 || gone != 0 {
		t.Fatalf("saved players: first = %d, gone = %d", first, gone)
	}
}

// What a pad holds comes up on its old port before a swap, and only held
// directions follow it.
func TestPlayerSwapReleasesHeldButtons(t *testing.T) {
	dir := t.TempDir()
	pipePad(t, dir, "pad-a")
	pipePad(t, dir, "pad-b")
	feed := &localPadRecorder{}
	app := runningLocalCoreApp(feed)
	inputs := choiceInputs(t, dir, app)
	plug(t, app, inputs, dir, "pad-a", "pad-b")
	first := inputs.devices[0]
	first.button(app, ButtonSouth, 1, time.Now())
	feed.events = nil
	if err := inputs.ports.SetPlayerPort(first.fd, 2); err != nil {
		t.Fatal(err)
	}
	inputs.applyPlayerPorts(app)
	wantPorts(t, inputs, "after the swap", map[string]int8{"pad-a": 1, "pad-b": 0})
	if len(feed.events) == 0 || feed.events[0].Player != 0 || feed.events[0].Code != remoteinput.ButtonA || feed.events[0].Action != remoteinput.ActionRelease {
		t.Fatalf("swap events: %+v", feed.events)
	}
	feed.events = nil
	first.button(app, ButtonSouth, 0, time.Now())
	first.button(app, ButtonSouth, 1, time.Now())
	if n := len(feed.events); n == 0 || feed.events[n-1].Player != 1 || feed.events[n-1].Action != remoteinput.ActionPress {
		t.Fatalf("press after the swap: %+v", feed.events)
	}
	if err := inputs.ports.SetPlayerPort(first.fd, 3); err == nil {
		t.Fatal("a kit accepted player 3")
	}
}

func TestPadIdentity(t *testing.T) {
	for _, tc := range []struct{ serial, want string }{
		{"A0:AB:51:00:00:01", "054c:0ce6:a0:ab:51:00:00:01"},
		{"", "guid"},
		{"00:00:00:00:00:00", "guid"},
	} {
		if got := padIdentity(0x054c, 0x0ce6, tc.serial, "guid"); got != tc.want {
			t.Errorf("padIdentity(%q) = %q, want %q", tc.serial, got, tc.want)
		}
	}
}
