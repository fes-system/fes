//go:build linux

package tenfoot

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/testwait"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/controller"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"golang.org/x/sys/unix"
)

func TestNativeEvdevBothABIs(t *testing.T) {
	for _, size := range []int{16, 24} {
		b := make([]byte, size)
		binary.LittleEndian.PutUint16(b[size-8:], 1)
		binary.LittleEndian.PutUint16(b[size-6:], 103)
		binary.LittleEndian.PutUint32(b[size-4:], 1)
		typ, code, value := decodeNativeEvent(b)
		if typ != 1 || code != 103 || value != 1 {
			t.Fatalf("size %d: %d %d %d", size, typ, code, value)
		}
	}
}

// superFamicomPad is the kit's 081f:e401 USB pad as EVIOCGID/EVIOCGBIT report it.
func superFamicomPad(axes map[uint16]controller.Range) controller.Device {
	keys := make([]byte, 96)
	for code := 288; code <= 297; code++ {
		keys[code/8] |= 1 << uint(code%8)
	}
	return controller.Device{Name: "USB gamepad           ", Bus: 3, Vendor: 0x081f, Product: 0xe401, Version: 0x0110,
		Keys: keys, Abs: []byte{0x03, 0, 0, 0, 0, 0, 0, 0}, Axes: axes}
}

// The profile saved under a pad's GUID reaches a kit-local core: its preset
// swaps A and B and a binding puts keypad 1 on the left shoulder. Another
// pad's profile, an invalid one and an unreadable tenfoot.json leave the pad
// as its mapping reads it.
func TestSavedProfileRemapsThatPad(t *testing.T) {
	pad := superFamicomPad(nil)
	guid := pad.GUID()
	for _, tc := range []struct {
		name, prefs string
		wantErr     bool
		want        [2]remoteinput.Code
	}{
		{"saved", `{"controllers": {"` + guid + `": {"preset": "swap-ab", "bindings": {"l": "keypad-1"}}}}`, false,
			[2]remoteinput.Code{remoteinput.ButtonB, remoteinput.Keypad0 + 1}},
		{"another pad's", `{"controllers": {"0300e9f51f08000001e4000011010000": {"preset": "swap-ab"}}}`, false,
			[2]remoteinput.Code{remoteinput.ButtonA, remoteinput.ButtonL}},
		{"invalid", `{"controllers": {"` + guid + `": {"bindings": {"l": "keypad-10"}}}}`, true,
			[2]remoteinput.Code{remoteinput.ButtonA, remoteinput.ButtonL}},
		{"unreadable", `{"controllers": {"` + guid + `": {"preset": "swap-ab"},}}`, true,
			[2]remoteinput.Code{remoteinput.ButtonA, remoteinput.ButtonL}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tenfoot.json")
			if err := os.WriteFile(path, []byte(tc.prefs), 0o644); err != nil {
				t.Fatal(err)
			}
			a := runningLocalCoreApp(nil)
			feed := &localPadRecorder{}
			a.mu.Lock()
			a.localFeed = feed
			a.mu.Unlock()
			a.SetPrefsPath(path)
			if _, err := savedRemap(a, guid); (err != nil) != tc.wantErr {
				t.Fatalf("saved profile error %v", err)
			}
			// 290 is the DB's a (South), 292 its left shoulder.
			inputs, poll := pollNative(t, nativeTestEvent(1, 290, 1), nativeTestEvent(1, 292, 1))
			inputs.devices[0].mapper, inputs.devices[0].remap, _ = padMapper(pad, a.padProfile)
			poll(a)
			if len(feed.events) != 2 || feed.events[0].Code != tc.want[0] || feed.events[1].Code != tc.want[1] {
				t.Fatalf("local events: %+v", feed.events)
			}
		})
	}
}

func TestTenfootSuperFamicomPadNormalizationAndVirtualFilter(t *testing.T) {
	if controller.Eligible(6, "FogCast Virtual Gamepad", true) || controller.Eligible(3, "USB pad", false) {
		t.Fatal("automatic selection admitted virtual/non-gamepad device")
	}
	if !controller.Eligible(3, "USB SNES Pad", true) {
		t.Fatal("physical gamepad rejected")
	}
	pad := superFamicomPad(map[uint16]controller.Range{
		0: {Min: 0, Max: 255}, 1: {Min: 0, Max: 255},
	})
	if !pad.Tested() {
		t.Fatal("wired 081f:e401 pad should be Tested")
	}
	bt := pad
	bt.Bus = 5
	if bt.Tested() {
		t.Fatal("bluetooth 081f:e401 pad should not inherit USB Tested status")
	}
	clone := pad
	clone.Name = "Different USB Gamepad"
	if clone.Tested() {
		t.Fatal("unrelated device reusing 081f:e401 should not be Tested")
	}
	mapper := controller.NewMapper(pad)
	for _, tc := range []struct {
		code  uint16
		value int32
		want  remoteinput.Code
	}{
		{288, 1, remoteinput.ButtonY}, {289, 1, remoteinput.ButtonB},
		{290, 1, remoteinput.ButtonA}, {296, 1, remoteinput.ButtonSelect},
		{297, 1, remoteinput.ButtonStart},
	} {
		e, ok := mapper.Map(1, tc.code, tc.value)
		if !ok || e.Code != tc.want {
			t.Fatalf("button %d mapped to %#v, %v", tc.code, e, ok)
		}
	}
	for _, tc := range []struct {
		code  uint16
		value int32
		want  remoteinput.Code
	}{
		{0, 0, remoteinput.AxisLeftX}, {0, 255, remoteinput.AxisLeftX},
		{1, 0, remoteinput.AxisLeftY},
	} {
		e, ok := mapper.Map(3, tc.code, tc.value)
		if !ok || e.Code != tc.want {
			t.Fatalf("axis %d=%d mapped to %#v, %v", tc.code, tc.value, e, ok)
		}
	}
}
func TestFramebufferKeyboardUsesTextInsteadOfShortcuts(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	a.mu.Lock()
	a.settingsOpen = true
	a.openKitNameOSKLocked()
	a.mu.Unlock()
	in := nativeInput{}
	for _, code := range []uint16{16, 30, 2} {
		if in.key(a, code, 1, time.Now()) {
			t.Fatal("typing q quit")
		}
	}
	if got := a.Snapshot().OSK.Buffer; got != "qa1" {
		t.Fatalf("text = %q", got)
	}
	in.key(a, 42, 1, time.Now())
	in.key(a, 30, 1, time.Now())
	in.key(a, 42, 0, time.Now())
	if got := a.Snapshot().OSK.Buffer; got != "qa1A" {
		t.Fatalf("shift text = %q", got)
	}
	in.key(a, 1, 1, time.Now())
	in.key(a, 1, 0, time.Now())
	in.key(a, 1, 1, time.Now())
	if a.OSKOpen() {
		t.Fatal("escape did not close the keyboard")
	}
	a.mu.Lock()
	a.settingsOpen = false
	a.mu.Unlock()
	if !in.key(a, 16, 1, time.Now()) {
		t.Fatal("q outside text did not quit")
	}
}
func TestFramebufferControllerBackAndSettings(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	in := nativeInput{}
	inputs := &nativeInputs{devices: []*nativeInput{&in}}
	in.button(a, ButtonEast, 1, time.Now())
	if inputs.applyButtons(a, time.Now()) {
		t.Fatal("back quits launcher")
	}
	in.key(a, 24, 1, time.Now())
	if !a.Snapshot().Settings.Open {
		t.Fatal("settings did not open")
	}
	in.button(a, ButtonEast, 0, time.Now())
	inputs.applyButtons(a, time.Now())
	in.button(a, ButtonEast, 1, time.Now())
	inputs.applyButtons(a, time.Now())
	in.button(a, ButtonEast, 0, time.Now())
	inputs.applyButtons(a, time.Now())
	if a.Snapshot().Settings.Open {
		t.Fatal("controller back did not close settings")
	}
}

func TestFramebufferLoopDropsTraceWhenItReturns(t *testing.T) {
	app := newTestApp(nil, 320, 240)
	dev, err := gfx.NewSoftware(320, 240)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	dir := t.TempDir()
	t.Setenv("FOGCAST_FRAME_TRACE_DIR", dir)
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGUSR1)
	defer signal.Stop(signals)

	polls := 0
	err = framebufferLoop(context.Background(), Options{}, app, dev, func(*App, time.Time) (bool, error) {
		polls++
		if polls == 1 {
			if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
				return true, err
			}
			deadline := time.Now().Add(testwait.Timeout)
			for time.Now().Before(deadline) {
				entries, readErr := os.ReadDir(dir)
				if readErr != nil {
					return true, readErr
				}
				if len(entries) > 0 {
					return false, nil
				}
				time.Sleep(5 * time.Millisecond)
			}
			return true, nil
		}
		return true, nil
	}, "trace-stop")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("dumps while the loop ran = %d, want 1", len(entries))
	}
	app.mu.Lock()
	leftover := app.frameTrace
	app.mu.Unlock()
	if leftover != nil {
		t.Fatal("display loop left the frame trace attached")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-signals:
	case <-time.After(testwait.Timeout):
		t.Fatal("SIGUSR1 was not delivered after the loop returned")
	}
	time.Sleep(50 * time.Millisecond)
	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("exited loop wrote another dump (%d files)", len(entries))
	}
}

func TestLateDisplayTickDoesNotCountSchedulerDelayAsPoll(t *testing.T) {
	app := newTestApp(nil, 320, 240)
	dev, err := gfx.NewSoftware(320, 240)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	polls := 0
	var first, second frameTraceRecord
	err = framebufferLoop(context.Background(), Options{}, app, dev, func(*App, time.Time) (bool, error) {
		polls++
		switch polls {
		case 1:
			time.Sleep(80 * time.Millisecond)
			return false, nil
		case 2:
			time.Sleep(2 * time.Millisecond)
			return false, nil
		default:
			app.mu.Lock()
			records := app.frameTrace.records()
			app.mu.Unlock()
			var ticks []frameTraceRecord
			for _, record := range records {
				if record.Kind == "tick" {
					ticks = append(ticks, record)
				}
			}
			if len(ticks) >= 2 {
				first, second = ticks[0], ticks[1]
			}
			return true, nil
		}
	}, "late-tick")
	if err != nil {
		t.Fatal(err)
	}
	if first.Kind != "tick" || second.Kind != "tick" {
		t.Fatalf("ticks = %+v %+v", first, second)
	}
	if first.PollUS < 50_000 {
		t.Fatalf("first poll = %d us, want the overrun that makes the next tick late", first.PollUS)
	}
	if second.PollUS > 20_000 {
		t.Fatalf("late tick poll = %d us, want the poll itself and not the ticker delay", second.PollUS)
	}
}

func TestFramebufferFullAppLoop(t *testing.T) {
	server := framebufferFixture(t)
	// The catalog fixture is Pong, which is held back from v1.
	opts := Options{APIBase: server.URL, Width: 640, Height: 480, Smoke: true, AllCores: true, PrefsPath: t.TempDir() + "/prefs.json"}.normalized()
	app, err := configuredTestApp(opts)
	if err != nil {
		t.Fatal(err)
	}
	app.Start(t.Context())
	defer app.Stop()
	dst := make([]byte, 640*480*4)
	dev, err := gfx.NewLinuxFB(640, 480, dst, gfx.FBConfig{Width: 640, Height: 480, BPP: 32, Stride: 640 * 4})
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := framebufferLoop(ctx, opts, app, dev, func(*App, time.Time) (bool, error) { return false, nil }, "linuxfb"); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(dst, make([]byte, len(dst))) {
		t.Fatal("full application did not render")
	}
	// Exercise the same Systems UI through native keyboard/controller events.
	in := nativeInput{}
	inputs := &nativeInputs{devices: []*nativeInput{&in}}
	in.key(app, 24, 1, time.Now())
	// Systems is under Updates.
	for _, want := range []string{settingsSectionRowPrefix + settingsSectionUpdates, "systems"} {
		for index, row := range app.Snapshot().Settings.Rows {
			if row.ID == want {
				for step := app.Snapshot().Settings.Index; step < index; step++ {
					in.hat(app, 17, 1, time.Now())
					inputs.applyButtons(app, time.Now())
					in.hat(app, 17, 0, time.Now())
					inputs.applyButtons(app, time.Now())
				}
				in.button(app, ButtonSouth, 1, time.Now())
				inputs.applyButtons(app, time.Now())
				in.button(app, ButtonSouth, 0, time.Now())
				inputs.applyButtons(app, time.Now())
				break
			}
		}
	}
	waitCoreLibrary(t, app)
	if rows := app.Snapshot().CoreLibrary.Rows; len(rows) != 2 || !strings.HasPrefix(rows[1].Name, "SMS") {
		t.Fatalf("systems = %#v", rows)
	}
	textures, labels := map[string]gpuTexture{}, map[string]gpuTexture{}
	presentFrame(dev, app.Snapshot(), textures, labels, false)
	defer destroyTextures(dev, textures)
	defer destroyTextures(dev, labels)
}

func framebufferFixture(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/debug/ui-events" {
			// Home's navigation diagnostics change no host state.
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("display smoke attempted mutation: %s %s", r.Method, r.URL)
			http.Error(w, "mutation", 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/games":
			json.NewEncoder(w).Encode(map[string]any{"games": []hostclient.Game{availableGame("sms-one", "SMS test one", "sms"), availableGame("sg-two", "SG-1000 test two", "sg1000")}})
		case "/api/v1/core-catalog":
			io.WriteString(w, `{"cores":[{"source_id":"fixture","core_id":"fes.sms","label":"SMS","artifact_state":"installed"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// Opt-in local display check: private fixture, no target/real host requests.
func TestFramebufferLocalDisplay(t *testing.T) {
	path := os.Getenv("FOGCAST_TEST_FRAMEBUFFER")
	if path == "" {
		t.Skip("local framebuffer check is opt-in")
	}
	dev, err := gfx.OpenLinuxFB(path)
	if err != nil {
		t.Fatal(err)
	}
	before := append([]byte(nil), dev.Destination()...)
	dev.Close()
	server := framebufferFixture(t)
	if err := Run(t.Context(), Options{GFX: "linuxfb", Framebuffer: path, Input: "none", APIBase: server.URL, Smoke: true, SmokeTimeout: 5 * time.Second, PrefsPath: t.TempDir() + "/prefs.json"}); err != nil {
		t.Fatal(err)
	}
	dev, err = gfx.OpenLinuxFB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	if !bytes.Equal(before, dev.Destination()) {
		t.Fatal("framebuffer was not restored")
	}
	t.Logf("full tenfoot library rendered on %s (%s); original framebuffer restored; fixture API only", path, dev.Config())

}

func TestFramebufferControllerHoldUsesSharedGate(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	in := &nativeInput{}
	inputs := &nativeInputs{devices: []*nativeInput{in}}
	now := time.Now()
	pending := func() int {
		a.hold.mu.Lock()
		defer a.hold.mu.Unlock()
		return len(a.hold.pending)
	}
	in.button(a, ButtonNorth, 1, now)
	inputs.applyButtons(a, now)
	if pending() != 1 {
		t.Fatal("North acted before hold/release")
	}
	in.button(a, ButtonNorth, 0, now.Add(100*time.Millisecond))
	inputs.applyButtons(a, now.Add(100*time.Millisecond))
	if pending() != 0 {
		t.Fatal("short North release stayed in the hold gate")
	}
}

func nativeTestEvent(typ, code uint16, value int32) []byte {
	b := make([]byte, nativeEventSize)
	tail := b[nativeEventSize-8:]
	binary.NativeEndian.PutUint16(tail, typ)
	binary.NativeEndian.PutUint16(tail[2:], code)
	binary.NativeEndian.PutUint32(tail[4:], uint32(value))
	return b
}
func TestFramebufferPollPreservesPartialRecordsAndQuickTaps(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	fd := int(reader.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	in := &nativeInput{fd: fd}
	inputs := &nativeInputs{devices: []*nativeInput{in}}
	a := newTestApp(nil, 1280, 720)
	event := nativeTestEvent(1, 24, 1) // o opens Settings.
	writer.Write(event[:7])
	if _, err := inputs.poll(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	if a.Snapshot().Settings.Open {
		t.Fatal("partial record was dispatched")
	}
	writer.Write(event[7:])
	if _, err := inputs.poll(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !a.Snapshot().Settings.Open {
		t.Fatal("fragmented key record was lost")
	}
	// A complete East down/up pair in a single read must close Settings.
	writer.Write(append(nativeTestEvent(1, 305, 1), nativeTestEvent(1, 305, 0)...))
	if _, err := inputs.poll(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	if a.Snapshot().Settings.Open {
		t.Fatal("quick controller tap was lost")
	}
}

func TestFramebufferPollPreservesQuickAxisTap(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	fd := int(r.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	mapper := controller.NewMapper(superFamicomPad(map[uint16]controller.Range{1: {Min: -1, Max: 1}}))
	in := &nativeInput{fd: fd, mapper: mapper}
	inputs := &nativeInputs{devices: []*nativeInput{in}}
	a := newTestApp(nil, 1280, 720)
	a.mu.Lock()
	a.settingsOpen = true
	before := a.settingsIndex
	a.mu.Unlock()
	batch := append(nativeTestEvent(3, 1, 1), nativeTestEvent(3, 1, 0)...)
	if _, err := w.Write(batch); err != nil {
		t.Fatal(err)
	}
	if _, err := inputs.poll(a, time.Now()); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	got := a.settingsIndex
	a.mu.Unlock()
	// One Down from the same start, for the rows Settings skips.
	ref := newTestApp(nil, 1280, 720)
	ref.mu.Lock()
	ref.settingsOpen = true
	ref.mu.Unlock()
	ref.HandleCommand(CmdDown, time.Now())
	ref.mu.Lock()
	want := ref.settingsIndex
	ref.mu.Unlock()
	if got != want || want == before {
		t.Fatalf("quick axis tap settings row = %d, want %d: one step exactly once", got, want)
	}
}

type localPadRecorder struct{ events []remoteinput.Event }

func (f *localPadRecorder) Send(e remoteinput.Event, _ time.Time) error {
	f.events = append(f.events, e)
	return nil
}
func (f *localPadRecorder) Close() {}

func TestFramebufferDpadRoutesToLocalCoreAndMenu(t *testing.T) {
	for _, tc := range []struct {
		name string
		send func(*nativeInput, *App, time.Time)
	}{
		{"hat", func(in *nativeInput, a *App, n time.Time) { in.hat(a, 17, 1, n) }},
		{"axis", func(in *nativeInput, a *App, n time.Time) { in.axis(a, remoteinput.AxisLeftY, 32767, n) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(nil, 1280, 720)
			feed := &localPadRecorder{}
			a.mu.Lock()
			a.session.State = "active"
			a.localCores = &fakeLocalCores{}
			a.localFeed = feed
			a.mu.Unlock()
			in := &nativeInput{fd: 9}
			now := time.Now()
			tc.send(in, a, now)
			if len(feed.events) != 1 || feed.events[0].Code != remoteinput.ButtonDPadDown || feed.events[0].Action != remoteinput.ActionPress {
				t.Fatalf("local events: %#v", feed.events)
			}
			if tc.name == "hat" {
				in.hat(a, 17, 0, now.Add(time.Millisecond))
			} else {
				in.axis(a, remoteinput.AxisLeftY, 0, now.Add(time.Millisecond))
			}
			if len(feed.events) != 2 || feed.events[1].Action != remoteinput.ActionRelease {
				t.Fatalf("local release: %#v", feed.events)
			}
			a.mu.Lock()
			a.session.State = "idle"
			a.settingsOpen = true
			before := a.settingsIndex
			a.mu.Unlock()
			tc.send(in, a, now.Add(2*time.Millisecond))
			inputs := &nativeInputs{devices: []*nativeInput{in}}
			inputs.applyButtons(a, now.Add(2*time.Millisecond))
			a.mu.Lock()
			after := a.settingsIndex
			a.mu.Unlock()
			if after == before {
				t.Fatal("menu did not receive d-pad")
			}
		})
	}
}

func TestAutoInputRejectsUnknownIdentity(t *testing.T) {
	keys := make([]byte, 96)
	keys[304/8] |= 1 << uint(304%8)
	if got := nativeKindWithIdentity(keys, 0, ""); got != InputNone {
		t.Fatalf("unknown identity classified as %v", got)
	}
	keys = make([]byte, 96)
	keys[288/8] |= 1 << uint(288%8)
	keys[289/8] |= 1 << uint(289%8)
	if got := nativeKindWithIdentity(keys, 0, ""); got != InputNone {
		t.Fatalf("unknown BTN_GAMEPAD identity classified as %v", got)
	}
	keys = make([]byte, 96)
	keys[304/8] |= 1 << uint(304%8)
	if got := nativeKindWithIdentity(keys, 3, "physical pad"); got != InputGamepad {
		t.Fatalf("known physical pad classified as %v", got)
	}
}

func TestAutoInputAcceptsGenericPhysicalTriggerPad(t *testing.T) {
	keys := make([]byte, 96)
	keys[288/8] |= 1 << uint(288%8)
	keys[289/8] |= 1 << uint(289%8)
	if got := nativeKindWithIdentity(keys, 3, "Generic USB Pad"); got != InputGamepad {
		t.Fatalf("generic physical trigger pad classified as %v", got)
	}
}

func TestAutoInputRejectsVirtualGamepadIdentity(t *testing.T) {
	keys := make([]byte, 96)
	keys[288/8] |= 1 << uint(288%8)
	keys[289/8] |= 1 << uint(289%8)
	for _, tc := range []struct {
		bus  uint16
		name string
	}{{6, "USB Pad"}, {3, "FogCast Virtual Gamepad"}} {
		if got := nativeKindWithIdentity(keys, tc.bus, tc.name); got != InputNone {
			t.Errorf("virtual identity (%d, %q) classified as %v", tc.bus, tc.name, got)
		}
	}
}
func TestFramebufferControllerLongHold(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	in := &nativeInput{}
	inputs := &nativeInputs{devices: []*nativeInput{in}}
	now := time.Now()
	in.button(a, ButtonSouth, 1, now)
	inputs.applyButtons(a, now)
	if got := a.Tick(now.Add(longPressMin + time.Millisecond)); got != CmdViewPicker {
		t.Fatalf("long South = %s, want the long-press command", got)
	}
}

func TestNativeHIDUsageCarriesEveryKitKey(t *testing.T) {
	for code, want := range map[uint16]uint8{
		// Keys the old partial table already carried.
		1: 0x29, 2: 0x1e, 11: 0x27, 16: 0x14, 28: 0x28, 29: 0xe0, 42: 0xe1, 57: 0x2c, 103: 0x52, 125: 0xe3,
		// F1-F11 (F12 is the running selector), the keypad, Print Screen, Scroll Lock and Pause (#1331).
		59: 0x3a, 68: 0x43, 87: 0x44, 69: 0x53, 55: 0x55, 71: 0x5f, 79: 0x59, 82: 0x62, 83: 0x63, 96: 0x58,
		98: 0x54, 99: 0x46, 70: 0x47, 119: 0x48,
	} {
		if got := nativeHIDUsage(code); got != want {
			t.Errorf("key %d: usage %#x, want %#x", code, got, want)
		}
	}
	if got := nativeHIDUsage(240); got != 0 {
		t.Errorf("unmapped key: usage %#x, want 0", got)
	}
}

func TestNativeDeviceClassification(t *testing.T) {
	keys := make([]byte, 96)
	set := func(code int) { keys[code/8] |= 1 << uint(code%8) }
	set(272)
	set(116)
	if nativeKindFromKeys(keys) != InputNone {
		t.Fatal("unrelated device accepted")
	}
	set(30)
	set(44)
	set(28)
	if nativeKindFromKeys(keys) != InputKeyboard {
		t.Fatal("keyboard not detected")
	}
	set(304)
	if nativeKindFromKeys(keys) != InputGamepad {
		t.Fatal("gamepad not detected")
	}
}
func TestAutoInputDisconnectCancelsHeldAction(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	fd, err := unix.Dup(int(reader.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	reader.Close()
	unix.SetNonblock(fd, true)
	writer.Close()
	in := &nativeInput{fd: fd, kind: InputGamepad}
	inputs := &nativeInputs{devices: []*nativeInput{in}, automatic: true}
	app := newTestApp(nil, 1280, 720)
	now := time.Now()
	in.button(app, ButtonNorth, 1, now)
	inputs.applyButtons(app, now)
	if _, err := inputs.poll(app, now.Add(time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if app.OSKOpen() {
		t.Fatal("disconnect emitted short North search")
	}
	if len(inputs.devices) != 0 || len(inputs.held) != 0 {
		t.Fatal("lost device kept held state")
	}
}

func TestNativeInputSeedPrefersGamepad(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	inputs := &nativeInputs{devices: []*nativeInput{{fd: 10, kind: InputKeyboard}, {fd: 11, kind: InputGamepad}}}
	inputs.seed(a)
	if got := a.Affinity(); got.Kind != InputGamepad || got.ID != 11 {
		t.Fatalf("startup affinity = %#v", got)
	}
}
func TestNativeInputLocalDiscovery(t *testing.T) {
	if os.Getenv("FOGCAST_TEST_EVDEV") != "1" {
		t.Skip("live evdev discovery is opt-in")
	}
	inputs, err := openNativeInputs("auto", "linuxfb", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer inputs.close()
	a := newTestApp(nil, 1280, 720)
	inputs.seed(a)
	t.Logf("classified %d supported nodes; startup owner %s; no events read", len(inputs.devices), a.Affinity().Kind)
}
func TestNativeInputLabel(t *testing.T) {
	_, err := openNativeInputs("/no/such/evdev", "menu-display", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "menu-display input /no/such/evdev:") {
		t.Fatalf("menu-display label: %v", err)
	}
	_, err = openNativeInputs("/no/such/evdev", "linuxfb", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "linuxfb input /no/such/evdev:") {
		t.Fatalf("linuxfb label: %v", err)
	}
}

func TestExplicitInputDisconnectStaysStrict(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	writer.Close()
	fd := int(reader.Fd())
	unix.SetNonblock(fd, true)
	inputs := &nativeInputs{devices: []*nativeInput{{fd: fd}}}
	if _, err := inputs.poll(newTestApp(nil, 1280, 720), time.Now()); err == nil {
		t.Fatal("explicit input disconnect did not fail")
	}
}

func TestAutoDroppedEventsKeepOtherDeviceHeld(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	fd, err := unix.Dup(int(r.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	unix.SetNonblock(fd, true)
	otherR, otherW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer otherR.Close()
	defer otherW.Close()
	otherFD := int(otherR.Fd())
	unix.SetNonblock(otherFD, true)
	lost := &nativeInput{fd: fd, kind: InputGamepad}
	other := &nativeInput{fd: otherFD, kind: InputGamepad}
	inputs := &nativeInputs{devices: []*nativeInput{lost, other}, automatic: true}
	a := newTestApp(nil, 1280, 720)
	inputs.seed(a)
	now := time.Now()
	other.button(a, ButtonDPadRight, 1, now)
	lost.button(a, ButtonNorth, 1, now)
	inputs.applyButtons(a, now)
	w.Write(nativeTestEvent(0, 3, 0))
	if quit, err := inputs.poll(a, now.Add(time.Millisecond)); err != nil || quit {
		t.Fatalf("poll = %v, %v", quit, err)
	}
	if len(inputs.devices) != 1 || inputs.devices[0] != other || !inputs.held[CmdRight] {
		t.Fatal("healthy device hold lost")
	}
	if a.OSKOpen() || inputs.held[CmdSearch] {
		t.Fatal("dropped events emitted or retained search")
	}
}

func TestAutoInputNoNodesStaysLive(t *testing.T) {
	dir := t.TempDir()
	// A node the real classifier rejects must not be fatal and must not leak.
	rejected := filepath.Join(dir, "event0")
	if err := os.WriteFile(rejected, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err := openNativeInputsDir("auto", "menu-display", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer inputs.close()
	if inputs == nil || !inputs.automatic || len(inputs.devices) != 0 {
		t.Fatalf("inputs automatic=%v devices=%d", inputs != nil && inputs.automatic, len(inputs.devices))
	}
	app := newTestApp(nil, 1280, 720)
	if quit, err := inputs.poll(app, inputs.lastScan); err != nil || quit {
		t.Fatalf("poll = %v %v", quit, err)
	}
	if n := fdsFor(rejected); n != 0 {
		t.Fatalf("rejected node leaked %d fds", n)
	}
}

func TestAutoInputHotplugRescanIsBounded(t *testing.T) {
	dir := t.TempDir()
	inputs, err := openNativeInputsDir("auto", "menu-display", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer inputs.close()
	app := newTestApp(nil, 1280, 720)

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	gamepad := filepath.Join(dir, "event0")
	if err := os.Symlink(fdPath(int(reader.Fd())), gamepad); err != nil {
		t.Fatal(err)
	}
	rejected := filepath.Join(dir, "event1")
	if err := os.WriteFile(rejected, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var gamepadOpens, otherOpens int
	inputs.kindOf = func(fd int) InputKind {
		// Stand-in for EVIOCGBIT: a pipe is the hotplugged pad, anything else is not.
		link, err := os.Readlink(fdPath(fd))
		if err == nil && strings.HasPrefix(link, "pipe:") {
			return InputGamepad
		}
		return InputNone
	}
	inputs.openFile = func(path string) (int, error) {
		if filepath.Base(path) == "event0" {
			gamepadOpens++
		} else {
			otherOpens++
		}
		return unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}

	base := inputs.lastScan
	if quit, err := inputs.poll(app, base.Add(time.Second-time.Millisecond)); err != nil || quit {
		t.Fatalf("early poll = %v %v", quit, err)
	}
	if gamepadOpens != 0 || otherOpens != 0 || len(inputs.devices) != 0 {
		t.Fatalf("rescanned before the interval: pad=%d other=%d devices=%d", gamepadOpens, otherOpens, len(inputs.devices))
	}

	if quit, err := inputs.poll(app, base.Add(time.Second)); err != nil || quit {
		t.Fatalf("hotplug poll = %v %v", quit, err)
	}
	if gamepadOpens != 1 || otherOpens != 1 || len(inputs.devices) != 1 {
		t.Fatalf("after hotplug pad=%d other=%d devices=%d", gamepadOpens, otherOpens, len(inputs.devices))
	}
	opened := inputs.devices[0]
	if opened.path != gamepad || opened.kind != InputGamepad {
		t.Fatalf("opened %#v", opened)
	}
	if got := app.Affinity(); got.Kind != InputGamepad || got.ID != opened.fd {
		t.Fatalf("hotplug affinity = %#v", got)
	}
	if n := fdsFor(rejected); n != 0 {
		t.Fatalf("rejected node leaked %d fds on first scan", n)
	}
	if err := unix.SetNonblock(opened.fd, true); err != nil {
		t.Fatal(err)
	}
	var buf [8]byte
	if _, err := unix.Read(opened.fd, buf[:]); err != unix.EAGAIN && err != unix.EWOULDBLOCK {
		t.Fatalf("open gamepad read: %v", err)
	}

	// Neither the active pad nor the identified unsupported device needs reopening.
	now := base.Add(time.Second)
	for step := 0; step < 5; step++ {
		now = now.Add(time.Second)
		if quit, err := inputs.poll(app, now); err != nil || quit {
			t.Fatalf("rescan %d = %v %v", step, quit, err)
		}
	}
	if gamepadOpens != 1 || otherOpens != 1 || len(inputs.devices) != 1 || inputs.devices[0] != opened {
		t.Fatalf("unbounded rescan pad=%d other=%d devices=%d same=%v", gamepadOpens, otherOpens, len(inputs.devices), len(inputs.devices) == 1 && inputs.devices[0] == opened)
	}
	if n := fdsFor(rejected); n != 0 {
		t.Fatalf("rejected node leaked %d fds", n)
	}

	// Same timestamp does not scan again.
	if quit, err := inputs.poll(app, now); err != nil || quit {
		t.Fatalf("repeat poll = %v %v", quit, err)
	}
	if gamepadOpens != 1 || otherOpens != 1 {
		t.Fatalf("repeat scan pad=%d other=%d", gamepadOpens, otherOpens)
	}

	// Hot-unplug drops the pad and leaves the loop alive.
	writer.Close()
	if quit, err := inputs.poll(app, now.Add(time.Millisecond)); err != nil || quit {
		t.Fatalf("unplug poll = %v %v", quit, err)
	}
	if len(inputs.devices) != 0 {
		t.Fatalf("unplugged devices = %d", len(inputs.devices))
	}
	// A replacement can arrive at the same path between two scans.
	if err := os.Remove(gamepad); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(rejected); err != nil {
		t.Fatal(err)
	}
	pipePad(t, dir, filepath.Base(rejected))
	if quit, err := inputs.poll(app, now.Add(time.Second)); err != nil || quit {
		t.Fatalf("replacement poll = %v %v", quit, err)
	}
	if otherOpens != 2 || len(inputs.devices) != 1 || inputs.devices[0].path != rejected || len(inputs.rejected) != 0 {
		t.Fatalf("replacement not detected, opens=%d devices=%d rejected=%v", otherOpens, len(inputs.devices), inputs.rejected)
	}
}

func TestAutoInputRetriesIncompleteProbes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "event0")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opens := 0
	ins := nativeInputs{automatic: true, dir: dir, openFile: func(path string) (int, error) {
		opens++
		if opens == 1 {
			return -1, unix.EACCES
		}
		return unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}}
	defer ins.close()
	now := time.Now()
	ins.maybeRescan(nil, now)
	ins.maybeRescan(nil, now.Add(time.Second)) // Regular file fails EVIOCGBIT.
	ins.kindOf = func(int) InputKind { return InputNone }
	ins.maybeRescan(nil, now.Add(2*time.Second))
	ins.maybeRescan(nil, now.Add(3*time.Second))
	if opens != 3 || len(ins.rejected) != 1 || fdsFor(path) != 0 {
		t.Fatalf("opens=%d rejected=%v leaked=%d", opens, ins.rejected, fdsFor(path))
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ins.maybeRescan(nil, now.Add(4*time.Second))
	if len(ins.rejected) != 0 {
		t.Fatal("removed device retained")
	}
}

func fdPath(fd int) string {
	return "/proc/self/fd/" + strconv.Itoa(fd)
}

func fdsFor(path string) int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	n := 0
	for _, entry := range entries {
		target, err := os.Readlink("/proc/self/fd/" + entry.Name())
		if err == nil && target == path {
			n++
		}
	}
	return n
}

// runningLocalApp is a kit app whose local core is running with a known
// generation, as after a successful kit-local launch.
func pollNative(t *testing.T, events ...[]byte) (*nativeInputs, func(*App)) {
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
	inputs := &nativeInputs{devices: []*nativeInput{{fd: fd}}}
	return inputs, func(a *App) {
		for _, e := range events {
			writer.Write(e)
		}
		if _, err := inputs.poll(a, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionGuideKeepsRoomAndCartridgeActionsDistinct(t *testing.T) {
	for _, tc := range []struct {
		name    string
		session SessionSnapshot
		want    Command
	}{
		{name: "cartridge play opens cartridge picker", session: SessionSnapshot{CartridgeSwap: true, HardwareRoom: true}, want: CmdSearch},
		{name: "open room keeps its room picker", session: SessionSnapshot{CartridgeSwap: true, HardwareRoom: true, ControlsOpen: true}, want: CmdHome},
		{name: "other media room opens normally", session: SessionSnapshot{HardwareRoom: true}, want: CmdHome},
		{name: "no room leaves Guide alone", session: SessionSnapshot{CartridgeSwap: true}, want: CmdNone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionGuideCommand(tc.session); got != tc.want {
				t.Fatalf("sessionGuideCommand(%+v) = %v, want %v", tc.session, got, tc.want)
			}
		})
	}
}

func TestNativeGuideStopsRoomlessHostSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   uint16
		mapped bool
	}{
		{name: "BTN_MODE", code: 316},
		{name: "mapped Guide", code: 300, mapped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rec stopRecorder
			a, _ := kitDisplayApp(t, rec.server(t))
			prior := fixedVideoKitSession()
			a.mu.Lock()
			a.session = prior
			a.syncGPUParkLocked()
			a.mu.Unlock()
			if snap := a.Snapshot(); snap.Session.HardwareRoom {
				t.Fatalf("roomless session has a playing room: %+v", snap.Session)
			}
			inputs, poll := pollNative(t, nativeTestEvent(1, tc.code, 1), nativeTestEvent(1, tc.code, 2), nativeTestEvent(1, tc.code, 0))
			inputs.devices[0].kind = InputGamepad
			if tc.mapped {
				keys := make([]byte, 96)
				for code := 288; code <= 301; code++ {
					keys[code/8] |= 1 << uint(code%8)
				}
				inputs.devices[0].mapper = controller.NewMapper(controller.Device{Name: "Wireless Controller", Bus: 3, Vendor: 0x054c, Product: 0x0ce6, Version: 0x0111,
					Keys: keys, Abs: []byte{0x3f, 0, 0x03, 0, 0, 0, 0, 0}})
				if !inputs.devices[0].mapper.Guide(tc.code) {
					t.Fatal("controller mapping did not identify Guide")
				}
			}
			poll(a)
			waitFor(t, a, "native Guide stop", func(s Snapshot) bool { return len(rec.stops()) == 1 && s.Session.State != "active" })
			stops := rec.stops()
			if len(stops) != 1 {
				t.Fatalf("Guide posted %d stops", len(stops))
			}
			body, err := json.Marshal(stops[0])
			if err != nil {
				t.Fatal(err)
			}
			assertStopReleasesCapturedPlay(t, string(body), prior)
			if snap := a.Snapshot(); snap.Settings.Open || snap.Room.DuringPlay || snap.Session.ControlsOpen {
				t.Fatalf("Guide opened UI while stopping: %+v", snap)
			}
		})
	}
}

func TestNativeGuideOpensPlayingRoomWithoutStopping(t *testing.T) {
	var rec stopRecorder
	a, _ := kitDisplayApp(t, rec.server(t))
	_, poll := pollNative(t, nativeTestEvent(1, 316, 1), nativeTestEvent(1, 316, 0))
	poll(a)
	snap := waitFor(t, a, "native Guide playing controls", func(s Snapshot) bool { return s.Session.ControlsOpen })
	if snap.Session.State != "active" || snap.Session.Stopping || snap.Settings.Open || len(rec.stops()) != 0 {
		t.Fatalf("Guide did not preserve the playing session: session=%+v settings=%v stops=%v", snap.Session, snap.Settings.Open, rec.stops())
	}
}

func TestEvdevF12OpensZX81SelectorWithoutPFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a tape"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := startEmptyZX81Kit(t, dir)
	_, poll := pollNative(t, nativeTestEvent(1, nativeKeyF12, 1))
	poll(app)
	assertEmptyLibrarySelector(t, app, dir)
	_, repeat := pollNative(t, nativeTestEvent(1, nativeKeyF12, 2))
	repeat(app)
	if !app.Snapshot().TapePicker.Open {
		t.Fatal("F12 key repeat dismissed the selector")
	}
}

func TestIdleF12LeavesTheMenuAlone(t *testing.T) {
	app := newTestApp(nil, 1280, 720)
	_, poll := pollNative(t, nativeTestEvent(1, nativeKeyF12, 1), nativeTestEvent(1, nativeKeyF12, 0))
	poll(app)
	snap := app.Snapshot()
	if snap.Settings.Open || snap.TapePicker.Open || snap.Session.ControlsOpen {
		t.Fatalf("idle F12 opened chrome: settings=%v picker=%v controls=%v", snap.Settings.Open, snap.TapePicker.Open, snap.Session.ControlsOpen)
	}
}

func TestGuideAndF12LeaveTheMenuAloneWithNoCore(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	_, poll := pollNative(t, nativeTestEvent(1, 316, 1), nativeTestEvent(1, 316, 0))
	poll(a)
	if !a.Snapshot().Settings.Open {
		t.Fatal("Guide no longer opens Settings in the menu")
	}
}

// A DB-mapped Guide can sit on any evdev code. Without hid-playstation a
// DualSense is a generic HID pad with PS on code 300 and nothing on BTN_MODE.
func TestMappedGuideFollowsTheDB(t *testing.T) {
	genericDualSense := func(t *testing.T) *controller.Mapper {
		t.Helper()
		keys := make([]byte, 96)
		for code := 288; code <= 301; code++ {
			keys[code/8] |= 1 << uint(code%8)
		}
		mapper := controller.NewMapper(controller.Device{Name: "Wireless Controller", Bus: 3, Vendor: 0x054c, Product: 0x0ce6, Version: 0x0111,
			Keys: keys, Abs: []byte{0x3f, 0, 0x03, 0, 0, 0, 0, 0}})
		if mapper.Mapping() != "PS5 Controller" {
			t.Fatalf("mapping %q", mapper.Mapping())
		}
		return mapper
	}
	t.Run("BTN_MODE is not Guide on this pad", func(t *testing.T) {
		a := newTestApp(nil, 1280, 720)
		inputs, poll := pollNative(t, nativeTestEvent(1, 316, 1), nativeTestEvent(1, 316, 0))
		inputs.devices[0].mapper = genericDualSense(t)
		poll(a)
		if a.Snapshot().Settings.Open {
			t.Fatal("an unmapped BTN_MODE opened Settings")
		}
	})
	t.Run("mapped Guide opens Settings", func(t *testing.T) {
		a := newTestApp(nil, 1280, 720)
		inputs, poll := pollNative(t, nativeTestEvent(1, 300, 1), nativeTestEvent(1, 300, 0))
		inputs.devices[0].mapper = genericDualSense(t)
		poll(a)
		if !a.Snapshot().Settings.Open {
			t.Fatal("the DB's Guide did not open Settings")
		}
	})

}

// PowerA's 0x200f entry binds guide and start both to its BTN_START. Start
// reaches a kit-local core and does not stop it.

func TestEscapeAfterRoomReturnKeepsLegacySession(t *testing.T) {
	for _, tc := range []struct{ inputReady, hid bool }{{true, false}, {false, false}, {false, true}} {
		t.Run(fmt.Sprintf("input-ready-%t-hid-%t", tc.inputReady, tc.hid), func(t *testing.T) {
			var rec stopRecorder
			app := newTestApp(NewClient(rec.server(t).URL, nil), 1280, 720)
			t.Cleanup(app.Stop)
			app.SetRooms(rooms.NewIndex([]rooms.Pack{testRoomPack(t, "esc-test", "function load() end\nfunction draw() end")}), "")
			app.mu.Lock()
			app.session = hostclient.SessionResult{ID: "esc-session", State: "active", CoreKeyboardHID: tc.hid}
			if tc.inputReady {
				app.session.Input = &hostclient.SessionInput{State: "attached", Ready: true}
			}
			app.openRoomLocked("esc-test")
			app.roomDuringPlay = true
			app.mu.Unlock()
			in := &nativeInput{kind: InputKeyboard, fd: 41}
			now := time.Now()
			in.key(app, 1, 1, now)
			in.key(app, 1, 0, now)
			if snap := app.Snapshot(); snap.Room.DuringPlay || snap.Session.State != "active" || snap.Session.Stopping {
				t.Fatalf("first Escape did not return to active play: %+v", snap.Session)
			}
			in.key(app, 1, 1, now.Add(time.Second))
			in.key(app, 1, 0, now.Add(time.Second))
			if snap := app.Snapshot(); snap.Session.State != "active" || snap.Session.Stopping || len(rec.stops()) != 0 {
				t.Fatalf("second Escape stopped play: session=%+v stops=%v", snap.Session, rec.stops())
			}
		})
	}
}
