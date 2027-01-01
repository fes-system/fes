// SPDX-License-Identifier: GPL-3.0-or-later
package bt

import (
	"errors"
	"fmt"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/bt/hci"
	"github.com/fes-system/fes/platform/embedded/fesos/bt/hidp"
	"github.com/fes-system/fes/platform/embedded/fesos/bt/l2cap"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
)

const dongleRetryBackoff = 500 * time.Millisecond

// Manager supervises one hotpluggable USB Bluetooth HCI dongle on a usb.BusHost
// and drives Classic Bluetooth HIDP sessions for up to 4 concurrent Sony
// DualSense, DualShock 4, Nintendo Switch Pro, BT HID Keyboard, and BT HID
// Boot Mouse devices.
type Manager struct {
	bus   usb.BusHost
	bonds *l2cap.BondStore
	fw    hci.FirmwareLoader
	now   func() time.Time

	dongleAddr     uint8
	tr             *hci.Transport
	sess           *hidp.Session
	gameplayActive bool
	retryAfter     time.Time

	OnGamepadState       func(slot uint8, kind controllers.Kind, state controllers.State)
	OnKeyboardReport     func(report []byte)
	OnSlotKeyboardReport func(slot uint8, report []byte)
	OnSlotMouseReport    func(slot uint8, dx, dy int8, buttons uint8)
	OnSlotChanged         func(slot uint8, connected bool, kind controllers.Kind, name string)
	OnDongleChanged       func(connected bool, spec hci.DongleSpec)
	OnPasskeyNotification func(addr l2cap.BDAddr, passkey uint32)
	// Optional bounded control-plane trace sink for BT adapter and pairing state.
	OnTrace func(string)
}

// NewManager constructs a Bluetooth input manager bound to bus. Any USB
// Bluetooth dongle already attached to bus is discovered on the first Service().
func NewManager(bus usb.BusHost, bonds *l2cap.BondStore, fw hci.FirmwareLoader, now func() time.Time) *Manager {
	if bonds == nil {
		bonds = l2cap.NewBondStore()
	}
	if now == nil {
		now = time.Now
	}
	return &Manager{bus: bus, bonds: bonds, fw: fw, now: now}
}

// DongleConnected reports whether an initialized USB BT HCI dongle is active.
func (m *Manager) DongleConnected() bool { return m != nil && m.sess != nil }

// DongleSpec returns the active dongle's curated specification and quirks.
func (m *Manager) DongleSpec() hci.DongleSpec {
	if m == nil || m.tr == nil {
		return hci.DongleSpec{}
	}
	return m.tr.Spec()
}

// Bonds returns the shared BondStore for FES/BTBONDS.JSON checkpointing.
func (m *Manager) Bonds() *l2cap.BondStore { return m.bonds }

// PairingActive reports whether a bounded SSP pairing window is currently open.
func (m *Manager) PairingActive() bool {
	return m != nil && m.sess != nil && m.sess.PairingActive()
}

// PairingRemaining returns the remaining duration of an active SSP pairing window.
func (m *Manager) PairingRemaining() time.Duration {
	if m == nil || m.sess == nil {
		return 0
	}
	return m.sess.PairingRemaining()
}

// ActivePasskey returns the current 6-digit SSP passkey to display for a
// pairing keyboard, if one has been notified.
func (m *Manager) ActivePasskey() (l2cap.BDAddr, uint32, bool) {
	if m == nil || m.sess == nil {
		return l2cap.BDAddr{}, 0, false
	}
	return m.sess.ActivePasskey()
}

// ForgetDevice closes any open pairing window, deletes any stored bond for
// addr, and disconnects any active link so the forgotten peer cannot re-pair.
func (m *Manager) ForgetDevice(addr l2cap.BDAddr) (bool, error) {
	if m == nil {
		return false, errors.New("bt: nil manager")
	}
	var stopErr error
	if m.sess != nil && m.sess.PairingActive() {
		stopErr = m.sess.SetPairingMode(false, 0)
	}
	removed := m.bonds.Remove(addr)
	var disconnected bool
	if m.sess != nil {
		var err error
		disconnected, err = m.sess.DisconnectAddr(addr)
		if err != nil {
			return removed || disconnected, err
		}
	}
	if stopErr != nil {
		return removed || disconnected, stopErr
	}
	return removed || disconnected, nil
}

// StartPairing opens a bounded SSP pairing window (default 30 s) for Tenfoot
// Settings. Refused while gameplay is active so RF inquiry never disrupts play.
func (m *Manager) StartPairing(duration time.Duration) error {
	if m == nil || m.sess == nil {
		return errors.New("bt: no Bluetooth dongle connected")
	}
	if m.gameplayActive {
		return errors.New("bt: cannot start pairing while gameplay is active")
	}
	return m.sess.SetPairingMode(true, duration)
}

// StopPairing closes an open SSP pairing window and restores Page Scan only.
func (m *Manager) StopPairing() error {
	if m == nil || m.sess == nil {
		return nil
	}
	return m.sess.SetPairingMode(false, 0)
}

// SetGameplayActive transitions the radio between gameplay mode (ScanDisabled,
// zero RF scan spikes) and menu/idle mode (Page Scan only for fast reconnect).
func (m *Manager) SetGameplayActive(active bool) error {
	if m == nil {
		return nil
	}
	m.gameplayActive = active
	if m.sess == nil {
		return nil
	}
	return m.sess.SetGameplayActive(active)
}

// ConnectedPlayers returns the count of active BT HIDP controllers.
func (m *Manager) ConnectedPlayers() int {
	if m == nil || m.sess == nil {
		return 0
	}
	return m.sess.ConnectedCount()
}

// Player returns a snapshot of player slot index (0..3).
func (m *Manager) Player(slot uint8) (hidp.PlayerSlot, bool) {
	if m == nil || m.sess == nil {
		return hidp.PlayerSlot{}, false
	}
	return m.sess.Slot(slot)
}

// SetRumble sends a rumble/LED update to an active DualSense slot (0..3).
func (m *Manager) SetRumble(slot uint8, right, left uint8) error {
	if m == nil || m.sess == nil {
		return errors.New("bt: no Bluetooth dongle connected")
	}
	return m.sess.SetRumble(slot, right, left)
}

// SetPlayerPort configures or updates the unified P1..P4 player-port LED
// assignment for an active HIDP slot (0..3).
func (m *Manager) SetPlayerPort(slot uint8, playerPort uint8, assigned bool) error {
	if m == nil || m.sess == nil {
		return errors.New("bt: no Bluetooth dongle connected")
	}
	return m.sess.SetPlayerPort(slot, playerPort, assigned)
}

func (m *Manager) tracef(format string, args ...any) {
	if m == nil || m.OnTrace == nil {
		return
	}
	m.OnTrace(fmt.Sprintf(format, args...))
}

func (m *Manager) attachDongle(dev usb.BusDevice) {
	if m.sess != nil {
		return // One active BT HCI radio at a time
	}
	if _, _, ok := hci.FindBluetoothInterface(dev); !ok {
		return
	}
	tr, err := hci.Open(m.bus, dev)
	if err != nil {
		m.tracef("bt: open_dongle addr=%d vid=%04x pid=%04x err=%v",
			dev.Address, dev.Descriptor.VendorID, dev.Descriptor.ProductID, err)
		return
	}
	tr.OnTrace = m.OnTrace
	if err := tr.Initialize(m.fw); err != nil {
		m.tracef("bt: init_dongle addr=%d vid=%04x pid=%04x err=%v",
			dev.Address, dev.Descriptor.VendorID, dev.Descriptor.ProductID, err)
		_ = tr.Close()
		return
	}
	sess, err := hidp.NewSession(tr, m.bonds, m.now)
	if err != nil {
		m.tracef("bt: session_dongle addr=%d err=%v", dev.Address, err)
		_ = tr.Close()
		return
	}
	sess.SetTrace(m.OnTrace)
	sess.OnGamepadState = func(slot uint8, kind controllers.Kind, state controllers.State) {
		if m.OnGamepadState != nil {
			m.OnGamepadState(slot, kind, state)
		}
	}
	sess.OnKeyboardReport = func(report []byte) {
		if m.OnKeyboardReport != nil {
			m.OnKeyboardReport(report)
		}
	}
	sess.OnSlotKeyboardReport = func(slot uint8, report []byte) {
		if m.OnSlotKeyboardReport != nil {
			m.OnSlotKeyboardReport(slot, report)
		}
	}
	sess.OnSlotMouseReport = func(slot uint8, dx, dy int8, buttons uint8) {
		if m.OnSlotMouseReport != nil {
			m.OnSlotMouseReport(slot, dx, dy, buttons)
		}
	}
	sess.OnSlotChanged = func(slot uint8, connected bool, kind controllers.Kind, name string) {
		if m.OnSlotChanged != nil {
			m.OnSlotChanged(slot, connected, kind, name)
		}
	}
	sess.OnPasskeyNotification = func(addr l2cap.BDAddr, passkey uint32) {
		if m.OnPasskeyNotification != nil {
			m.OnPasskeyNotification(addr, passkey)
		}
	}
	if m.gameplayActive {
		if err := sess.SetGameplayActive(true); err != nil {
			_ = tr.Close()
			return
		}
	}
	m.dongleAddr = dev.Address
	m.tr = tr
	m.sess = sess
	if m.OnDongleChanged != nil {
		m.OnDongleChanged(true, tr.Spec())
	}
}

func (m *Manager) detachDongle() {
	if m.sess == nil && m.tr == nil {
		return
	}
	spec := m.DongleSpec()
	// Emit neutral/disconnected notifications for any active player slots so
	// gameplay never sees stuck buttons or keys after a dongle unplug.
	if m.sess != nil {
		var neutralKeyboardReport [8]byte
		for idx := uint8(0); idx < hidp.MaxPlayerSlots; idx++ {
			if slot, ok := m.sess.Slot(idx); ok {
				if slot.Kind.IsGamepad() {
					if m.OnGamepadState != nil {
						m.OnGamepadState(idx, slot.Kind, controllers.State{})
					}
				} else if slot.Kind == controllers.KindMouse {
					if slot.MouseButtons != 0 && m.OnSlotMouseReport != nil {
						m.OnSlotMouseReport(idx, 0, 0, 0)
					}
				} else {
					if m.OnSlotKeyboardReport != nil {
						m.OnSlotKeyboardReport(idx, neutralKeyboardReport[:])
					}
					if m.OnKeyboardReport != nil {
						m.OnKeyboardReport(neutralKeyboardReport[:])
					}
					if slot.MouseButtons != 0 && m.OnSlotMouseReport != nil {
						m.OnSlotMouseReport(idx, 0, 0, 0)
					}
				}
				if m.OnSlotChanged != nil {
					m.OnSlotChanged(idx, false, slot.Kind, slot.Name)
				}
			}
		}
	}
	if m.tr != nil {
		_ = m.tr.Close()
	}
	m.dongleAddr = 0
	m.tr = nil
	m.sess = nil
	if m.OnDongleChanged != nil {
		m.OnDongleChanged(false, spec)
	}
}

// HandleBusEvent applies one externally dispatched USB bus topology event
// without polling NextEvent or Service on the underlying BusHost.
func (m *Manager) HandleBusEvent(ev usb.HostEvent) {
	if m == nil {
		return
	}
	switch ev.Kind {
	case usb.DeviceAttached:
		if _, _, ok := hci.FindBluetoothInterface(ev.Device); !ok {
			return
		}
		m.attachDongle(ev.Device)
		if m.sess != nil {
			m.retryAfter = time.Time{}
		} else {
			m.retryAfter = m.now().Add(dongleRetryBackoff)
		}
	case usb.DeviceDetached:
		if m.dongleAddr != 0 && ev.Device.Address == m.dongleAddr {
			m.detachDongle()
			m.retryAfter = time.Time{}
		}
	}
}

// ServiceDataOnly pumps ACL HIDP traffic for an already-attached dongle
// without discovering/initializing dongles or running blocking HCI commands.
func (m *Manager) ServiceDataOnly() error {
	if m == nil || m.bus == nil {
		return errors.New("bt: nil bus host")
	}
	if m.sess == nil {
		return nil
	}
	if err := m.sess.ServiceDataOnly(); err != nil {
		m.tracef("bt: service_data detach err=%v", err)
		m.detachDongle()
		m.retryAfter = m.now().Add(dongleRetryBackoff)
	}
	return nil
}

// ServiceSession discovers unattached dongles from bus.Devices() (when backoff
// permits) and pumps the active HIDP session without calling bus.Service() or
// bus.NextEvent(). Coordinators sharing one usb.BusHost call bus.Service(),
// drain NextEvent() into HandleBusEvent, and then call ServiceSession.
func (m *Manager) ServiceSession() error {
	if m == nil || m.bus == nil {
		return errors.New("bt: nil bus host")
	}
	if m.sess == nil && (m.retryAfter.IsZero() || !m.now().Before(m.retryAfter)) {
		for _, dev := range m.bus.Devices() {
			if _, _, ok := hci.FindBluetoothInterface(dev); !ok {
				continue
			}
			m.attachDongle(dev)
			if m.sess != nil {
				m.retryAfter = time.Time{}
				break
			}
			m.retryAfter = m.now().Add(dongleRetryBackoff)
		}
	}
	if m.sess == nil {
		return nil
	}
	if err := m.sess.Service(); err != nil {
		// Isolate per-dongle pipe errors by detaching cleanly without crashing the bus,
		// and back off before re-attaching a still-enumerated adapter.
		m.tracef("bt: service_session detach err=%v", err)
		m.detachDongle()
		m.retryAfter = m.now().Add(dongleRetryBackoff)
	}
	return nil
}

// Service advances the underlying USB bus, attaches/detaches hotplugged USB BT
// dongles, and pumps active HIDP controller traffic.
func (m *Manager) Service() error {
	if m == nil || m.bus == nil {
		return errors.New("bt: nil bus host")
	}
	if err := m.bus.Service(); err != nil {
		return err
	}
	for {
		ev, ok := m.bus.NextEvent()
		if !ok {
			break
		}
		m.HandleBusEvent(ev)
	}
	return m.ServiceSession()
}
