// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"encoding/binary"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

func TestVirtualMultiSourceKeyboardMenuCoreAndPhysicalMerge(t *testing.T) {
	ctx := context.Background()
	f, b, c := backendFixture(t)
	src := newFakeMultiSource()
	virt := NewVirtualMultiSource(src)
	defer virt.Close()

	p, err := NewProgramMultiInputPlatform(&programInputBase{}, b, virt, multiTestConfig())
	if err != nil {
		t.Fatal(err)
	}

	// Arm startup neutral fences.
	multiNext(t, p, "arm neutral")

	// Physical key held + virtual key pressed: merged report must include both keys.
	src.keys([8]byte{0x02, 0, 0x04}) // Left Shift + 'a'
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "press", Key: "b"}); apiErr != nil {
		t.Fatalf("virtual press: %v", apiErr)
	}
	frame, err := p.Next(ctx)
	if err != nil {
		t.Fatalf("Next merged press: %v", err)
	}
	if frame.Text != "bA" {
		t.Fatalf("merged Text = %q, want %q", frame.Text, "bA")
	}

	// Release virtual 'b' and physical 'a'.
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "release", Key: "b"}); apiErr != nil {
		t.Fatalf("virtual release: %v", apiErr)
	}
	src.keys([8]byte{})
	multiNext(t, p, "release both keyboards")

	// Tap 'o' in MENU emits CmdSettings cleanly.
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "o", HoldMS: 15}); apiErr != nil {
		t.Fatalf("virtual tap 'o': %v", apiErr)
	}
	multiNext(t, p, "menu tap 'o' opens Settings", tenfoot.CmdSettings)

	// Launch core and verify virtual keyboard typing reaches computer rows and Ctrl+Alt+Esc returns.
	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	multiNext(t, p, "enter ProgramRunning")

	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "press", Key: "enter"}); apiErr != nil {
		t.Fatalf("virtual press enter in core: %v", apiErr)
	}
	multiNext(t, p, "poll core enter")
	if got := f.cpu.keyboardRows[2] & (1 << (0x28 % 16)); got == 0 {
		t.Fatalf("expected enter usage in core keyboardRows[2], got %v", f.cpu.keyboardRows)
	}
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "release", Key: "enter"}); apiErr != nil {
		t.Fatalf("virtual release enter: %v", apiErr)
	}
	multiNext(t, p, "release enter in core")

	// Ctrl+Alt+Esc (0x01|0x04 = 0x05) stops the running core and returns CmdStop ("s").
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "escape", Modifiers: 0x05, HoldMS: 15}); apiErr != nil {
		t.Fatalf("virtual Ctrl+Alt+Esc: %v", apiErr)
	}
	multiNext(t, p, "Ctrl+Alt+Esc emits CmdStop", tenfoot.CmdStop)
	if _, err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestVirtualMultiSourceGamepadsAndMouseAndReset(t *testing.T) {
	ctx := context.Background()
	var prefs *ProgramPreferences
	f, b, c := backendFixture(t, func(fix *serviceFixture) {
		var err error
		prefs, err = LoadProgramPreferences(ctx, fix.s.state.store, false)
		if err != nil {
			t.Fatalf("LoadProgramPreferences: %v", err)
		}
		if err := fix.s.AttachPreferences(prefs); err != nil {
			t.Fatalf("AttachPreferences: %v", err)
		}
	})
	client := tenfoot.NewClient("http://native.invalid", &http.Client{Transport: b, Timeout: 5 * time.Second})
	app := tenfoot.NewApp(client, 1280, 720, 40)
	if err := app.SetPreferenceStore(prefs); err != nil {
		t.Fatalf("SetPreferenceStore: %v", err)
	}

	src := newFakeMultiSource()
	virt := NewVirtualMultiSource(src)
	defer virt.Close()
	cfg := multiTestConfig()
	cfg.App = app
	cfg.Preferences = prefs
	p, err := NewProgramMultiInputPlatform(&programInputBase{}, b, virt, cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Arm neutral.
	multiNext(t, p, "arm neutral")

	// Attach a virtual generic HID pad (NoGuide=true) and a virtual DualSense (BT).
	if st, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action: "attach",
		ID:     1000,
		Kind:   "hid",
		Name:   "HIL Virtual SNES",
	}); apiErr != nil || len(st.Gamepads) != 1 || st.Gamepads[0].Player != 1 {
		t.Fatalf("attach virtual HID: st=%+v err=%v", st, apiErr)
	}
	if st, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action:    "attach",
		ID:        1001,
		Kind:      "dualsense",
		Bluetooth: true,
	}); apiErr != nil || len(st.Gamepads) != 2 || st.Gamepads[1].Player != 2 {
		t.Fatalf("attach virtual DualSense: st=%+v err=%v", st, apiErr)
	}
	multiNext(t, p, "sync Tenfoot virtual pad topology")

	// Verify Tenfoot sees both virtual pads with correct families and prompt glyphs.
	if app.Snapshot().Gamepads != 2 {
		t.Fatalf("Tenfoot Gamepads = %d, want 2", app.Snapshot().Gamepads)
	}
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action:  "tap",
		ID:      1001,
		Buttons: []string{"north"},
		HoldMS:  15,
	}); apiErr != nil {
		t.Fatalf("DualSense tap north: %v", apiErr)
	}
	multiNext(t, p, "DualSense north sets PS glyphs", tenfoot.CmdDetails)
	if got := app.Snapshot().Prompts["A"]; got != string(gfx.PromptRune(gfx.PromptPlayStation, gfx.PromptSouth)) {
		t.Fatalf("Prompts[A] = %q, want PlayStation rune", got)
	}

	// Generic virtual HID pad Select+Start opens Settings (NoGuide=true).
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action:  "tap",
		ID:      1000,
		Buttons: []string{"select", "start"},
		HoldMS:  15,
	}); apiErr != nil {
		t.Fatalf("Generic Select+Start tap: %v", apiErr)
	}
	multiNext(t, p, "Generic Select+Start opens Settings", tenfoot.CmdSettings)

	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	// Re-open Computer handle advertising GamepadPorts and MouseRelative.
	wantCaps := cg.FesComputerCapabilityVideoFixed720p60 | cg.FesComputerCapabilityKeyboardHid | cg.FesComputerCapabilityGamepadPorts | cg.FesComputerCapabilityMouseRelative
	f.cpu.words[7] = uint16(wantCaps)
	var build [16]byte
	for i := range 8 {
		binary.LittleEndian.PutUint16(build[2*i:], f.cpu.words[8+i])
	}
	reopened, reopenErr := computer.Open(ctx, f.s.state.computer.port, computerLimits(), computer.Identity{
		Capabilities: wantCaps,
		Build:        build,
	})
	if reopenErr != nil {
		t.Fatalf("reopen Computer: %v", reopenErr)
	}
	f.s.state.computer.control = reopened
	f.s.state.viewMu.Lock()
	f.s.state.capabilities = wantCaps
	f.s.state.viewMu.Unlock()

	multiNext(t, p, "enter ProgramRunning")

	// Concurrently click virtual mouse & drive virtual pad D-Pad Left + A while polling.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = virt.DevInputMouse(ctx, agentapi.DevMouseRequest{Action: "click", DX: 7, DY: -4, Buttons: 1, HoldMS: 15})
	}()
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action:  "state",
		ID:      1000,
		Buttons: []string{"left", "a"},
	}); apiErr != nil {
		t.Fatalf("virtual pad state in core: %v", apiErr)
	}
	for i := 0; i < 4; i++ {
		if _, err := p.Next(ctx); err != nil {
			t.Fatalf("Next during core: %v", err)
		}
		time.Sleep(8 * time.Millisecond)
	}
	wg.Wait()
	if f.cpu.mouseWrites == 0 || f.cpu.controllerPorts[0] == 0 {
		t.Fatalf("expected mouse and controller port writes: mouseWrites=%d port0=%#x", f.cpu.mouseWrites, f.cpu.controllerPorts[0])
	}

	// Generic Select+Start in running core triggers CmdStop ("s").
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action:  "tap",
		ID:      1000,
		Buttons: []string{"select", "start"},
		HoldMS:  15,
	}); apiErr != nil {
		t.Fatalf("Select+Start tap in core: %v", apiErr)
	}
	multiNext(t, p, "Generic Select+Start in core emits CmdStop", tenfoot.CmdStop)
	if _, err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// Reset detaches virtual pads and clears Tenfoot gamepads.
	if st, apiErr := virt.DevInputReset(ctx); apiErr != nil || len(st.Gamepads) != 0 {
		t.Fatalf("DevInputReset: st=%+v err=%v", st, apiErr)
	}
	multiNext(t, p, "sync Tenfoot after reset")
	if app.Snapshot().Gamepads != 0 {
		t.Fatalf("Tenfoot Gamepads after reset = %d, want 0", app.Snapshot().Gamepads)
	}
}

func TestVirtualMultiSourceStateGenerationAndInterruptedTaps(t *testing.T) {
	ctx := context.Background()
	virt := NewVirtualMultiSource(nil)
	defer virt.Close()

	// Attaching neutral pad then updating via "state" must advance GamepadGeneration()
	// so cached snapshots stay current without a queued topology change.
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action: "attach",
		ID:     1000,
		Kind:   "dualsense",
	}); apiErr != nil {
		t.Fatalf("attach: %v", apiErr)
	}
	gen0 := virt.GamepadGeneration()
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action:  "state",
		ID:      1000,
		Buttons: []string{"a", "right"},
	}); apiErr != nil {
		t.Fatalf("state: %v", apiErr)
	}
	gen1 := virt.GamepadGeneration()
	if gen1 <= gen0 {
		t.Fatalf("GamepadGeneration after state = %d, want > %d", gen1, gen0)
	}

	// Interrupted keyboard tap: Shift+A held, long tap of B started, then reset mid-tap.
	// Delayed tap cleanup must not restore Shift after reset.
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "press", Key: "a", Modifiers: 0x02}); apiErr != nil {
		t.Fatalf("press Shift+A: %v", apiErr)
	}
	var kbWg sync.WaitGroup
	kbWg.Add(1)
	go func() {
		defer kbWg.Done()
		_, _ = virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "b", HoldMS: 100})
	}()
	time.Sleep(20 * time.Millisecond)
	if _, apiErr := virt.DevInputReset(ctx); apiErr != nil {
		t.Fatalf("reset during tap: %v", apiErr)
	}
	kbWg.Wait()
	st, apiErr := virt.DevInputStatus(ctx)
	if apiErr != nil {
		t.Fatalf("status after interrupted kb tap: %v", apiErr)
	}
	if st.KeyboardModifiers != 0 || len(st.KeyboardKeys) != 0 || !virt.KeyboardNeutral() {
		t.Fatalf("delayed tap cleanup leaked keyboard state after reset: %+v", st)
	}

	// Interrupted keyboard tap: newer press of same key stays held.
	kbWg.Add(1)
	go func() {
		defer kbWg.Done()
		_, _ = virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "a", HoldMS: 100})
	}()
	time.Sleep(20 * time.Millisecond)
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "press", Key: "a"}); apiErr != nil {
		t.Fatalf("newer press 'a': %v", apiErr)
	}
	kbWg.Wait()
	st, _ = virt.DevInputStatus(ctx)
	if len(st.KeyboardKeys) != 1 || st.KeyboardKeys[0] != 0x04 {
		t.Fatalf("delayed tap cleanup removed newer press 'a': %+v", st)
	}

	// Overlapping tap(A) + press(B) must release A without dropping B or sticking A.
	_, _ = virt.DevInputReset(ctx)
	kbWg.Add(1)
	go func() {
		defer kbWg.Done()
		_, _ = virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "a", Modifiers: 0x02, HoldMS: 100})
	}()
	time.Sleep(20 * time.Millisecond)
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "press", Key: "b"}); apiErr != nil {
		t.Fatalf("press 'b' during tap 'a': %v", apiErr)
	}
	kbWg.Wait()
	st, _ = virt.DevInputStatus(ctx)
	if st.KeyboardModifiers != 0 || len(st.KeyboardKeys) != 1 || st.KeyboardKeys[0] != 0x05 {
		t.Fatalf("overlapping tap 'a' + press 'b' left wrong state: %+v", st)
	}

	// Overlapping Shift taps of different durations keep Shift until the longer finishes.
	_, _ = virt.DevInputReset(ctx)
	kbWg.Add(2)
	go func() {
		defer kbWg.Done()
		_, _ = virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "a", Modifiers: 0x02, HoldMS: 50})
	}()
	go func() {
		defer kbWg.Done()
		time.Sleep(15 * time.Millisecond)
		_, _ = virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "b", Modifiers: 0x02, HoldMS: 110})
	}()
	time.Sleep(80 * time.Millisecond)
	st, _ = virt.DevInputStatus(ctx)
	if st.KeyboardModifiers != 0x02 || len(st.KeyboardKeys) != 1 || st.KeyboardKeys[0] != 0x05 {
		t.Fatalf("mid-overlap Shift/B state = %+v", st)
	}
	kbWg.Wait()
	st, _ = virt.DevInputStatus(ctx)
	if st.KeyboardModifiers != 0 || len(st.KeyboardKeys) != 0 || !virt.KeyboardNeutral() {
		t.Fatalf("completed overlapping taps left state: %+v", st)
	}

	// Interrupted gamepad tap: newer state stays held.
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{Action: "attach", ID: 1000, Kind: "hid"}); apiErr != nil {
		t.Fatalf("re-attach 1000: %v", apiErr)
	}
	var padWg sync.WaitGroup
	padWg.Add(1)
	go func() {
		defer padWg.Done()
		_, _ = virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{Action: "tap", ID: 1000, Buttons: []string{"a"}, HoldMS: 100})
	}()
	time.Sleep(20 * time.Millisecond)
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{Action: "state", ID: 1000, Buttons: []string{"b"}}); apiErr != nil {
		t.Fatalf("newer gamepad state: %v", apiErr)
	}
	padWg.Wait()
	st, _ = virt.DevInputStatus(ctx)
	if len(st.Gamepads) != 1 || len(st.Gamepads[0].Buttons) != 1 || st.Gamepads[0].Buttons[0] != "east" {
		t.Fatalf("delayed gamepad tap cleared newer state: %+v", st.Gamepads)
	}

	// Interrupted mouse click: newer state button mask stays held.
	var mouseWg sync.WaitGroup
	mouseWg.Add(1)
	go func() {
		defer mouseWg.Done()
		_, _ = virt.DevInputMouse(ctx, agentapi.DevMouseRequest{Action: "click", Buttons: 1, HoldMS: 100})
	}()
	time.Sleep(20 * time.Millisecond)
	if _, apiErr := virt.DevInputMouse(ctx, agentapi.DevMouseRequest{Action: "state", Buttons: 2}); apiErr != nil {
		t.Fatalf("newer mouse state: %v", apiErr)
	}
	mouseWg.Wait()
	st, _ = virt.DevInputStatus(ctx)
	if st.MouseButtons != 2 {
		t.Fatalf("delayed mouse click cleared newer state: %+v", st)
	}
}

func TestVirtualMultiSourceNilBaseHeadlessFallback(t *testing.T) {
	ctx := context.Background()
	_, b, c := backendFixture(t)
	virt := NewVirtualMultiSource(nil)
	defer virt.Close()

	client := tenfoot.NewClient("http://native.invalid", &http.Client{Transport: b, Timeout: 5 * time.Second})
	app := tenfoot.NewApp(client, 1280, 720, 40)
	cfg := multiTestConfig()
	cfg.App = app
	p, err := NewProgramMultiInputPlatform(&programInputBase{}, b, virt, cfg)
	if err != nil {
		t.Fatalf("NewProgramMultiInputPlatform(nil base): %v", err)
	}
	if err := app.SetBluetooth(p); err != nil {
		t.Fatalf("SetBluetooth: %v", err)
	}

	// Arm startup neutral fences with no physical USB source attached.
	multiNext(t, p, "arm neutral")

	// Bluetooth status and pairing queries must work without panicking when base is nil.
	if st := p.BluetoothStatus(); st.DongleConnected {
		t.Fatalf("expected Bluetooth dongle disconnected in headless mode, got %+v", st)
	}
	if err := p.StartBluetoothPairing(30 * time.Second); err != nil {
		t.Fatalf("unexpected error from StartBluetoothPairing in headless mode: %v", err)
	}
	if st := p.BluetoothStatus(); st.PairingActive || st.DongleConnected {
		t.Fatalf("expected headless Bluetooth pairing inactive and disconnected, got %+v", st)
	}

	// Virtual keyboard input works end-to-end in menu and running core.
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "o", HoldMS: 15}); apiErr != nil {
		t.Fatalf("virtual tap 'o': %v", apiErr)
	}
	multiNext(t, p, "headless menu tap 'o' opens Settings", tenfoot.CmdSettings)

	// Virtual gamepad attach and tap work without a physical USB source.
	if st, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action: "attach",
		ID:     VirtualGamepadBaseID,
		Kind:   "hid",
		Name:   "Headless Pad",
	}); apiErr != nil || len(st.Gamepads) != 1 {
		t.Fatalf("attach virtual gamepad: st=%+v err=%v", st, apiErr)
	}
	multiNext(t, p, "sync headless virtual pad")
	if got := app.Snapshot().Gamepads; got != 1 {
		t.Fatalf("Tenfoot Gamepads = %d, want 1", got)
	}

	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	multiNext(t, p, "enter ProgramRunning")
	if _, apiErr := virt.DevInputKeyboard(ctx, agentapi.DevKeyboardRequest{Action: "tap", Key: "escape", Modifiers: 0x05, HoldMS: 15}); apiErr != nil {
		t.Fatalf("virtual Ctrl+Alt+Esc: %v", apiErr)
	}
	multiNext(t, p, "Ctrl+Alt+Esc emits CmdStop", tenfoot.CmdStop)
	if _, err := c.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestVirtualMultiSourceSetPlayerPortSwapsPhysicalAndVirtual(t *testing.T) {
	ctx := context.Background()
	bus := newMultiTestBus()
	hub, err := usbhub.NewHub(bus, usbhub.Config{Now: func() time.Time { return time.Unix(700, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	virt := NewVirtualMultiSource(hub)
	defer virt.Close()

	if err := virt.Service(); err != nil {
		t.Fatalf("initial Service: %v", err)
	}
	// Attach virtual pad on P2 (ID=1000) alongside physical wired pad on P1 (ID=1).
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action: "attach",
		ID:     VirtualGamepadBaseID,
		Kind:   "switchpro",
		Name:   "Virtual Pro",
	}); apiErr != nil {
		t.Fatalf("attach virtual pad: %v", apiErr)
	}
	checkPorts := func(wantPhys, wantVirt int, label string) {
		t.Helper()
		var buf [usbhub.MaxGamepadDevices]usbhub.GamepadDevice
		n := virt.GamepadDevicesInto(buf[:])
		got := map[int]int{}
		for _, d := range buf[:n] {
			got[d.ID] = d.Player
		}
		if got[1] != wantPhys || got[VirtualGamepadBaseID] != wantVirt {
			t.Fatalf("%s: ports=%v, want phys=%d virt=%d", label, got, wantPhys, wantVirt)
		}
	}
	drainLastUpd := func() usbhub.GamepadUpdate {
		var last usbhub.GamepadUpdate
		for upd, ok := virt.NextGamepadUpdate(); ok; upd, ok = virt.NextGamepadUpdate() {
			last = upd
		}
		return last
	}
	checkPorts(1, 2, "initial")

	// 1. Virtual pad (P2) -> P1 swaps physical pad (P1) to P2.
	if err := virt.SetPlayerPort(VirtualGamepadBaseID, 1); err != nil {
		t.Fatalf("SetPlayerPort(virt, 1): %v", err)
	}
	checkPorts(2, 1, "after virt->P1")
	bus.report(multiTestPad, padConfirmReport)
	if err := virt.Service(); err != nil {
		t.Fatalf("Service after swap: %v", err)
	}
	if _, apiErr := virt.DevInputGamepad(ctx, agentapi.DevGamepadRequest{
		Action:  "state",
		ID:      VirtualGamepadBaseID,
		Buttons: []string{"east"},
	}); apiErr != nil {
		t.Fatalf("set virtual east: %v", apiErr)
	}
	upd := drainLastUpd()
	if upd.Ports[0] != (1<<5) || upd.Ports[1] != (1<<4) {
		t.Fatalf("after virt->P1 routing: Ports=%#v, want P1=east(0x20) P2=south(0x10)", upd.Ports)
	}

	// 2. Reverse: physical pad (P2) -> P1 swaps virtual pad (P1) back to P2.
	if err := virt.SetPlayerPort(1, 1); err != nil {
		t.Fatalf("SetPlayerPort(phys, 1): %v", err)
	}
	checkPorts(1, 2, "after phys->P1")
	upd = drainLastUpd()
	if upd.Ports[0] != (1<<4) || upd.Ports[1] != (1<<5) {
		t.Fatalf("after phys->P1 routing: Ports=%#v, want P1=south(0x10) P2=east(0x20)", upd.Ports)
	}

	// 3. Overflow virtual pad (Player=0) -> P1 displaces physical pad to Player=0 via ClearPlayerPort.
	virt.mu.Lock()
	virt.virtPads[VirtualGamepadBaseID].player = 0
	virt.mu.Unlock()
	if err := virt.SetPlayerPort(VirtualGamepadBaseID, 1); err != nil {
		t.Fatalf("SetPlayerPort(overflow virt, 1): %v", err)
	}
	checkPorts(0, 1, "after overflow virt->P1")
}
