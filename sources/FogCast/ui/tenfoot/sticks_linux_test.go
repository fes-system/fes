//go:build linux

package tenfoot

import (
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/controller"
)

func TestStickTravel(t *testing.T) {
	for _, tc := range []struct{ x, y, wantX, wantY int32 }{
		{0, 0, 0, 0},
		{stickRest, 0, 0, 0},
		{-2900, 2890, 0, 0},
		{32767, 0, 32767, 0},
		{0, -32768, 0, -32767},
		{32767, 32767, 32767, 32767},
		{-32768, 32767, -32767, 32767},
		// Halfway between the rest zone and full.
		{0, (stickRest + 32767) / 2, 0, 16383},
		// A stick pushed straight keeps a small sideways movement.
		{20000, 1000, 18182, 909},
	} {
		if x, y := stickTravel(tc.x, tc.y); x != tc.wantX || y != tc.wantY {
			t.Errorf("stickTravel(%d, %d) = %d, %d, want %d, %d", tc.x, tc.y, x, y, tc.wantX, tc.wantY)
		}
	}
}

// twoStickPad is a pad no mapping database knows, read by the fallback
// layout: two sticks, a hat, triggers and stick clicks.
func twoStickPad(t *testing.T) (*nativeInputs, *nativeInput, func(*App, ...[]byte)) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close(); writer.Close() })
	fd := int(reader.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	stick := controller.Range{Min: -32768, Max: 32767}
	pad := controller.Device{Name: "Test two stick pad", Bus: 3, Vendor: 0xfe50, Product: 0x0064, Version: 1,
		Axes: map[uint16]controller.Range{0: stick, 1: stick, 3: stick, 4: stick, 16: {Min: -1, Max: 1}, 17: {Min: -1, Max: 1}}}
	if pad.Recognised() {
		t.Fatal("the test pad must not be in the mapping database")
	}
	in := &nativeInput{fd: fd, kind: InputGamepad, player: 0, device: pad, mapper: controller.NewMapper(pad)}
	ins := &nativeInputs{devices: []*nativeInput{in}}
	return ins, in, func(app *App, events ...[]byte) {
		t.Helper()
		for _, e := range events {
			writer.Write(e)
		}
		if _, err := ins.poll(app, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

func machineThatTakesSticks(feed localPadSender) *App {
	app := runningLocalCoreApp(feed)
	app.mu.Lock()
	app.session.CorePackage = &hostclient.SessionCorePackage{ActiveInterfaces: []hostclient.SessionCoreInterface{
		{ID: "fes.gamepad", Major: 1}, {ID: protocol.GamepadAnalogInterfaceID, Major: 1}}}
	app.mu.Unlock()
	return app
}

type padStep struct {
	kind   remoteinput.Kind
	code   remoteinput.Code
	action remoteinput.Action
	value  int32
}

func checkPadSteps(t *testing.T, got []remoteinput.Event, want ...padStep) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("events = %+v, want %+v", got, want)
	}
	for i, w := range want {
		if e := got[i]; e.Kind != w.kind || e.Code != w.code || e.Action != w.action || e.Value != w.value ||
			e.Device != remoteinput.DeviceGamepad || e.Player != 0 {
			t.Fatalf("event %d = %+v, want %+v", i, e, w)
		}
	}
}

// A machine that takes a pad with its sticks gets the stick as a stick: its
// whole travel, the second stick, the triggers and the stick clicks. The
// pad's D-pad stays its D-pad.
func TestSticksReachAMachineThatTakesThem(t *testing.T) {
	feed := &localPadRecorder{}
	app := machineThatTakesSticks(feed)
	_, in, poll := twoStickPad(t)
	axis, button := remoteinput.KindAxis, remoteinput.KindButton
	absolute, press, release := remoteinput.ActionAbsolute, remoteinput.ActionPress, remoteinput.ActionRelease

	// Several reports in one read are one position; a stick inside its
	// rest zone has not moved.
	poll(app, nativeTestEvent(3, 0, 3000), nativeTestEvent(3, 0, 20000), nativeTestEvent(3, 0, 32767), nativeTestEvent(3, 1, -1000))
	checkPadSteps(t, feed.events, padStep{axis, remoteinput.AxisLeftX, absolute, 32767}, padStep{axis, remoteinput.AxisLeftY, absolute, -999})
	feed.events = nil

	// A small movement the menus would never see still reaches the machine.
	poll(app, nativeTestEvent(3, 0, 6000), nativeTestEvent(3, 1, 0))
	checkPadSteps(t, feed.events, padStep{axis, remoteinput.AxisLeftX, absolute, 2176}, padStep{axis, remoteinput.AxisLeftY, absolute, 0})
	feed.events = nil

	// The hat presses the D-pad and leaves the stick where it is, and the
	// stick moves under a held hat.
	poll(app, nativeTestEvent(3, 16, -1), nativeTestEvent(3, 0, 0))
	checkPadSteps(t, feed.events, padStep{button, remoteinput.ButtonDPadLeft, press, 0}, padStep{axis, remoteinput.AxisLeftX, absolute, 0})
	feed.events = nil
	poll(app, nativeTestEvent(3, 16, 0))
	checkPadSteps(t, feed.events, padStep{button, remoteinput.ButtonDPadLeft, release, 0})
	feed.events = nil

	poll(app, nativeTestEvent(3, 4, -32768), nativeTestEvent(1, 312, 1), nativeTestEvent(1, 318, 1), nativeTestEvent(1, 312, 0))
	checkPadSteps(t, feed.events, padStep{button, remoteinput.ButtonL2, press, 0}, padStep{button, remoteinput.ButtonR3, press, 0},
		padStep{button, remoteinput.ButtonL2, release, 0}, padStep{axis, remoteinput.AxisRightY, absolute, -32767})
	feed.events = nil

	// A pad that leaves its port puts the stick back and lets go of the
	// button before it departs.
	app.mu.Lock()
	events := releasePortLocked(app, in)
	app.mu.Unlock()
	if len(events) != 3 || !remoteinput.IsLocalPlayerDeparture(events[2]) {
		t.Fatalf("release = %+v", events)
	}
	for _, e := range events[:2] {
		switch {
		case e.Kind == axis && e.Code == remoteinput.AxisRightY && e.Action == absolute && e.Value == 0:
		case e.Kind == button && e.Code == remoteinput.ButtonR3 && e.Action == release:
		default:
			t.Fatalf("release = %+v", events)
		}
	}
}

// A machine that takes no sticks keeps what it had: the left stick presses
// its D-pad, and the second stick, triggers and stick clicks never reach it.
func TestAMachineWithoutSticksSeesTheStickAsItsDPad(t *testing.T) {
	feed := &localPadRecorder{}
	app := runningLocalCoreApp(feed)
	_, _, poll := twoStickPad(t)
	poll(app, nativeTestEvent(3, 0, 6000), nativeTestEvent(3, 0, 32767), nativeTestEvent(3, 3, 32767), nativeTestEvent(3, 4, -32768),
		nativeTestEvent(1, 312, 1), nativeTestEvent(1, 312, 0), nativeTestEvent(1, 317, 1), nativeTestEvent(3, 0, 0))
	checkPadSteps(t, feed.events, padStep{remoteinput.KindButton, remoteinput.ButtonDPadRight, remoteinput.ActionPress, 0},
		padStep{remoteinput.KindButton, remoteinput.ButtonDPadRight, remoteinput.ActionRelease, 0})
}

// No menu reads the second stick, the triggers or the stick clicks.
func TestMenusIgnoreTheSecondStickAndTriggers(t *testing.T) {
	feed := &localPadRecorder{}
	app := newTestApp(nil, 1280, 720)
	app.mu.Lock()
	app.localFeed = feed
	app.mu.Unlock()
	ins, in, poll := twoStickPad(t)
	poll(app, nativeTestEvent(3, 3, 32767), nativeTestEvent(3, 4, 32767), nativeTestEvent(1, 312, 1), nativeTestEvent(1, 313, 1),
		nativeTestEvent(1, 317, 1), nativeTestEvent(1, 318, 1))
	if len(feed.events) != 0 || len(in.axes) != 0 || len(in.controls) != 0 || len(ins.held) != 0 || len(in.padHeld) != 0 {
		t.Fatalf("events %+v axes %v controls %v held %v pad %v", feed.events, in.axes, in.controls, ins.held, in.padHeld)
	}
	// The first stick still moves the menus.
	poll(app, nativeTestEvent(3, 1, 32767))
	if in.axes[uint16(remoteinput.AxisLeftY)] != CmdDown || !ins.held[CmdDown] {
		t.Fatalf("axes %v held %v", in.axes, ins.held)
	}
}

// When the launcher takes the pad over a running machine, a pushed stick
// goes back to rest for the machine. It is pushed again when play returns.
func TestAPushedStickRestsWhileTheLauncherHasThePad(t *testing.T) {
	feed := &localPadRecorder{}
	app := machineThatTakesSticks(feed)
	_, in, poll := twoStickPad(t)
	axis, absolute := remoteinput.KindAxis, remoteinput.ActionAbsolute
	poll(app, nativeTestEvent(3, 1, 32767))
	checkPadSteps(t, feed.events, padStep{axis, remoteinput.AxisLeftY, absolute, 32767})
	feed.events = nil

	app.mu.Lock()
	app.roomDuringPlay = true
	app.mu.Unlock()
	poll(app)
	checkPadSteps(t, feed.events, padStep{axis, remoteinput.AxisLeftY, absolute, 0})
	app.mu.Lock()
	held := len(app.playPadHeld)
	app.mu.Unlock()
	if held != 0 || len(in.padHeld) != 0 {
		t.Fatalf("held %d pad %v", held, in.padHeld)
	}
	feed.events = nil

	app.mu.Lock()
	app.roomDuringPlay = false
	app.mu.Unlock()
	poll(app)
	checkPadSteps(t, feed.events, padStep{axis, remoteinput.AxisLeftY, absolute, 32767})
}
