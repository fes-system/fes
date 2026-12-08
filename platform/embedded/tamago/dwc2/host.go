// SPDX-License-Identifier: GPL-3.0-or-later

// Package dwc2 is an exploratory polling PIO keyboard/gamepad host. Firmware
// owns SoC clocks, ULPI PHY, pinmux and VBUS routing. DMA is never enabled.
package dwc2

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/gic"
	"github.com/fes-system/fes/platform/embedded/tamago/usb"
)

// Register identities were checked against Linux v6.12 drivers/usb/dwc2/hw.h.
const (
	gahb           = 0x008
	gusb           = 0x00c
	reset          = 0x010
	gint           = 0x014
	gintmask       = 0x018
	rxpeek         = 0x01c
	rxpop          = 0x020
	rxsize         = 0x024
	nptxsize       = 0x028
	nptxstatus     = 0x02c
	snpsid         = 0x040
	hwcfg2         = 0x048
	hwcfg3         = 0x04c
	ptxsize        = 0x100
	hcfg           = 0x400
	hfir           = 0x404
	hfnum          = 0x408
	ptxstatus      = 0x410
	hprt           = 0x440
	hcchar         = 0x500
	hcsplit        = 0x504
	hcint          = 0x508
	hcmask         = 0x50c
	hctsiz         = 0x510
	pcgc           = 0xe00
	fifo           = 0x1000
	channelEnable  = uint32(1 << 31)
	channelDisable = uint32(1 << 30)
	dataToggle     = uint32(1 << 10)
	fatalChannel   = uint32(1<<2 | 1<<3 | 1<<6 | 1<<7 | 1<<8 | 1<<9 | 1<<10)
)

type Registers interface {
	Read32(uint32) uint32
	Write32(uint32, uint32)
	Now() time.Time
}

// Config is an actual firmware clock declaration. This prototype requires a
// 60 MHz ULPI PHY already configured, reset released and VBUS supply available.
type Config struct{ PHYClockHz uint32 }

type packet struct {
	split, completeSplit, waiting bool
	ack, nyet                     bool
	char, transferSize            uint32
	outBuf                        [64]byte
	outLen                        int
	startFrame, nextFrame         uint16

	active, in, done, nak, received, halting bool
	pid                                      uint32
	limit                                    int
	inBuf                                    [64]byte
	inLen                                    int
	deadline                                 time.Time
	polls                                    int
	lastStep                                 time.Time
	stepGapNS, maxStepGapNS                  int64
	toggleRX, toggleIRQs                     uint32
	ackIRQs                                  uint32
	nakIRQs                                  uint32
	continuations                            uint32
	requestAfter                             time.Time
	lastContinue                             continuationState
	firstToggle                              error
	toggleRetiring, toggleRetry              bool
	toggleCancelled                          bool
	handledToggleRX, handledToggleIRQs       uint32
	toggleRetirements                        uint32
}

type Host struct {
	packetSequence        uint64
	channelCommands       channelCommands
	pollingPaused         bool
	draining              bool
	channels              uint32
	gamepadMode           bool
	gamepad               *usb.Gamepad
	reportDescriptor      []byte
	reportDescriptorBytes uint16
	initializing          bool
	bootDeadline          time.Time

	keyboard                 target
	keyboardFound            bool
	path                     []hubPort
	nextAddress              uint32
	portBudget               int
	interval                 time.Duration
	healthNext               time.Time
	healthStage, healthIndex int
	healthPolls              int
	healthDeadline           time.Time
	healthStatus             uint32
	devices                  []string

	rootSpeed uint32
	route     splitRoute

	io      Registers
	owned   bool
	speed   uint32
	address uint32
	ep0     uint16
	config  usb.Configuration
	pending packet
	fault   error
	next    time.Time
	toggle  uint32

	irqMu          sync.Mutex
	irqGIC         *gic.Controller
	irqID          uint32
	irqMode        atomic.Bool
	irqActive      atomic.Bool
	irqSuspended   bool
	irqGuard       func() bool
	irqReady       chan struct{}
	irqCount       atomic.Uint64
	irqTimestampNS atomic.Int64
	latency        latencyTracker
}

func Open(io Registers, config Config) (*Host, error) {
	return openInput(io, config, false)
}

func openInput(io Registers, config Config, gamepad bool) (*Host, error) {
	if io == nil || config.PHYClockHz != 60000000 {
		return nil, fmt.Errorf("dwc2: requires firmware-configured 60 MHz ULPI PHY")
	}
	h := &Host{io: io, ep0: 8, gamepadMode: gamepad, initializing: true, bootDeadline: io.Now().Add(4 * time.Second)}
	if err := h.initialize(); err != nil {
		return h, h.fail(err)
	}
	if err := h.enumerate(); err != nil {
		return h, h.fail(err)
	}
	h.initializing = false
	return h, nil
}

func (h *Host) controlDeadline(end time.Time) time.Time {
	if h.initializing && h.bootDeadline.Before(end) {
		return h.bootDeadline
	}
	return end
}

func (h *Host) wait(reg, mask, want uint32) error {
	start := h.io.Now()
	end := h.controlDeadline(start.Add(500 * time.Millisecond))
	var last uint32
	for n := 0; n < 1000000; n++ {
		last = h.io.Read32(reg)
		if last&mask == want {
			return nil
		}
		if !h.io.Now().Before(end) {
			break
		}
		if n&255 == 255 {
			runtime.Gosched()
		}
	}
	return fmt.Errorf("dwc2: register wait exhausted address=%#x value=%#x mask=%#x want=%#x elapsed=%s", reg, last, mask, want, h.io.Now().Sub(start))
}

func (h *Host) pause(duration time.Duration) error {
	start := h.io.Now()
	end := start.Add(duration)
	if h.initializing && end.After(h.bootDeadline) {
		return fmt.Errorf("dwc2: initialization delay exceeds startup budget")
	}
	for n := 0; n < 1000000; n++ {
		if !h.io.Now().Before(end) {
			return nil
		}
		if n&255 == 255 {
			runtime.Gosched()
		}
	}
	return fmt.Errorf("dwc2: delay poll budget exhausted duration=%s elapsed=%s", duration, h.io.Now().Sub(start))
}

// fail permanently retires this host. No report or channel is reused after
// ambiguity; PIO holds no Go-heap DMA addresses. A fresh boot is required.
func (h *Host) fail(err error) error {
	if h.fault != nil {
		return h.fault
	}
	h.fault = err
	if !h.owned {
		h.retireIRQ(false)
		return err
	}
	if h.io.Read32(gahb)&(1<<5) != 0 {
		// DMA state no longer belongs to this PIO driver. Do not halt or
		// rewrite a channel whose address/ownership is now uncertain.
		h.retireIRQ(false)
		return h.fault
	}
	h.retireIRQ(true)
	h.io.Write32(gintmask, 0)
	// Do not touch a firmware-owned active DMA/channel on admission failure.
	if h.pending.active && h.io.Read32(hcchar)&channelEnable != 0 {
		h.writeChannel("containment", h.io.Read32(hcchar)|channelEnable|channelDisable)
		if halt := h.wait(hcchar, channelEnable, 0); halt != nil {
			h.fault = fmt.Errorf("%w; containment: %v; channel_commands={%s}", err, halt, h.channelCommands)
		}
	}
	return h.fault
}

func (h *Host) portWrite(set, clear uint32) {
	// ENA is write-one-to-disable; connection/enable/overcurrent changes are W1C.
	v := h.io.Read32(hprt) &^ (uint32(1<<1|1<<2|1<<3|1<<5) | clear)
	h.io.Write32(hprt, v|set)
}

func (h *Host) initialize() error {
	id := h.io.Read32(snpsid)
	if id < 0x4f542000 || id >= 0x4f544000 {
		return fmt.Errorf("dwc2: unsupported core ID %#x", id)
	}
	cfg := h.io.Read32(hwcfg2)
	mode := cfg & 7
	if mode == 3 || mode == 4 || mode == 7 || (cfg>>3)&3 == 1 || (cfg>>3)&3 == 3 || cfg&(1<<19) == 0 || h.io.Read32(hwcfg3)>>16 < 256 {
		return fmt.Errorf("dwc2: unsupported host/PIO/FIFO capabilities")
	}
	if h.io.Read32(gusb)&(1<<4|1<<6|1<<3) != 1<<4 {
		return fmt.Errorf("dwc2: firmware ULPI configuration missing")
	}
	if h.io.Read32(gahb)&(1<<5) != 0 {
		return fmt.Errorf("dwc2: firmware DMA still enabled")
	}
	channels := ((cfg >> 14) & 15) + 1
	h.channels = channels
	for n := uint32(0); n < channels; n++ {
		if h.io.Read32(hcchar+n*0x20)&channelEnable != 0 {
			return fmt.Errorf("dwc2: firmware channel still active")
		}
	}
	h.owned = true
	h.io.Write32(gahb, 0) // polling, slave PIO, no global IRQ or DMA
	h.io.Write32(gintmask, 0)
	h.io.Write32(pcgc, 0)
	if err := h.wait(reset, 1<<31, 1<<31); err != nil {
		return err
	}
	h.io.Write32(reset, 1)
	if err := h.wait(reset, 1, 0); err != nil {
		return err
	}
	if err := h.wait(reset, 1<<31, 1<<31); err != nil {
		return err
	}
	if err := h.pause(time.Millisecond); err != nil {
		return err
	}
	h.io.Write32(gusb, (h.io.Read32(gusb)&^uint32(1<<30|1<<15|1<<9|1<<8))|1<<29)
	if err := h.pause(50 * time.Millisecond); err != nil {
		return err
	}
	if err := h.wait(gint, 1, 1); err != nil {
		return err
	}
	h.io.Write32(hcfg, 0) // 30/60 MHz HS PHY; FS/LS operation, no descriptor DMA
	h.io.Write32(rxsize, 128)
	h.io.Write32(nptxsize, 64<<16|128)
	h.io.Write32(ptxsize, 64<<16|192)
	h.io.Write32(reset, 0x10<<6|1<<5|1<<4)
	if err := h.wait(reset, 1<<5|1<<4, 0); err != nil {
		return err
	}
	if h.io.Read32(hprt)&(1<<4) != 0 {
		return fmt.Errorf("dwc2: port overcurrent")
	}
	h.portWrite(1<<12, 0)
	if err := h.pause(100 * time.Millisecond); err != nil {
		return err
	}
	if err := h.wait(hprt, 1, 1); err != nil {
		return err
	}
	h.portWrite(1<<8, 0)
	if err := h.pause(50 * time.Millisecond); err != nil {
		return err
	}
	h.portWrite(0, 1<<8)
	if err := h.wait(hprt, 1|1<<2, 1|1<<2); err != nil {
		return err
	}
	if err := h.pause(10 * time.Millisecond); err != nil {
		return err
	}
	h.speed = (h.io.Read32(hprt) >> 17) & 3
	if h.speed > 2 {
		return fmt.Errorf("dwc2: invalid root speed")
	}
	h.rootSpeed = h.speed
	if h.speed == 0 {
		h.ep0 = 64
	}
	h.io.Write32(gint, 0xffffffff) // retire stale disconnect/port status before enumeration
	interval := uint32(59999)
	if h.rootSpeed == 0 {
		interval = 7499
	}
	h.io.Write32(hfir, interval) // 60 MHz ULPI: HS microframes or FS/LS frames, after enable
	return nil
}

func (h *Host) link() error {
	port := h.io.Read32(hprt)
	if port&(5|1<<12) != 5|1<<12 || port&(1<<4|1<<7|1<<8) != 0 || (port>>17)&3 != h.rootSpeed || h.io.Read32(gint)&(1<<29) != 0 {
		return fmt.Errorf("dwc2: root link disconnected/reset/changed: %#x", port)
	}
	return nil
}
