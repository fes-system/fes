package tenfoot

import (
	"fmt"
	"strings"
	"time"
)

const (
	defaultBluetoothPairingDuration = 30 * time.Second
	// openBluetoothPairingDuration is for an adapter that keeps the window
	// open after a device has paired: time for a keyboard and then a mouse.
	openBluetoothPairingDuration     = time.Minute
	settingsBluetoothDeviceRowPrefix = "bt-device-"
)

// BluetoothDevice describes one paired or connected Bluetooth device for
// Settings › Bluetooth.
type BluetoothDevice struct {
	Address   string
	Name      string
	Kind      string
	Connected bool
	Slot      int
}

// BluetoothStatus describes the local Bluetooth adapter, active pairing window,
// paired/connected devices, and bond save status.
type BluetoothStatus struct {
	DongleConnected  bool
	DongleName       string
	PairingActive    bool
	PairingRemaining time.Duration
	// PairingPasskey is a 6-digit SSP passkey to type on a pairing keyboard,
	// when the adapter has requested one.
	PairingPasskey string
	ConnectedCount int
	Devices        []BluetoothDevice
	// PairedAddress is the device that paired in the last pairing window,
	// where the adapter says so.
	PairedAddress   string
	BondsPending    bool
	BondsSaveFailed bool
}

// BluetoothController connects Settings › Bluetooth to a local Bluetooth stack.
// BluetoothStatus must be nonblocking and perform no IO; no method may call back into App.
type BluetoothController interface {
	BluetoothStatus() BluetoothStatus
	StartBluetoothPairing(duration time.Duration) error
	StopBluetoothPairing() error
	ForgetBluetoothDevice(address string) error
}

// SetBluetooth attaches an optional local Bluetooth controller before Start.
func (a *App) SetBluetooth(bt BluetoothController) error {
	if a == nil || bt == nil {
		return fmt.Errorf("tenfoot bluetooth controller is nil")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		return fmt.Errorf("tenfoot bluetooth controller must be set before Start")
	}
	a.bluetooth = bt
	return nil
}

func settingsBluetoothDeviceRowID(addr string) string {
	return settingsBluetoothDeviceRowPrefix + strings.ToUpper(strings.TrimSpace(addr))
}

func parseSettingsBluetoothDeviceRowID(id string) (string, bool) {
	addr, ok := strings.CutPrefix(id, settingsBluetoothDeviceRowPrefix)
	if !ok || strings.TrimSpace(addr) == "" {
		return "", false
	}
	return addr, true
}

func btRemainingSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Second - 1) / time.Second)
}

func (a *App) bluetoothStatusLocked() BluetoothStatus {
	if a.bluetooth == nil {
		return BluetoothStatus{}
	}
	return a.bluetooth.BluetoothStatus()
}

func (a *App) settingsBluetoothSummaryLocked() string {
	st := a.bluetoothStatusLocked()
	if st.PairingActive {
		if passkey := strings.TrimSpace(st.PairingPasskey); passkey != "" {
			return fmt.Sprintf("Type %s + Enter", passkey)
		}
		if sec := btRemainingSeconds(st.PairingRemaining); sec > 0 {
			return fmt.Sprintf("Pairing  ·  %ds left", sec)
		}
		return "Pairing…"
	}
	if !st.DongleConnected {
		if len(st.Devices) > 0 {
			return fmt.Sprintf("No adapter  ·  %d paired", len(st.Devices))
		}
		return "No adapter"
	}
	if st.ConnectedCount > 0 {
		if len(st.Devices) > st.ConnectedCount {
			return fmt.Sprintf("%d connected  ·  %d paired", st.ConnectedCount, len(st.Devices))
		}
		return fmt.Sprintf("%d connected", st.ConnectedCount)
	}
	if len(st.Devices) > 0 {
		return fmt.Sprintf("%d paired", len(st.Devices))
	}
	return "Ready"
}

func (a *App) settingsBluetoothRowsLocked() []SettingsRow {
	if a.bluetooth == nil {
		return nil
	}
	st := a.bluetooth.BluetoothStatus()
	adapter := "Not connected"
	if st.DongleConnected {
		adapter = strings.TrimSpace(st.DongleName)
		if adapter == "" {
			adapter = "Connected"
		}
	}
	pairValue := "Connect a USB Bluetooth adapter"
	switch {
	case st.PairingActive:
		if passkey := strings.TrimSpace(st.PairingPasskey); passkey != "" {
			if sec := btRemainingSeconds(st.PairingRemaining); sec > 0 {
				pairValue = a.padHintLocked(fmt.Sprintf("Type %s + Enter (%ds)  ·  A stop", passkey, sec))
			} else {
				pairValue = a.padHintLocked(fmt.Sprintf("Type %s + Enter  ·  A stop", passkey))
			}
		} else if sec := btRemainingSeconds(st.PairingRemaining); sec > 0 {
			pairValue = a.padHintLocked(fmt.Sprintf("Pairing (%ds)  ·  A stop", sec))
		} else {
			pairValue = a.padHintLocked("Pairing  ·  A stop")
		}
	case st.DongleConnected:
		if a.settingsConfirm == "bt-pair" {
			pairValue = a.padHintLocked("A again to pair a nearby pad, keyboard or mouse")
		} else {
			pairValue = a.padHintLocked("A pair")
		}
	}
	rows := []SettingsRow{
		{ID: "bt-adapter", Label: "Adapter", Value: adapter},
		{ID: "bt-pair", Label: "Pair a device", Value: pairValue},
	}
	if len(st.Devices) == 0 {
		return append(rows, SettingsRow{ID: "bt-none", Label: "Paired devices", Value: "None"})
	}
	for _, dev := range st.Devices {
		addr := strings.TrimSpace(dev.Address)
		if addr == "" {
			continue
		}
		id := settingsBluetoothDeviceRowID(addr)
		label := strings.TrimSpace(dev.Name)
		kind := strings.TrimSpace(dev.Kind)
		if label == "" {
			label = kind
		}
		if label == "" {
			label = addr
		}
		var value string
		switch {
		case a.settingsConfirm == id:
			value = a.padHintLocked("A again to forget")
		case dev.Connected:
			if dev.Slot > 0 {
				value = fmt.Sprintf("Connected  ·  P%d", dev.Slot)
			} else {
				value = "Connected"
			}
		case kind != "" && !strings.EqualFold(kind, label):
			value = "Paired  ·  " + kind
		default:
			value = "Paired"
		}
		rows = append(rows, SettingsRow{ID: id, Label: label, Value: value})
	}
	return rows
}

func (a *App) toggleSettingsBluetoothPairingLocked() {
	if a.bluetooth == nil {
		return
	}
	st := a.bluetooth.BluetoothStatus()
	if st.PairingActive {
		if err := a.bluetooth.StopBluetoothPairing(); err != nil {
			a.settingsStatus = settingsStatusError(err)
		} else {
			a.settingsStatus = "Bluetooth pairing stopped"
		}
		a.status = a.settingsStatus
		return
	}
	if !st.DongleConnected {
		a.settingsConfirm = ""
		a.settingsStatus = "Connect a USB Bluetooth adapter"
		a.status = a.settingsStatus
		return
	}
	if a.settingsConfirm != "bt-pair" {
		a.settingsConfirm = "bt-pair"
		a.settingsStatus = ""
		return
	}
	a.settingsConfirm = ""
	var err error
	if bt, ok := a.bluetooth.(bluetoothPairingExtender); ok {
		err = bt.ExtendBluetoothPairing(openBluetoothPairingDuration)
	} else {
		err = a.bluetooth.StartBluetoothPairing(defaultBluetoothPairingDuration)
	}
	if err != nil {
		a.settingsStatus = settingsStatusError(err)
	} else {
		a.settingsStatus = bluetoothPairPrompt
		a.bluetoothPairing = &bluetoothPairRun{before: map[string]bool{}, status: bluetoothPairPrompt}
		for _, dev := range st.Devices {
			a.bluetoothPairing.before[dev.Address] = true
		}
	}
	a.status = a.settingsStatus
}

// bluetoothPairPrompt stands on the status line while the pairing window is
// open and nothing has paired; followBluetoothPairingLocked then puts the
// result there.
const bluetoothPairPrompt = "Put the pad, keyboard or mouse in pairing mode"

// bluetoothPairRun is a pairing window opened in Settings.
type bluetoothPairRun struct {
	// before holds the devices known when the window opened, by address.
	before map[string]bool
	// status is the line the window last put up. Another line in its place
	// belongs to something else and stays.
	status         string
	showingPasskey bool
}

// paired is the device that paired last in the window. An adapter that does
// not name that device has added it to the list; a known one that reconnected
// was there already.
func (r *bluetoothPairRun) paired(st BluetoothStatus) (BluetoothDevice, bool) {
	for _, dev := range st.Devices {
		if dev.Address == st.PairedAddress || st.PairedAddress == "" && !r.before[dev.Address] {
			return dev, true
		}
	}
	return BluetoothDevice{}, false
}

// followBluetoothPairingLocked says how a pairing window opened in Settings is
// going: which device paired, and that the window is still open for another,
// or that it ended without one.
func (a *App) followBluetoothPairingLocked() {
	run := a.bluetoothPairing
	if run == nil {
		return
	}
	st := a.bluetoothStatusLocked()
	if !st.PairingActive {
		a.bluetoothPairing = nil
	}
	if a.settingsStatus != run.status {
		return
	}
	passkey := strings.TrimSpace(st.PairingPasskey)
	dev, ok := run.paired(st)
	switch {
	case st.PairingActive && passkey != "":
		next := fmt.Sprintf("Type %s and press Enter on the keyboard", passkey)
		if run.status == next && run.showingPasskey {
			return
		}
		run.status = next
		run.showingPasskey = true
	case ok:
		run.showingPasskey = false
		name := strings.TrimSpace(dev.Name)
		if name == "" {
			name = "Device"
		}
		run.status = name + " is paired"
		if dev.Connected {
			run.status += " and connected"
		}
		if st.PairingActive {
			run.status += ". You can pair another now."
		}
	case st.PairingActive:
		if !run.showingPasskey {
			return
		}
		run.showingPasskey = false
		run.status = bluetoothPairPrompt
	case !st.DongleConnected:
		run.showingPasskey = false
		run.status = "The Bluetooth adapter was unplugged"
	default:
		run.showingPasskey = false
		run.status = "No new device paired. Select Pair a device to try again."
	}
	a.settingsStatus = run.status
	a.status = a.settingsStatus
}

func (a *App) handleSettingsBluetoothDeviceLocked(id, addr string) {
	if a.bluetooth == nil {
		return
	}
	if a.settingsConfirm != id {
		a.settingsConfirm = id
		a.settingsStatus = ""
		return
	}
	a.settingsConfirm = ""
	if err := a.bluetooth.ForgetBluetoothDevice(addr); err != nil {
		a.settingsStatus = settingsStatusError(err)
		a.status = a.settingsStatus
		return
	}
	a.settingsStatus = "Device forgotten"
	a.status = a.settingsStatus
	a.clampSettingsIndexLocked()
}
