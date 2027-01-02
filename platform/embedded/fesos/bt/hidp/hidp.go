// SPDX-License-Identifier: GPL-3.0-or-later

package hidp

import (
	"errors"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/bt/hci"
	"github.com/fes-system/fes/platform/embedded/fesos/bt/l2cap"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
)

const (
	MaxPlayerSlots = 4

	// HIDP transaction header bytes (Bluetooth HID Profile 1.1).
	hidpHandshake        byte = 0x00 // HANDSHAKE (0x00) | HANDSHAKE_SUCCESSFUL (0x00)
	hidpGetReportInput   byte = 0x41 // GET_REPORT (0x40) | Input (0x01)
	hidpGetReportFeature byte = 0x43 // GET_REPORT (0x40) | Feature (0x03)
	hidpSetProtocolBoot  byte = 0x70 // SET_PROTOCOL (0x70) | Boot Protocol (0x00)
	hidpDataInput        byte = 0xa1 // DATA (0xA0) | Input (0x01)
	hidpDataOutput       byte = 0xa2 // DATA (0xA0) | Output (0x02)

	initStepDone uint8 = 0xff

	switchProSubcmdRetryInterval = 250 * time.Millisecond
	switchProMaxStepAttempts     = 5
)

var neutralKeyboardReport [8]byte

// PlayerSlot tracks one active Classic Bluetooth controller connection.
type PlayerSlot struct {
	Connected bool
	Slot      uint8
	Handle    uint16
	Addr      l2cap.BDAddr
	Name      string
	Kind      controllers.Kind
	State     controllers.State

	ctrlOpen          bool
	intrOpen          bool
	initStep          uint8
	initWaitingAck    bool
	initNextTry       time.Time
	initAttempts      uint8
	cal               controllers.SwitchStickCal
	outputSeq         uint8
	ledManaged        bool
	ledAssigned       bool
	ledPort           uint8
	ledSentPort       uint8
	ledDirty          bool
	ledWaiting        bool
	ledNextTry        time.Time
	ledAttempts       uint8
	rumbleRight       uint8
	rumbleLeft        uint8
	MouseButtons      uint8
	firstReportLogged bool
	ctrlRxCount       uint8
}

func (p *PlayerSlot) ready() bool {
	return p.Connected && p.ctrlOpen && p.intrOpen
}

func (p *PlayerSlot) effectiveLEDPort() (uint8, bool) {
	if !p.ledManaged {
		return p.Slot, true
	}
	if p.ledAssigned {
		return p.ledPort, true
	}
	return 0, false
}

func (p *PlayerSlot) clearLEDState() {
	p.ledManaged = false
	p.ledAssigned = false
	p.ledPort = 0
	p.ledSentPort = 0
	p.ledDirty = false
	p.ledWaiting = false
	p.ledNextTry = time.Time{}
	p.ledAttempts = 0
	p.rumbleRight = 0
	p.rumbleLeft = 0
}

// Session runs Classic Bluetooth HIDP (PSM 0x0011 Control + PSM 0x0013
// Interrupt) over an l2cap.Manager for up to 4 concurrent Sony DualSense,
// DualShock 4, Nintendo Switch Pro, BT HID Keyboard, and BT HID Boot Mouse
// devices with zero steady-state heap allocations.
type Session struct {
	tr  *hci.Transport
	mgr *l2cap.Manager
	now func() time.Time

	slots   [MaxPlayerSlots]PlayerSlot
	txBuf   [1 + controllers.DualSenseBTOutputLen]byte
	onTrace func(string)

	OnGamepadState       func(slot uint8, kind controllers.Kind, state controllers.State)
	OnKeyboardReport     func(report []byte)
	OnSlotKeyboardReport func(slot uint8, report []byte)
	OnSlotMouseReport     func(slot uint8, dx, dy int8, buttons uint8)
	OnSlotChanged         func(slot uint8, connected bool, kind controllers.Kind, name string)
	OnPasskeyNotification func(addr l2cap.BDAddr, passkey uint32)
}

// NewSession attaches Classic BT HIDP handling to an initialized hci.Transport.
func NewSession(tr *hci.Transport, bonds *l2cap.BondStore, now func() time.Time) (*Session, error) {
	if tr == nil {
		return nil, errors.New("bt/hidp: nil HCI transport")
	}
	if now == nil {
		now = time.Now
	}
	mgr, err := l2cap.NewManager(tr, bonds, now)
	if err != nil {
		return nil, err
	}
	s := &Session{tr: tr, mgr: mgr, now: now}
	mgr.OnChannelOpen = s.onChannelOpen
	mgr.OnChannelClose = s.onChannelClose
	mgr.OnDisconnect = s.onDisconnect
	mgr.OnNameResolved = s.onNameResolved
	mgr.OnHIDControl = s.onHIDControl
	mgr.OnHIDInterrupt = s.onHIDInterrupt
	mgr.OnHOGPReady = s.onHOGPReady
	mgr.OnHOGPReport = s.onHOGPReport
	mgr.OnPasskeyNotification = func(addr l2cap.BDAddr, passkey uint32) {
		if s.OnPasskeyNotification != nil {
			s.OnPasskeyNotification(addr, passkey)
		}
	}
	return s, nil
}

// SetTrace configures an optional control-plane trace sink on the underlying
// L2CAP/SSP manager and HCI transport.
func (s *Session) SetTrace(fn func(string)) {
	if s == nil {
		return
	}
	if s.mgr != nil {
		s.mgr.OnTrace = fn
	}
	if s.tr != nil {
		s.tr.OnTrace = fn
	}
	s.onTrace = fn
}

// ServiceDataOnly pumps active ACL HIDP traffic without triggering blocking
// HCI control commands or pairing expiry.
func (s *Session) ServiceDataOnly() error {
	if err := s.mgr.ServiceDataOnly(); err != nil {
		return err
	}
	s.serviceActiveSlots()
	return nil
}

// Service pumps HCI + L2CAP + HIDP traffic with zero steady-state allocations.
func (s *Session) Service() error {
	if err := s.mgr.Service(); err != nil {
		return err
	}
	s.serviceActiveSlots()
	return nil
}

func (s *Session) serviceActiveSlots() {
	for i := range s.slots {
		if !s.slots[i].Connected {
			continue
		}
		if s.slots[i].initStep != initStepDone {
			s.maybeInitController(&s.slots[i])
		} else if s.slots[i].ledDirty {
			s.maybeSyncPlayerLED(&s.slots[i])
		}
	}
}

// SetPairingMode opens or closes the bounded SSP pairing window.
func (s *Session) SetPairingMode(enabled bool, duration time.Duration) error {
	return s.mgr.SetPairingMode(enabled, duration)
}

// PairingActive reports whether the SSP pairing window is currently open.
func (s *Session) PairingActive() bool { return s.mgr.PairingActive() }

// PairingRemaining returns the remaining duration of an active SSP pairing window.
func (s *Session) PairingRemaining() time.Duration {
	if s == nil || s.mgr == nil {
		return 0
	}
	return s.mgr.PairingRemaining()
}

// ActivePasskey returns the current 6-digit SSP passkey to display for a
// pairing keyboard, if one has been notified.
func (s *Session) ActivePasskey() (l2cap.BDAddr, uint32, bool) {
	if s == nil || s.mgr == nil {
		return l2cap.BDAddr{}, 0, false
	}
	return s.mgr.ActivePasskey()
}

// DisconnectAddr disconnects an active or pending link to addr and closes its HID channels.
func (s *Session) DisconnectAddr(addr l2cap.BDAddr) (bool, error) {
	if s == nil || s.mgr == nil {
		return false, nil
	}
	return s.mgr.DisconnectAddr(addr)
}

// SetGameplayActive disables inquiry/page scan during active gameplay to avoid
// 10–30 ms RF scan window spikes, stops LE scanning, and restores Page Scan
// (and passive bonded-only LE scanning when LE bonds exist) in menu/idle.
func (s *Session) SetGameplayActive(active bool) error {
	var cancelErr error
	if active && s.mgr.PairingActive() {
		cancelErr = s.mgr.SetPairingMode(false, 0)
	}
	s.mgr.SetGameplayActive(active)
	if err := s.tr.SetGameplayRadioMode(active); err != nil {
		if cancelErr != nil {
			return cancelErr
		}
		return err
	}
	return cancelErr
}

// Slot returns a snapshot of player slot index (0..3).
func (s *Session) Slot(index uint8) (PlayerSlot, bool) {
	if index >= MaxPlayerSlots || !s.slots[index].ready() {
		return PlayerSlot{}, false
	}
	return s.slots[index], true
}

// ConnectedCount returns the number of currently connected BT HIDP devices.
func (s *Session) ConnectedCount() int {
	n := 0
	for i := range s.slots {
		if s.slots[i].ready() {
			n++
		}
	}
	return n
}

func (s *Session) syncBondSlot(addr l2cap.BDAddr, slotIdx uint8) {
	if s.mgr == nil {
		return
	}
	bonds := s.mgr.Bonds()
	if bonds == nil {
		return
	}
	if rec, ok := bonds.Lookup(addr); ok && rec.Slot != slotIdx {
		rec.Slot = slotIdx
		_ = bonds.Upsert(rec)
	}
}

func (s *Session) findOrAllocSlot(handle uint16, addr l2cap.BDAddr, name string, kind controllers.Kind) *PlayerSlot {
	for i := range s.slots {
		if s.slots[i].Connected && s.slots[i].Handle == handle {
			if name != "" {
				s.slots[i].Name = name
			}
			if kind != controllers.KindUnknown {
				s.slots[i].Kind = kind
			}
			s.syncBondSlot(s.slots[i].Addr, s.slots[i].Slot)
			return &s.slots[i]
		}
	}
	// Prefer persisted slot index when available and free.
	if rec, ok := s.mgr.Bonds().Lookup(addr); ok && rec.Slot < MaxPlayerSlots && !s.slots[rec.Slot].Connected {
		slot := &s.slots[rec.Slot]
		*slot = PlayerSlot{Connected: true, Slot: rec.Slot, Handle: handle, Addr: addr, Name: name, Kind: kind}
		return slot
	}
	for i := range s.slots {
		if !s.slots[i].Connected {
			slotIdx := uint8(i)
			s.slots[i] = PlayerSlot{Connected: true, Slot: slotIdx, Handle: handle, Addr: addr, Name: name, Kind: kind}
			s.syncBondSlot(addr, slotIdx)
			return &s.slots[i]
		}
	}
	return nil
}

func (s *Session) findSlotByHandle(handle uint16) *PlayerSlot {
	for i := range s.slots {
		if s.slots[i].Connected && s.slots[i].Handle == handle {
			return &s.slots[i]
		}
	}
	return nil
}

func (s *Session) onChannelOpen(handle uint16, addr l2cap.BDAddr, name string, kind controllers.Kind, psm uint16) {
	slot := s.findOrAllocSlot(handle, addr, name, kind)
	if slot == nil {
		return
	}
	wasReady := slot.ctrlOpen && slot.intrOpen
	switch psm {
	case l2cap.PSMHIDControl:
		slot.ctrlOpen = true
	case l2cap.PSMHIDInterrupt:
		slot.intrOpen = true
	}
	if !wasReady && slot.ctrlOpen && slot.intrOpen && s.OnSlotChanged != nil {
		s.OnSlotChanged(slot.Slot, true, slot.Kind, slot.Name)
	}
	s.maybeInitController(slot)
}

func (s *Session) onNameResolved(handle uint16, _ l2cap.BDAddr, name string, kind controllers.Kind) {
	slot := s.findSlotByHandle(handle)
	if slot == nil {
		return
	}
	prevKind := slot.Kind
	slot.Name = name
	if kind != controllers.KindUnknown {
		slot.Kind = kind
	}
	if prevKind == controllers.KindUnknown && slot.Kind != controllers.KindUnknown {
		slot.initStep = 0
		slot.initWaitingAck = false
		slot.initNextTry = time.Time{}
		slot.initAttempts = 0
	}
	if prevKind == controllers.KindUnknown && slot.Kind != controllers.KindUnknown && slot.ctrlOpen && slot.intrOpen && s.OnSlotChanged != nil {
		s.OnSlotChanged(slot.Slot, true, slot.Kind, slot.Name)
	}
	s.maybeInitController(slot)
}

func (s *Session) emitKeyboardReport(slot uint8, report []byte) {
	if s.OnSlotKeyboardReport != nil {
		s.OnSlotKeyboardReport(slot, report)
	}
	if s.OnKeyboardReport != nil {
		s.OnKeyboardReport(report)
	}
}

func (s *Session) emitMouseReport(slot uint8, dx, dy int8, buttons uint8) {
	if s.OnSlotMouseReport != nil {
		s.OnSlotMouseReport(slot, dx, dy, buttons)
	}
}

func (s *Session) neutralizeSlotInput(idx uint8, kind controllers.Kind, hadMouseButtons bool) {
	if kind.IsGamepad() {
		if s.OnGamepadState != nil {
			s.OnGamepadState(idx, kind, controllers.State{})
		}
		return
	}
	if kind != controllers.KindMouse {
		s.emitKeyboardReport(idx, neutralKeyboardReport[:])
	}
	if hadMouseButtons {
		s.emitMouseReport(idx, 0, 0, 0)
	}
}

func (s *Session) onChannelClose(handle uint16, _ l2cap.BDAddr, psm uint16) {
	slot := s.findSlotByHandle(handle)
	if slot == nil {
		return
	}
	wasReady := slot.ready()
	hadActiveState := !slot.State.Neutral()
	hadMouseButtons := slot.MouseButtons != 0
	idx, kind, name := slot.Slot, slot.Kind, slot.Name
	switch psm {
	case l2cap.PSMHIDControl:
		slot.ctrlOpen = false
	case l2cap.PSMHIDInterrupt:
		slot.intrOpen = false
	default:
		return
	}
	slot.State = controllers.State{}
	slot.MouseButtons = 0
	slot.initStep = 0
	slot.initWaitingAck = false
	slot.initNextTry = time.Time{}
	slot.initAttempts = 0
	slot.clearLEDState()
	if !slot.ctrlOpen && !slot.intrOpen {
		*slot = PlayerSlot{}
	}
	// Clear any held buttons/axes before announcing channel loss so downstream
	// consumers driven by OnGamepadState / OnKeyboardReport / OnSlotMouseReport
	// never see stuck input.
	if wasReady || hadActiveState || !kind.IsGamepad() {
		s.neutralizeSlotInput(idx, kind, hadMouseButtons)
	}
	if wasReady && s.OnSlotChanged != nil {
		s.OnSlotChanged(idx, false, kind, name)
	}
}

func (s *Session) onDisconnect(handle uint16, _ l2cap.BDAddr) {
	slot := s.findSlotByHandle(handle)
	if slot == nil {
		return
	}
	wasReady := slot.ready()
	hadActiveState := !slot.State.Neutral()
	hadMouseButtons := slot.MouseButtons != 0
	idx, kind, name := slot.Slot, slot.Kind, slot.Name
	*slot = PlayerSlot{}
	if wasReady || hadActiveState || !kind.IsGamepad() {
		s.neutralizeSlotInput(idx, kind, hadMouseButtons)
	}
	if wasReady && s.OnSlotChanged != nil {
		s.OnSlotChanged(idx, false, kind, name)
	}
}
