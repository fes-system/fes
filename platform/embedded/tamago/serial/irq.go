//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later

package serial

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/gic"
)

var (
	rxRing    Ring
	txRing    TXRing
	txDrainMu sync.Mutex
	rxReady   = make(chan struct{}, 1)
	rxBytes   atomic.Uint64
	rxErrors  ErrorCounters
	irqActive atomic.Bool
	irqCount  atomic.Uint64
)

// Read returns the next received console byte without blocking.
// When EnableIRQ is active it pops from the interrupt-fed ring buffer;
// otherwise it polls the UART RX register directly. Parity/framing/break bytes
// are discarded; ErrOverrun is counted in ConsoleStats() while preserving valid bytes.
func Read() (byte, bool) {
	if irqActive.Load() {
		return rxRing.Pop()
	}
	for i := 0; i < ringSize; i++ {
		b, ok, errs := readRawStatus()
		rxErrors.Record(errs)
		if !ok {
			if errs == 0 {
				return 0, false
			}
			continue
		}
		if errs.Corrupt() {
			continue
		}
		rxBytes.Add(1)
		return b, true
	}
	return 0, false
}

// Ready returns a channel signalled (non-blocking, buffered 1) whenever an RX
// interrupt buffers new bytes. Callers can select on Ready() to wake directly
// from WFI instead of waiting for a polling timer.
func Ready() <-chan struct{} { return rxReady }

// IRQCount returns the number of console UART RX interrupts handled since EnableIRQ.
func IRQCount() uint64 { return irqCount.Load() }

// Dropped returns the number of RX bytes dropped because the ring buffer was full.
func Dropped() uint32 { return rxRing.Dropped() }

// ConsoleStats returns cumulative console UART interrupt, RX byte, ring-drop,
// and receive line-error counters.
func ConsoleStats() Stats {
	overrun, parity, framing, brk := rxErrors.Snapshot()
	return Stats{
		IRQCount:  irqCount.Load(),
		RXBytes:   rxBytes.Load(),
		RXDropped: rxRing.Dropped(),
		Overrun:   overrun,
		Parity:    parity,
		Framing:   framing,
		Break:     brk,
	}
}

// EnableIRQ routes the console UART's RX SPI through g into a fixed 256-byte
// ring buffer. Call after g.Init(); g.Serve must run to dispatch interrupts.
func EnableIRQ(g *gic.Controller) error {
	if g == nil {
		return errors.New("serial: nil GIC controller")
	}
	id, err := consoleIRQ()
	if err != nil {
		return err
	}
	if id >= g.Lines() {
		return gic.ErrInvalidConfig
	}

	disableHWIRQ()
	g.Disable(id)
	rxRing.Reset()
	txRing.Reset()
	rxErrors.Reset()
	rxBytes.Store(0)
	irqCount.Store(0)
	select {
	case <-rxReady:
	default:
	}

	g.Register(id, handleRXIRQ)
	irqActive.Store(true)
	drainFIFO()
	clearHWIRQ()
	g.Enable(id)
	enableHWIRQ()
	return nil
}

// DisableIRQ flushes any queued TX bytes, masks the console UART's interrupts
// in both the peripheral and GIC, and returns Read() to direct hardware polling.
func DisableIRQ(g *gic.Controller) {
	FlushTX()
	disableHWIRQ()
	if g != nil {
		if id, err := consoleIRQ(); err == nil {
			g.Disable(id)
			g.Register(id, nil)
		}
	}
	irqActive.Store(false)
}

// WriteTXAsync atomically enqueues a complete line for IRQ-driven TX draining.
// It returns false without queuing when IRQ mode is inactive or the 4 KiB
// ring cannot fit the entire slice.
func WriteTXAsync(p []byte) bool {
	if !irqActive.Load() {
		return false
	}
	if !txRing.WriteAtomic(p) {
		return false
	}
	DrainTX()
	return true
}

// PendingTX returns the number of bytes queued in the async TX ring.
func PendingTX() int {
	return txRing.Len()
}

// DrainTX pushes queued bytes into the console UART until empty or the hardware
// transmitter reports busy, enabling or masking the HW TX-empty interrupt.
func DrainTX() int {
	txDrainMu.Lock()
	defer txDrainMu.Unlock()
	written := 0
	for i := 0; i < txRingSize; i++ {
		b, ok := txRing.Peek()
		if !ok {
			break
		}
		if !writeTXRaw(b) {
			break
		}
		txRing.Consume(1)
		written++
	}
	if irqActive.Load() {
		setTXIRQ(txRing.Len() > 0)
	}
	return written
}

// FlushTX waits (bounded) for all queued async TX bytes to drain cleanly so
// synchronous callers never interleave console output mid-line.
func FlushTX() {
	deadline := time.Now().Add(2 * time.Second)
	for PendingTX() > 0 {
		DrainTX()
		if PendingTX() == 0 || time.Now().After(deadline) {
			return
		}
		runtime.Gosched()
		time.Sleep(250 * time.Microsecond)
	}
}

func handleRXIRQ() {
	irqCount.Add(1)
	clearHWIRQ()
	drainFIFO()
	DrainTX()
}

func drainFIFO() {
	got := false
	for i := 0; i < ringSize; i++ {
		b, ok, errs := readRawStatus()
		rxErrors.Record(errs)
		if !ok {
			if errs == 0 {
				break
			}
			continue
		}
		if errs.Corrupt() {
			continue
		}
		rxBytes.Add(1)
		rxRing.Push(b)
		got = true
	}
	if got {
		select {
		case rxReady <- struct{}{}:
		default:
		}
	}
}
