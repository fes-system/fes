package tenfoot

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
)

type fakeBluetoothController struct {
	status    BluetoothStatus
	startErr  error
	stopErr   error
	forgetErr error
	starts    []time.Duration
	stops     int
	forgotten []string
}

func (f *fakeBluetoothController) BluetoothStatus() BluetoothStatus {
	st := f.status
	if len(st.Devices) > 0 {
		st.Devices = append([]BluetoothDevice(nil), st.Devices...)
	}
	return st
}

func (f *fakeBluetoothController) StartBluetoothPairing(duration time.Duration) error {
	f.starts = append(f.starts, duration)
	if f.startErr != nil {
		return f.startErr
	}
	f.status.PairingActive = true
	f.status.PairingRemaining = duration
	return nil
}

func (f *fakeBluetoothController) StopBluetoothPairing() error {
	f.stops++
	if f.stopErr != nil {
		return f.stopErr
	}
	f.status.PairingActive = false
	f.status.PairingRemaining = 0
	return nil
}

func (f *fakeBluetoothController) ForgetBluetoothDevice(address string) error {
	f.forgotten = append(f.forgotten, address)
	if f.forgetErr != nil {
		return f.forgetErr
	}
	kept := f.status.Devices[:0]
	for _, dev := range f.status.Devices {
		if !strings.EqualFold(dev.Address, address) {
			kept = append(kept, dev)
		} else if dev.Connected && f.status.ConnectedCount > 0 {
			f.status.ConnectedCount--
		}
	}
	f.status.Devices = kept
	return nil
}

func TestSetBluetoothValidationAndSectionOmission(t *testing.T) {
	app := pairedKitSettingsApp(t)
	if err := app.SetBluetooth(nil); err == nil {
		t.Fatal("expected error for nil BluetoothController")
	}
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	if strings.Contains(settingsLabels(app.Snapshot()), "Bluetooth") {
		t.Fatal("Bluetooth section should be omitted when no BluetoothController is attached")
	}

	app.Start(t.Context())
	defer app.Stop()
	if err := app.SetBluetooth(&fakeBluetoothController{}); err == nil {
		t.Fatal("expected SetBluetooth after Start to fail")
	}
}

func TestSettingsBluetoothPairingAndForgetLifecycle(t *testing.T) {
	app := pairedKitSettingsApp(t)
	bt := &fakeBluetoothController{
		status: BluetoothStatus{
			DongleConnected: false,
		},
	}
	if err := app.SetBluetooth(bt); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	if got := settingsRowByID(t, app, settingsSectionRowPrefix+settingsSectionBluetooth).Value; got != "No adapter" {
		t.Fatalf("no-adapter summary = %q", got)
	}

	// Open Bluetooth section with no adapter -> bt-pair refuses gracefully.
	focusSettingsRow(t, app, "bt-pair", now)
	if snap := app.Snapshot(); snap.Settings.Title != "Bluetooth" || settingsLabels(snap) != "Adapter, Pair a device, Paired devices" {
		t.Fatalf("no-adapter rows = %#v", snap.Settings)
	}
	app.HandleCommand(CmdSelect, now)
	if snap := app.Snapshot(); snap.Settings.Status != "Connect a USB Bluetooth adapter" {
		t.Fatalf("no-adapter pair status = %q", snap.Settings.Status)
	}

	// Plug adapter + add one connected pad (P1) and one paired-offline controller.
	bt.status = BluetoothStatus{
		DongleConnected: true,
		DongleName:      "Realtek RTL8761BU",
		ConnectedCount:  1,
		Devices: []BluetoothDevice{
			{Address: "AA:BB:CC:DD:EE:01", Name: "DualSense Wireless Controller", Kind: "DualSense", Connected: true, Slot: 1},
			{Address: "AA:BB:CC:DD:EE:02", Name: "Pro Controller", Kind: "Switch Pro"},
		},
		BondsPending: true,
	}
	snap := app.Snapshot()
	if !strings.HasPrefix(snap.Settings.Hint, "Bluetooth bonds waiting to save · ") {
		t.Fatalf("expected bond pending prefix in hint, got %q", snap.Settings.Hint)
	}
	if got := settingsRowByID(t, app, "bt-adapter").Value; got != "Realtek RTL8761BU" {
		t.Fatalf("adapter value = %q", got)
	}
	if got := settingsRowByID(t, app, "bt-device-AA:BB:CC:DD:EE:01").Value; got != "Connected  ·  P1" {
		t.Fatalf("connected device value = %q", got)
	}
	if got := settingsRowByID(t, app, "bt-device-AA:BB:CC:DD:EE:02").Value; got != "Paired  ·  Switch Pro" {
		t.Fatalf("offline device value = %q", got)
	}

	// Pairing requires a second Select before opening the 30s window.
	focusSettingsRow(t, app, "bt-pair", now)
	app.HandleCommand(CmdSelect, now)
	if len(bt.starts) != 0 {
		t.Fatal("first Select should only confirm the nearby-controller pairing action")
	}
	if got := settingsRowByID(t, app, "bt-pair").Value; got != "A again to pair a nearby pad, keyboard or mouse" {
		t.Fatalf("pairing confirmation = %q", got)
	}
	app.HandleCommand(CmdSelect, now)
	if len(bt.starts) != 1 || bt.starts[0] != 30*time.Second {
		t.Fatalf("expected 30s pairing start, got %v", bt.starts)
	}
	bt.status.PairingRemaining = 14200 * time.Millisecond
	if got := settingsRowByID(t, app, "bt-pair").Value; got != "Pairing (15s)  ·  A stop" {
		t.Fatalf("pairing value = %q", got)
	}
	// Back to section list checks summary during pairing.
	app.HandleCommand(CmdBack, now)
	if got := settingsRowByID(t, app, settingsSectionRowPrefix+settingsSectionBluetooth).Value; got != "Pairing  ·  15s left" {
		t.Fatalf("pairing summary = %q", got)
	}
	focusSettingsRow(t, app, "bt-pair", now)
	app.HandleCommand(CmdSelect, now)
	if bt.stops != 1 || bt.status.PairingActive {
		t.Fatalf("expected pairing stopped, stops=%d active=%t", bt.stops, bt.status.PairingActive)
	}

	// Render check at 1280x720.
	dev, err := gfx.NewSoftware(1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	presenter, err := NewPresenter(dev)
	if err != nil {
		t.Fatal(err)
	}
	defer presenter.Close()
	if err := presenter.Draw(app.Snapshot()); err != nil {
		t.Fatalf("Draw settings bluetooth failed: %v", err)
	}

	// First Select on paired device arms two-press confirm; Up/Down cancels it.
	focusSettingsRow(t, app, "bt-device-AA:BB:CC:DD:EE:02", now)
	app.HandleCommand(CmdSelect, now)
	if got := settingsRowByID(t, app, "bt-device-AA:BB:CC:DD:EE:02").Value; got != "A again to forget" {
		t.Fatalf("forget confirm = %q", got)
	}
	if len(bt.forgotten) != 0 {
		t.Fatal("first Select should not forget without confirmation")
	}
	app.HandleCommand(CmdUp, now)
	app.HandleCommand(CmdDown, now)
	if got := settingsRowByID(t, app, "bt-device-AA:BB:CC:DD:EE:02").Value; got != "Paired  ·  Switch Pro" {
		t.Fatalf("moving away did not cancel forget confirm: %q", got)
	}

	// Failed bond save prefix surfaces in footer, then second Select forgets device.
	bt.status.BondsPending = false
	bt.status.BondsSaveFailed = true
	snap = app.Snapshot()
	if !strings.HasPrefix(snap.Settings.Hint, "Bluetooth bonds not saved · ") {
		t.Fatalf("expected bond save failed prefix in hint, got %q", snap.Settings.Hint)
	}

	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdSelect, now)
	if len(bt.forgotten) != 1 || bt.forgotten[0] != "AA:BB:CC:DD:EE:02" {
		t.Fatalf("expected AA:BB:CC:DD:EE:02 forgotten, got %v", bt.forgotten)
	}
	if len(bt.status.Devices) != 1 {
		t.Fatalf("expected 1 device remaining, got %+v", bt.status.Devices)
	}

	// Error paths on Start/Stop/Forget surface cleanly in settingsStatus.
	bt.forgetErr = errors.New("forget failed")
	focusSettingsRow(t, app, "bt-device-AA:BB:CC:DD:EE:01", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdSelect, now)
	if got := app.Snapshot().Settings.Status; got != "forget failed" {
		t.Fatalf("forget error status = %q", got)
	}
	bt.startErr = errors.New("start failed")
	focusSettingsRow(t, app, "bt-pair", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdSelect, now)
	if got := app.Snapshot().Settings.Status; got != "start failed" {
		t.Fatalf("start error status = %q", got)
	}
	bt.startErr = nil
	bt.status.PairingActive = true
	bt.stopErr = errors.New("stop failed")
	app.HandleCommand(CmdSelect, now)
	if got := app.Snapshot().Settings.Status; got != "stop failed" {
		t.Fatalf("stop error status = %q", got)
	}
}

// The status line follows a pairing window to its end.
func TestSettingsBluetoothPairingEndsOnAResult(t *testing.T) {
	paired := BluetoothDevice{Address: "AA:BB:CC:DD:EE:01", Name: "DualSense Wireless Controller", Connected: true}
	known := func(connected bool) BluetoothDevice {
		return BluetoothDevice{Address: "AA:BB:CC:DD:EE:02", Name: "Pro Controller", Connected: connected}
	}
	for _, tc := range []struct {
		end  func(*BluetoothStatus)
		want string
	}{
		{func(st *BluetoothStatus) { st.Devices = append(st.Devices, paired) }, "DualSense Wireless Controller is paired and connected"},
		{func(st *BluetoothStatus) {
			st.Devices = append(st.Devices, paired)
			st.Devices[0], st.PairedAddress = known(true), known(true).Address
		}, "Pro Controller is paired and connected"},
		{func(st *BluetoothStatus) { st.Devices[0] = known(true) }, "No new device paired. Select Pair a device to try again."},
		{func(st *BluetoothStatus) {}, "No new device paired. Select Pair a device to try again."},
		{func(st *BluetoothStatus) { *st = BluetoothStatus{} }, "The Bluetooth adapter was unplugged"},
	} {
		app := pairedKitSettingsApp(t)
		bt := &fakeBluetoothController{status: BluetoothStatus{
			DongleConnected: true,
			Devices:         []BluetoothDevice{known(false)},
		}}
		if err := app.SetBluetooth(bt); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		app.HandleCommand(CmdSettings, now)
		focusSettingsRow(t, app, "bt-pair", now)
		app.HandleCommand(CmdSelect, now)
		app.HandleCommand(CmdSelect, now)
		app.Tick(now)
		if got := app.Snapshot().Settings.Status; got != bluetoothPairPrompt {
			t.Fatalf("status while pairing = %q", got)
		}
		bt.status.PairingActive = false
		tc.end(&bt.status)
		app.Tick(now)
		if got := app.Snapshot().Settings.Status; got != tc.want {
			t.Fatalf("status after pairing = %q, want %q", got, tc.want)
		}
	}
}

// keptOpenBluetooth is an adapter whose window outlives the first pairing.
type keptOpenBluetooth struct {
	fakeBluetoothController
	extends []time.Duration
}

func (f *keptOpenBluetooth) ExtendBluetoothPairing(d time.Duration) error {
	f.extends = append(f.extends, d)
	f.status.PairingActive, f.status.PairingRemaining = true, d
	return nil
}

// A keyboard and then a mouse pair in one window, each named as it pairs.
func TestSettingsBluetoothPairsSeveralDevicesInOneWindow(t *testing.T) {
	app := pairedKitSettingsApp(t)
	bt := &keptOpenBluetooth{fakeBluetoothController: fakeBluetoothController{status: BluetoothStatus{DongleConnected: true}}}
	if err := app.SetBluetooth(bt); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "bt-pair", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdSelect, now)
	if len(bt.extends) != 1 || bt.extends[0] != openBluetoothPairingDuration || len(bt.starts) != 0 {
		t.Fatalf("window: extends %v, starts %v", bt.extends, bt.starts)
	}
	expect := func(want string) {
		t.Helper()
		app.Tick(now)
		if got := app.Snapshot().Settings.Status; got != want {
			t.Fatalf("status = %q, want %q", got, want)
		}
	}
	expect(bluetoothPairPrompt)
	for i, name := range []string{"Keyboard", "Mouse"} {
		dev := BluetoothDevice{Address: fmt.Sprintf("AA:BB:CC:DD:EE:0%d", i), Name: name, Connected: true}
		bt.status.Devices = append(bt.status.Devices, dev)
		bt.status.PairedAddress = dev.Address
		expect(name + " is paired and connected. You can pair another now.")
	}
	bt.status.PairingActive = false
	expect("Mouse is paired and connected")
	if app.bluetoothPairing != nil {
		t.Fatal("still following a window that ended")
	}
}

func TestSettingsBluetoothPasskeyDisplayLifecycle(t *testing.T) {
	app := pairedKitSettingsApp(t)
	bt := &keptOpenBluetooth{fakeBluetoothController: fakeBluetoothController{status: BluetoothStatus{DongleConnected: true}}}
	if err := app.SetBluetooth(bt); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "bt-pair", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdSelect, now)
	bt.status.PairingRemaining = 30 * time.Second
	app.Tick(now)
	if got := app.Snapshot().Settings.Status; got != bluetoothPairPrompt {
		t.Fatalf("initial pairing status = %q, want %q", got, bluetoothPairPrompt)
	}

	// Passkey notification updates summary, bt-pair row, and status line.
	bt.status.PairingPasskey = "042719"
	app.Tick(now)
	if got := app.settingsBluetoothSummaryLocked(); got != "Type 042719 + Enter" {
		t.Fatalf("summary with passkey = %q", got)
	}
	if got := settingsRowByID(t, app, "bt-pair").Value; got != "Type 042719 + Enter (30s)  ·  A stop" {
		t.Fatalf("bt-pair row with passkey = %q", got)
	}
	if got := app.Snapshot().Settings.Status; got != "Type 042719 and press Enter on the keyboard" {
		t.Fatalf("status with passkey = %q", got)
	}

	// Clearing passkey before any device pairs restores the pairing prompt.
	bt.status.PairingPasskey = ""
	app.Tick(now)
	if got := app.Snapshot().Settings.Status; got != bluetoothPairPrompt {
		t.Fatalf("status after passkey cleared = %q, want %q", got, bluetoothPairPrompt)
	}

	// First device pairs in the open window.
	dev := BluetoothDevice{Address: "AA:BB:CC:DD:EE:01", Name: "Keyboard", Connected: true}
	bt.status.Devices = append(bt.status.Devices, dev)
	bt.status.PairedAddress = dev.Address
	app.Tick(now)
	if got := app.Snapshot().Settings.Status; got != "Keyboard is paired and connected. You can pair another now." {
		t.Fatalf("status after first pair = %q", got)
	}

	// Second keyboard passkey takes precedence over the earlier paired status.
	bt.status.PairingPasskey = "123456"
	app.Tick(now)
	if got := app.Snapshot().Settings.Status; got != "Type 123456 and press Enter on the keyboard" {
		t.Fatalf("status for second keyboard passkey = %q", got)
	}
}
