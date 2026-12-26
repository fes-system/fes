// SPDX-License-Identifier: GPL-3.0-or-later
package dwc2

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/usb"
)

// multiSimDevice models one virtual USB 2.0 device (hub, BT HCI, gamepad, or keyboard)
// attached to the multi-channel DWC2 register simulator.
type multiSimDevice struct {
	addr         uint8
	speed        usb.Speed
	deviceDesc   []byte
	configDesc   []byte
	hubDesc      []byte
	isHub        bool
	multiTTSet   bool
	hubStatus    uint32
	ports        [4]uint32
	portChildren [4]*multiSimDevice

	// Queued IN payloads per endpoint number (1..15)
	inQueues map[uint8][][]byte
	// Optional fixed repeating IN payload per endpoint (zero-alloc test mode)
	inRepeat [16][]byte
	// Recorded OUT payloads per endpoint number (0 = EP0 Control OUT, 1..15 = Int/Bulk OUT)
	outLog map[uint8][][]byte
	// Inject fatal STALL on a specific endpoint number
	stallEP map[uint8]bool
	// Reject GET_DESCRIPTOR(Device) with wLength < 18 (FS bMaxPacketSize0=64 quirk).
	stallShortDevDesc bool
	// Transiently STALL the first N EP0 device-descriptor or SET_INTERFACE requests
	failDescCount     int
	failSetIfaceCount int
	// Count of CLEAR_FEATURE(ENDPOINT_HALT) requests per endpoint address
	clearHaltCount map[uint8]int
	// Reject SET_PORT_FEATURE(PORT_POWER) or GET_PORT_STATUS transiently
	stallPortPower      bool
	failPortPowerCount  int
	failPortStatusCount int
}

func newSimHub(ports int, multiTT bool) *multiSimDevice {
	proto := byte(1)
	if multiTT {
		proto = 2
	}
	// Config with alt 0 (single-TT) and alt 1 (multi-TT) + EP1 Int-IN status endpoint.
	cfg := []byte{
		9, 2, 41, 0, 1, 1, 0, 0xe0, 50,
		9, 4, 0, 0, 1, 9, 0, 1, 0,
		7, 5, 0x81, 3, 1, 0, 12,
		9, 4, 0, 1, 1, 9, 0, 2, 0,
		7, 5, 0x81, 3, 1, 0, 12,
	}
	return &multiSimDevice{
		speed:      usb.SpeedHigh,
		isHub:      true,
		deviceDesc: []byte{18, 1, 0, 2, 9, 0, proto, 64, 0x42, 0x1a, 0x01, 0x01, 0, 1, 0, 0, 0, 1},
		configDesc: cfg,
		hubDesc:    []byte{9, 0x29, byte(ports), 0, 0, 10, 0, 0, 0xff},
		inQueues:   map[uint8][][]byte{},
		outLog:     map[uint8][][]byte{},
		stallEP:    map[uint8]bool{},
	}
}

func newSimBTDongle() *multiSimDevice {
	cfg := []byte{
		9, 2, 39, 0, 1, 1, 0, 0xe0, 50,
		9, 4, 0, 0, 3, 0xe0, 0x01, 0x01, 0,
		7, 5, 0x81, 3, 16, 0, 1, // EP1 Int-IN (HCI Events)
		7, 5, 0x82, 2, 0x00, 0x02, 0, // EP2 Bulk-IN 512B (ACL RX)
		7, 5, 0x02, 2, 0x00, 0x02, 0, // EP2 Bulk-OUT 512B (ACL TX)
	}
	return &multiSimDevice{
		speed:      usb.SpeedHigh,
		deviceDesc: []byte{18, 1, 0, 2, 0xe0, 0x01, 0x01, 64, 0xda, 0x0b, 0x71, 0x87, 0, 2, 0, 0, 0, 1},
		configDesc: cfg,
		inQueues:   map[uint8][][]byte{},
		outLog:     map[uint8][][]byte{},
		stallEP:    map[uint8]bool{},
	}
}

func newSimGamepad() *multiSimDevice {
	cfg := []byte{
		9, 2, 41, 0, 1, 1, 0, 0xa0, 250,
		9, 4, 0, 0, 2, 3, 0, 0, 0,
		9, 0x21, 0x11, 1, 0, 1, 0x22, 64, 0,
		7, 5, 0x81, 3, 64, 0, 4, // EP1 Int-IN 64B, 4ms (overridable to 1ms)
		7, 5, 0x02, 3, 64, 0, 4, // EP2 Int-OUT 64B (LEDs/rumble/init)
	}
	return &multiSimDevice{
		speed:      usb.SpeedFull,
		deviceDesc: []byte{18, 1, 0, 2, 0, 0, 0, 64, 0x4c, 0x05, 0xe6, 0x0c, 0, 1, 0, 0, 0, 1},
		configDesc: cfg,
		inQueues:   map[uint8][][]byte{},
		outLog:     map[uint8][][]byte{},
		stallEP:    map[uint8]bool{},
	}
}

func newSimKeyboard() *multiSimDevice {
	cfg := []byte{
		9, 2, 34, 0, 1, 1, 0, 0xa0, 50,
		9, 4, 0, 0, 1, 3, 1, 1, 0,
		9, 0x21, 0x11, 1, 0, 1, 0x22, 63, 0,
		7, 5, 0x81, 3, 8, 0, 8,
	}
	return &multiSimDevice{
		speed:      usb.SpeedFull,
		deviceDesc: []byte{18, 1, 0, 2, 0, 0, 0, 8, 0x34, 0x12, 0x78, 0x56, 0, 1, 0, 0, 0, 1},
		configDesc: cfg,
		inQueues:   map[uint8][][]byte{},
		outLog:     map[uint8][][]byte{},
		stallEP:    map[uint8]bool{},
	}
}

type simCtrlState struct {
	dev     *multiSimDevice
	reqType byte
	req     byte
	value   uint16
	index   uint16
	length  int
	resp    []byte
	offset  int
	outBuf  []byte
}

type multiChannelSim struct {
	mu                 sync.Mutex
	regs               map[uint32]uint32
	tick               time.Time
	frame              uint16
	rx                 []uint32
	rxHead             int
	rxWords            []uint32
	rxWHead            int
	rootDev            *multiSimDevice
	byAddr             map[uint8]*multiSimDevice
	resetDev           *multiSimDevice // device currently addressed at 0 during enumeration
	ctrl               *simCtrlState
	txExpect           [16]int
	txBuf              [16][]byte
	txDev              [16]*multiSimDevice
	txEP               [16]uint8
	txSplit            [16]bool
	noOutLog           bool
	wedgeCh            int // if >= 0 (when wedgeSet), channel wedgeCh refuses to clear CHENA on halt
	wedgeSet           bool
	failRootEnable     bool
	rootResets         int
	freezeFrame        bool
	frrem              uint16
	nyetCSplitCount    int
	nyetCH0SSplitCount int
	nyetBulkOutCount   int
	nyetCtrlOutCount   int
	nakPingCount       int
	pingCount          int
	npBusyReads        int
	ch0ArmedWhenBusy   bool
}

func newMultiChannelSim(fifoWords uint32, channels int) *multiChannelSim {
	s := &multiChannelSim{
		regs: map[uint32]uint32{
			snpsid:     0x4f54330a,
			hwcfg2:     1<<19 | 2<<6 | 2<<3 | uint32(channels-1)<<14,
			hwcfg3:     fifoWords << 16,
			gusb:       1 << 4,
			reset:      1 << 31,
			gint:       1,
			hprt:       0, // initially disconnected unless attachRoot called
			nptxstatus: 16<<16 | 256,
			ptxstatus:  16<<16 | 256,
		},
		tick:    time.Unix(10, 0),
		rx:      make([]uint32, 0, 64),
		rxWords: make([]uint32, 0, 512),
		byAddr:  map[uint8]*multiSimDevice{},
	}
	for ch := range s.txBuf {
		s.txBuf[ch] = make([]byte, 0, 512)
	}
	return s
}

func (s *multiChannelSim) attachRoot(dev *multiSimDevice) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rootDev = dev
	s.resetDev = dev
	dev.addr = 0
	s.regs[hprt] = uint32(dev.speed)<<17 | 1<<12 | 1<<1 | 1 // powered, connected, connect-changed
}

func (s *multiChannelSim) detachRoot() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rootDev = nil
	s.resetDev = nil
	s.byAddr = map[uint8]*multiSimDevice{}
	s.regs[hprt] = 1<<12 | 1<<1 | 1<<3 // powered, disconnected, change bits set
	s.regs[gint] |= gintDisconn | gintPRTINT
}

func (s *multiChannelSim) attachHubPort(hub *multiSimDevice, port int, child *multiSimDevice) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hub.portChildren[port-1] = child
	spdBits := uint32(0) // FS
	if child.speed == usb.SpeedLow {
		spdBits = 1 << 9
	} else if child.speed == usb.SpeedHigh {
		spdBits = 1 << 10
	}
	hub.ports[port-1] = 1 | 1<<8 | 1<<16 | spdBits // connected, powered, C_PORT_CONNECTION
}

func (s *multiChannelSim) detachHubPort(hub *multiSimDevice, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := hub.portChildren[port-1]; old != nil && old.addr != 0 {
		delete(s.byAddr, old.addr)
	}
	hub.portChildren[port-1] = nil
	hub.ports[port-1] = 1<<8 | 1<<16 // powered, disconnected, C_PORT_CONNECTION
}

func (s *multiChannelSim) Now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tick = s.tick.Add(10 * time.Microsecond)
	return s.tick
}

func (s *multiChannelSim) advance(d time.Duration) {
	s.mu.Lock()
	s.tick = s.tick.Add(d)
	s.mu.Unlock()
}

func (s *multiChannelSim) Read32(reg uint32) uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch reg {
	case gint:
		v := s.regs[reg]
		if s.rxHead < len(s.rx) {
			v |= gintRXFLVL
		}
		return v
	case hfnum:
		v := uint32(s.frrem)<<16 | uint32(s.frame)
		if !s.freezeFrame {
			s.frame = (s.frame + 1) & 0x3fff
		}
		return v
	case nptxstatus:
		if s.npBusyReads > 0 {
			s.npBusyReads--
			return 0
		}
		return s.regs[reg]
	case rxpeek:
		if s.rxHead < len(s.rx) {
			return s.rx[s.rxHead]
		}
		return 0
	case rxpop:
		if s.rxHead >= len(s.rx) {
			return 0
		}
		v := s.rx[s.rxHead]
		s.rxHead++
		if s.rxHead >= len(s.rx) {
			s.rx = s.rx[:0]
			s.rxHead = 0
		}
		return v
	case fifo:
		if s.rxWHead >= len(s.rxWords) {
			return 0
		}
		v := s.rxWords[s.rxWHead]
		s.rxWHead++
		if s.rxWHead >= len(s.rxWords) {
			s.rxWords = s.rxWords[:0]
			s.rxWHead = 0
		}
		return v
	default:
		return s.regs[reg]
	}
}

func (s *multiChannelSim) enqueueRX(ch int, pid uint32, payload []byte) {
	s.rx = append(s.rx, 2<<17|pid<<15|uint32(len(payload))<<4|uint32(ch), 3<<17|uint32(ch))
	for i := 0; i < len(payload); i += 4 {
		var w [4]byte
		copy(w[:], payload[i:min(i+4, len(payload))])
		s.rxWords = append(s.rxWords, binary.LittleEndian.Uint32(w[:]))
	}
}

func (s *multiChannelSim) Write32(reg, val uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch reg {
	case gint:
		s.regs[reg] &^= val &^ uint32(1|gintRXFLVL)
		return
	case reset:
		s.regs[reg] = 1 << 31
		return
	case hprt:
		// Clear W1C bits (1,3,5) if written 1; handle port reset (bit 8) -> enable (bit 2).
		cur := s.regs[hprt]
		cur &^= val & uint32(1<<1|1<<3|1<<5)
		cur = (cur &^ uint32(1<<12|1<<8)) | (val & uint32(1<<12|1<<8))
		if val&(1<<8) == 0 && s.regs[hprt]&(1<<8) != 0 && s.rootDev != nil {
			s.rootResets++
			if !s.failRootEnable {
				cur |= 1<<2 | 1 | uint32(s.rootDev.speed)<<17
				s.resetDev = s.rootDev
				s.rootDev.addr = 0
			}
		}
		s.regs[hprt] = cur
		return
	}

	// Channel TX FIFO writes (0x1000 + ch*0x1000)
	if reg >= fifo && (reg-fifo)%0x1000 == 0 {
		ch := int((reg - fifo) / 0x1000)
		if ch >= 0 && ch < 16 && s.txExpect[ch] > 0 {
			var w [4]byte
			binary.LittleEndian.PutUint32(w[:], val)
			need := min(4, s.txExpect[ch]-len(s.txBuf[ch]))
			s.txBuf[ch] = append(s.txBuf[ch], w[:need]...)
			if len(s.txBuf[ch]) >= s.txExpect[ch] {
				s.finishTX(ch)
			}
		}
		return
	}

	// Channel register writes (0x500..0x700)
	if reg >= hcchar && reg < hcchar+16*0x20 {
		ch := int((reg - hcchar) / 0x20)
		off := (reg - hcchar) % 0x20
		if off == 8 { // HCINT W1C
			s.regs[reg] &^= val
			if s.regs[reg] == 0 {
				s.regs[haint] &^= 1 << uint(ch)
			}
			return
		}
		s.regs[reg] = val
		if off == 0 { // HCCHAR
			s.handleHCCHAR(ch, val)
		}
		return
	}

	s.regs[reg] = val
}

func (s *multiChannelSim) findDevice(addr uint8) *multiSimDevice {
	if addr == 0 {
		return s.resetDev
	}
	return s.byAddr[addr]
}

func (s *multiChannelSim) handleHCCHAR(ch int, val uint32) {
	if val&channelDisable != 0 {
		if s.wedgeSet && ch == s.wedgeCh {
			s.regs[chReg(ch, hcchar)] |= channelEnable
			return
		}
		s.regs[chReg(ch, hcchar)] &^= channelEnable | channelDisable
		s.regs[chReg(ch, hcint)] |= 1 << 1
		s.regs[haint] |= 1 << uint(ch)
		return
	}
	if val&channelEnable == 0 {
		return
	}
	if ch == 0 && s.npBusyReads > 0 {
		s.ch0ArmedWhenBusy = true
	}
	addr := uint8((val >> 22) & 0x7f)
	ep := uint8((val >> 11) & 0x0f)
	in := val&(1<<15) != 0
	tsiz := s.regs[chReg(ch, hctsiz)]
	size := int(tsiz & 0x7ffff)
	pid := (tsiz >> 29) & 3
	splt := s.regs[chReg(ch, hcsplit)]
	split := splt&(1<<31) != 0
	compSplit := splt&(1<<16) != 0

	dev := s.findDevice(addr)
	if dev == nil {
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		s.regs[chReg(ch, hcint)] |= 1<<7 | 1<<1 // XACTERR + CHHLTD
		s.regs[haint] |= 1 << uint(ch)
		return
	}

	// USB 2.0 High-Speed PING token (HCTSIZ.DoPng = bit 31).
	if tsiz&hctsizDoPng != 0 {
		s.pingCount++
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		if s.nakPingCount > 0 {
			s.nakPingCount--
			s.regs[chReg(ch, hcint)] |= 1<<4 | 1<<1 // NAK + CHHLTD
		} else {
			s.regs[chReg(ch, hcint)] |= 1<<5 | 1<<1 // ACK + CHHLTD
		}
		s.regs[haint] |= 1 << uint(ch)
		return
	}

	// Optional CSPLIT NYET injection for testing deferred nextFrame backoff.
	if split && compSplit && ch != 0 && s.nyetCSplitCount > 0 {
		s.nyetCSplitCount--
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		s.regs[chReg(ch, hcint)] |= 1<<6 | 1<<1 // NYET + CHHLTD
		s.regs[haint] |= 1 << uint(ch)
		return
	}

	// Optional CH0 SSPLIT NYET injection for testing SSPLIT retry on transient TT busy.
	if split && !compSplit && ch == 0 && s.nyetCH0SSplitCount > 0 {
		s.nyetCH0SSplitCount--
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		s.regs[chReg(ch, hcint)] |= 1<<6 | 1<<1 // NYET + CHHLTD
		s.regs[haint] |= 1 << uint(ch)
		return
	}

	// Start-split on IN or zero-length OUT immediately ACKs so host issues CSPLIT.
	if split && !compSplit && (in || size == 0) {
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		s.regs[chReg(ch, hcint)] |= 1<<5 | 1<<1 // ACK + CHHLTD
		s.regs[haint] |= 1 << uint(ch)
		return
	}

	if !in {
		if split && compSplit {
			// CSPLIT OUT completes the earlier SSPLIT OUT payload.
			s.regs[chReg(ch, hcchar)] &^= channelEnable
			s.regs[chReg(ch, hcint)] |= 1 | 1<<1
			s.regs[haint] |= 1 << uint(ch)
			return
		}
		if size == 0 {
			// Zero-length OUT (control status stage).
			if ch == 0 && s.ctrl != nil {
				s.ctrl = nil
			}
			s.regs[chReg(ch, hcchar)] &^= channelEnable
			s.regs[chReg(ch, hcint)] |= 1 | 1<<1
			s.regs[haint] |= 1 << uint(ch)
			return
		}
		s.txExpect[ch] = size
		s.txBuf[ch] = s.txBuf[ch][:0]
		s.txDev[ch] = dev
		s.txEP[ch] = ep
		s.txSplit[ch] = split
		return
	}

	// IN direction
	if ch == 0 {
		// Control DATA IN or STATUS IN
		if s.ctrl == nil {
			s.regs[chReg(ch, hcchar)] &^= channelEnable
			s.regs[chReg(ch, hcint)] |= 1<<3 | 1<<1
			return
		}
		if s.ctrl.reqType&0x80 == 0 {
			// Status IN for OUT/no-data control request
			if s.ctrl.reqType == 0x00 && s.ctrl.req == 5 { // SET_ADDRESS
				newAddr := uint8(s.ctrl.value)
				s.ctrl.dev.addr = newAddr
				s.byAddr[newAddr] = s.ctrl.dev
			}
			if s.ctrl.reqType == 0x23 && s.ctrl.req == 3 && s.ctrl.value == 8 && (s.ctrl.dev.stallPortPower || s.ctrl.dev.failPortPowerCount > 0) {
				if s.ctrl.dev.failPortPowerCount > 0 {
					s.ctrl.dev.failPortPowerCount--
				}
				s.ctrl = nil
				s.regs[chReg(0, hcchar)] &^= channelEnable
				s.regs[chReg(0, hcint)] |= 1<<3 | 1<<1 // STALL
				return
			}
			if s.ctrl.reqType == 0x02 && s.ctrl.req == 1 && s.ctrl.value == 0 { // CLEAR_FEATURE(ENDPOINT_HALT)
				if s.ctrl.dev.clearHaltCount == nil {
					s.ctrl.dev.clearHaltCount = map[uint8]int{}
				}
				s.ctrl.dev.clearHaltCount[uint8(s.ctrl.index)]++
			}
			if s.ctrl.reqType == 0x01 && s.ctrl.req == 11 && s.ctrl.value == 1 { // SET_INTERFACE alt=1
				if s.ctrl.dev.failSetIfaceCount > 0 {
					s.ctrl.dev.failSetIfaceCount--
					s.ctrl = nil
					s.regs[chReg(0, hcchar)] &^= channelEnable
					s.regs[chReg(0, hcint)] |= 1<<3 | 1<<1 // transient STALL
					return
				}
				s.ctrl.dev.multiTTSet = true
			}
			if s.ctrl.length > 0 {
				s.ctrl.dev.outLog[0] = append(s.ctrl.dev.outLog[0], append([]byte(nil), s.ctrl.outBuf...))
			}
			s.ctrl = nil
			s.enqueueRX(0, pid, nil)
			if !(s.wedgeSet && s.wedgeCh == 0) {
				s.regs[chReg(ch, hcchar)] &^= channelEnable
			}
			s.regs[chReg(ch, hcint)] |= 1 | 1<<1
			return
		}
		if s.ctrl.reqType == 0xa3 && s.ctrl.req == 0 && s.ctrl.dev.failPortStatusCount > 0 {
			s.ctrl.dev.failPortStatusCount--
			s.ctrl = nil
			s.regs[chReg(0, hcchar)] &^= channelEnable
			s.regs[chReg(0, hcint)] |= 1<<3 | 1<<1 // transient STALL
			return
		}
		if s.ctrl.reqType&0x80 != 0 && s.ctrl.req == 6 && s.ctrl.value>>8 == 1 && s.ctrl.dev.stallShortDevDesc && s.ctrl.length < 18 {
			s.ctrl = nil
			s.regs[chReg(0, hcchar)] &^= channelEnable
			s.regs[chReg(0, hcint)] |= 1<<3 | 1<<1 // STALL + CHHLTD
			return
		}
		if s.ctrl.reqType&0x80 != 0 && s.ctrl.req == 6 && s.ctrl.value>>8 == 1 && s.ctrl.dev.failDescCount > 0 {
			s.ctrl.dev.failDescCount--
			s.ctrl = nil
			s.regs[chReg(0, hcchar)] &^= channelEnable
			s.regs[chReg(0, hcint)] |= 1<<3 | 1<<1 // transient STALL
			return
		}
		rem := len(s.ctrl.resp) - s.ctrl.offset
		n := min(size, rem)
		chunk := s.ctrl.resp[s.ctrl.offset : s.ctrl.offset+n]
		s.ctrl.offset += n
		s.enqueueRX(0, pid, chunk)
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		s.regs[chReg(ch, hcint)] |= 1 | 1<<1
		return
	}

	// Non-EP0 IN pipe (Interrupt-IN or Bulk-IN)
	if dev.stallEP[ep] {
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		s.regs[chReg(ch, hcint)] |= 1<<3 | 1<<1 // STALL + CHHLTD
		s.regs[haint] |= 1 << uint(ch)
		return
	}
	if dev.isHub && ep == 1 {
		// Real USB 2.0 hub status-change endpoint reports bit 0 (C_HUB_*) and live C_PORT_* bits.
		var bitmap byte
		if dev.hubStatus&(0x3<<16) != 0 {
			bitmap |= 1
		}
		for p := 0; p < len(dev.ports); p++ {
			if dev.ports[p]&(0x1f<<16) != 0 {
				bitmap |= 1 << uint(p+1)
			}
		}
		if bitmap == 0 {
			s.regs[chReg(ch, hcchar)] &^= channelEnable
			s.regs[chReg(ch, hcint)] |= 1<<4 | 1<<1 // NAK + CHHLTD
			s.regs[haint] |= 1 << uint(ch)
			return
		}
		s.enqueueRX(ch, pid, []byte{bitmap})
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		s.regs[chReg(ch, hcint)] |= 1 | 1<<1 // XFERCOMPL + CHHLTD
		s.regs[haint] |= 1 << uint(ch)
		return
	}
	var pkt []byte
	if int(ep) < len(dev.inRepeat) && dev.inRepeat[ep] != nil {
		pkt = dev.inRepeat[ep]
	} else {
		q := dev.inQueues[ep]
		if len(q) == 0 {
			s.regs[chReg(ch, hcchar)] &^= channelEnable
			s.regs[chReg(ch, hcint)] |= 1<<4 | 1<<1 // NAK + CHHLTD
			s.regs[haint] |= 1 << uint(ch)
			return
		}
		pkt = q[0]
		dev.inQueues[ep] = q[1:]
	}
	s.enqueueRX(ch, pid, pkt)
	s.regs[chReg(ch, hcchar)] &^= channelEnable
	s.regs[chReg(ch, hcint)] |= 1 | 1<<1 // XFERCOMPL + CHHLTD
	s.regs[haint] |= 1 << uint(ch)
}

func (s *multiChannelSim) finishTX(ch int) {
	dev := s.txDev[ch]
	ep := s.txEP[ch]
	split := s.txSplit[ch]
	s.txExpect[ch] = 0
	var payload []byte
	if !s.noOutLog || ch == 0 {
		payload = append([]byte(nil), s.txBuf[ch]...)
	}
	s.txBuf[ch] = s.txBuf[ch][:0]

	if ch == 0 {
		pid := (s.regs[chReg(0, hctsiz)] >> 29) & 3
		if pid == 3 { // SETUP packet
			reqType, req := payload[0], payload[1]
			val := binary.LittleEndian.Uint16(payload[2:4])
			idx := binary.LittleEndian.Uint16(payload[4:6])
			length := int(binary.LittleEndian.Uint16(payload[6:8]))
			cs := &simCtrlState{dev: dev, reqType: reqType, req: req, value: val, index: idx, length: length}
			switch {
			case reqType == 0x80 && req == 6 && val>>8 == 1: // GET_DESCRIPTOR Device
				cs.resp = dev.deviceDesc[:min(length, len(dev.deviceDesc))]
			case reqType == 0x80 && req == 6 && val>>8 == 2: // GET_DESCRIPTOR Config
				cs.resp = dev.configDesc[:min(length, len(dev.configDesc))]
			case reqType == 0xa0 && req == 6 && val>>8 == 0x29: // GET_DESCRIPTOR Hub
				cs.resp = dev.hubDesc[:min(length, len(dev.hubDesc))]
			case reqType == 0xa0 && req == 0: // GET_HUB_STATUS
				var b [4]byte
				binary.LittleEndian.PutUint32(b[:], dev.hubStatus)
				cs.resp = b[:]
			case reqType == 0x20 && req == 1: // CLEAR_HUB_FEATURE
				if val <= 1 {
					dev.hubStatus &^= 1 << (16 + val)
				}
			case reqType == 0xa3 && req == 0: // GET_PORT_STATUS
				var b [4]byte
				if idx >= 1 && int(idx) <= len(dev.ports) {
					binary.LittleEndian.PutUint32(b[:], dev.ports[idx-1])
				}
				cs.resp = b[:]
			case reqType == 0x23 && req == 3: // SET_PORT_FEATURE
				if idx >= 1 && int(idx) <= len(dev.ports) {
					switch val {
					case 8: // PORT_POWER
						dev.ports[idx-1] |= 1 << 8
					case 4: // PORT_RESET -> enable child at address 0
						dev.ports[idx-1] |= 1<<1 | 1<<20 // PORT_ENABLE + C_PORT_RESET
						if child := dev.portChildren[idx-1]; child != nil {
							child.addr = 0
							s.resetDev = child
						}
					}
				}
			case reqType == 0x23 && req == 1: // CLEAR_PORT_FEATURE
				if idx >= 1 && int(idx) <= len(dev.ports) && val >= 16 && val <= 20 {
					dev.ports[idx-1] &^= 1 << val
				}
			}
			s.ctrl = cs
		} else if s.ctrl != nil {
			s.ctrl.outBuf = append(s.ctrl.outBuf, payload...)
		}
		s.regs[chReg(0, hcchar)] &^= channelEnable
		if split {
			s.regs[chReg(0, hcint)] |= 1<<5 | 1<<1 // ACK for SSPLIT
		} else if pid != 3 && s.nyetCtrlOutCount > 0 {
			s.nyetCtrlOutCount--
			s.regs[chReg(0, hcint)] |= 1<<6 | 1<<1 // HS Control-OUT NYET
		} else {
			s.regs[chReg(0, hcint)] |= 1 | 1<<1
		}
		return
	}

	// Non-EP0 OUT transfer (Interrupt OUT or Bulk OUT)
	if dev.stallEP[ep] {
		s.regs[chReg(ch, hcchar)] &^= channelEnable
		s.regs[chReg(ch, hcint)] |= 1<<3 | 1<<1
		s.regs[haint] |= 1 << uint(ch)
		return
	}
	if !s.noOutLog {
		dev.outLog[ep] = append(dev.outLog[ep], payload)
	}
	s.regs[chReg(ch, hcchar)] &^= channelEnable
	if split {
		s.regs[chReg(ch, hcint)] |= 1<<5 | 1<<1 // SSPLIT ACK -> CSPLIT completes
	} else if s.nyetBulkOutCount > 0 {
		s.nyetBulkOutCount--
		s.regs[chReg(ch, hcint)] |= 1<<6 | 1<<1 // HS Bulk-OUT NYET
	} else {
		s.regs[chReg(ch, hcint)] |= 1 | 1<<1
	}
	s.regs[haint] |= 1 << uint(ch)
}

func TestMultiHostDynamicFIFOsAndEmptyBootHotplug(t *testing.T) {
	// Verify Agilex 5 1024-word FIFO partitioning and zero-device boot!
	sim := newMultiChannelSim(1024, 16)
	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti empty boot failed: %v", err)
	}
	if host.Channels() != 16 || host.FIFOWords() != 1024 {
		t.Fatalf("channels=%d fifo=%d", host.Channels(), host.FIFOWords())
	}
	if sim.regs[rxsize] != 512 || sim.regs[nptxsize] != (256<<16|512) || sim.regs[ptxsize] != (256<<16|768) {
		t.Fatalf("unexpected FIFO partition rx=%#x nptx=%#x ptx=%#x", sim.regs[rxsize], sim.regs[nptxsize], sim.regs[ptxsize])
	}
	if devs := host.Devices(); len(devs) != 0 {
		t.Fatalf("expected 0 devices at empty boot, got %d", len(devs))
	}

	// Now hotplug a keyboard directly into the root port!
	kbd := newSimKeyboard()
	sim.attachRoot(kbd)
	if err := host.Service(); err != nil {
		t.Fatalf("Service on root attach: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached || ev.Device.Descriptor.VendorID != 0x1234 {
		t.Fatalf("expected root DeviceAttached, got ok=%t ev=%+v", ok, ev)
	}

	// Unplug from root port -> clean DeviceDetached, host stays alive!
	sim.detachRoot()
	if err := host.Service(); err != nil {
		t.Fatalf("Service on root detach: %v", err)
	}
	ev, ok = host.NextEvent()
	if !ok || ev.Kind != usb.DeviceDetached || len(host.Devices()) != 0 {
		t.Fatalf("expected DeviceDetached, got ok=%t ev=%+v devs=%d", ok, ev, len(host.Devices()))
	}
}

func TestMultiHostConcurrentBTDongleGamepadKeyboardAndHubHotplug(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(3, true)
	bt := newSimBTDongle()
	pad := newSimGamepad()
	kbd := newSimKeyboard()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, bt)
	sim.attachHubPort(hub, 2, pad)
	sim.attachHubPort(hub, 3, kbd)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	if !hub.multiTTSet {
		t.Fatal("expected Multi-TT SET_INTERFACE alt=1 on HS protocol-2 hub")
	}
	if len(host.Devices()) != 3 {
		t.Fatalf("expected 3 non-hub devices, got %d", len(host.Devices()))
	}

	// Drain initial attach events and locate addresses.
	var btDev, padDev, kbdDev usb.BusDevice
	for range 3 {
		ev, ok := host.NextEvent()
		if !ok || ev.Kind != usb.DeviceAttached {
			t.Fatalf("missing attach event: ok=%t ev=%+v", ok, ev)
		}
		switch ev.Device.Descriptor.VendorID {
		case 0x0bda:
			btDev = ev.Device
		case 0x054c:
			padDev = ev.Device
		case 0x1234:
			kbdDev = ev.Device
		}
	}
	if btDev.Address == 0 || padDev.Address == 0 || kbdDev.Address == 0 {
		t.Fatalf("missing device addresses bt=%d pad=%d kbd=%d", btDev.Address, padDev.Address, kbdDev.Address)
	}

	// 1. Open BT HCI pipes: EP1 Int-IN (Events), EP2 Bulk-IN (512B ACL RX), EP2 Bulk-OUT (512B ACL TX).
	hciIf, _ := btDev.Config.FindInterface(0xe0, 0x01, 0x01)
	epEv, _ := hciIf.FindEndpoint(usb.TransferInterrupt, true)
	epAclIn, _ := hciIf.FindEndpoint(usb.TransferBulk, true)
	epAclOut, _ := hciIf.FindEndpoint(usb.TransferBulk, false)

	btEvPipe, err := host.OpenPipe(btDev.Address, epEv)
	if err != nil {
		t.Fatalf("OpenPipe BT Event: %v", err)
	}
	btAclInPipe, err := host.OpenPipe(btDev.Address, epAclIn)
	if err != nil {
		t.Fatalf("OpenPipe BT ACL IN: %v", err)
	}
	btAclOutPipe, err := host.OpenPipe(btDev.Address, epAclOut)
	if err != nil {
		t.Fatalf("OpenPipe BT ACL OUT: %v", err)
	}

	// Send HCI_Reset command over EP0 Control OUT (bmRequestType=0x20, DATA OUT)!
	hciReset := []byte{0x03, 0x0c, 0x00}
	if n, err := host.ControlTransfer(btDev.Address, 0x20, 0x00, 0, 0, hciReset); err != nil || n != 3 {
		t.Fatalf("HCI Control OUT failed: n=%d err=%v", n, err)
	}
	if len(bt.outLog[0]) != 1 || !bytes.Equal(bt.outLog[0][0], hciReset) {
		t.Fatalf("BT dongle did not receive HCI command: %x", bt.outLog[0])
	}

	// 2. Open Gamepad (1000 Hz override!) Int-IN + Int-OUT and Keyboard Int-IN simultaneously!
	padIf := padDev.Config.Interfaces[0]
	padEpIn, _ := padIf.FindEndpoint(usb.TransferInterrupt, true)
	padEpOut, _ := padIf.FindEndpoint(usb.TransferInterrupt, false)
	padInPipe, err := host.OpenPipe(padDev.Address, padEpIn)
	if err != nil {
		t.Fatalf("OpenPipe Pad IN: %v", err)
	}
	padInPipe.SetIntervalOverride(time.Millisecond)
	padOutPipe, err := host.OpenPipe(padDev.Address, padEpOut)
	if err != nil {
		t.Fatalf("OpenPipe Pad OUT: %v", err)
	}
	kbdEpIn, _ := kbdDev.Config.Interfaces[0].FindEndpoint(usb.TransferInterrupt, true)
	kbdInPipe, err := host.OpenPipe(kbdDev.Address, kbdEpIn)
	if err != nil {
		t.Fatalf("OpenPipe Kbd IN: %v", err)
	}

	// Queue simultaneous traffic on ALL pipes: 512-byte HS Bulk ACL IN/OUT + BT Event + Gamepad IN/OUT + Keyboard IN!
	aclRxWant := make([]byte, 512)
	aclTxWant := make([]byte, 512)
	for i := range aclRxWant {
		aclRxWant[i] = byte(i ^ 0x5a)
		aclTxWant[i] = byte(i ^ 0xa5)
	}
	btEvWant := []byte{0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}
	padReportWant := []byte{0x01, 0x80, 0x80, 0x80, 0x80, 0x08, 0x10, 0x00}
	padOutWant := []byte{0x02, 0xff, 0x01, 0x04}
	kbdReportWant := []byte{0, 0, 4, 0, 0, 0, 0, 0}

	sim.mu.Lock()
	bt.inQueues[1] = append(bt.inQueues[1], btEvWant)
	bt.inQueues[2] = append(bt.inQueues[2], aclRxWant)
	pad.inQueues[1] = append(pad.inQueues[1], padReportWant)
	kbd.inQueues[1] = append(kbd.inQueues[1], kbdReportWant)
	sim.mu.Unlock()

	if err := btAclOutPipe.Write(aclTxWant); err != nil {
		t.Fatalf("btAclOutPipe.Write: %v", err)
	}
	if err := padOutPipe.Write(padOutWant); err != nil {
		t.Fatalf("padOutPipe.Write: %v", err)
	}

	// Service until all concurrent pipes complete (including Multi-TT splits for FS pad & kbd!).
	var gotEv, gotAcl, gotPad, gotKbd []byte
	var buf [512]byte
	for range 32 {
		if err := host.Service(); err != nil {
			t.Fatalf("Service: %v", err)
		}
		if gotEv == nil {
			if n, err := btEvPipe.PollInto(buf[:]); err != nil {
				t.Fatal(err)
			} else if n > 0 {
				gotEv = append([]byte(nil), buf[:n]...)
			}
		}
		if gotAcl == nil {
			if n, err := btAclInPipe.PollInto(buf[:]); err != nil {
				t.Fatal(err)
			} else if n > 0 {
				gotAcl = append([]byte(nil), buf[:n]...)
			}
		}
		if gotPad == nil {
			if n, err := padInPipe.PollInto(buf[:]); err != nil {
				t.Fatal(err)
			} else if n > 0 {
				gotPad = append([]byte(nil), buf[:n]...)
			}
		}
		if gotKbd == nil {
			if n, err := kbdInPipe.PollInto(buf[:]); err != nil {
				t.Fatal(err)
			} else if n > 0 {
				gotKbd = append([]byte(nil), buf[:n]...)
			}
		}
		sim.advance(time.Millisecond)
	}
	if !bytes.Equal(gotEv, btEvWant) || !bytes.Equal(gotAcl, aclRxWant) || !bytes.Equal(gotPad, padReportWant) || !bytes.Equal(gotKbd, kbdReportWant) {
		t.Fatalf("concurrent RX mismatch ev=%d acl=%d pad=%d kbd=%d", len(gotEv), len(gotAcl), len(gotPad), len(gotKbd))
	}
	if ok, err := btAclOutPipe.WriteDone(); !ok || err != nil || len(bt.outLog[2]) != 1 || !bytes.Equal(bt.outLog[2][0], aclTxWant) {
		t.Fatalf("512B BT Bulk OUT failed ok=%t err=%v", ok, err)
	}
	if ok, err := padOutPipe.WriteDone(); !ok || err != nil || len(pad.outLog[2]) != 1 || !bytes.Equal(pad.outLog[2][0], padOutWant) {
		t.Fatalf("Gamepad Int OUT failed ok=%t err=%v", ok, err)
	}

	// 3. Hot-unplug Keyboard on Hub Port 3 via Interrupt-IN hub bitmap!
	// HS hub bInterval=12 is 256ms; advance 330ms across Service ticks.
	// BT Dongle (Port 1) and Gamepad (Port 2) must keep working uninterrupted!
	sim.detachHubPort(hub, 3)
	for range 22 {
		sim.advance(15 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service during hub detach: %v", err)
		}
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceDetached || ev.Device.Address != kbdDev.Address {
		t.Fatalf("expected keyboard DeviceDetached, got ok=%t ev=%+v", ok, ev)
	}
	if _, err := kbdInPipe.PollInto(buf[:]); err == nil {
		t.Fatal("detached keyboard pipe did not return error")
	}

	// Verify BT ACL RX STILL works right after keyboard unplug!
	sim.mu.Lock()
	bt.inQueues[2] = append(bt.inQueues[2], aclRxWant)
	sim.mu.Unlock()
	gotAcl = nil
	for range 8 {
		sim.advance(time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if n, err := btAclInPipe.PollInto(buf[:]); err != nil {
			t.Fatal(err)
		} else if n > 0 {
			gotAcl = append([]byte(nil), buf[:n]...)
			break
		}
	}
	if !bytes.Equal(gotAcl, aclRxWant) {
		t.Fatal("BT ACL pipe disrupted by sibling keyboard detach")
	}

	// 4. Per-device fault isolation: STALL on Gamepad EP1 faults ONLY padInPipe,
	// while BT Dongle keeps running cleanly!
	sim.mu.Lock()
	pad.stallEP[1] = true
	bt.inQueues[1] = append(bt.inQueues[1], btEvWant)
	sim.mu.Unlock()
	for range 12 {
		sim.advance(time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("per-device STALL retired entire host: %v", err)
		}
	}
	if _, err := padInPipe.PollInto(buf[:]); err == nil {
		t.Fatal("expected STALL fault on padInPipe")
	}
	if n, err := btEvPipe.PollInto(buf[:]); err != nil || n != len(btEvWant) {
		t.Fatalf("BT Event pipe affected by gamepad STALL: n=%d err=%v", n, err)
	}

	// 5. Pipe introspection/Close, Devices(), GICv3 IRQ + Pause/Resume + Guarded/Retire!
	if devs := host.Devices(); len(devs) != 2 {
		t.Fatalf("expected 2 attached non-hub devices after keyboard unplug, got %d", len(devs))
	}
	if btEvPipe.DeviceAddress() != btDev.Address || btEvPipe.Endpoint().Address != 0x81 {
		t.Fatalf("unexpected pipe metadata addr=%d ep=%#x", btEvPipe.DeviceAddress(), btEvPipe.Endpoint().Address)
	}
	if err := padOutPipe.Close(); err != nil {
		t.Fatalf("padOutPipe.Close: %v", err)
	}

	ctrl, ghw := newMockGIC(t)
	if err := host.EnableIRQ(ctrl, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ: %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service with IRQ: %v", err)
	}
	if sim.regs[haintmsk] == 0 || sim.regs[gahb] != gahbGlobalIRQ {
		t.Fatalf("unexpected IRQ regs haintmsk=%#x gahb=%#x", sim.regs[haintmsk], sim.regs[gahb])
	}
	ghw.fire(ctrl, testUSBIRQ)
	select {
	case <-host.Ready():
	default:
		t.Fatal("MultiHost IRQ did not signal Ready()")
	}
	if host.IRQCount() != 1 {
		t.Fatalf("IRQCount=%d, want 1", host.IRQCount())
	}
	// Deliver one packet after IRQ to record latency telemetry and verify ResetLatency.
	sim.mu.Lock()
	bt.inQueues[1] = append(bt.inQueues[1], btEvWant)
	sim.mu.Unlock()
	for range 6 {
		sim.advance(time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if n, _ := btEvPipe.PollInto(buf[:]); n > 0 {
			break
		}
	}
	if st := host.Latency(); st.Samples == 0 {
		t.Fatalf("expected >=1 latency sample, got %+v", st)
	}
	host.ResetLatency()
	if st := host.Latency(); st.Samples != 0 {
		t.Fatalf("ResetLatency left samples=%d", st.Samples)
	}
	if err := host.PausePolling(context.Background()); err != nil {
		t.Fatalf("PausePolling: %v", err)
	}
	if sim.regs[gahb] != 0 || sim.regs[gintmask] != 0 || sim.regs[haintmsk] != 0 {
		t.Fatalf("PausePolling left IRQ regs set: gahb=%#x gintmask=%#x haintmsk=%#x",
			sim.regs[gahb], sim.regs[gintmask], sim.regs[haintmsk])
	}
	if err := host.ResumePolling(context.Background()); err != nil {
		t.Fatalf("ResumePolling: %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service after ResumePolling: %v", err)
	}
	if sim.regs[gahb] != gahbGlobalIRQ || sim.regs[haintmsk] == 0 {
		t.Fatalf("Service after ResumePolling did not re-enable IRQ: gahb=%#x haintmsk=%#x",
			sim.regs[gahb], sim.regs[haintmsk])
	}
	host.DisableIRQ()

	// Verify EnableIRQGuarded + RetireIRQ.
	allowed := true
	if err := host.EnableIRQGuarded(ctrl, testUSBIRQ, func() bool { return allowed }); err != nil {
		t.Fatalf("EnableIRQGuarded: %v", err)
	}
	allowed = false
	host.RetireIRQ()
	if host.Ready() != nil {
		t.Fatal("Ready() still non-nil after RetireIRQ")
	}
}

func TestMultiHostHubHotReplugReusesChannels(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	bt := newSimBTDongle()
	kbd := newSimKeyboard()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, bt)
	sim.attachHubPort(hub, 3, kbd)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var btDev, kbdDev usb.BusDevice
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached {
			switch ev.Device.Descriptor.VendorID {
			case 0x0bda:
				btDev = ev.Device
			case 0x1234:
				kbdDev = ev.Device
			}
		}
	}
	if btDev.Address == 0 || kbdDev.Address == 0 {
		t.Fatalf("missing initial devices bt=%d kbd=%d", btDev.Address, kbdDev.Address)
	}
	hciIf, _ := btDev.Config.FindInterface(0xe0, 0x01, 0x01)
	btEvEP, _ := hciIf.FindEndpoint(usb.TransferInterrupt, true)
	btPipe, err := host.OpenPipe(btDev.Address, btEvEP)
	if err != nil {
		t.Fatalf("OpenPipe(BT): %v", err)
	}
	kbdIf, _ := kbdDev.Config.FindInterface(3, 1, 1)
	kbdEP, _ := kbdIf.FindEndpoint(usb.TransferInterrupt, true)
	kbdPipe, err := host.OpenPipe(kbdDev.Address, kbdEP)
	if err != nil {
		t.Fatalf("OpenPipe(KBD): %v", err)
	}
	kbdCh := kbdPipe.(*multiPipe).ch

	// Unplug keyboard on port 3.
	sim.detachHubPort(hub, 3)
	for range 22 {
		sim.advance(15 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceDetached || ev.Device.Address != kbdDev.Address {
		t.Fatalf("expected keyboard detach, got ok=%t ev=%+v", ok, ev)
	}

	// Hot-replug a DualSense gamepad onto the same hub port 3!
	pad := newSimGamepad()
	sim.attachHubPort(hub, 3, pad)
	for range 22 {
		sim.advance(15 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
	}
	ev, ok = host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached || ev.Device.Descriptor.VendorID != 0x054c {
		t.Fatalf("expected gamepad hot-replug DeviceAttached, got ok=%t ev=%+v", ok, ev)
	}
	padIf, _ := ev.Device.Config.FindInterface(3, -1, -1)
	padEP, _ := padIf.FindEndpoint(usb.TransferInterrupt, true)
	padPipe, err := host.OpenPipe(ev.Device.Address, padEP)
	if err != nil {
		t.Fatalf("OpenPipe(replugged gamepad): %v", err)
	}
	if padPipe.(*multiPipe).ch != kbdCh {
		t.Fatalf("replugged pipe got ch %d, expected reused freed ch %d", padPipe.(*multiPipe).ch, kbdCh)
	}

	// Both the newly replugged gamepad and the original BT dongle deliver reports concurrently.
	padWant := []byte{1, 2, 3, 4}
	btWant := []byte{0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}
	sim.mu.Lock()
	pad.inQueues[1] = append(pad.inQueues[1], padWant)
	bt.inQueues[1] = append(bt.inQueues[1], btWant)
	sim.mu.Unlock()
	var buf [64]byte
	var gotPad, gotBT []byte
	for range 12 {
		sim.advance(time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if gotPad == nil {
			if n, err := padPipe.PollInto(buf[:]); err != nil {
				t.Fatal(err)
			} else if n > 0 {
				gotPad = append([]byte(nil), buf[:n]...)
			}
		}
		if gotBT == nil {
			if n, err := btPipe.PollInto(buf[:]); err != nil {
				t.Fatal(err)
			} else if n > 0 {
				gotBT = append([]byte(nil), buf[:n]...)
			}
		}
	}
	if !bytes.Equal(gotPad, padWant) || !bytes.Equal(gotBT, btWant) {
		t.Fatalf("post-replug RX mismatch pad=%x bt=%x", gotPad, gotBT)
	}
}

func TestMultiHostServiceAndPipesZeroAllocs(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	sim.noOutLog = true
	bt := newSimBTDongle()
	sim.attachRoot(bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("missing BT attach event")
	}
	hciIf, _ := ev.Device.Config.FindInterface(0xe0, 0x01, 0x01)
	intInEP, _ := hciIf.FindEndpoint(usb.TransferInterrupt, true)
	bulkInEP, _ := hciIf.FindEndpoint(usb.TransferBulk, true)
	bulkOutEP, _ := hciIf.FindEndpoint(usb.TransferBulk, false)

	intPipe, err := host.OpenPipe(ev.Device.Address, intInEP)
	if err != nil {
		t.Fatal(err)
	}
	bulkInPipe, err := host.OpenPipe(ev.Device.Address, bulkInEP)
	if err != nil {
		t.Fatal(err)
	}
	bulkOutPipe, err := host.OpenPipe(ev.Device.Address, bulkOutEP)
	if err != nil {
		t.Fatal(err)
	}

	// Preallocate repeating packets so the simulator does not allocate either.
	evPkt := []byte{0x0e, 0x04, 0x01, 0x03, 0x0c, 0x00}
	aclPkt := make([]byte, 512)
	for i := range aclPkt {
		aclPkt[i] = byte(i)
	}
	bt.inRepeat[1] = evPkt
	bt.inRepeat[2] = aclPkt

	var rxBuf [512]byte
	// Warm up one cycle so channels settle.
	for range 4 {
		sim.advance(time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		_, _ = intPipe.PollInto(rxBuf[:])
		_, _ = bulkInPipe.PollInto(rxBuf[:])
	}

	allocs := testing.AllocsPerRun(50, func() {
		if err := bulkOutPipe.Write(aclPkt); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			sim.advance(time.Millisecond)
			if err := host.Service(); err != nil {
				t.Fatal(err)
			}
			_, _ = intPipe.PollInto(rxBuf[:])
			_, _ = bulkInPipe.PollInto(rxBuf[:])
			if done, err := bulkOutPipe.WriteDone(); err != nil {
				t.Fatal(err)
			} else if done {
				break
			}
		}
	})
	if allocs > 0 {
		t.Fatalf("MultiHost steady-state Service+PollInto+Write allocated %.2f allocs/run, want 0", allocs)
	}
}

func TestMultiHostWedgedChannelFailsPauseAndClose(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	bt := newSimBTDongle()
	sim.attachRoot(bt)
	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := host.NextEvent()
	hciIf, _ := ev.Device.Config.FindInterface(0xe0, 0x01, 0x01)
	intEP, _ := hciIf.FindEndpoint(usb.TransferInterrupt, true)
	pipe, err := host.OpenPipe(ev.Device.Address, intEP)
	if err != nil {
		t.Fatal(err)
	}
	ch := pipe.(*multiPipe).ch

	// Simulate hardware leaving CHENA=1 stuck on ch.
	sim.mu.Lock()
	sim.wedgeSet = true
	sim.wedgeCh = ch
	sim.regs[chReg(ch, hcchar)] |= channelEnable
	sim.mu.Unlock()

	if err := host.PausePolling(context.Background()); err == nil {
		t.Fatal("PausePolling succeeded while hardware left CHENA set")
	}
	if host.paused {
		t.Fatal("host marked paused after channel halt failure")
	}

	// Verify Close also fails closed and refuses to clear/reuse a stuck channel slot.
	sim2 := newMultiChannelSim(1024, 16)
	bt2 := newSimBTDongle()
	sim2.attachRoot(bt2)
	host2, err := OpenMulti(sim2, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatal(err)
	}
	ev2, _ := host2.NextEvent()
	pipe2, err := host2.OpenPipe(ev2.Device.Address, intEP)
	if err != nil {
		t.Fatal(err)
	}
	ch2 := pipe2.(*multiPipe).ch
	sim2.mu.Lock()
	sim2.wedgeSet = true
	sim2.wedgeCh = ch2
	sim2.regs[chReg(ch2, hcchar)] |= channelEnable
	sim2.mu.Unlock()
	if err := pipe2.Close(); err == nil {
		t.Fatal("pipe.Close succeeded while hardware left CHENA set")
	}
	if !host2.slots[ch2].allocated || host2.slots[ch2].fault == nil {
		t.Fatal("stuck channel slot was cleared for reuse")
	}

	// Verify CH0 control-completion halt failure latches controller fault instead of returning success.
	sim3 := newMultiChannelSim(1024, 16)
	bt3 := newSimBTDongle()
	sim3.attachRoot(bt3)
	host3, err := OpenMulti(sim3, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatal(err)
	}
	ev3, _ := host3.NextEvent()
	sim3.mu.Lock()
	sim3.wedgeSet = true
	sim3.wedgeCh = 0
	sim3.mu.Unlock()
	if _, err := host3.ControlTransfer(ev3.Device.Address, 0x20, 0x00, 0, 0, []byte{0x03, 0x0c, 0x00}); err == nil {
		t.Fatal("ControlTransfer returned success while CH0 failed to halt")
	}
	if host3.fault == nil {
		t.Fatal("CH0 halt failure did not latch controller fault")
	}
}

type haltDrainSim struct {
	*multiChannelSim
	ch            int
	haltedOnDrain bool
}

func (s *haltDrainSim) Read32(reg uint32) uint32 {
	v := s.multiChannelSim.Read32(reg)
	if reg == chReg(s.ch, hcchar) {
		s.mu.Lock()
		pending := s.rxHead < len(s.rx)
		haltedOnDrain := s.haltedOnDrain
		s.mu.Unlock()
		if pending {
			v |= channelEnable
		} else if haltedOnDrain {
			v &^= channelEnable
		}
	}
	return v
}

func (s *haltDrainSim) Write32(reg, val uint32) {
	if reg == chReg(s.ch, hcchar) && val&channelDisable != 0 {
		s.mu.Lock()
		s.haltedOnDrain = true
		s.mu.Unlock()
	}
	s.multiChannelSim.Write32(reg, val)
}

func TestMultiHostHaltDrainsPendingRXFIFO(t *testing.T) {
	base := newMultiChannelSim(1024, 16)
	sim := &haltDrainSim{multiChannelSim: base, ch: 0}
	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	// Seed a CH0 transfer-complete marker in RX FIFO and assert CHENA while pending.
	sim.mu.Lock()
	sim.rx = append(sim.rx, 0|uint32(3)<<17) // ch=0, kind=3 (XFERCOMPL)
	sim.regs[chReg(0, hcchar)] = channelEnable | 8
	sim.mu.Unlock()

	if err := host.haltChannel(0); err != nil {
		t.Fatalf("haltChannel failed despite drainable RX FIFO: %v", err)
	}
	sim.mu.Lock()
	remaining := len(sim.rx) - sim.rxHead
	sim.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("haltChannel left %d RX FIFO entries undrained", remaining)
	}
}

func TestMultiHostRootDeviceRetryOnTransientEnumFailure(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	bt := newSimBTDongle()
	bt.failDescCount = 1 // Transient STALL on first boot descriptor read
	sim.attachRoot(bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	if _, ok := host.NextEvent(); ok {
		t.Fatal("unexpected attach event before transient failure cleared")
	}
	var attached bool
	for range 20 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x0bda {
			attached = true
			break
		}
	}
	if !attached {
		t.Fatal("directly attached root device was not retried after transient descriptor failure")
	}
}

func TestMultiHostHotplugRetryAndMaxHubDepth(t *testing.T) {
	// 1. Transient first-attempt descriptor STALL on a hot-plugged hub child must retry and succeed.
	sim := newMultiChannelSim(1024, 16)
	hub1 := newSimHub(4, true)
	sim.attachRoot(hub1)
	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatal(err)
	}
	pad := newSimGamepad()
	pad.failDescCount = 1 // Fail first GET_DESCRIPTOR(Device) transiently
	sim.attachHubPort(hub1, 1, pad)
	var attached bool
	for range 40 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			attached = true
			break
		}
	}
	if !attached {
		t.Fatal("hot-plugged gamepad was not retried after transient descriptor failure")
	}

	// 2. Preserve hub topology depth during dynamic hotplug: hot-plugging a hub beyond
	// maxHubDepth (3 levels) must be rejected instead of bypassing the limit.
	hub2 := newSimHub(2, true)
	sim.attachHubPort(hub1, 2, hub2)
	for range 25 {
		sim.advance(20 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
	}
	hub3 := newSimHub(2, true)
	sim.attachHubPort(hub2, 1, hub3)
	for range 25 {
		sim.advance(20 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
	}
	if len(host.hubs) != 2 {
		// Depth 0 = hub1, Depth 1 = hub2 -> hub3 is at depth 2 (< maxHubDepth=3), check exact count:
		if len(host.hubs) != 3 {
			t.Fatalf("expected 3 hubs at depths 0,1,2, got %d", len(host.hubs))
		}
	}
	hubsBefore := len(host.hubs)
	hub4 := newSimHub(2, true)
	sim.attachHubPort(hub3, 1, hub4) // Depth 3 == maxHubDepth -> MUST be rejected!
	for range 25 {
		sim.advance(20 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
	}
	if len(host.hubs) != hubsBefore {
		t.Fatalf("hub beyond maxHubDepth was admitted during dynamic hotplug: hubs=%d want=%d", len(host.hubs), hubsBefore)
	}
}

func TestMultiHostPausePreservesCompletedPacketAndToggle(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attached gamepad event, got %+v ok=%v", ev, ok)
	}
	iface, ok := ev.Device.Config.FindInterface(3, -1, -1)
	if !ok {
		t.Fatal("missing HID interface")
	}
	ep, ok := iface.FindEndpoint(usb.TransferInterrupt, true)
	if !ok {
		t.Fatal("missing Interrupt-IN endpoint")
	}
	pipe, err := host.OpenPipe(ev.Device.Address, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Queue first packet so Service() arms the channel, hardware immediately posts
	// the DATA0 packet into RX FIFO + HCINT.XFERCOMPL, and PausePolling runs
	// before a second Service() processes it.
	pkt1 := []byte{0x01, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77}
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt1)
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm): %v", err)
	}
	if !host.slots[mp.ch].armed {
		t.Fatal("expected channel to be armed before PausePolling")
	}

	if err := host.PausePolling(context.Background()); err != nil {
		t.Fatalf("PausePolling: %v", err)
	}
	if got := host.slots[mp.ch].toggle; got != 2 {
		t.Fatalf("PausePolling failed to advance DATA toggle: got %d want 2 (DATA1)", got)
	}

	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil {
		t.Fatalf("PollInto after pause: %v", err)
	}
	if n != len(pkt1) || string(buf[:n]) != string(pkt1) {
		t.Fatalf("lost or corrupted packet across PausePolling: got %x want %x", buf[:n], pkt1)
	}

	if err := host.ResumePolling(context.Background()); err != nil {
		t.Fatalf("ResumePolling: %v", err)
	}
	// Next packet on the wire uses DATA1; if toggle had desynchronized, drainRXIntoSlots
	// would reject it with an invalid dpid fault.
	pkt2 := []byte{0x02, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00}
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt2)
	for range 5 {
		sim.advance(5 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service after resume: %v", err)
		}
		n, err = pipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("PollInto after resume: %v", err)
		}
		if n > 0 {
			break
		}
	}
	if n != len(pkt2) || string(buf[:n]) != string(pkt2) {
		t.Fatalf("post-resume packet mismatch: got %x want %x", buf[:n], pkt2)
	}
}

func TestMultiHostHubStatusPipeRecovery(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	for {
		if _, ok := host.NextEvent(); !ok {
			break
		}
	}
	if len(host.hubs) != 1 || host.hubs[0].statusPipe == nil {
		t.Fatalf("expected 1 hub with active statusPipe, got hubs=%d", len(host.hubs))
	}
	origPipe := host.hubs[0].statusPipe
	origGen := origPipe.gen

	// Inject a fatal error on the hub status pipe channel so it faults on Service().
	host.slots[origPipe.ch].fault = errors.New("injected hub status pipe error")
	if err := host.Service(); err != nil {
		t.Fatalf("Service on faulted hub status pipe: %v", err)
	}
	if host.hubs[0].statusPipe != nil {
		t.Fatal("expected pollHubHotplug to close faulted statusPipe before backoff retry")
	}

	// Advance past hubEnumRetryDelay and verify the status pipe is re-established.
	sim.advance(300 * time.Millisecond)
	if err := host.Service(); err != nil {
		t.Fatalf("Service (reopen): %v", err)
	}
	if host.hubs[0].statusPipe == nil {
		t.Fatal("expected hub statusPipe to be re-opened after retry delay")
	}
	if host.hubs[0].statusPipe.gen <= origGen {
		t.Fatalf("expected fresh pipe generation > %d, got %d", origGen, host.hubs[0].statusPipe.gen)
	}
	if hub.clearHaltCount[0x81] != 1 {
		t.Fatalf("expected CLEAR_FEATURE(ENDPOINT_HALT) on status endpoint 0x81 to resync DATA0 toggle before reopening, got %d", hub.clearHaltCount[0x81])
	}

	// Verify downstream hot-unplug still fires through the recovered status pipe.
	sim.detachHubPort(hub, 1)
	var detached bool
	for range 20 {
		sim.advance(10 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service (detach): %v", err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceDetached {
			detached = true
			break
		}
	}
	if !detached {
		t.Fatal("downstream detach not detected after hub status pipe recovery")
	}
}

func TestMultiHostStalePipeGenerationRejected(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad1 := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad1)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padID uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padID = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	stalePipe, err := host.OpenPipe(padID, ep)
	if err != nil {
		t.Fatalf("OpenPipe(pad1): %v", err)
	}
	staleCh := stalePipe.(*multiPipe).ch

	// Detach pad1 and force address allocation to wrap back to padID so the new
	// device gets the exact same (ch, ownerAddr) tuple with a new slot generation.
	sim.detachHubPort(hub, 1)
	for range 25 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceDetached && ev.Device.Address == padID {
			break
		}
	}
	host.nextID = padID

	pad2 := newSimGamepad()
	sim.attachHubPort(hub, 1, pad2)
	var pad2ID uint8
	for range 25 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			pad2ID = ev.Device.Address
			break
		}
	}
	if pad2ID != padID {
		t.Fatalf("test setup expected wrapped addr %d, got %d", padID, pad2ID)
	}
	livePipe, err := host.OpenPipe(pad2ID, ep)
	if err != nil {
		t.Fatalf("OpenPipe(pad2): %v", err)
	}
	if livePipe.(*multiPipe).ch != staleCh {
		t.Fatalf("test setup expected reused channel %d, got %d", staleCh, livePipe.(*multiPipe).ch)
	}

	var buf [64]byte
	if _, err := stalePipe.PollInto(buf[:]); err == nil {
		t.Fatal("stalePipe.PollInto succeeded against reused channel/address")
	}
	if err := stalePipe.Close(); err != nil {
		t.Fatalf("stalePipe.Close returned unexpected error: %v", err)
	}
	// Closing the stale pipe must NOT have disturbed livePipe.
	if !host.slots[staleCh].allocated || host.slots[staleCh].gen != livePipe.(*multiPipe).gen {
		t.Fatal("stalePipe.Close disturbed live reused channel slot")
	}
	pkt := []byte{0x05, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07}
	pad2.inQueues[ep.Number()] = append(pad2.inQueues[ep.Number()], pkt)
	var gotN int
	for range 40 {
		sim.advance(2 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		gotN, err = livePipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("livePipe.PollInto: %v", err)
		}
		if gotN > 0 {
			break
		}
	}
	if gotN != len(pkt) || string(buf[:gotN]) != string(pkt) {
		t.Fatalf("livePipe did not receive packet after stalePipe.Close: got %x want %x", buf[:gotN], pkt)
	}
}

func TestMultiHostPauseFinishesAckedSplit(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Queue a report on the hub-attached FS gamepad, align the frame so SSPLIT
	// starts immediately, and run one Service() so SSPLIT is ACKed on the wire
	// while s.armed is still true (or promoted to CSPLIT) right before PausePolling.
	pkt1 := []byte{0x01, 0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03}
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt1)
	sim.mu.Lock()
	sim.frame = 6 // hub.statusPipe (ch1) reads 6->7, then pad (ch2) sees frame 7 -> wire 8 (uFrame 0)
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm SSPLIT): %v", err)
	}
	if !host.slots[mp.ch].armed || host.slots[mp.ch].completeSplit {
		t.Fatalf("expected channel armed on SSPLIT before pause: armed=%v completeSplit=%v", host.slots[mp.ch].armed, host.slots[mp.ch].completeSplit)
	}

	// PausePolling must finish the ACKed split's CSPLIT, preserve the packet,
	// advance DATA toggle, and leave all channels halted.
	if err := host.PausePolling(context.Background()); err != nil {
		t.Fatalf("PausePolling: %v", err)
	}
	if host.slots[mp.ch].completeSplit || host.slots[mp.ch].waitingSplit {
		t.Fatalf("expected split phase finished before pause completed: completeSplit=%v waitingSplit=%v", host.slots[mp.ch].completeSplit, host.slots[mp.ch].waitingSplit)
	}
	if got := host.slots[mp.ch].toggle; got != 2 {
		t.Fatalf("expected DATA1 toggle after split pause completion, got %d", got)
	}

	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil {
		t.Fatalf("PollInto after split pause: %v", err)
	}
	if n != len(pkt1) || string(buf[:n]) != string(pkt1) {
		t.Fatalf("split packet lost across PausePolling: got %x want %x", buf[:n], pkt1)
	}

	// Resume and verify the next split transfer completes cleanly on DATA1.
	if err := host.ResumePolling(context.Background()); err != nil {
		t.Fatalf("ResumePolling: %v", err)
	}
	pkt2 := []byte{0x02, 0xca, 0xfe, 0xba, 0xbe, 0x04, 0x05, 0x06}
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt2)
	for range 40 {
		sim.advance(2 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service after resume: %v", err)
		}
		n, err = pipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("PollInto after resume: %v", err)
		}
		if n > 0 {
			break
		}
	}
	if n != len(pkt2) || string(buf[:n]) != string(pkt2) {
		t.Fatalf("post-resume split packet mismatch: got %x want %x", buf[:n], pkt2)
	}
}

func TestMultiHostControlTransferValidatesNonCH0RX(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	bt := newSimBTDongle()
	sim.attachRoot(bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected BT attach event, got %+v ok=%v", ev, ok)
	}
	hciIf, _ := ev.Device.Config.FindInterface(0xe0, 0x01, 0x01)
	epEv, _ := hciIf.FindEndpoint(usb.TransferInterrupt, true)
	pipe, err := host.OpenPipe(ev.Device.Address, epEv)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Inject a stale/mismatched RX FIFO entry for mp.ch (which is NOT armed and
	// has wrong DATA1 PID when slot expects DATA0) before a CH0 ControlTransfer.
	sim.mu.Lock()
	sim.enqueueRX(mp.ch, 2, []byte{0xde, 0xad, 0xbe, 0xef})
	sim.mu.Unlock()

	hciReset := []byte{0x03, 0x0c, 0x00}
	if _, err := host.ControlTransfer(ev.Device.Address, 0x20, 0x00, 0, 0, hciReset); err != nil {
		t.Fatalf("ControlTransfer: %v", err)
	}
	if host.slots[mp.ch].received {
		t.Fatal("ch0Transfer accepted unvalidated non-CH0 RX packet into unarmed/wrong-PID slot")
	}
	if host.slots[mp.ch].fault == nil {
		t.Fatal("expected ch0Transfer to fault slot on invalid non-CH0 RX packet")
	}
}

func TestMultiHostIRQKeepsSOFWhenQueueBusy(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
	pipe, err := host.OpenPipe(ev.Device.Address, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	ctrl, _ := newMockGIC(t)
	if err := host.EnableIRQ(ctrl, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ: %v", err)
	}
	defer host.DisableIRQ()

	// Make the periodic TX request queue full (0 free slots) while the pipe is
	// due (nextDue <= now): armSlot must leave the slot unarmed, and armMultiIRQ
	// MUST keep gintSOF enabled so the next SOF retries arming!
	sim.mu.Lock()
	savedPTX := sim.regs[ptxstatus]
	sim.regs[ptxstatus] = 0
	sim.mu.Unlock()
	sim.advance(10 * time.Millisecond)

	if err := host.Service(); err != nil {
		t.Fatalf("Service (queue full): %v", err)
	}
	if host.slots[mp.ch].armed {
		t.Fatal("expected slot to remain unarmed while ptxstatus queue is full")
	}
	sim.mu.Lock()
	mask := sim.regs[gintmask]
	sim.mu.Unlock()
	if mask&gintSOF == 0 {
		t.Fatalf("armMultiIRQ failed to keep gintSOF enabled for due-but-unarmed channel: gintmask=%#x", mask)
	}

	// Restore queue capacity and verify the channel arms and delivers a packet.
	pkt := []byte{0x01, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x01}
	sim.mu.Lock()
	sim.regs[ptxstatus] = savedPTX
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.mu.Unlock()

	var buf [64]byte
	var gotN int
	for range 5 {
		if err := host.Service(); err != nil {
			t.Fatalf("Service (after queue freed): %v", err)
		}
		gotN, err = pipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("PollInto: %v", err)
		}
		if gotN > 0 {
			break
		}
	}
	if gotN != len(pkt) || string(buf[:gotN]) != string(pkt) {
		t.Fatalf("expected packet after queue freed: got %x want %x", buf[:gotN], pkt)
	}
}

func TestMultiHostRootPortEnableLossRecovery(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected initial attach event, got %+v ok=%v", ev, ok)
	}
	origAddr := ev.Device.Address

	// Simulate a babble event that disables the root port (PRTENA=0, PRTENCHNG=1)
	// while keeping PRTCONNSTS=1 and PRTCONNDET=0.
	sim.mu.Lock()
	sim.regs[hprt] = (sim.regs[hprt] &^ (1 << 2)) | (1 << 3)
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (enable loss): %v", err)
	}

	// Verify PRTENCHNG was cleared, stale device was detached, and root port was
	// reset and re-enumerated.
	sim.mu.Lock()
	hprtVal := sim.regs[hprt]
	sim.mu.Unlock()
	if hprtVal&(1<<3) != 0 {
		t.Fatalf("PRTENCHNG was not cleared: hprt=%#x", hprtVal)
	}
	if hprtVal&(1<<2) == 0 {
		t.Fatalf("root port was not re-enabled after enable-loss recovery: hprt=%#x", hprtVal)
	}
	var sawDetach, sawReattach bool
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceDetached && ev.Device.Address == origAddr {
			sawDetach = true
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			sawReattach = true
		}
	}
	if !sawDetach || !sawReattach {
		t.Fatalf("expected detach+reattach after PRTENA loss: sawDetach=%v sawReattach=%v", sawDetach, sawReattach)
	}
}

func TestMultiHostPollIntoPreservesPacketWhenBufferTooSmall(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
	pipe, err := host.OpenPipe(ev.Device.Address, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}

	pkt := []byte{0x01, 0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.mu.Unlock()
	for range 3 {
		if err := host.Service(); err != nil {
			t.Fatalf("Service: %v", err)
		}
	}

	var small [4]byte
	if n, err := pipe.PollInto(small[:]); err == nil || n != 0 {
		t.Fatalf("expected buffer-too-small error and n=0, got n=%d err=%v", n, err)
	}
	var full [64]byte
	n, err := pipe.PollInto(full[:])
	if err != nil {
		t.Fatalf("PollInto retry with full buffer: %v", err)
	}
	if n != len(pkt) || !bytes.Equal(full[:n], pkt) {
		t.Fatalf("packet not preserved after short-buffer error: got %x want %x", full[:n], pkt)
	}
}

func TestMultiHostRootResetRespectsBackoffAndRetryBound(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.failRootEnable = true
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	// OpenMulti's initial enumerateRoot attempted 1 reset and scheduled retry #1.
	if sim.rootResets != 1 {
		t.Fatalf("expected 1 initial reset, got %d", sim.rootResets)
	}
	// Immediate Service() calls before hubEnumRetryDelay must NOT re-reset the port.
	for range 5 {
		sim.advance(5 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service (during backoff): %v", err)
		}
	}
	if sim.rootResets != 1 {
		t.Fatalf("root port was reset during backoff window: resets=%d want 1", sim.rootResets)
	}

	// Advancing past backoff retries up to maxHubEnumRetries (3 retries = 4 total attempts),
	// then marks rootExhausted and stops resetting.
	for range 8 {
		sim.advance(150 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service (retry): %v", err)
		}
	}
	wantTotal := 1 + maxHubEnumRetries
	if sim.rootResets != wantTotal {
		t.Fatalf("expected bounded %d total reset attempts, got %d", wantTotal, sim.rootResets)
	}
	if !host.rootExhausted {
		t.Fatal("expected rootExhausted=true after retry bound exhausted")
	}
}

func TestMultiHostHubStatusBitZeroClearsAndDetaches(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
		}
	}
	if padAddr == 0 {
		t.Fatal("expected gamepad attached behind hub")
	}

	// Assert hub-level global overcurrent (HUB_OVER_CURRENT=bit 1, C_HUB_OVER_CURRENT=bit 17).
	sim.mu.Lock()
	hub.hubStatus = (1 << 1) | (1 << 17)
	sim.mu.Unlock()

	var detached bool
	for range 25 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service (hub overcurrent): %v", err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceDetached && ev.Device.Address == padAddr {
			detached = true
			break
		}
	}
	if !detached {
		t.Fatal("downstream gamepad was not detached on hub-level overcurrent (bitmap bit 0)")
	}
	sim.mu.Lock()
	st := hub.hubStatus
	sim.mu.Unlock()
	if st&(1<<17) != 0 {
		t.Fatalf("C_HUB_OVER_CURRENT was not cleared: hubStatus=%#x", st)
	}
}

func TestMultiHostPauseChecksPIOBeforeDraining(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, _ := host.NextEvent()
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
	pipe, err := host.OpenPipe(ev.Device.Address, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Queue an RX entry and mark the channel armed, then simulate a foreign owner
	// enabling DMA before PausePolling runs.
	sim.mu.Lock()
	sim.enqueueRX(mp.ch, 0, []byte{1, 2, 3, 4})
	rxCountBefore := len(sim.rx)
	sim.regs[gahb] |= 1 << 5 // foreign DMAEN
	sim.mu.Unlock()

	if err := host.PausePolling(context.Background()); err == nil {
		t.Fatal("PausePolling succeeded despite foreign DMA enabled")
	}
	sim.mu.Lock()
	rxCountAfter := len(sim.rx)
	sim.mu.Unlock()
	if rxCountAfter != rxCountBefore {
		t.Fatalf("PausePolling drained RX FIFO before pioCheck: rx before=%d after=%d", rxCountBefore, rxCountAfter)
	}
}

func TestMultiHostOpenPipeRejectsMPSExceedingFIFO(t *testing.T) {
	// 256-word minimum profile partitions to rx=128, nptx=64, ptx=64 words.
	sim := newMultiChannelSim(256, 8)
	bt := newSimBTDongle()
	sim.attachRoot(bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti(256 words): %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected BT attach event, got %+v ok=%v", ev, ok)
	}
	hciIf, _ := ev.Device.Config.FindInterface(0xe0, 0x01, 0x01)
	epEv, _ := hciIf.FindEndpoint(usb.TransferInterrupt, true) // 16B -> fits 128-word RX
	epAclIn, _ := hciIf.FindEndpoint(usb.TransferBulk, true)   // 512B (128+2 > 128) -> must fail
	epAclOut, _ := hciIf.FindEndpoint(usb.TransferBulk, false) // 512B (128 > 64) -> must fail

	if _, err := host.OpenPipe(ev.Device.Address, epAclOut); err == nil {
		t.Fatal("OpenPipe accepted 512B Bulk-OUT endpoint on 64-word non-periodic TX FIFO")
	}
	if _, err := host.OpenPipe(ev.Device.Address, epAclIn); err == nil {
		t.Fatal("OpenPipe accepted 512B Bulk-IN endpoint exceeding 128-word RX FIFO status+data budget")
	}
	if _, err := host.OpenPipe(ev.Device.Address, epEv); err != nil {
		t.Fatalf("OpenPipe rejected valid 16B Interrupt-IN endpoint: %v", err)
	}
}

func TestMultiHostInitHubAbortsOnMultiTTSelectFailure(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	hub.failSetIfaceCount = 1 // Fail initial SET_INTERFACE(alt=1) transiently
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	if len(host.hubs) != 0 {
		t.Fatalf("expected hub setup to abort when Multi-TT SET_INTERFACE fails, got %d hubs", len(host.hubs))
	}
	if _, ok := host.NextEvent(); ok {
		t.Fatal("unexpected child attach event before Multi-TT hub setup succeeded")
	}

	// Retry after backoff should succeed in selecting Multi-TT and enumerating the child.
	var attached bool
	for range 25 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service (hub retry): %v", err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			attached = true
			break
		}
	}
	if !attached || !hub.multiTTSet {
		t.Fatalf("expected Multi-TT hub retry to succeed: attached=%v multiTTSet=%v", attached, hub.multiTTSet)
	}
}

func TestMultiHostCSPLITNYETHonorsDeferredNextFrame(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	pkt := []byte{0x01, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	// Freeze hfnum at microframe 7 (wire=8, uFrame 0 for Interrupt) to arm SSPLIT.
	sim.frame = 7
	sim.freezeFrame = true
	sim.nyetCSplitCount = 1
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT): %v", err)
	}
	// Advance to microframe 9 (wire=10 == startFrame+2) so CSPLIT fires and hits NYET!
	// Because freezeFrame=true, armSlot in the same Service() sees the SAME microframe
	// and MUST NOT immediately re-arm CSPLIT before nextFrame = wire+1.
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT arm): %v", err)
	}
	if !host.slots[mp.ch].armed || !host.slots[mp.ch].completeSplit {
		t.Fatalf("expected CSPLIT armed on microframe 9: armed=%v completeSplit=%v", host.slots[mp.ch].armed, host.slots[mp.ch].completeSplit)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT NYET): %v", err)
	}
	if host.slots[mp.ch].armed {
		t.Fatal("armSlot re-armed CSPLIT in the same microframe immediately after NYET instead of waiting for nextFrame")
	}
	if !host.slots[mp.ch].waitingSplit || !host.slots[mp.ch].completeSplit {
		t.Fatalf("expected channel waiting for deferred CSPLIT: waitingSplit=%v completeSplit=%v", host.slots[mp.ch].waitingSplit, host.slots[mp.ch].completeSplit)
	}

	// Advance by 1 microframe (frame=10 -> wire=11 == nextFrame): CSPLIT now arms and completes!
	sim.mu.Lock()
	sim.frame = 10
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT retry arm): %v", err)
	}
	if !host.slots[mp.ch].armed {
		t.Fatal("expected CSPLIT to arm once microframe reached nextFrame")
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT complete): %v", err)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil {
		t.Fatalf("PollInto: %v", err)
	}
	if n != len(pkt) || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("packet mismatch after CSPLIT NYET backoff: got %x want %x", buf[:n], pkt)
	}
}

func TestMultiHostSingleTTHubSerializesSplits(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false) // Single-TT high-speed hub (bDeviceProtocol == 1)
	pad := newSimGamepad()
	kbd := newSimKeyboard()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)
	sim.attachHubPort(hub, 2, kbd)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	if len(host.hubs) != 1 || !host.hubs[0].singleTT {
		t.Fatalf("expected 1 single-TT hub, got hubs=%d singleTT=%v", len(host.hubs), len(host.hubs) > 0 && host.hubs[0].singleTT)
	}
	var padDev, kbdDev usb.BusDevice
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached {
			switch ev.Device.Descriptor.VendorID {
			case 0x054c:
				padDev = ev.Device
			case 0x1234:
				kbdDev = ev.Device
			}
		}
	}
	if padDev.Address == 0 || kbdDev.Address == 0 {
		t.Fatalf("expected both children behind single-TT hub, got pad=%d kbd=%d", padDev.Address, kbdDev.Address)
	}
	padEp, _ := padDev.Config.Interfaces[0].FindEndpoint(usb.TransferInterrupt, true)
	kbdEp, _ := kbdDev.Config.Interfaces[0].FindEndpoint(usb.TransferInterrupt, true)
	padPipe, err := host.OpenPipe(padDev.Address, padEp)
	if err != nil {
		t.Fatalf("OpenPipe(pad): %v", err)
	}
	kbdPipe, err := host.OpenPipe(kbdDev.Address, kbdEp)
	if err != nil {
		t.Fatalf("OpenPipe(kbd): %v", err)
	}

	padPkt := []byte{0x01, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77}
	kbdPkt := []byte{0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00}
	sim.mu.Lock()
	pad.inQueues[padEp.Number()] = append(pad.inQueues[padEp.Number()], padPkt)
	kbd.inQueues[kbdEp.Number()] = append(kbd.inQueues[kbdEp.Number()], kbdPkt)
	sim.mu.Unlock()

	var gotPad, gotKbd []byte
	var buf [64]byte
	for range 60 {
		sim.advance(2 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service: %v", err)
		}
		// Verify invariant: at most ONE split channel targeting the single-TT hub
		// is ever simultaneously armed or waiting for CSPLIT.
		active := 0
		for ch := 1; ch < host.channels; ch++ {
			s := &host.slots[ch]
			if s.allocated && s.route.hub == uint32(hub.addr) && (s.armed || (s.waitingSplit && s.completeSplit)) {
				active++
			}
		}
		if active > 1 {
			t.Fatalf("single-TT hub had %d concurrent active split channels (must serialize to <= 1)", active)
		}
		if gotPad == nil {
			if n, err := padPipe.PollInto(buf[:]); err != nil {
				t.Fatal(err)
			} else if n > 0 {
				gotPad = append([]byte(nil), buf[:n]...)
			}
		}
		if gotKbd == nil {
			if n, err := kbdPipe.PollInto(buf[:]); err != nil {
				t.Fatal(err)
			} else if n > 0 {
				gotKbd = append([]byte(nil), buf[:n]...)
			}
		}
		if gotPad != nil && gotKbd != nil {
			break
		}
	}
	if !bytes.Equal(gotPad, padPkt) || !bytes.Equal(gotKbd, kbdPkt) {
		t.Fatalf("single-TT serialized delivery failed: pad=%x kbd=%x", gotPad, gotKbd)
	}
}

func TestMultiHostRefusesCH0WhenSingleTTStaysBusy(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false) // Single-TT HS hub
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Hold the single-TT hub busy with a channel stuck in CSPLIT NYET/frozen frame
	// for the entire 4 ms CH0 drain window so CH0 must refuse rather than collide.
	sim.mu.Lock()
	sim.frame = 7
	sim.freezeFrame = true
	sim.nyetCSplitCount = 100
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT): %v", err)
	}
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT): %v", err)
	}
	if !host.slots[mp.ch].armed || !host.slots[mp.ch].completeSplit {
		t.Fatalf("expected active CSPLIT holding single TT busy")
	}

	var desc [18]byte
	if _, err := host.ControlTransfer(padAddr, 0x80, 6, 0x0100, 0, desc[:]); err == nil {
		t.Fatal("ControlTransfer proceeded on CH0 while single-TT hub remained busy past 4 ms")
	}
}

func TestMultiHostOpenPipeRejectsDuplicateEndpoint(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)

	p1, err := host.OpenPipe(ev.Device.Address, ep)
	if err != nil {
		t.Fatalf("OpenPipe #1: %v", err)
	}
	if _, err := host.OpenPipe(ev.Device.Address, ep); err == nil {
		t.Fatal("OpenPipe allowed duplicate pipe for already-open (addr, ep.Address)")
	}
	if err := p1.Close(); err != nil {
		t.Fatalf("p1.Close: %v", err)
	}
	p2, err := host.OpenPipe(ev.Device.Address, ep)
	if err != nil {
		t.Fatalf("OpenPipe after Close: %v", err)
	}
	_ = p2.Close()
}

func TestMultiHostCH0WaitsForNonPeriodicQueueSpace(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	bt := newSimBTDongle()
	sim.attachRoot(bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}

	// Simulate non-periodic request queue/FIFO temporarily full for 3 reads.
	sim.mu.Lock()
	sim.npBusyReads = 3
	sim.ch0ArmedWhenBusy = false
	sim.mu.Unlock()

	hciReset := []byte{0x03, 0x0c, 0x00}
	if n, err := host.ControlTransfer(ev.Device.Address, 0x20, 0x00, 0, 0, hciReset); err != nil || n != 3 {
		t.Fatalf("ControlTransfer after transient nptxstatus busy: n=%d err=%v", n, err)
	}
	sim.mu.Lock()
	armedBusy := sim.ch0ArmedWhenBusy
	rem := sim.npBusyReads
	sim.mu.Unlock()
	if armedBusy {
		t.Fatal("CH0 was armed while GNPTXSTS reported 0 free queue/FIFO space")
	}
	if rem != 0 {
		t.Fatalf("expected all busy reads to be waited out, remaining=%d", rem)
	}
}

func TestMultiHostHubUsesSelectedMultiTTAlternateStatusEndpoint(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	// Give alt 1 (Multi-TT) a distinct Interrupt-IN status endpoint (0x82, interval 8)
	// from alt 0 (0x81, interval 12).
	hub.configDesc = []byte{
		9, 2, 41, 0, 1, 1, 0, 0xe0, 50,
		9, 4, 0, 0, 1, 9, 0, 1, 0,
		7, 5, 0x81, 3, 1, 0, 12,
		9, 4, 0, 1, 1, 9, 0, 2, 0,
		7, 5, 0x82, 3, 1, 0, 8,
	}
	sim.attachRoot(hub)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	if len(host.hubs) != 1 || host.hubs[0].statusPipe == nil {
		t.Fatalf("expected 1 hub with active statusPipe, got hubs=%d", len(host.hubs))
	}
	gotEP := host.hubs[0].statusPipe.Endpoint()
	if gotEP.Address != 0x82 || gotEP.Interval != 8 {
		t.Fatalf("hub status pipe opened alt 0 instead of selected Multi-TT alt 1 endpoint: got addr=%#x interval=%d want addr=0x82 interval=8", gotEP.Address, gotEP.Interval)
	}
}

func TestMultiHostRejectsHubWithoutStatusEndpoint(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	// Hub interface with 0 endpoints (missing Interrupt-IN status-change endpoint).
	hub.configDesc = []byte{
		9, 2, 18, 0, 1, 1, 0, 0xe0, 50,
		9, 4, 0, 0, 0, 9, 0, 1, 0,
	}
	sim.attachRoot(hub)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	if len(host.hubs) != 0 {
		t.Fatalf("expected hub without Interrupt-IN status endpoint to be rejected, got %d hubs", len(host.hubs))
	}
}

func TestMultiHostAlwaysPoweredHubSkipsPortPower(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	// wHubCharacteristics bits 1:0 = 2 (no power switching / always-powered hub)
	hub.hubDesc[3] = 0x02
	hub.stallPortPower = true
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	if len(host.hubs) != 1 || host.hubs[0].powerSwitched {
		t.Fatalf("expected 1 always-powered hub (powerSwitched=false), got hubs=%d powerSwitched=%v", len(host.hubs), len(host.hubs) > 0 && host.hubs[0].powerSwitched)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached || ev.Device.Descriptor.VendorID != 0x054c {
		t.Fatalf("expected child gamepad attached behind always-powered hub, got ok=%v ev=%+v", ok, ev)
	}
}

func TestMultiHostOpenMultiReturnsFatalFaultDuringInitialEnumeration(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)
	// Wedge CH0 so initial enumerateRoot hits a fatal controller fault.
	sim.wedgeSet = true
	sim.wedgeCh = 0

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err == nil {
		t.Fatal("OpenMulti succeeded despite fatal controller fault during initial enumeration")
	}
	if host == nil {
		t.Fatal("OpenMulti did not retain partial host when returning fatal enumeration fault")
	}
}

func TestMultiHostCH0RetriesOnSSPLITNYET(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
		}
	}
	if padAddr == 0 {
		t.Fatal("expected gamepad attached behind hub")
	}

	// Inject a transient NYET on CH0's SSPLIT; ControlTransfer must retry and succeed.
	sim.mu.Lock()
	sim.nyetCH0SSplitCount = 2
	sim.mu.Unlock()

	var desc [18]byte
	n, err := host.ControlTransfer(padAddr, 0x80, 6, 0x0100, 0, desc[:])
	if err != nil || n != 18 {
		t.Fatalf("ControlTransfer failed after transient CH0 SSPLIT NYET: n=%d err=%v", n, err)
	}
	sim.mu.Lock()
	rem := sim.nyetCH0SSplitCount
	sim.mu.Unlock()
	if rem != 0 {
		t.Fatalf("expected all injected CH0 SSPLIT NYETs to be consumed, remaining=%d", rem)
	}
}

func TestMultiHostServiceDefersCompletionsWhileRXFIFOStillNonEmpty(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
	pipe, err := host.OpenPipe(ev.Device.Address, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Arm the channel so hardware queues pkt in RX FIFO and sets HCINT.XFERCOMPL,
	// then prepend 260 non-data RX status markers ahead of pkt so the next
	// Service() hits the 256-entry drain bound while gintRXFLVL stays asserted.
	pkt := []byte{0x01, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm): %v", err)
	}
	if !host.slots[mp.ch].armed {
		t.Fatal("expected channel armed with completed packet in RX FIFO")
	}

	sim.mu.Lock()
	markers := make([]uint32, 260)
	for i := range markers {
		markers[i] = 7<<17 | uint32(mp.ch) // CHHLTD status marker (no payload)
	}
	sim.rx = append(markers, sim.rx[sim.rxHead:]...)
	sim.rxHead = 0
	sim.mu.Unlock()

	// This Service() drains 256 markers and sees gintRXFLVL still set, so it MUST
	// defer channel completion instead of retiring HCINT.XFERCOMPL without payload!
	if err := host.Service(); err != nil {
		t.Fatalf("Service #1 (drain markers): %v", err)
	}
	if !host.slots[mp.ch].armed || host.slots[mp.ch].toggle != 0 {
		t.Fatalf("Service prematurely retired channel before RX FIFO drained: armed=%v toggle=%d", host.slots[mp.ch].armed, host.slots[mp.ch].toggle)
	}
	if host.slots[mp.ch].fault != nil {
		t.Fatalf("unexpected channel fault: %v", host.slots[mp.ch].fault)
	}

	// Next Service() drains the remaining 4 markers + pkt and delivers pkt cleanly.
	if err := host.Service(); err != nil {
		t.Fatalf("Service #2 (finish drain): %v", err)
	}
	var buf [64]byte
	gotN, err := pipe.PollInto(buf[:])
	if err != nil {
		t.Fatalf("PollInto: %v", err)
	}
	if gotN != len(pkt) || !bytes.Equal(buf[:gotN], pkt) {
		t.Fatalf("packet lost or corrupted when RX FIFO exceeded per-call drain bound: got %x want %x", buf[:gotN], pkt)
	}
}

func TestMultiHostHubRecoveryWaitsPowerGoodDelay(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	hub.hubDesc[5] = 60 // bPwrOn2PwrGood = 60 * 2 ms = 120 ms
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	for {
		if _, ok := host.NextEvent(); !ok {
			break
		}
	}
	if host.hubs[0].pwrGoodDelay != 120*time.Millisecond {
		t.Fatalf("expected pwrGoodDelay=120ms, got %s", host.hubs[0].pwrGoodDelay)
	}

	// Trigger hub overcurrent to detach child, then recover (C_HUB_OVER_CURRENT=1, HUB_OVER_CURRENT=0).
	sim.mu.Lock()
	hub.hubStatus = (1 << 1) | (1 << 17)
	sim.mu.Unlock()
	for range 25 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceDetached {
			break
		}
	}

	// Signal overcurrent cleared; record time before the status bitmap is processed.
	sim.mu.Lock()
	hub.hubStatus = 1 << 17 // C_HUB_OVER_CURRENT set, HUB_OVER_CURRENT cleared
	sim.mu.Unlock()
	var reattached bool
	var maxStep time.Duration
	for range 25 {
		sim.advance(25 * time.Millisecond)
		before := sim.Now()
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if step := sim.Now().Sub(before); step > maxStep {
			maxStep = step
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			reattached = true
			break
		}
	}
	if !reattached {
		t.Fatal("downstream gamepad did not re-enumerate after hub overcurrent recovery")
	}
	if maxStep < 120*time.Millisecond {
		t.Fatalf("hub recovery did not wait bPwrOn2PwrGood (120ms) after PORT_POWER: maxServiceStep=%s", maxStep)
	}
}

func TestMultiHostHubRecoveryRetriesFailedPortPower(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	for {
		if _, ok := host.NextEvent(); !ok {
			break
		}
	}

	// Trigger hub overcurrent to detach child.
	sim.mu.Lock()
	hub.hubStatus = (1 << 1) | (1 << 17)
	sim.mu.Unlock()
	for range 25 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceDetached {
			break
		}
	}

	// Fail the first recovery PORT_POWER transiently; the hub must schedule a
	// bounded repower retry instead of dropping the downstream child.
	sim.mu.Lock()
	hub.failPortPowerCount = 1
	hub.hubStatus = 1 << 17 // C_HUB_OVER_CURRENT set, HUB_OVER_CURRENT cleared
	sim.mu.Unlock()

	var reattached bool
	for range 40 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			reattached = true
			break
		}
	}
	if !reattached {
		t.Fatal("downstream gamepad was not recovered after transient PORT_POWER failure")
	}
	if host.hubs[0].repowerRetries != 0 {
		t.Fatalf("expected repowerRetries cleared after success, got %d", host.hubs[0].repowerRetries)
	}
}

func TestMultiHostServiceStopsArmingAfterControllerFault(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	bt := newSimBTDongle()
	sim.attachRoot(bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	hciIf, _ := ev.Device.Config.FindInterface(0xe0, 0x01, 0x01)
	ep1, _ := hciIf.FindEndpoint(usb.TransferInterrupt, true)
	ep2, _ := hciIf.FindEndpoint(usb.TransferBulk, true)

	p1, err := host.OpenPipe(ev.Device.Address, ep1)
	if err != nil {
		t.Fatalf("OpenPipe(ch1): %v", err)
	}
	p2, err := host.OpenPipe(ev.Device.Address, ep2)
	if err != nil {
		t.Fatalf("OpenPipe(ch2): %v", err)
	}
	mp1, mp2 := p1.(*multiPipe), p2.(*multiPipe)

	// Make ch1 appear armed with a fatal STALL while wedged so stepChannel(ch1)
	// fails haltChannel and latches h.fault. ch2 is unarmed and due; Service()
	// MUST return h.fault immediately and NEVER arm ch2.
	sim.mu.Lock()
	sim.wedgeSet = true
	sim.wedgeCh = mp1.ch
	sim.regs[chReg(mp1.ch, hcchar)] = channelEnable
	sim.regs[chReg(mp1.ch, hcint)] = 1 << 3 // STALL
	sim.regs[chReg(mp2.ch, hcchar)] = 0
	sim.mu.Unlock()
	host.slots[mp1.ch].armed = true
	host.slots[mp2.ch].armed = false
	host.slots[mp2.ch].nextDue = sim.Now().Add(-time.Millisecond)

	if err := host.Service(); err == nil {
		t.Fatal("Service succeeded despite wedged halt controller fault on ch1")
	}
	if host.slots[mp2.ch].armed {
		t.Fatal("Service armed ch2 after stepChannel(ch1) latched a controller fault")
	}
	sim.mu.Lock()
	ch2HCCHAR := sim.regs[chReg(mp2.ch, hcchar)]
	sim.mu.Unlock()
	if ch2HCCHAR&channelEnable != 0 {
		t.Fatalf("ch2 hardware channel was enabled after controller fault: hcchar=%#x", ch2HCCHAR)
	}
}

func TestMultiHostPausedRejectsPipeCloseAndOpen(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	epIn, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
	epOut, _ := iface.FindEndpoint(usb.TransferInterrupt, false)

	pipe, err := host.OpenPipe(ev.Device.Address, epIn)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	if err := host.PausePolling(context.Background()); err != nil {
		t.Fatalf("PausePolling: %v", err)
	}
	// While paused, raw Close and OpenPipe MUST fail without touching MMIO or
	// freeing the slot.
	if err := pipe.Close(); err == nil {
		t.Fatal("pipe.Close succeeded while MultiHost polling was paused")
	}
	if !host.slots[mp.ch].allocated {
		t.Fatal("pipe.Close freed channel slot while MultiHost was paused")
	}
	if _, err := host.OpenPipe(ev.Device.Address, epOut); err == nil {
		t.Fatal("OpenPipe succeeded while MultiHost polling was paused")
	}

	// After ResumePolling, closing the pipe succeeds normally.
	if err := host.ResumePolling(context.Background()); err != nil {
		t.Fatalf("ResumePolling: %v", err)
	}
	if err := pipe.Close(); err != nil {
		t.Fatalf("pipe.Close after resume: %v", err)
	}
}

func TestMultiHostRetriesInitialHubPortGetStatusFailure(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	hub.failPortStatusCount = 1 // Fail initial GET_PORT_STATUS on port 1 transiently
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	if _, ok := host.NextEvent(); ok {
		t.Fatal("unexpected attach event before transient GET_PORT_STATUS retry")
	}
	var attached bool
	for range 25 {
		sim.advance(25 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if ev, ok := host.NextEvent(); ok && ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			attached = true
			break
		}
	}
	if !attached {
		t.Fatal("initially connected hub child was not retried after transient GET_PORT_STATUS failure")
	}
}

func TestMultiHostInterruptOUTPreservesInterval(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	epOut, _ := iface.FindEndpoint(usb.TransferInterrupt, false)
	outPipe, err := host.OpenPipe(ev.Device.Address, epOut)
	if err != nil {
		t.Fatalf("OpenPipe(OUT): %v", err)
	}
	mp := outPipe.(*multiPipe)

	// Complete first Interrupt-OUT write.
	if err := outPipe.Write([]byte{0x02, 0x01, 0x02, 0x03}); err != nil {
		t.Fatalf("Write #1: %v", err)
	}
	for range 3 {
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		if done, err := outPipe.WriteDone(); err != nil {
			t.Fatal(err)
		} else if done {
			break
		}
	}

	// Immediately submit a second Interrupt-OUT write; it must NOT arm before
	// epOut.Interval (4 ms for FS gamepad) has elapsed!
	if err := outPipe.Write([]byte{0x02, 0x04, 0x05, 0x06}); err != nil {
		t.Fatalf("Write #2: %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatal(err)
	}
	if host.slots[mp.ch].armed || host.slots[mp.ch].outDone {
		t.Fatalf("Interrupt-OUT armed immediately without honoring bInterval: armed=%v outDone=%v", host.slots[mp.ch].armed, host.slots[mp.ch].outDone)
	}

	// Advance past bInterval and verify Write #2 completes.
	sim.advance(host.slots[mp.ch].effectiveInterval() + time.Millisecond)
	var done2 bool
	for range 3 {
		if err := host.Service(); err != nil {
			t.Fatal(err)
		}
		var err error
		done2, err = outPipe.WriteDone()
		if err != nil {
			t.Fatal(err)
		}
		if done2 {
			break
		}
	}
	if !done2 {
		t.Fatal("Interrupt-OUT Write #2 did not complete after bInterval elapsed")
	}
}

func TestMultiHostHSBulkOUTAndControlOUTHandleNYETWithPing(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	bt := newSimBTDongle() // High-Speed USB 2.0 BT dongle
	sim.attachRoot(bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected BT attach event, got %+v ok=%v", ev, ok)
	}
	hciIf, _ := ev.Device.Config.FindInterface(0xe0, 0x01, 0x01)
	epAclOut, _ := hciIf.FindEndpoint(usb.TransferBulk, false)
	outPipe, err := host.OpenPipe(ev.Device.Address, epAclOut)
	if err != nil {
		t.Fatalf("OpenPipe(ACL OUT): %v", err)
	}
	mp := outPipe.(*multiPipe)

	// 1. Bulk-OUT packet #1 receives HS NYET (accepted, triggers doPing=true).
	sim.mu.Lock()
	sim.nyetBulkOutCount = 1
	sim.nakPingCount = 1 // First PING returns NAK, second PING returns ACK
	sim.mu.Unlock()

	pkt1 := []byte{0x01, 0x02, 0x03, 0x04}
	if err := outPipe.Write(pkt1); err != nil {
		t.Fatalf("Write #1: %v", err)
	}
	var done1 bool
	for range 5 {
		if err := host.Service(); err != nil {
			t.Fatalf("Service #1: %v", err)
		}
		done1, err = outPipe.WriteDone()
		if err != nil {
			t.Fatalf("WriteDone #1 (NYET should not fault HS Bulk-OUT): %v", err)
		}
		if done1 {
			break
		}
	}
	if !done1 || !host.slots[mp.ch].doPing {
		t.Fatalf("expected Write #1 done with doPing=true: done=%v doPing=%v", done1, host.slots[mp.ch].doPing)
	}

	// 2. Bulk-OUT packet #2 must PING first (NAK -> retry -> ACK), then send DATA.
	pkt2 := []byte{0x05, 0x06, 0x07, 0x08}
	if err := outPipe.Write(pkt2); err != nil {
		t.Fatalf("Write #2: %v", err)
	}
	var done2 bool
	for range 12 {
		sim.advance(200 * time.Microsecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service #2: %v", err)
		}
		done2, err = outPipe.WriteDone()
		if err != nil {
			t.Fatalf("WriteDone #2: %v", err)
		}
		if done2 {
			break
		}
	}
	if !done2 || host.slots[mp.ch].doPing {
		t.Fatalf("expected Write #2 done with doPing cleared: done=%v doPing=%v", done2, host.slots[mp.ch].doPing)
	}
	sim.mu.Lock()
	pingsAfterBulk := sim.pingCount
	sim.mu.Unlock()
	if pingsAfterBulk < 2 {
		t.Fatalf("expected >=2 PING tokens (NAK + ACK), got %d", pingsAfterBulk)
	}
	if len(bt.outLog[2]) != 2 || !bytes.Equal(bt.outLog[2][0], pkt1) || !bytes.Equal(bt.outLog[2][1], pkt2) {
		t.Fatalf("unexpected Bulk-OUT log: %x", bt.outLog[2])
	}

	// 3. Multi-packet HS Control-OUT where chunk 1 returns NYET must PING before chunk 2.
	ctrlPayload := make([]byte, 128)
	for i := range ctrlPayload {
		ctrlPayload[i] = byte(i)
	}
	sim.mu.Lock()
	sim.nyetCtrlOutCount = 1
	sim.mu.Unlock()
	n, err := host.ControlTransfer(ev.Device.Address, 0x20, 0x00, 0, 0, ctrlPayload)
	if err != nil || n != len(ctrlPayload) {
		t.Fatalf("HS Control-OUT with NYET failed: n=%d err=%v", n, err)
	}
	sim.mu.Lock()
	pingsAfterCtrl := sim.pingCount
	sim.mu.Unlock()
	if pingsAfterCtrl <= pingsAfterBulk {
		t.Fatalf("expected CH0 to issue PING after HS Control-OUT NYET: before=%d after=%d", pingsAfterBulk, pingsAfterCtrl)
	}
}

func TestMultiHostPausePreservesCSPLITNYET(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Arm SSPLIT -> advance to CSPLIT which hits NYET while CHENA is still set
	// so PausePolling Step 2 observes the CSPLIT NYET during haltChannelCapture!
	pkt := []byte{0x01, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x42}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.frame = 7
	sim.freezeFrame = true
	sim.nyetCSplitCount = 1
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT): %v", err)
	}
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm CSPLIT -> NYET): %v", err)
	}
	// Keep CHENA=1 with HCINT=NYET so Step 1 leaves it halting and Step 2's
	// haltChannelCapture observes the concurrent CSPLIT NYET!
	sim.mu.Lock()
	sim.regs[chReg(mp.ch, hcchar)] |= channelEnable
	sim.freezeFrame = false
	sim.mu.Unlock()

	if err := host.PausePolling(context.Background()); err != nil {
		t.Fatalf("PausePolling: %v", err)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil {
		t.Fatalf("PollInto after CSPLIT NYET pause: %v", err)
	}
	if n != len(pkt) || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("PausePolling dropped CSPLIT after concurrent NYET: got %x want %x", buf[:n], pkt)
	}
}

func TestMultiHostOpenPipeChecksPIOBeforeHAINTMSK(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, _ := host.NextEvent()
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	epIn, _ := iface.FindEndpoint(usb.TransferInterrupt, true)

	ctrl, _ := newMockGIC(t)
	if err := host.EnableIRQ(ctrl, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ: %v", err)
	}
	defer host.DisableIRQ()

	// Inject foreign DMA before OpenPipe; OpenPipe must fail without writing HAINTMSK.
	sim.mu.Lock()
	haintBefore := sim.regs[haintmsk]
	sim.regs[gahb] |= 1 << 5
	sim.mu.Unlock()

	if _, err := host.OpenPipe(ev.Device.Address, epIn); err == nil {
		t.Fatal("OpenPipe succeeded despite foreign DMA enabled")
	}
	sim.mu.Lock()
	haintAfter := sim.regs[haintmsk]
	sim.mu.Unlock()
	if haintAfter != haintBefore {
		t.Fatalf("OpenPipe wrote HAINTMSK after foreign DMA: before=%#x after=%#x", haintBefore, haintAfter)
	}
}

func TestMultiHostPipeRejectsOperationsAfterControllerFault(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, _ := host.NextEvent()
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	epIn, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
	epOut, _ := iface.FindEndpoint(usb.TransferInterrupt, false)

	inPipe, err := host.OpenPipe(ev.Device.Address, epIn)
	if err != nil {
		t.Fatalf("OpenPipe(IN): %v", err)
	}
	outPipe, err := host.OpenPipe(ev.Device.Address, epOut)
	if err != nil {
		t.Fatalf("OpenPipe(OUT): %v", err)
	}

	// Trigger a controller-level foreign DMA fault via Service().
	sim.mu.Lock()
	sim.regs[gahb] |= 1 << 5
	sim.mu.Unlock()
	if err := host.Service(); err == nil {
		t.Fatal("Service did not report foreign DMA fault")
	}

	var buf [64]byte
	if _, err := inPipe.PollInto(buf[:]); err == nil {
		t.Fatal("inPipe.PollInto succeeded after controller retirement")
	}
	if err := outPipe.Write([]byte{0x02, 0x01}); err == nil {
		t.Fatal("outPipe.Write succeeded after controller retirement")
	}
	if _, err := outPipe.WriteDone(); err == nil {
		t.Fatal("outPipe.WriteDone succeeded after controller retirement")
	}
}

func TestMultiHostOpenPipeAndWriteWakeIRQMode(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	epIn, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
	epOut, _ := iface.FindEndpoint(usb.TransferInterrupt, false)

	ctrl, _ := newMockGIC(t)
	if err := host.EnableIRQ(ctrl, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ: %v", err)
	}
	defer host.DisableIRQ()

	// Run Service before any pipes are opened: GINTMSK should NOT have gintSOF set.
	if err := host.Service(); err != nil {
		t.Fatalf("Service (no pipes): %v", err)
	}
	sim.mu.Lock()
	maskBefore := sim.regs[gintmask]
	sim.mu.Unlock()
	if maskBefore&gintSOF != 0 {
		t.Fatalf("expected gintSOF clear before pipes opened, got gintmask=%#x", maskBefore)
	}
	drainReady := func() {
		for {
			select {
			case <-host.Ready():
			default:
				return
			}
		}
	}
	drainReady()

	// Opening an IN pipe in IRQ mode after Service() must arm SOF / HAINTMSK and
	// immediately signal Ready() so the IRQ loop wakes up to arm it.
	inPipe, err := host.OpenPipe(ev.Device.Address, epIn)
	if err != nil {
		t.Fatalf("OpenPipe(IN): %v", err)
	}
	defer inPipe.Close()

	sim.mu.Lock()
	maskAfter := sim.regs[gintmask]
	haintAfter := sim.regs[haintmsk]
	sim.mu.Unlock()
	if maskAfter&gintSOF == 0 || haintAfter == 0 {
		t.Fatalf("OpenPipe in IRQ mode did not re-evaluate IRQ masks: gintmask=%#x haintmsk=%#x", maskAfter, haintAfter)
	}
	select {
	case <-host.Ready():
	default:
		t.Fatal("OpenPipe(IN) in IRQ mode did not signal Ready() wakeup")
	}

	// Open an OUT pipe, run Service(), drain Ready(), and verify Write() wakes Ready().
	outPipe, err := host.OpenPipe(ev.Device.Address, epOut)
	if err != nil {
		t.Fatalf("OpenPipe(OUT): %v", err)
	}
	defer outPipe.Close()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (after opening OUT pipe): %v", err)
	}
	drainReady()

	if err := outPipe.Write([]byte{0x02, 0x01, 0x02, 0x03}); err != nil {
		t.Fatalf("outPipe.Write: %v", err)
	}
	select {
	case <-host.Ready():
	default:
		t.Fatal("Write() on unarmed OUT pipe in IRQ mode did not signal Ready() wakeup")
	}
}

func TestMultiHostDisableIRQSkipsMMIOOnDescDMA(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ctrl, _ := newMockGIC(t)
	if err := host.EnableIRQ(ctrl, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ: %v", err)
	}

	// Simulate another owner enabling HCFG.DESCDMA (bit 23) while keeping GAHBCFG.DMAEN=0;
	// DisableIRQ MUST unregister from GIC without writing GINTMSK/HAINTMSK/GAHBCFG.
	sim.mu.Lock()
	sim.regs[hcfg] |= 1 << 23
	sim.regs[gintmask] = 0x12345678
	sim.regs[haintmsk] = 0x000000ff
	sim.regs[gahb] = gahbGlobalIRQ
	sim.mu.Unlock()

	host.DisableIRQ()

	sim.mu.Lock()
	gotMask := sim.regs[gintmask]
	gotHaint := sim.regs[haintmsk]
	gotAHB := sim.regs[gahb]
	sim.mu.Unlock()
	if gotMask != 0x12345678 || gotHaint != 0x000000ff || gotAHB != gahbGlobalIRQ {
		t.Fatalf("DisableIRQ performed MMIO despite HCFG.DESCDMA active: gintmask=%#x haintmsk=%#x gahb=%#x", gotMask, gotHaint, gotAHB)
	}
}

func TestMultiHostDisableIRQRefusesDescriptorDMAMMIO(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ctrl, _ := newMockGIC(t)
	if err := host.EnableIRQ(ctrl, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ: %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service: %v", err)
	}

	sim.mu.Lock()
	gintBefore := sim.regs[gintmask]
	haintBefore := sim.regs[haintmsk]
	gahbBefore := sim.regs[gahb]
	// External owner enables HCFG.DESCDMA (bit 23) before DisableIRQ runs.
	sim.regs[hcfg] |= 1 << 23
	sim.mu.Unlock()

	host.DisableIRQ()

	if host.Ready() != nil {
		t.Fatal("DisableIRQ did not unregister GIC IRQ handler when HCFG.DESCDMA was set")
	}
	sim.mu.Lock()
	gintAfter := sim.regs[gintmask]
	haintAfter := sim.regs[haintmsk]
	gahbAfter := sim.regs[gahb]
	sim.mu.Unlock()
	if gintAfter != gintBefore || haintAfter != haintBefore || gahbAfter != gahbBefore {
		t.Fatalf("DisableIRQ touched DWC2 registers with HCFG.DESCDMA active: gintmask %#x->%#x haintmsk %#x->%#x gahb %#x->%#x",
			gintBefore, gintAfter, haintBefore, haintAfter, gahbBefore, gahbAfter)
	}

	// OpenMulti must also reject a controller where HCFG.DESCDMA is already set at init.
	sim2 := newMultiChannelSim(1024, 16)
	sim2.regs[hcfg] = 1 << 23
	if _, err := OpenMulti(sim2, Config{PHYClockHz: 60000000}); err == nil {
		t.Fatal("OpenMulti succeeded despite HCFG.DESCDMA already active at init")
	}
}

func TestMultiHostPauseFailsWhenIRQSuspendLosesOwnership(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ctrl, _ := newMockGIC(t)
	allowed := true
	if err := host.EnableIRQGuarded(ctrl, testUSBIRQ, func() bool { return allowed }); err != nil {
		t.Fatalf("EnableIRQGuarded: %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service: %v", err)
	}

	// Simulate lease guard revoking ownership after PausePolling's pioCheck passes
	// (while GAHB/GINTMSK still look intact so pioCheck itself returns nil).
	allowed = false
	sim.mu.Lock()
	gintBefore := sim.regs[gintmask]
	haintBefore := sim.regs[haintmsk]
	gahbBefore := sim.regs[gahb]
	sim.mu.Unlock()

	if err := host.PausePolling(context.Background()); err == nil {
		t.Fatal("PausePolling succeeded when suspendIRQ lost lease ownership")
	}
	if host.paused {
		t.Fatal("PausePolling left host.paused=true after suspendIRQ ownership loss")
	}
	if host.fault == nil {
		t.Fatal("PausePolling did not latch host.fault on suspendIRQ ownership loss")
	}
	if host.Ready() != nil {
		t.Fatal("PausePolling did not unregister GIC handler on suspendIRQ ownership loss")
	}
	sim.mu.Lock()
	gintAfter := sim.regs[gintmask]
	haintAfter := sim.regs[haintmsk]
	gahbAfter := sim.regs[gahb]
	sim.mu.Unlock()
	if gintAfter != gintBefore || haintAfter != haintBefore || gahbAfter != gahbBefore {
		t.Fatalf("PausePolling touched DWC2 IRQ registers after guard became inactive: gintmask %#x->%#x haintmsk %#x->%#x gahb %#x->%#x",
			gintBefore, gintAfter, haintBefore, haintAfter, gahbBefore, gahbAfter)
	}

	// Also verify suspendIRQ directly refuses HCFG.DESCDMA without DWC2 MMIO.
	sim2 := newMultiChannelSim(1024, 16)
	sim2.attachRoot(newSimGamepad())
	host2, err := OpenMulti(sim2, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti #2: %v", err)
	}
	ctrl2, _ := newMockGIC(t)
	if err := host2.EnableIRQ(ctrl2, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ #2: %v", err)
	}
	if err := host2.Service(); err != nil {
		t.Fatalf("Service #2: %v", err)
	}
	sim2.mu.Lock()
	g2Before := sim2.regs[gintmask]
	h2Before := sim2.regs[haintmsk]
	a2Before := sim2.regs[gahb]
	sim2.regs[hcfg] |= 1 << 23
	sim2.mu.Unlock()
	if err := host2.suspendIRQ(); err == nil {
		t.Fatal("suspendIRQ succeeded despite HCFG.DESCDMA active")
	}
	sim2.mu.Lock()
	g2After := sim2.regs[gintmask]
	h2After := sim2.regs[haintmsk]
	a2After := sim2.regs[gahb]
	sim2.mu.Unlock()
	if g2After != g2Before || h2After != h2Before || a2After != a2Before {
		t.Fatalf("suspendIRQ wrote DWC2 registers with HCFG.DESCDMA active: gintmask %#x->%#x haintmsk %#x->%#x gahb %#x->%#x",
			g2Before, g2After, h2Before, h2After, a2Before, a2After)
	}
}

func TestMultiHostEnableIRQWakesPreOpenedPipes(t *testing.T) {
	// 1. Idle controller with no open pipes and no pending interrupts must NOT
	// enable gintSOF or spuriously signal Ready().
	idleSim := newMultiChannelSim(1024, 16)
	idleHost, err := OpenMulti(idleSim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti(idle): %v", err)
	}
	idleCtrl, _ := newMockGIC(t)
	if err := idleHost.EnableIRQ(idleCtrl, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ(idle): %v", err)
	}
	idleSim.mu.Lock()
	idleMask := idleSim.regs[gintmask]
	idleSim.mu.Unlock()
	if idleMask&gintSOF != 0 {
		t.Fatalf("idle EnableIRQ unexpectedly armed gintSOF: gintmask=%#x", idleMask)
	}
	select {
	case <-idleHost.Ready():
		t.Fatal("idle EnableIRQ spuriously signaled Ready()")
	default:
	}
	idleHost.DisableIRQ()

	// 2. Opening an Interrupt-IN pipe BEFORE calling EnableIRQ must enable gintSOF
	// AND signal Ready() immediately so callers arm the pre-opened pipe without stalling.
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
	}
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	epIn, _ := iface.FindEndpoint(usb.TransferInterrupt, true)

	inPipe, err := host.OpenPipe(ev.Device.Address, epIn)
	if err != nil {
		t.Fatalf("OpenPipe(IN): %v", err)
	}
	defer inPipe.Close()

	ctrl, _ := newMockGIC(t)
	if err := host.EnableIRQ(ctrl, testUSBIRQ); err != nil {
		t.Fatalf("EnableIRQ: %v", err)
	}
	defer host.DisableIRQ()

	sim.mu.Lock()
	mask := sim.regs[gintmask]
	haint := sim.regs[haintmsk]
	sim.mu.Unlock()
	if mask&gintSOF == 0 || haint == 0 {
		t.Fatalf("EnableIRQ with pre-opened pipe did not arm gintSOF/HAINTMSK: gintmask=%#x haintmsk=%#x", mask, haint)
	}
	select {
	case <-host.Ready():
	default:
		t.Fatal("EnableIRQ with pre-opened IN pipe did not signal Ready() wakeup")
	}

	pkt := []byte{0x01, 0xca, 0xfe, 0xba, 0xbe, 0x11, 0x22, 0x33}
	sim.mu.Lock()
	pad.inQueues[epIn.Number()] = append(pad.inQueues[epIn.Number()], pkt)
	sim.mu.Unlock()
	var buf [64]byte
	var gotN int
	for range 4 {
		if err := host.Service(); err != nil {
			t.Fatalf("Service: %v", err)
		}
		gotN, err = inPipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("PollInto: %v", err)
		}
		if gotN > 0 {
			break
		}
	}
	if gotN != len(pkt) || !bytes.Equal(buf[:gotN], pkt) {
		t.Fatalf("pre-opened pipe packet mismatch: got %x want %x", buf[:gotN], pkt)
	}
}

type panicOnMMIORegs struct {
	Registers
	t *testing.T
}

func (p panicOnMMIORegs) Read32(reg uint32) uint32 {
	p.t.Fatalf("unexpected Read32(%#x) while IRQ ownership guard inactive", reg)
	return 0
}

func (p panicOnMMIORegs) Write32(reg, val uint32) {
	p.t.Fatalf("unexpected Write32(%#x, %#x) while IRQ ownership guard inactive", reg, val)
}

func TestMultiHostEnableIRQGuardedChecksGuardBeforeMMIO(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	host.io = panicOnMMIORegs{Registers: sim, t: t}
	ctrl, _ := newMockGIC(t)
	if err := host.EnableIRQGuarded(ctrl, testUSBIRQ, func() bool { return false }); err == nil {
		t.Fatal("EnableIRQGuarded succeeded despite inactive ownership guard")
	}
}

// lateINInjectRegs wraps multiChannelSim and injects an IN packet + HCINT.XFERCOMPL
// right when stepChannel reads HCINT[targetCh] (after top-of-Service/PausePolling
// RX draining and gintRXFLVL==0 checks).
type lateINInjectRegs struct {
	sim            *multiChannelSim
	targetCh       int
	pid            uint32
	payload        []byte
	prependMarkers int
	armed          bool
	injected       bool
}

func (r *lateINInjectRegs) Read32(reg uint32) uint32 {
	if r.armed && !r.injected && reg == chReg(r.targetCh, hcint) {
		r.injected = true
		r.sim.mu.Lock()
		for i := 0; i < r.prependMarkers; i++ {
			r.sim.rx = append(r.sim.rx, 7<<17|uint32(r.targetCh))
		}
		r.sim.enqueueRX(r.targetCh, r.pid, r.payload)
		r.sim.regs[chReg(r.targetCh, hcchar)] &^= channelEnable
		r.sim.regs[chReg(r.targetCh, hcint)] |= 1 | 1<<1 // XFERCOMPL | CHHLTD
		r.sim.regs[haint] |= 1 << uint(r.targetCh)
		r.sim.mu.Unlock()
	}
	return r.sim.Read32(reg)
}

func (r *lateINInjectRegs) Write32(reg, val uint32) { r.sim.Write32(reg, val) }
func (r *lateINInjectRegs) Now() time.Time          { return r.sim.Now() }

func TestMultiHostServiceHandlesLateINBeforeStepChannel(t *testing.T) {
	cases := []struct {
		name           string
		prependMarkers int
		expectDeferred bool
	}{
		{name: "LateINDrainedInStepChannel", prependMarkers: 0, expectDeferred: false},
		{name: "LateINBehind260MarkersDefersRetirement", prependMarkers: 260, expectDeferred: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sim := newMultiChannelSim(1024, 16)
			pad := newSimGamepad()
			sim.attachRoot(pad)

			host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
			if err != nil {
				t.Fatalf("OpenMulti: %v", err)
			}
			ev, ok := host.NextEvent()
			if !ok || ev.Kind != usb.DeviceAttached {
				t.Fatalf("expected attach event, got %+v ok=%v", ev, ok)
			}
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
			pipe, err := host.OpenPipe(ev.Device.Address, ep)
			if err != nil {
				t.Fatalf("OpenPipe: %v", err)
			}
			mp := pipe.(*multiPipe)

			// Arm the IN channel with no packet yet; simulate an in-flight transfer
			// (CHENA=1, HCINT=0) so top-of-Service sees RX FIFO empty (gintRXFLVL==0).
			if err := host.Service(); err != nil {
				t.Fatalf("Service (arm): %v", err)
			}
			sim.mu.Lock()
			sim.regs[chReg(mp.ch, hcchar)] |= channelEnable
			sim.regs[chReg(mp.ch, hcint)] = 0
			sim.mu.Unlock()

			pkt1 := []byte{0x01, 0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70}
			wrapper := &lateINInjectRegs{
				sim:            sim,
				targetCh:       mp.ch,
				pid:            0, // DATA0
				payload:        pkt1,
				prependMarkers: tc.prependMarkers,
				armed:          true,
			}
			host.io = wrapper

			if err := host.Service(); err != nil {
				t.Fatalf("Service (late IN): %v", err)
			}
			if !wrapper.injected {
				t.Fatal("late IN injection did not trigger inside stepChannel")
			}
			if host.slots[mp.ch].fault != nil {
				t.Fatalf("unexpected channel fault after late IN: %v", host.slots[mp.ch].fault)
			}

			if tc.expectDeferred {
				// 260 markers exceed stepChannel's 256-entry drain bound, so stepChannel
				// must keep s.armed=true, toggle unflipped, and HCINT.XFERCOMPL intact.
				if !host.slots[mp.ch].armed || host.slots[mp.ch].toggle != 0 {
					t.Fatalf("stepChannel retired IN XFERCOMPL before RX payload consumed: armed=%v toggle=%d",
						host.slots[mp.ch].armed, host.slots[mp.ch].toggle)
				}
				sim.mu.Lock()
				hcintVal := sim.regs[chReg(mp.ch, hcint)]
				sim.mu.Unlock()
				if hcintVal&1 == 0 {
					t.Fatalf("expected HCINT.XFERCOMPL kept intact while deferred, got %#x", hcintVal)
				}
				// Next Service() drains remaining markers + payload and delivers pkt1.
				if err := host.Service(); err != nil {
					t.Fatalf("Service (complete deferred): %v", err)
				}
			}

			var buf [64]byte
			n, err := pipe.PollInto(buf[:])
			if err != nil {
				t.Fatalf("PollInto(pkt1): %v", err)
			}
			if n != len(pkt1) || !bytes.Equal(buf[:n], pkt1) {
				t.Fatalf("pkt1 mismatch: got %x want %x", buf[:n], pkt1)
			}
			if got := host.slots[mp.ch].toggle; got != 2 {
				t.Fatalf("expected DATA1 toggle after pkt1, got %d", got)
			}

			// Verify next packet on DATA1 succeeds with no invalid-RX fault.
			host.io = sim
			pkt2 := []byte{0x02, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x01}
			sim.mu.Lock()
			pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt2)
			sim.mu.Unlock()
			var gotN int
			for range 6 {
				sim.advance(5 * time.Millisecond)
				if err := host.Service(); err != nil {
					t.Fatalf("Service (pkt2): %v", err)
				}
				gotN, err = pipe.PollInto(buf[:])
				if err != nil {
					t.Fatalf("PollInto(pkt2): %v", err)
				}
				if gotN > 0 {
					break
				}
			}
			if gotN != len(pkt2) || !bytes.Equal(buf[:gotN], pkt2) {
				t.Fatalf("pkt2 mismatch: got %x want %x", buf[:gotN], pkt2)
			}
		})
	}
}

func TestMultiHostPausePollingDefersStepChannelWhileRXFLVLAsserted(t *testing.T) {
	t.Run("MoreThan64MarkersInStep1", func(t *testing.T) {
		sim := newMultiChannelSim(1024, 16)
		pad := newSimGamepad()
		sim.attachRoot(pad)

		host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
		if err != nil {
			t.Fatalf("OpenMulti: %v", err)
		}
		ev, _ := host.NextEvent()
		iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
		ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
		pipe, err := host.OpenPipe(ev.Device.Address, ep)
		if err != nil {
			t.Fatalf("OpenPipe: %v", err)
		}
		mp := pipe.(*multiPipe)

		pkt1 := []byte{0x01, 0xde, 0xad, 0xbe, 0xef, 0x11, 0x22, 0x33}
		sim.mu.Lock()
		pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt1)
		sim.mu.Unlock()
		if err := host.Service(); err != nil {
			t.Fatalf("Service (arm): %v", err)
		}

		// Prepend 70 status markers ahead of pkt1 so PausePolling step 1's 64-entry
		// drain leaves gintRXFLVL asserted.
		sim.mu.Lock()
		markers := make([]uint32, 70)
		for i := range markers {
			markers[i] = 7<<17 | uint32(mp.ch)
		}
		sim.rx = append(markers, sim.rx[sim.rxHead:]...)
		sim.rxHead = 0
		sim.mu.Unlock()

		if err := host.PausePolling(context.Background()); err != nil {
			t.Fatalf("PausePolling: %v", err)
		}
		if host.slots[mp.ch].fault != nil {
			t.Fatalf("PausePolling faulted channel: %v", host.slots[mp.ch].fault)
		}
		var buf [64]byte
		n, err := pipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("PollInto after pause: %v", err)
		}
		if n != len(pkt1) || !bytes.Equal(buf[:n], pkt1) {
			t.Fatalf("pkt1 lost across PausePolling: got %x want %x", buf[:n], pkt1)
		}
		if got := host.slots[mp.ch].toggle; got != 2 {
			t.Fatalf("expected DATA1 toggle after pause, got %d", got)
		}
	})

	t.Run("LateINBeforeStep1StepChannel", func(t *testing.T) {
		sim := newMultiChannelSim(1024, 16)
		pad := newSimGamepad()
		sim.attachRoot(pad)

		host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
		if err != nil {
			t.Fatalf("OpenMulti: %v", err)
		}
		ev, _ := host.NextEvent()
		iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
		ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
		pipe, err := host.OpenPipe(ev.Device.Address, ep)
		if err != nil {
			t.Fatalf("OpenPipe: %v", err)
		}
		mp := pipe.(*multiPipe)

		if err := host.Service(); err != nil {
			t.Fatalf("Service (arm): %v", err)
		}
		sim.mu.Lock()
		sim.regs[chReg(mp.ch, hcchar)] |= channelEnable
		sim.regs[chReg(mp.ch, hcint)] = 0
		sim.mu.Unlock()

		pkt1 := []byte{0x01, 0xca, 0xfe, 0xba, 0xbe, 0x44, 0x55, 0x66}
		wrapper := &lateINInjectRegs{
			sim:      sim,
			targetCh: mp.ch,
			pid:      0,
			payload:  pkt1,
			armed:    true,
		}
		host.io = wrapper

		if err := host.PausePolling(context.Background()); err != nil {
			t.Fatalf("PausePolling: %v", err)
		}
		if !wrapper.injected {
			t.Fatal("late IN injection did not trigger during PausePolling step 1")
		}
		if host.slots[mp.ch].fault != nil {
			t.Fatalf("PausePolling faulted channel: %v", host.slots[mp.ch].fault)
		}
		var buf [64]byte
		n, err := pipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("PollInto after pause: %v", err)
		}
		if n != len(pkt1) || !bytes.Equal(buf[:n], pkt1) {
			t.Fatalf("pkt1 lost across PausePolling: got %x want %x", buf[:n], pkt1)
		}
		if got := host.slots[mp.ch].toggle; got != 2 {
			t.Fatalf("expected DATA1 toggle after pause, got %d", got)
		}
	})
}

func TestMultiHostHSBulkOUTDataACKDoesNotHaltOrRetransmit(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	bt := newSimBTDongle()
	sim.attachRoot(bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected BT attach event, got %+v ok=%v", ev, ok)
	}
	hciIf, _ := ev.Device.Config.FindInterface(0xe0, 0x01, 0x01)
	epAclOut, _ := hciIf.FindEndpoint(usb.TransferBulk, false)
	outPipe, err := host.OpenPipe(ev.Device.Address, epAclOut)
	if err != nil {
		t.Fatalf("OpenPipe(ACL OUT): %v", err)
	}
	mp := outPipe.(*multiPipe)

	pkt := []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}
	if err := outPipe.Write(pkt); err != nil {
		t.Fatalf("Write: %v", err)
	}

	// Arm the HS Bulk-OUT DATA transfer (not PING).
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm): %v", err)
	}
	if !host.slots[mp.ch].armed || host.slots[mp.ch].pinging {
		t.Fatalf("expected armed non-PING HS Bulk-OUT: armed=%v pinging=%v",
			host.slots[mp.ch].armed, host.slots[mp.ch].pinging)
	}

	// Simulate hardware asserting HCINT.ACK (bit 5) while CHENA is still set and
	// before XFERCOMPL (bit 0) latches.
	sim.mu.Lock()
	sim.regs[chReg(mp.ch, hcchar)] |= channelEnable
	sim.regs[chReg(mp.ch, hcint)] = 1 << 5 // ACK only, no XFERCOMPL
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (HS Bulk-OUT DATA ACK): %v", err)
	}
	if !host.slots[mp.ch].armed || host.slots[mp.ch].halting {
		t.Fatalf("HS Bulk-OUT DATA ACK halted or retired channel prematurely: armed=%v halting=%v",
			host.slots[mp.ch].armed, host.slots[mp.ch].halting)
	}
	if host.slots[mp.ch].ack {
		t.Fatal("HS Bulk-OUT DATA ACK set s.ack on non-PING transfer")
	}
	sim.mu.Lock()
	ackInt := sim.regs[chReg(mp.ch, hcint)]
	hccharVal := sim.regs[chReg(mp.ch, hcchar)]
	txCountBefore := len(bt.outLog[epAclOut.Number()])
	sim.mu.Unlock()
	if ackInt&(1<<5) != 0 {
		t.Fatalf("HCINT.ACK was not W1C cleared on non-PING HS Bulk-OUT: hcint=%#x", ackInt)
	}
	if hccharVal&channelDisable != 0 {
		t.Fatalf("channelDisable written on HS Bulk-OUT DATA ACK: hcchar=%#x", hccharVal)
	}
	done, err := outPipe.WriteDone()
	if err != nil || done {
		t.Fatalf("WriteDone before XFERCOMPL: done=%v err=%v", done, err)
	}
	if txCountBefore != 1 {
		t.Fatalf("unexpected TX count before XFERCOMPL: got %d want 1", txCountBefore)
	}

	// Now hardware finishes with XFERCOMPL | CHHLTD and CHENA=0.
	sim.mu.Lock()
	sim.regs[chReg(mp.ch, hcchar)] &^= channelEnable
	sim.regs[chReg(mp.ch, hcint)] = 1 | 1<<1 // XFERCOMPL | CHHLTD
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (XFERCOMPL): %v", err)
	}
	done, err = outPipe.WriteDone()
	if err != nil || !done {
		t.Fatalf("WriteDone after XFERCOMPL: done=%v err=%v", done, err)
	}
	if got := host.slots[mp.ch].toggle; got != 2 {
		t.Fatalf("expected DATA1 toggle after XFERCOMPL, got %d", got)
	}
	if len(bt.outLog[epAclOut.Number()]) != 1 || !bytes.Equal(bt.outLog[epAclOut.Number()][0], pkt) {
		t.Fatalf("HS Bulk-OUT retransmitted or corrupted packet: %x", bt.outLog[epAclOut.Number()])
	}
}

func TestMultiHostServiceConcurrentGuardedIRQRetireRace(t *testing.T) {
	// Exercise concurrent Service() reading irqSuspended while retireIRQLocked
	// writes irqSuspended=false under go test -race.
	t.Run("GuardedISR", func(t *testing.T) {
		for range 32 {
			sim := newMultiChannelSim(1024, 16)
			pad := newSimGamepad()
			sim.attachRoot(pad)

			host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
			if err != nil {
				t.Fatalf("OpenMulti: %v", err)
			}
			ctrl, hw := newMockGIC(t)
			var allowed atomic.Bool
			allowed.Store(true)
			if err := host.EnableIRQGuarded(ctrl, testUSBIRQ, func() bool { return allowed.Load() }); err != nil {
				t.Fatalf("EnableIRQGuarded: %v", err)
			}
			// Keep Service() on the non-armMultiIRQ path so only the GIC ISR calls
			// gic.Register(id, nil) while ctrl.Dispatch is active (gic.Controller is
			// single-core bare-metal and does not lock its handler table).
			host.draining = true

			var wg sync.WaitGroup
			start := make(chan struct{})
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				allowed.Store(false)
				hw.fire(ctrl, testUSBIRQ)
			}()

			close(start)
			for range 8 {
				if err := host.Service(); err != nil {
					break
				}
			}
			wg.Wait()
			if host.Ready() != nil {
				t.Fatal("expected guarded GIC ISR to retire IRQ")
			}
		}
	})

	t.Run("RetireIRQ", func(t *testing.T) {
		for range 32 {
			sim := newMultiChannelSim(1024, 16)
			pad := newSimGamepad()
			sim.attachRoot(pad)

			host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
			if err != nil {
				t.Fatalf("OpenMulti: %v", err)
			}
			ctrl, _ := newMockGIC(t)
			if err := host.EnableIRQGuarded(ctrl, testUSBIRQ, func() bool { return true }); err != nil {
				t.Fatalf("EnableIRQGuarded: %v", err)
			}

			var wg sync.WaitGroup
			start := make(chan struct{})
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				host.RetireIRQ()
			}()

			close(start)
			for range 8 {
				if err := host.Service(); err != nil {
					break
				}
			}
			wg.Wait()
			if host.Ready() != nil {
				t.Fatal("expected RetireIRQ to retire IRQ")
			}
		}
	})
}

func TestMultiHostSplitCSPLITTimeoutResetsSplitState(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Arm SSPLIT at frame 7 (uFrame 0) -> advances to CSPLIT armed at frame 9.
	sim.mu.Lock()
	sim.frame = 7
	sim.freezeFrame = true
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT): %v", err)
	}
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm CSPLIT): %v", err)
	}
	if !host.slots[mp.ch].armed || !host.slots[mp.ch].completeSplit {
		t.Fatalf("expected CSPLIT armed: armed=%v completeSplit=%v",
			host.slots[mp.ch].armed, host.slots[mp.ch].completeSplit)
	}

	// Simulate silent CSPLIT: CHENA=1, HCINT=0 until past the 500 ms deadline.
	sim.mu.Lock()
	sim.regs[chReg(mp.ch, hcchar)] |= channelEnable
	sim.regs[chReg(mp.ch, hcint)] = 0
	sim.mu.Unlock()
	sim.advance(600 * time.Millisecond)

	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT timeout): %v", err)
	}
	s := &host.slots[mp.ch]
	if s.fault != nil {
		t.Fatalf("unexpected channel fault on CSPLIT timeout: %v", s.fault)
	}
	if s.armed || s.completeSplit || s.waitingSplit || s.halting {
		t.Fatalf("CSPLIT timeout left stale split/halt state: armed=%v completeSplit=%v waitingSplit=%v halting=%v",
			s.armed, s.completeSplit, s.waitingSplit, s.halting)
	}

	// Queue a real packet and verify the next SSPLIT ACK transitions cleanly to
	// CSPLIT and delivers the packet.
	pkt := []byte{0x01, 0xde, 0xad, 0xca, 0xfe, 0x12, 0x34, 0x56}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.frame = 0
	sim.freezeFrame = false
	sim.mu.Unlock()

	var buf [64]byte
	var gotN int
	for range 20 {
		sim.advance(5 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service (post-timeout recovery): %v", err)
		}
		gotN, err = pipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("PollInto: %v", err)
		}
		if gotN > 0 {
			break
		}
	}
	if gotN != len(pkt) || !bytes.Equal(buf[:gotN], pkt) {
		t.Fatalf("post-timeout split transfer failed: got %x want %x", buf[:gotN], pkt)
	}
}

func TestMultiHostStepChannelHaltingEnforcesDeadline(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	sim.attachRoot(pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, _ := host.NextEvent()
	iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
	ep, _ := iface.FindEndpoint(usb.TransferInterrupt, true)
	pipe, err := host.OpenPipe(ev.Device.Address, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// Arm channel, then leave CHENA=1 with HCINT.NAK set while wedged so
	// stepChannel issues channelDisable and enters s.halting=true.
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm): %v", err)
	}
	sim.mu.Lock()
	sim.wedgeSet = true
	sim.wedgeCh = mp.ch
	sim.regs[chReg(mp.ch, hcchar)] |= channelEnable
	sim.regs[chReg(mp.ch, hcint)] = 1 << 4 // NAK -> triggers halt
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (enter halting): %v", err)
	}
	if !host.slots[mp.ch].halting || !host.slots[mp.ch].armed {
		t.Fatalf("expected channel halting: halting=%v armed=%v",
			host.slots[mp.ch].halting, host.slots[mp.ch].armed)
	}

	// Before the 50 ms halt deadline expires, Service still waits without faulting.
	sim.advance(20 * time.Millisecond)
	if err := host.Service(); err != nil {
		t.Fatalf("Service (before halt deadline): %v", err)
	}
	if host.fault != nil || !host.slots[mp.ch].halting {
		t.Fatalf("faulted prematurely before halt deadline: fault=%v halting=%v",
			host.fault, host.slots[mp.ch].halting)
	}

	// Once past the 50 ms halt deadline with CHENA still wedged, Service must
	// detect the wedged channel and fail closed.
	sim.advance(40 * time.Millisecond)
	if err := host.Service(); err == nil {
		t.Fatal("Service did not detect wedged halting channel after halt deadline")
	}
	if host.fault == nil || host.slots[mp.ch].fault == nil {
		t.Fatalf("expected controller and slot fault on halt timeout: host.fault=%v slot.fault=%v",
			host.fault, host.slots[mp.ch].fault)
	}
	if host.slots[mp.ch].armed || host.slots[mp.ch].halting {
		t.Fatalf("expected slot disarmed after halt timeout: armed=%v halting=%v",
			host.slots[mp.ch].armed, host.slots[mp.ch].halting)
	}
}

func TestMultiHostFullSpeedMPS64BehindSingleTTHub(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	// Model 214b:7250 Single-TT HS hub (protocol=1, 4 ports) with a Full-Speed
	// Realtek BT 5.4 radio (0bda:a728, bMaxPacketSize0=64) on port 3.
	hub := &multiSimDevice{
		speed:      usb.SpeedHigh,
		isHub:      true,
		deviceDesc: []byte{18, 1, 0, 2, 9, 0, 1, 64, 0x4b, 0x21, 0x50, 0x72, 0, 1, 0, 0, 0, 1},
		configDesc: []byte{
			9, 2, 25, 0, 1, 1, 0, 0xe0, 50,
			9, 4, 0, 0, 1, 9, 0, 0, 0,
			7, 5, 0x81, 3, 1, 0, 12,
		},
		hubDesc:  []byte{9, 0x29, 4, 0, 0, 10, 0, 0, 0xff},
		inQueues: map[uint8][][]byte{},
		outLog:   map[uint8][][]byte{},
		stallEP:  map[uint8]bool{},
	}
	bt := newSimBTDongle()
	bt.speed = usb.SpeedFull
	bt.deviceDesc = append([]byte(nil), bt.deviceDesc...)
	bt.deviceDesc[10], bt.deviceDesc[11] = 0x28, 0xa7 // 0bda:a728
	bt.stallShortDevDesc = true
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 3, bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	devs := host.Devices()
	if len(devs) != 1 || devs[0].Descriptor.VendorID != 0x0bda || devs[0].Descriptor.ProductID != 0xa728 {
		t.Fatalf("expected 0bda:a728 attached behind single-TT hub, got %+v", devs)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached || ev.Device.Descriptor.VendorID != 0x0bda || ev.Device.Descriptor.ProductID != 0xa728 {
		t.Fatalf("expected DeviceAttached for 0bda:a728, got ok=%t ev=%+v", ok, ev)
	}
}

func TestMultiHostSingleTTRoundRobinPreventsBulkStarvation(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false) // Single-TT HS hub
	bt := newSimBTDongle()
	bt.speed = usb.SpeedFull
	kbd := newSimKeyboard()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, bt)
	sim.attachHubPort(hub, 2, kbd)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var btDev, kbdDev usb.BusDevice
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached {
			switch ev.Device.Descriptor.VendorID {
			case 0x0bda:
				btDev = ev.Device
			case 0x1234:
				kbdDev = ev.Device
			}
		}
	}
	epAclIn, ok := btDev.Config.Interfaces[0].FindEndpoint(usb.TransferBulk, true)
	if !ok {
		t.Fatal("missing BT Bulk-IN endpoint")
	}
	kbdEP, ok := kbdDev.Config.Interfaces[0].FindEndpoint(usb.TransferInterrupt, true)
	if !ok {
		t.Fatal("missing keyboard Interrupt-IN endpoint")
	}
	// Open BT Bulk-IN on a lower channel before opening keyboard Interrupt-IN on a higher channel.
	if _, err := host.OpenPipe(btDev.Address, epAclIn); err != nil {
		t.Fatalf("OpenPipe(BT ACL IN): %v", err)
	}
	kbdPipe, err := host.OpenPipe(kbdDev.Address, kbdEP)
	if err != nil {
		t.Fatalf("OpenPipe(KBD): %v", err)
	}

	wantKbd := []byte{0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00}
	sim.mu.Lock()
	kbd.inQueues[kbdEP.Number()] = append(kbd.inQueues[kbdEP.Number()], wantKbd)
	sim.mu.Unlock()

	if host.HasInFlightSplit() {
		t.Fatal("HasInFlightSplit = true before any split armed")
	}

	var gotKbd []byte
	var buf [64]byte
	sawInFlight := false
	for step := 0; step < 80; step++ {
		sim.advance(150 * time.Microsecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service(step=%d): %v", step, err)
		}
		if host.HasInFlightSplit() {
			sawInFlight = true
		}
		if n, err := kbdPipe.PollInto(buf[:]); err != nil {
			t.Fatal(err)
		} else if n > 0 {
			gotKbd = append([]byte(nil), buf[:n]...)
			break
		}
	}
	if !sawInFlight {
		t.Fatal("expected HasInFlightSplit to report active split phase during pumping")
	}
	if !bytes.Equal(gotKbd, wantKbd) {
		t.Fatalf("keyboard behind single-TT hub starved by NAKing Bulk-IN: got %x want %x", gotKbd, wantKbd)
	}
}

func TestMultiHostInvalidRXHaltsChannelWithPendingRXFIFO(t *testing.T) {
	base := newMultiChannelSim(1024, 16)
	pad := newSimGamepad()
	base.attachRoot(pad)

	// Wrap after OpenMulti or allocate channel 1; haltDrainSim tracks ch=1.
	sim := &haltDrainSim{multiChannelSim: base, ch: 1}
	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)
	if mp.ch != 1 {
		t.Fatalf("expected ch=1, got %d", mp.ch)
	}

	// Arm ch1 with no packet queued so CHENA remains set.
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm): %v", err)
	}
	if !host.slots[mp.ch].armed {
		t.Fatal("expected ch1 armed")
	}

	// Inject mismatched DATA1 (pid=2 when slot expects DATA0=0) followed by
	// a trailing kind=3 (XFERCOMPL) status entry. haltDrainSim keeps CHENA
	// asserted until the trailing RX FIFO entry is drained.
	sim.mu.Lock()
	sim.enqueueRX(mp.ch, 2, []byte{0x01, 0x02, 0x03, 0x04})
	sim.regs[chReg(mp.ch, hcchar)] |= channelEnable
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (invalid RX): %v", err)
	}
	if host.fault != nil {
		t.Fatalf("controller faulted on single-channel invalid RX halt: %v", host.fault)
	}
	s := &host.slots[mp.ch]
	if s.fault == nil {
		t.Fatal("expected slot fault on invalid root Interrupt-IN dpid")
	}
	if s.armed || s.needsHalt || s.halting {
		t.Fatalf("slot left armed/halting after invalid RX halt: armed=%v needsHalt=%v halting=%v",
			s.armed, s.needsHalt, s.halting)
	}
	sim.mu.Lock()
	remaining := len(sim.rx) - sim.rxHead
	halted := sim.haltedOnDrain
	sim.mu.Unlock()
	chVal := sim.Read32(chReg(mp.ch, hcchar))
	if remaining != 0 || !halted || chVal&channelEnable != 0 {
		t.Fatalf("expected RX drained and CHENA cleared: remaining=%d halted=%v hcchar=%#x", remaining, halted, chVal)
	}
}

func TestMultiHostSplitInterruptResyncsDataToggleAfterMissedCSPLIT(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false) // Single-TT HS hub
	pad := newSimGamepad()
	pad.speed = usb.SpeedLow
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// 1. Wrong DPID in kind=2 RX (DATA1=2 when slot expects DATA0=0) after a missed CSPLIT.
	sim.mu.Lock()
	sim.frame = 7
	sim.freezeFrame = true
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT): %v", err)
	}
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT): %v", err)
	}
	pkt1 := []byte{0x01, 0xaa, 0xbb, 0xcc, 0xdd, 0x01, 0x02, 0x03}
	sim.mu.Lock()
	sim.enqueueRX(mp.ch, 2, pkt1)
	sim.regs[chReg(mp.ch, hcint)] = 1 // XFERCOMPL
	sim.regs[chReg(mp.ch, hcchar)] &^= channelEnable
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (resynced RX): %v", err)
	}
	if host.fault != nil || host.slots[mp.ch].fault != nil {
		t.Fatalf("unexpected fault on split Interrupt-IN DPID resync: host=%v slot=%v", host.fault, host.slots[mp.ch].fault)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil {
		t.Fatalf("PollInto(pkt1): %v", err)
	}
	if !bytes.Equal(buf[:n], pkt1) {
		t.Fatalf("pkt1 mismatch: got %x want %x", buf[:n], pkt1)
	}
	// slot toggled from resynced DATA1 (2) to DATA0 (0).
	if host.slots[mp.ch].toggle != 0 {
		t.Fatalf("expected toggle=0 after DATA1 resync, got %d", host.slots[mp.ch].toggle)
	}

	// 2. HCINT.DTERR on CSPLIT IN flips toggle cleanly without faulting and
	// lets the next transfer deliver data.
	sim.advance(5 * time.Millisecond)
	sim.mu.Lock()
	sim.frame = 7
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT 2): %v", err)
	}
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT 2): %v", err)
	}
	sim.mu.Lock()
	sim.regs[chReg(mp.ch, hcint)] = dataToggle
	sim.regs[chReg(mp.ch, hcchar)] &^= channelEnable
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (DTERR): %v", err)
	}
	if host.fault != nil || host.slots[mp.ch].fault != nil {
		t.Fatalf("unexpected fault on split Interrupt-IN DTERR: host=%v slot=%v", host.fault, host.slots[mp.ch].fault)
	}
	if host.slots[mp.ch].toggle != 2 {
		t.Fatalf("expected toggle flipped to 2 after DTERR, got %d", host.slots[mp.ch].toggle)
	}

	// Queue pkt2; sim returns it on the resynced DATA1 (2) toggle.
	pkt2 := []byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt2)
	sim.freezeFrame = false
	sim.mu.Unlock()

	var gotN int
	for range 20 {
		sim.advance(5 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service (post-DTERR): %v", err)
		}
		gotN, err = pipe.PollInto(buf[:])
		if err != nil {
			t.Fatalf("PollInto(pkt2): %v", err)
		}
		if gotN > 0 {
			break
		}
	}
	if !bytes.Equal(buf[:gotN], pkt2) {
		t.Fatalf("post-DTERR split packet failed: got %x want %x", buf[:gotN], pkt2)
	}
}

func TestMultiHostServiceInFlightSplitsFinishesWithoutArmingNewSSPLIT(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false) // Single-TT high-speed hub
	pad := newSimGamepad()
	kbd := newSimKeyboard()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)
	sim.attachHubPort(hub, 2, kbd)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr, kbdAddr uint8
	var padEP, kbdEP usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind != usb.DeviceAttached {
			continue
		}
		switch ev.Device.Descriptor.VendorID {
		case 0x054c:
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			padEP, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		case 0x1234:
			kbdAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			kbdEP, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	padPipe, err := host.OpenPipe(padAddr, padEP)
	if err != nil {
		t.Fatalf("OpenPipe(pad): %v", err)
	}
	kbdPipe, err := host.OpenPipe(kbdAddr, kbdEP)
	if err != nil {
		t.Fatalf("OpenPipe(kbd): %v", err)
	}
	padMP := padPipe.(*multiPipe)
	kbdMP := kbdPipe.(*multiPipe)

	pkt := []byte{0x01, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00}
	sim.mu.Lock()
	pad.inQueues[padEP.Number()] = append(pad.inQueues[padEP.Number()], pkt)
	sim.frame = 7
	sim.freezeFrame = true
	sim.mu.Unlock()

	// Step 1: Service() arms pad SSPLIT and defers kbd behind the busy single-TT hub.
	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT): %v", err)
	}
	if !host.HasActiveSplit() {
		t.Fatal("expected HasActiveSplit = true while pad SSPLIT is armed")
	}

	// Step 2: Advance microframe and drain via ServiceInFlightSplits only.
	sim.mu.Lock()
	sim.frame = 8
	sim.mu.Unlock()
	if err := host.ServiceInFlightSplits(); err != nil {
		t.Fatalf("ServiceInFlightSplits (SSPLIT->CSPLIT wait): %v", err)
	}
	// Advance to wire=10 (frame=9) to arm CSPLIT, then complete it.
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.ServiceInFlightSplits(); err != nil {
		t.Fatalf("ServiceInFlightSplits (CSPLIT arm): %v", err)
	}
	if !host.HasActiveSplit() || !host.slots[padMP.ch].completeSplit {
		t.Fatalf("expected pad CSPLIT active: active=%v armed=%v complete=%v",
			host.HasActiveSplit(), host.slots[padMP.ch].armed, host.slots[padMP.ch].completeSplit)
	}
	if err := host.ServiceInFlightSplits(); err != nil {
		t.Fatalf("ServiceInFlightSplits (CSPLIT complete): %v", err)
	}
	if host.HasActiveSplit() {
		t.Fatal("expected HasActiveSplit = false once pad CSPLIT completed")
	}
	if host.slots[kbdMP.ch].armed {
		t.Fatal("ServiceInFlightSplits unexpectedly armed a new SSPLIT on kbd channel")
	}
	var buf [64]byte
	n, err := padPipe.PollInto(buf[:])
	if err != nil || n != len(pkt) || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("pad PollInto = (%x, %v), want %x", buf[:n], err, pkt)
	}
}

func TestMultiHostServiceFastSkipsRootAndHubHotplug(t *testing.T) {
	// Part A: hub hotplug is deferred while already-attached keyboard input continues.
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	kbd := newSimKeyboard()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, kbd)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var kbdAddr uint8
	var kbdEP usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x1234 {
			kbdAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			kbdEP, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	if kbdAddr == 0 {
		t.Fatal("keyboard not enumerated during OpenMulti")
	}
	kbdPipe, err := host.OpenPipe(kbdAddr, kbdEP)
	if err != nil {
		t.Fatalf("OpenPipe(kbd): %v", err)
	}

	// Attach a gamepad on hub port 2 and queue a keyboard report on port 1.
	pad := newSimGamepad()
	sim.attachHubPort(hub, 2, pad)
	wantReport := []byte{0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00}
	sim.mu.Lock()
	kbd.inQueues[kbdEP.Number()] = append(kbd.inQueues[kbdEP.Number()], wantReport)
	sim.mu.Unlock()

	var buf [64]byte
	gotReport := false
	for range 8 {
		sim.advance(20 * time.Millisecond)
		if err := host.ServiceFast(); err != nil {
			t.Fatalf("ServiceFast (hub): %v", err)
		}
		if n, err := kbdPipe.PollInto(buf[:]); err != nil {
			t.Fatalf("kbd PollInto: %v", err)
		} else if n > 0 {
			if !bytes.Equal(buf[:n], wantReport) {
				t.Fatalf("kbd report = %x, want %x", buf[:n], wantReport)
			}
			gotReport = true
		}
		if ev, ok := host.NextEvent(); ok {
			t.Fatalf("ServiceFast unexpectedly emitted hub hotplug event: %+v", ev)
		}
	}
	if !gotReport {
		t.Fatal("ServiceFast did not deliver live keyboard report")
	}

	attachedHubPad := false
	for range 8 {
		sim.advance(20 * time.Millisecond)
		if err := host.Service(); err != nil {
			t.Fatalf("Service (hub): %v", err)
		}
		for {
			ev, ok := host.NextEvent()
			if !ok {
				break
			}
			if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
				attachedHubPad = true
			}
		}
		if attachedHubPad {
			break
		}
	}
	if !attachedHubPad {
		t.Fatal("Service() did not enumerate newly attached hub-port gamepad")
	}

	// Part B: root hotplug is skipped during ServiceFast and handled on Service.
	rootSim := newMultiChannelSim(1024, 16)
	rootHost, err := OpenMulti(rootSim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti (empty root): %v", err)
	}
	rootSim.attachRoot(newSimKeyboard())
	for range 4 {
		rootSim.advance(20 * time.Millisecond)
		if err := rootHost.ServiceFast(); err != nil {
			t.Fatalf("ServiceFast (root): %v", err)
		}
		if ev, ok := rootHost.NextEvent(); ok {
			t.Fatalf("ServiceFast unexpectedly emitted root hotplug event: %+v", ev)
		}
	}
	if got := len(rootHost.Devices()); got != 0 {
		t.Fatalf("ServiceFast enumerated %d root devices, want 0", got)
	}

	attachedRootKbd := false
	for range 8 {
		rootSim.advance(20 * time.Millisecond)
		if err := rootHost.Service(); err != nil {
			t.Fatalf("Service (root): %v", err)
		}
		for {
			ev, ok := rootHost.NextEvent()
			if !ok {
				break
			}
			if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x1234 {
				attachedRootKbd = true
			}
		}
		if attachedRootKbd {
			break
		}
	}
	if !attachedRootKbd {
		t.Fatal("Service() did not enumerate newly attached root keyboard")
	}
}

func TestMultiHostPeriodicCSPLITAllowsMicroframeWrapAround(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	pkt := []byte{0x01, 0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	// Microframe 7 -> wire=8 (uFrame 0, valid periodic SSPLIT).
	sim.frame = 7
	sim.freezeFrame = true
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT at wire=8): %v", err)
	}
	if !host.slots[mp.ch].armed || host.slots[mp.ch].startFrame != 8 {
		t.Fatalf("expected SSPLIT armed with startFrame=8, got armed=%v startFrame=%d",
			host.slots[mp.ch].armed, host.slots[mp.ch].startFrame)
	}
	// Advance frame=8 -> SSPLIT ACKs -> completeSplit=true, nextFrame=10.
	sim.mu.Lock()
	sim.frame = 8
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT ACK): %v", err)
	}
	// Wrap across high microframe range (e.g. near 0x3fff wrap): set frame=13 (wire=14 == startFrame+6 <= 7).
	sim.mu.Lock()
	sim.frame = 13
	sim.mu.Unlock()
	if err := host.ServiceInFlightSplits(); err != nil {
		t.Fatalf("ServiceInFlightSplits (CSPLIT wire=14): %v", err)
	}
	if !host.slots[mp.ch].armed || !host.slots[mp.ch].completeSplit {
		t.Fatalf("expected late periodic CSPLIT to arm: armed=%v completeSplit=%v waitingSplit=%v",
			host.slots[mp.ch].armed, host.slots[mp.ch].completeSplit, host.slots[mp.ch].waitingSplit)
	}
	if err := host.ServiceInFlightSplits(); err != nil {
		t.Fatalf("ServiceInFlightSplits (CSPLIT complete): %v", err)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil || n != len(pkt) || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("PollInto after CSPLIT wrap = (%x, %v), want %x", buf[:n], err, pkt)
	}
}

func TestMultiHostPeriodicCSPLITNYETAdvancesSingleMicroframe(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	pkt := []byte{0x01, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.frame = 7
	sim.freezeFrame = true
	sim.nyetCSplitCount = 2
	sim.mu.Unlock()

	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT): %v", err)
	}
	// Real hardware advances HFNUM while CSPLIT executes:
	// arm at frame=9 (wire=10), NYET arrives at frame=10.
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT 1 arm): %v", err)
	}
	sim.mu.Lock()
	sim.frame = 10
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT 1 NYET): %v", err)
	}
	// Must schedule wire=11 (hfnum=10 -> wire=11), NOT skip to wire=12!
	if !host.slots[mp.ch].armed || !host.slots[mp.ch].completeSplit || host.slots[mp.ch].csplitFrame != 11 {
		t.Fatalf("expected CSPLIT 2 armed on wire=11 without skipping microframe: armed=%v complete=%v csplitFrame=%d nextFrame=%d",
			host.slots[mp.ch].armed, host.slots[mp.ch].completeSplit, host.slots[mp.ch].csplitFrame, host.slots[mp.ch].nextFrame)
	}
	sim.mu.Lock()
	sim.frame = 11
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT 2 NYET): %v", err)
	}
	if !host.slots[mp.ch].armed || !host.slots[mp.ch].completeSplit || host.slots[mp.ch].csplitFrame != 12 {
		t.Fatalf("expected CSPLIT 3 armed on wire=12 without skipping microframe: armed=%v complete=%v csplitFrame=%d nextFrame=%d",
			host.slots[mp.ch].armed, host.slots[mp.ch].completeSplit, host.slots[mp.ch].csplitFrame, host.slots[mp.ch].nextFrame)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT 3 complete): %v", err)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil || n != len(pkt) || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("PollInto after consecutive CSPLIT NYETs = (%x, %v), want %x", buf[:n], err, pkt)
	}
	if dbg := host.PipeDebug(padAddr, ep.Address); !strings.Contains(dbg, "nyet=2") || !strings.Contains(dbg, "rx=1") {
		t.Fatalf("PipeDebug missing expected counters: %q", dbg)
	}
}

func TestMultiHostMultiTTHubSerializesPerPortAndAllowsDistinctPorts(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, true) // Multi-TT high-speed hub
	bt := newSimBTDongle()
	bt.speed = usb.SpeedFull
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, bt)
	sim.attachHubPort(hub, 2, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var btDev, padDev usb.BusDevice
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached {
			switch ev.Device.Descriptor.VendorID {
			case 0x0bda:
				btDev = ev.Device
			case 0x054c:
				padDev = ev.Device
			}
		}
	}
	evEP, ok := btDev.Config.Interfaces[0].FindEndpoint(usb.TransferInterrupt, true)
	if !ok {
		t.Fatal("missing BT Interrupt-IN endpoint")
	}
	aclInEP, ok := btDev.Config.Interfaces[0].FindEndpoint(usb.TransferBulk, true)
	if !ok {
		t.Fatal("missing BT Bulk-IN endpoint")
	}
	padIface, _ := padDev.Config.FindInterface(3, -1, -1)
	padEP, ok := padIface.FindEndpoint(usb.TransferInterrupt, true)
	if !ok {
		t.Fatal("missing gamepad Interrupt-IN endpoint")
	}

	evPipe, err := host.OpenPipe(btDev.Address, evEP)
	if err != nil {
		t.Fatalf("OpenPipe(BT ev): %v", err)
	}
	aclPipe, err := host.OpenPipe(btDev.Address, aclInEP)
	if err != nil {
		t.Fatalf("OpenPipe(BT aclIn): %v", err)
	}
	padPipe, err := host.OpenPipe(padDev.Address, padEP)
	if err != nil {
		t.Fatalf("OpenPipe(pad): %v", err)
	}
	evMP := evPipe.(*multiPipe)
	aclMP := aclPipe.(*multiPipe)
	padMP := padPipe.(*multiPipe)

	// Hold Multi-TT hub port 1 busy with evPipe CSPLIT NYETs: aclInPipe (same port 1)
	// must serialize while padPipe (port 2) can still run concurrently!
	sim.mu.Lock()
	sim.frame = 7
	sim.freezeFrame = true
	sim.nyetCSplitCount = 100
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT): %v", err)
	}
	if !host.slots[evMP.ch].armed || !host.slots[padMP.ch].armed {
		t.Fatalf("expected distinct ports 1 and 2 on Multi-TT hub to arm concurrently: ev=%v pad=%v",
			host.slots[evMP.ch].armed, host.slots[padMP.ch].armed)
	}
	if host.slots[aclMP.ch].armed {
		t.Fatal("expected same-port Bulk-IN split to defer while port 1 Interrupt-IN split is active")
	}

	// Advance evPipe into CSPLIT and freeze in NYET loop -> CH0 ControlTransfer to
	// btDev on busy port 1 must refuse, while CH0 ControlTransfer to padDev on port 2 succeeds
	// once padPipe is clear.
	_ = padPipe.Close()
	sim.mu.Lock()
	sim.frame = 9
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT): %v", err)
	}
	if !host.slots[evMP.ch].armed || !host.slots[evMP.ch].completeSplit {
		t.Fatal("expected BT evPipe holding port 1 TT busy in CSPLIT")
	}
	sim.mu.Lock()
	sim.freezeFrame = false
	sim.mu.Unlock()
	var desc [18]byte
	if _, err := host.ControlTransfer(padDev.Address, 0x80, 6, 0x0100, 0, desc[:]); err != nil {
		t.Fatalf("ControlTransfer on distinct Multi-TT port 2 failed while port 1 busy: %v", err)
	}
	sim.mu.Lock()
	sim.frame = 9
	sim.freezeFrame = true
	sim.mu.Unlock()
	if _, err := host.ControlTransfer(btDev.Address, 0x80, 6, 0x0100, 0, desc[:]); err == nil || !strings.Contains(err.Error(), "TT busy") {
		t.Fatalf("ControlTransfer on busy Multi-TT port 1 = %v, want TT busy refusal", err)
	}
}

func TestMultiHostPeriodicSplitWindowAndFRREMGuard(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// 1. Periodic Interrupt SSPLIT defers on uFrame 4..7 (frame=11 -> wire=12, uFrame 4).
	sim.mu.Lock()
	sim.freezeFrame = true
	sim.frrem = 4000
	sim.frame = 11
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (uFrame 4 defer): %v", err)
	}
	if host.slots[mp.ch].armed || !host.slots[mp.ch].waitingSplit {
		t.Fatalf("expected uFrame 4 periodic SSPLIT to defer: armed=%v wait=%v", host.slots[mp.ch].armed, host.slots[mp.ch].waitingSplit)
	}

	// 2. Low FRREM (< 750 clocks remaining in microframe) defers even at frame=0 (uFrame 1).
	sim.mu.Lock()
	sim.frame = 0
	sim.frrem = 400
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (low FRREM defer): %v", err)
	}
	if host.slots[mp.ch].armed || !host.slots[mp.ch].waitingSplit {
		t.Fatalf("expected low FRREM periodic SSPLIT to defer: armed=%v wait=%v", host.slots[mp.ch].armed, host.slots[mp.ch].waitingSplit)
	}

	// 3. Sufficient FRREM (4000) at frame=7 arms uFrame 0 (startFrame=8, nextFrame=10),
	// then frame=9 (wire=10 == nextFrame) arms CSPLIT and completes cleanly.
	pkt := []byte{0x01, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.frame = 7
	sim.frrem = 4000
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (arm at FRREM=4000): %v", err)
	}
	if host.slots[mp.ch].startFrame != 8 || !host.slots[mp.ch].completeSplit || !host.slots[mp.ch].waitingSplit || host.slots[mp.ch].nextFrame != 10 || host.slots[mp.ch].statSSplit == 0 {
		t.Fatalf("expected SSPLIT ACK retired inline waiting for nextFrame=10, got armed=%v startFrame=%d complete=%v wait=%v nextFrame=%d ssplit=%d",
			host.slots[mp.ch].armed, host.slots[mp.ch].startFrame, host.slots[mp.ch].completeSplit, host.slots[mp.ch].waitingSplit, host.slots[mp.ch].nextFrame, host.slots[mp.ch].statSSplit)
	}

	sim.mu.Lock()
	sim.frame = 9 // wire = 10 == startFrame + 2
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (CSPLIT inline complete at frame=9): %v", err)
	}
	if host.slots[mp.ch].csplitFrame != 10 || host.slots[mp.ch].statMissedCSplit != 0 {
		t.Fatalf("expected CSPLIT at csplitFrame=10 with zero misses, got csplitFrame=%d missed=%d",
			host.slots[mp.ch].csplitFrame, host.slots[mp.ch].statMissedCSplit)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil || n != len(pkt) || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("PollInto after FRREM guard = (%x, %v), want %x", buf[:n], err, pkt)
	}

	// 4. uFrame 1 (frame=0 -> wire=1) is also allowed in the 0..3 SSPLIT window.
	now := sim.Now()
	sim.mu.Lock()
	sim.frame = 0
	sim.frrem = 4000
	host.slots[mp.ch].nextDue = now
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (uFrame 1 allow): %v", err)
	}
	if host.slots[mp.ch].startFrame != 1 || !host.slots[mp.ch].completeSplit || !host.slots[mp.ch].waitingSplit {
		t.Fatalf("expected uFrame 1 periodic SSPLIT ACK retired inline: armed=%v startFrame=%d complete=%v wait=%v",
			host.slots[mp.ch].armed, host.slots[mp.ch].startFrame, host.slots[mp.ch].completeSplit, host.slots[mp.ch].waitingSplit)
	}
}

func TestMultiHostWaitPeriodicCSplitWindowAndFrozenClock(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// 1. Advancing hardware-like clock (freezeFrame=false, frrem!=0):
	// Complete SSPLIT -> ACK -> waitPeriodicCSplitWindow -> CSPLIT -> RX
	// atomically inside a single Service() call.
	pkt := []byte{0x01, 0xaa, 0xbb, 0xcc, 0xdd}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.freezeFrame = false
	sim.frrem = 4000
	sim.frame = 6 // hub status consumes frame 6 -> pad arms at frame 7 (startFrame=8)
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (inline periodic split): %v", err)
	}
	if host.slots[mp.ch].statMissedCSplit != 0 || host.slots[mp.ch].statSSplit != 1 || host.slots[mp.ch].statCSplit < 1 {
		t.Fatalf("expected atomic inline split completion: ssplit=%d csplit=%d missed=%d",
			host.slots[mp.ch].statSSplit, host.slots[mp.ch].statCSplit, host.slots[mp.ch].statMissedCSplit)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil || n != len(pkt) || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("PollInto after single inline Service() = (%x, %v), want %x", buf[:n], err, pkt)
	}

	// 2. Frozen clock with frrem != 0 must bail out cleanly without hanging.
	now := sim.Now()
	sim.mu.Lock()
	sim.freezeFrame = true
	sim.frrem = 4000
	sim.frame = 8 // wire=9, delta=(10-9)==1
	host.slots[mp.ch].nextDue = now
	sim.mu.Unlock()
	// Arm SSPLIT at frame=7 first (wire=8 -> startFrame=8, nextFrame=10), then freeze at frame=8.
	sim.mu.Lock()
	sim.frame = 7
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (SSPLIT arm before frozen test): %v", err)
	}
	sim.mu.Lock()
	sim.frame = 8
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (frozen waitPeriodicCSplitWindow bailout): %v", err)
	}
	s := &host.slots[mp.ch]
	if s.armed || !s.waitingSplit || !s.completeSplit || s.statMissedCSplit != 0 {
		t.Fatalf("expected clean deferred wait on frozen clock: armed=%v wait=%v complete=%v missed=%d",
			s.armed, s.waitingSplit, s.completeSplit, s.statMissedCSplit)
	}
}

func TestMultiHostBulkNAKHonorsIntervalOverride(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	bt := newSimBTDongle()
	bt.speed = usb.SpeedFull
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, bt)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var btAddr uint8
	var aclInEP usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x0bda {
			btAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(0xe0, 0x01, 0x01)
			aclInEP, _ = iface.FindEndpoint(usb.TransferBulk, true)
		}
	}
	if btAddr == 0 || aclInEP.Address == 0 {
		t.Fatalf("BT dongle or Bulk-IN endpoint not discovered: addr=%d ep=%#x", btAddr, aclInEP.Address)
	}
	pipe, err := host.OpenPipe(btAddr, aclInEP)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)
	pipe.SetIntervalOverride(100 * time.Millisecond)

	sim.mu.Lock()
	sim.freezeFrame = false
	sim.frame = 0
	sim.mu.Unlock()
	for i := 0; i < 16 && host.slots[mp.ch].statNAK == 0; i++ {
		if err := host.Service(); err != nil {
			t.Fatalf("Service (step %d): %v", i, err)
		}
	}
	if host.slots[mp.ch].statNAK != 1 {
		t.Fatalf("expected 1 Bulk-IN NAK, got %d", host.slots[mp.ch].statNAK)
	}
	ssBefore := host.slots[mp.ch].statSSplit

	// Advancing 50ms must keep the Bulk-IN pipe throttled by its 100ms override.
	sim.advance(50 * time.Millisecond)
	if err := host.Service(); err != nil {
		t.Fatalf("Service (+50ms): %v", err)
	}
	if host.slots[mp.ch].statSSplit != ssBefore || host.slots[mp.ch].armed {
		t.Fatalf("expected Bulk-IN pipe throttled at +50ms: ssplit=%d->%d armed=%v",
			ssBefore, host.slots[mp.ch].statSSplit, host.slots[mp.ch].armed)
	}

	// Advancing past 100ms re-arms Bulk-IN once inside the uFrame 0..3 SSPLIT window.
	sim.mu.Lock()
	sim.frame = 0
	sim.mu.Unlock()
	sim.advance(60 * time.Millisecond)
	if err := host.Service(); err != nil {
		t.Fatalf("Service (+110ms): %v", err)
	}
	if host.slots[mp.ch].statSSplit <= ssBefore {
		t.Fatalf("expected Bulk-IN pipe to re-arm after 100ms override: ssplit=%d->%d",
			ssBefore, host.slots[mp.ch].statSSplit)
	}

	// Clearing the override restores the 125us Bulk NAK yield.
	pipe.SetIntervalOverride(0)
	for i := 0; i < 16 && host.slots[mp.ch].statNAK < 2; i++ {
		if err := host.Service(); err != nil {
			t.Fatalf("Service (second NAK step %d): %v", i, err)
		}
	}
	if host.slots[mp.ch].statNAK < 2 {
		t.Fatalf("expected second Bulk-IN NAK, got %d", host.slots[mp.ch].statNAK)
	}
	ssAfter := host.slots[mp.ch].statSSplit
	sim.mu.Lock()
	sim.frame = 0
	sim.mu.Unlock()
	sim.advance(200 * time.Microsecond)
	if err := host.Service(); err != nil {
		t.Fatalf("Service (+200us): %v", err)
	}
	if host.slots[mp.ch].statSSplit <= ssAfter {
		t.Fatalf("expected Bulk-IN pipe to re-arm at 200us when override cleared: ssplit=%d->%d",
			ssAfter, host.slots[mp.ch].statSSplit)
	}
}

func TestMultiHostPeriodicSplitInlineNYETAndDeltaZeroWait(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)

	// 1. Complete SSPLIT -> ACK -> CSPLIT(NYET) -> CSPLIT(RX) inline inside one Service().
	pkt := []byte{0x01, 0x11, 0x22, 0x33, 0x44}
	sim.mu.Lock()
	pad.inQueues[ep.Number()] = append(pad.inQueues[ep.Number()], pkt)
	sim.freezeFrame = false
	sim.frrem = 4000
	sim.nyetCSplitCount = 1
	sim.frame = 6 // hub status reads 6 -> pad arms at 7 (startFrame=8)
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service (inline NYET retry): %v", err)
	}
	if host.slots[mp.ch].statNYET < 1 || host.slots[mp.ch].statMissedCSplit != 0 {
		t.Fatalf("expected inline CSPLIT NYET recovery with zero misses: nyet=%d missed=%d",
			host.slots[mp.ch].statNYET, host.slots[mp.ch].statMissedCSplit)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil || n != len(pkt) || !bytes.Equal(buf[:n], pkt) {
		t.Fatalf("PollInto after inline NYET retry = (%x, %v), want %x", buf[:n], err, pkt)
	}

	// 2. waitPeriodicCSplitWindow also waits inline when delta == 0 (nextFrame == startWire)
	// and FRREM < 180 on an advancing clock.
	sim.mu.Lock()
	sim.freezeFrame = false
	sim.frrem = 100
	sim.frame = 9 // startWire = 10 == nextFrame
	s := &host.slots[mp.ch]
	s.armed = false
	s.waitingSplit = true
	s.completeSplit = true
	s.startFrame = 8
	s.nextFrame = 10
	sim.mu.Unlock()
	host.waitPeriodicCSplitWindow(mp.ch, sim.Now())
	// Because frrem stays 100 (advancing frame makes curWire > nextFrame, frrem still < 180),
	// waitPeriodicCSplitWindow must bound cleanly without hanging or missing.
	if s.statMissedCSplit != 0 {
		t.Fatalf("unexpected missed CSPLIT during delta==0 wait: %d", s.statMissedCSplit)
	}
	// Now verify with frrem recovering after delta==0 check.
	sim.mu.Lock()
	sim.frame = 9 // startWire=10 == nextFrame
	sim.frrem = 4000
	sim.mu.Unlock()
	host.waitPeriodicCSplitWindow(mp.ch, sim.Now())
	sim.mu.Lock()
	curFrame := sim.frame
	sim.mu.Unlock()
	if curFrame <= 9 {
		t.Fatalf("expected advancing waitPeriodicCSplitWindow check on delta==0, frame=%d", curFrame)
	}
}

func TestMultiHostShortPacketXferComplWinsOverTrailingNAK(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	hub := newSimHub(4, false)
	pad := newSimGamepad()
	sim.attachRoot(hub)
	sim.attachHubPort(hub, 1, pad)

	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	var padAddr uint8
	var ep usb.EndpointDescriptor
	for {
		ev, ok := host.NextEvent()
		if !ok {
			break
		}
		if ev.Kind == usb.DeviceAttached && ev.Device.Descriptor.VendorID == 0x054c {
			padAddr = ev.Device.Address
			iface, _ := ev.Device.Config.FindInterface(3, -1, -1)
			ep, _ = iface.FindEndpoint(usb.TransferInterrupt, true)
		}
	}
	pipe, err := host.OpenPipe(padAddr, ep)
	if err != nil {
		t.Fatalf("OpenPipe: %v", err)
	}
	mp := pipe.(*multiPipe)
	ch := mp.ch
	s := &host.slots[ch]

	// (a) Simultaneous XFERCOMPL | NAK in HCINT on a 6-byte periodic Interrupt-IN CSPLIT
	// must deliver the 6-byte packet with statRX == 1 and statNAK == 0.
	pktA := []byte{0x0e, 0x04, 0x01, 0x02, 0x04, 0x00}
	now := sim.Now()
	sim.mu.Lock()
	sim.freezeFrame = true
	sim.frrem = 0
	s.armed = true
	s.completeSplit = true
	s.halting = false
	s.received = false
	s.done = false
	s.nak = false
	s.ack = false
	s.nyet = false
	s.deadline = now.Add(500 * time.Millisecond)
	sim.enqueueRX(ch, s.toggle, pktA)
	sim.regs[chReg(ch, hcchar)] = uint32(ep.MaxPacketSize)
	sim.regs[chReg(ch, hcint)] = 1 | (1 << 4) | (1 << 1) // XFERCOMPL | NAK | CHHLTD
	sim.mu.Unlock()
	if err := host.drainRXIntoSlots(64); err != nil {
		t.Fatalf("drainRXIntoSlots (a): %v", err)
	}
	host.stepChannel(ch, now)
	if s.statRX != 1 || s.statNAK != 0 {
		t.Fatalf("(a) expected statRX=1 statNAK=0, got statRX=%d statNAK=%d", s.statRX, s.statNAK)
	}
	var buf [64]byte
	n, err := pipe.PollInto(buf[:])
	if err != nil || n != len(pktA) || !bytes.Equal(buf[:n], pktA) {
		t.Fatalf("(a) PollInto = (%x, %v), want %x", buf[:n], err, pktA)
	}

	// (b) XFERCOMPL on pass 1 while CHENA remains set (halting), followed by NAK
	// appearing in HCINT on pass 2 once CHENA clears, must still deliver the short packet.
	pktB := []byte{0x01, 0x01, 0x00}
	sim.mu.Lock()
	s.armed = true
	s.completeSplit = true
	s.halting = false
	s.received = false
	s.done = false
	s.nak = false
	s.ack = false
	s.nyet = false
	s.deadline = now.Add(500 * time.Millisecond)
	sim.enqueueRX(ch, s.toggle, pktB)
	sim.wedgeSet = true
	sim.wedgeCh = ch
	sim.regs[chReg(ch, hcchar)] = uint32(ep.MaxPacketSize) | channelEnable
	sim.regs[chReg(ch, hcint)] = 1 // XFERCOMPL only, CHENA still set
	sim.mu.Unlock()
	if err := host.drainRXIntoSlots(64); err != nil {
		t.Fatalf("drainRXIntoSlots (b): %v", err)
	}
	host.stepChannel(ch, now)
	if !s.done || !s.armed || !s.halting {
		t.Fatalf("(b) expected done=true armed=true halting=true after pass 1, got done=%v armed=%v halting=%v",
			s.done, s.armed, s.halting)
	}
	// Pass 2: trailing NAK arrives alongside CHHLTD as CHENA clears.
	sim.mu.Lock()
	sim.wedgeSet = false
	sim.regs[chReg(ch, hcchar)] = uint32(ep.MaxPacketSize)
	sim.regs[chReg(ch, hcint)] = 1 | (1 << 4) | (1 << 1)
	sim.mu.Unlock()
	host.stepChannel(ch, now)
	if s.statRX != 2 || s.statNAK != 0 {
		t.Fatalf("(b) expected statRX=2 statNAK=0, got statRX=%d statNAK=%d", s.statRX, s.statNAK)
	}
	n, err = pipe.PollInto(buf[:])
	if err != nil || n != len(pktB) || !bytes.Equal(buf[:n], pktB) {
		t.Fatalf("(b) PollInto = (%x, %v), want %x", buf[:n], err, pktB)
	}
}

func TestMultiHostBulkStallReturnsErrStall(t *testing.T) {
	sim := newMultiChannelSim(1024, 16)
	msc := &multiSimDevice{
		speed: usb.SpeedHigh,
		deviceDesc: []byte{
			18, 1, 0, 2, 0, 0, 0, 64, 0xcd, 0xab, 0x34, 0x12, 0, 1, 0, 0, 0, 1,
		},
		configDesc: []byte{
			9, 2, 32, 0, 1, 1, 0, 0x80, 50,
			9, 4, 0, 0, 2, 0x08, 0x06, 0x50, 0,
			7, 5, 0x81, 2, 0x00, 0x02, 0, // EP1 Bulk-IN 512B
			7, 5, 0x02, 2, 0x00, 0x02, 0, // EP2 Bulk-OUT 512B
		},
		inQueues:       map[uint8][][]byte{},
		outLog:         map[uint8][][]byte{},
		stallEP:        map[uint8]bool{},
		clearHaltCount: map[uint8]int{},
	}
	sim.attachRoot(msc)
	host, err := OpenMulti(sim, Config{PHYClockHz: 60000000})
	if err != nil {
		t.Fatalf("OpenMulti: %v", err)
	}
	ev, ok := host.NextEvent()
	if !ok || ev.Kind != usb.DeviceAttached {
		t.Fatalf("expected MSC attach event, got %+v ok=%v", ev, ok)
	}
	addr := ev.Device.Address
	iface, ok := ev.Device.Config.FindInterface(0x08, 0x06, 0x50)
	if !ok {
		t.Fatal("missing MSC interface")
	}
	inEP, _ := iface.FindEndpoint(usb.TransferBulk, true)
	outEP, _ := iface.FindEndpoint(usb.TransferBulk, false)

	// 1. Bulk-IN STALL wraps usb.ErrStall without faulting MultiHost.
	msc.stallEP[1] = true
	inPipe, err := host.OpenPipe(addr, inEP)
	if err != nil {
		t.Fatalf("OpenPipe(in): %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service(in stall arm): %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service(in stall complete): %v", err)
	}
	var buf [512]byte
	if _, err := inPipe.PollInto(buf[:]); !errors.Is(err, usb.ErrStall) {
		t.Fatalf("Bulk-IN PollInto err = %v, want usb.ErrStall", err)
	}
	if host.fault != nil {
		t.Fatalf("Bulk-IN STALL unexpectedly faulted host: %v", host.fault)
	}
	if err := inPipe.Close(); err != nil {
		t.Fatalf("inPipe.Close: %v", err)
	}
	msc.stallEP[1] = false
	if _, err := host.ControlTransfer(addr, 0x02, 0x01, 0, uint16(inEP.Address), nil); err != nil {
		t.Fatalf("CLEAR_FEATURE(in): %v", err)
	}
	inPipe, err = host.OpenPipe(addr, inEP)
	if err != nil {
		t.Fatalf("reopen inPipe: %v", err)
	}
	sim.mu.Lock()
	msc.inQueues[1] = append(msc.inQueues[1], []byte("USBSok"))
	sim.mu.Unlock()
	if err := host.Service(); err != nil {
		t.Fatalf("Service(in recover arm): %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service(in recover complete): %v", err)
	}
	n, err := inPipe.PollInto(buf[:])
	if err != nil || string(buf[:n]) != "USBSok" {
		t.Fatalf("recovered Bulk-IN PollInto = (%q, %v), want USBSok", string(buf[:n]), err)
	}
	_ = inPipe.Close()

	// 2. Bulk-OUT STALL wraps usb.ErrStall without faulting MultiHost.
	msc.stallEP[2] = true
	outPipe, err := host.OpenPipe(addr, outEP)
	if err != nil {
		t.Fatalf("OpenPipe(out): %v", err)
	}
	if err := outPipe.Write([]byte("hello")); err != nil {
		t.Fatalf("outPipe.Write: %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service(out stall arm): %v", err)
	}
	if err := host.Service(); err != nil {
		t.Fatalf("Service(out stall complete): %v", err)
	}
	if _, err := outPipe.WriteDone(); !errors.Is(err, usb.ErrStall) {
		t.Fatalf("Bulk-OUT WriteDone err = %v, want usb.ErrStall", err)
	}
	if host.fault != nil {
		t.Fatalf("Bulk-OUT STALL unexpectedly faulted host: %v", host.fault)
	}
	_ = outPipe.Close()
}
