// SPDX-License-Identifier: GPL-3.0-or-later

// Package fpgairq provides a host-testable FPGA-to-HPS doorbell and VSync
// wakeup dispatcher over an ARM GICv3 controller (Agilex 5 f2s_irq lines
// 0..63 mapped to SPI INTIDs 48..111).
//
// Each claimed line exposes a coalesced wakeup channel (Ready), blocking
// Wait/WaitTimeout helpers that allow TamaGo's WFI idle governor to sleep
// between hardware events, and a YieldFunc adapter pluggable into
// scanout.ReaderLimits.Yield, scanout.MenuLimits.Yield, and computer.Limits.Yield.
package fpgairq

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/gic"
)

// Agilex 5 FPGA-to-HPS GIC-600 SPI range (socfpga_agilex5.dtsi).
const (
	BaseSPI   uint32 = 48 // SPI 16 (IRQFPGA2HPS0)
	LineCount uint32 = 64 // 64 lines: 0..63 -> INTIDs 48..111
)

// Trigger selects edge-triggered or level-sensitive SPI sensing.
type Trigger uint8

const (
	// Edge selects rising-edge-triggered interrupts.
	Edge Trigger = iota
	// Level selects active-high level-sensitive interrupts. Callers must
	// supply Config.Ack to clear the FPGA interrupt source inside the handler.
	Level
)

// String returns the human-readable trigger mode name.
func (t Trigger) String() string {
	switch t {
	case Edge:
		return "edge"
	case Level:
		return "level"
	default:
		return fmt.Sprintf("Trigger(%d)", uint8(t))
	}
}

// DoorbellStats summarizes the configuration, live status, and cumulative
// interrupt and wait-helper telemetry of a Doorbell.
type DoorbellStats struct {
	Line    uint32
	IRQ     uint32
	Trigger Trigger
	Active  bool
	Count   uint64
	// Coalesced counts interrupts that arrived while Ready() already held a pending signal.
	Coalesced uint64
	// WaitWakeups counts wakeups consumed through Wait, WaitTimeout, YieldFunc,
	// and YieldOrFallback (excludes direct receives from Ready()).
	WaitWakeups uint64
	// Timeouts counts bounded wait expirations in WaitTimeout(>0), YieldFunc(>0),
	// and YieldOrFallback(>0).
	Timeouts uint64
	// Canceled counts Wait calls aborted due to context cancellation or deadline.
	Canceled uint64
}

var (
	// ErrInvalidConfig is returned when a GIC controller, line index, or trigger config is invalid.
	ErrInvalidConfig = errors.New("fpgairq: invalid configuration")
	// ErrLineInUse is returned when opening an FPGA IRQ line that is already claimed.
	ErrLineInUse = errors.New("fpgairq: line already claimed")
	// ErrClosed is returned when operating on a closed dispatcher or doorbell.
	ErrClosed = errors.New("fpgairq: closed")
)

// Config configures one FPGA-to-HPS doorbell line.
type Config struct {
	// Line is the FPGA-to-HPS line index in [0, LineCount).
	Line uint32
	// Trigger selects Edge or Level sensing. Level requires a non-nil Ack.
	Trigger Trigger
	// Ack clears the hardware interrupt source inside the GIC handler while
	// holding the doorbell's IRQ lock. Required when Trigger == Level.
	Ack func()
	// OnEvent is an optional non-blocking callback invoked after Ack and
	// count increment, outside the doorbell lock.
	OnEvent func(count uint64)
}

var (
	claimsMu         sync.Mutex
	controllerClaims = make(map[*gic.Controller]map[uint32]*Doorbell)
)

// Dispatcher owns registration of FPGA-to-HPS SPI lines (48..111) on a GICv3
// controller. Line ownership is coordinated across all Dispatcher instances
// attached to the same Controller so two callers cannot claim the same SPI.
type Dispatcher struct {
	mu       sync.Mutex
	gic      *gic.Controller
	maxLines uint32
	closed   bool
	lines    map[uint32]*Doorbell
}

// New creates a Dispatcher bound to an initialized GICv3 controller.
func New(g *gic.Controller) (*Dispatcher, error) {
	if g == nil || g.Lines() <= BaseSPI {
		return nil, ErrInvalidConfig
	}
	avail := g.Lines() - BaseSPI
	if avail > LineCount {
		avail = LineCount
	}
	return &Dispatcher{
		gic:      g,
		maxLines: avail,
		lines:    make(map[uint32]*Doorbell),
	}, nil
}

// LineCount reports how many FPGA-to-HPS lines this controller can address (up to 64).
func (p *Dispatcher) LineCount() uint32 { return p.maxLines }

// ActiveCount reports how many FPGA-to-HPS doorbells are currently open.
func (p *Dispatcher) ActiveCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.lines)
}

// Stats returns a snapshot of telemetry for all currently open doorbells,
// sorted by FPGA-to-HPS line index.
func (p *Dispatcher) Stats() []DoorbellStats {
	p.mu.Lock()
	open := make([]*Doorbell, 0, len(p.lines))
	for _, d := range p.lines {
		open = append(open, d)
	}
	p.mu.Unlock()

	out := make([]DoorbellStats, len(open))
	for i, d := range open {
		out[i] = d.Stats()
	}
	slices.SortFunc(out, func(a, b DoorbellStats) int {
		return cmp.Compare(a.Line, b.Line)
	})
	return out
}

// Open exclusively claims cfg.Line, configures its GIC SPI sensing, clears any
// stale pending state, registers its handler, and unmasks the SPI.
func (p *Dispatcher) Open(cfg Config) (*Doorbell, error) {
	if cfg.Line >= p.maxLines {
		return nil, fmt.Errorf("%w: line %d >= %d", ErrInvalidConfig, cfg.Line, p.maxLines)
	}
	if cfg.Trigger != Edge && cfg.Trigger != Level {
		return nil, fmt.Errorf("%w: unknown trigger %d", ErrInvalidConfig, cfg.Trigger)
	}
	if cfg.Trigger == Level && cfg.Ack == nil {
		return nil, fmt.Errorf("%w: level-sensitive line requires Ack callback", ErrInvalidConfig)
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, ErrClosed
	}

	claimsMu.Lock()
	defer claimsMu.Unlock()
	byLine := controllerClaims[p.gic]
	if _, exists := byLine[cfg.Line]; exists {
		return nil, fmt.Errorf("%w: line %d", ErrLineInUse, cfg.Line)
	}

	irqID := BaseSPI + cfg.Line
	d := &Doorbell{
		disp:    p,
		gic:     p.gic,
		line:    cfg.Line,
		irq:     irqID,
		trigger: cfg.Trigger,
		ack:     cfg.Ack,
		onEvent: cfg.OnEvent,
		ready:   make(chan struct{}, 1),
		closed:  make(chan struct{}),
	}
	d.active.Store(true)
	if byLine == nil {
		byLine = make(map[uint32]*Doorbell)
		controllerClaims[p.gic] = byLine
	}
	byLine[cfg.Line] = d
	p.lines[cfg.Line] = d

	p.gic.Disable(irqID)
	p.gic.ClearPending(irqID)
	p.gic.SetEdge(irqID, cfg.Trigger == Edge)
	p.gic.Register(irqID, d.handleIRQ)
	p.gic.Enable(irqID)
	return d, nil
}

// DirectSlotIRQ represents an FPGA-to-HPS SPI line (48..111) exclusively
// claimed for direct routing to a secondary App Core slot (bypassing Core 0).
type DirectSlotIRQ struct {
	disp        *Dispatcher
	gic         *gic.Controller
	line        uint32
	irq         uint32
	targetMPIDR uint64
	trigger     Trigger
	closed      atomic.Bool
}

// Line returns the FPGA-to-HPS line index (0..63).
func (d *DirectSlotIRQ) Line() uint32 { return d.line }

// IRQ returns the GICv3 SPI INTID (48..111).
func (d *DirectSlotIRQ) IRQ() uint32 { return d.irq }

// TargetMPIDR returns the secondary CPU affinity receiving this SPI.
func (d *DirectSlotIRQ) TargetMPIDR() uint64 { return d.targetMPIDR }

// Close masks and clears the SPI, re-routes it back to Core 0, and releases
// the controller-wide line claim. Idempotent.
func (d *DirectSlotIRQ) Close() error {
	if d == nil || d.closed.Swap(true) {
		return nil
	}
	d.gic.Disable(d.irq)
	d.gic.ClearPending(d.irq)
	d.gic.RouteSPI(d.irq, d.gic.PrimaryMPIDR())

	claimsMu.Lock()
	if byLine := controllerClaims[d.gic]; byLine != nil {
		if existing, ok := byLine[d.line]; ok && existing == nil {
			delete(byLine, d.line)
			if len(byLine) == 0 {
				delete(controllerClaims, d.gic)
			}
		}
	}
	claimsMu.Unlock()
	return nil
}

// OpenDirectSlot exclusively claims line, configures its sensing, routes
// BaseSPI+line (48..111) directly to targetMPIDR, and unmasks it in GICD.
func (p *Dispatcher) OpenDirectSlot(line uint32, trigger Trigger, targetMPIDR uint64) (*DirectSlotIRQ, error) {
	if line >= p.maxLines {
		return nil, fmt.Errorf("%w: line %d >= %d", ErrInvalidConfig, line, p.maxLines)
	}
	if trigger != Edge && trigger != Level {
		return nil, fmt.Errorf("%w: unknown trigger %d", ErrInvalidConfig, trigger)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, ErrClosed
	}

	claimsMu.Lock()
	defer claimsMu.Unlock()
	byLine := controllerClaims[p.gic]
	if _, exists := byLine[line]; exists {
		return nil, fmt.Errorf("%w: line %d", ErrLineInUse, line)
	}
	if byLine == nil {
		byLine = make(map[uint32]*Doorbell)
		controllerClaims[p.gic] = byLine
	}
	// Reserve with nil sentinel so neither Open nor OpenDirectSlot can double-claim.
	byLine[line] = nil

	irqID := BaseSPI + line
	p.gic.Disable(irqID)
	p.gic.ClearPending(irqID)
	p.gic.SetEdge(irqID, trigger == Edge)
	p.gic.EnableSPIFor(irqID, targetMPIDR)

	return &DirectSlotIRQ{
		disp:        p,
		gic:         p.gic,
		line:        line,
		irq:         irqID,
		targetMPIDR: targetMPIDR,
		trigger:     trigger,
	}, nil
}

// Close masks, clears, and unregisters all open doorbells, waits for any
// in-flight handlers to finish, and prevents future Open calls.
func (p *Dispatcher) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	open := make([]*Doorbell, 0, len(p.lines))
	for _, d := range p.lines {
		open = append(open, d)
	}
	p.mu.Unlock()

	for _, d := range open {
		_ = d.Close()
	}
	return nil
}

// Doorbell represents one claimed FPGA-to-HPS IRQ wakeup channel.
type Doorbell struct {
	disp    *Dispatcher
	gic     *gic.Controller
	line    uint32
	irq     uint32
	trigger Trigger
	ready   chan struct{}
	closed  chan struct{}

	closeMu   sync.Mutex
	irqMu     sync.Mutex
	wg        sync.WaitGroup
	active    atomic.Bool
	ack       func()
	onEvent   func(count uint64)
	count     atomic.Uint64
	coalesced atomic.Uint64
	wakeups   atomic.Uint64
	timeouts  atomic.Uint64
	canceled  atomic.Uint64
}

// Line returns the FPGA-to-HPS line index (0..63).
func (d *Doorbell) Line() uint32 { return d.line }

// IRQ returns the GICv3 SPI INTID (48..111).
func (d *Doorbell) IRQ() uint32 { return d.irq }

// Ready returns a capacity-1 coalesced notification channel pulsed on each IRQ.
func (d *Doorbell) Ready() <-chan struct{} { return d.ready }

// Count returns the total number of interrupts handled on this doorbell.
func (d *Doorbell) Count() uint64 { return d.count.Load() }

// Stats returns a snapshot of the doorbell's configuration, active status, and
// cumulative interrupt and wait-helper counters.
func (d *Doorbell) Stats() DoorbellStats {
	return DoorbellStats{
		Line:        d.line,
		IRQ:         d.irq,
		Trigger:     d.trigger,
		Active:      d.active.Load(),
		Count:       d.count.Load(),
		Coalesced:   d.coalesced.Load(),
		WaitWakeups: d.wakeups.Load(),
		Timeouts:    d.timeouts.Load(),
		Canceled:    d.canceled.Load(),
	}
}

// TriggerPending sets the bound SPI pending in GICD_ISPENDR (for self-tests
// and software wakeup verification). No-op once closed.
func (d *Doorbell) TriggerPending() {
	d.irqMu.Lock()
	defer d.irqMu.Unlock()
	if !d.active.Load() {
		return
	}
	d.gic.SetPending(d.irq)
}

// Wait blocks until an IRQ arrives on this doorbell, ctx is canceled, or the
// doorbell is closed. Parking in Wait lets TamaGo's WFI idle governor sleep.
func (d *Doorbell) Wait(ctx context.Context) error {
	if !d.active.Load() {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		d.canceled.Add(1)
		return err
	}
	select {
	case <-d.ready:
		d.wakeups.Add(1)
		return nil
	case <-d.closed:
		return ErrClosed
	case <-ctx.Done():
		d.canceled.Add(1)
		return ctx.Err()
	}
}

// WaitTimeout blocks until an IRQ arrives or timeout elapses, returning true
// if a doorbell event woke the caller.
func (d *Doorbell) WaitTimeout(timeout time.Duration) bool {
	if !d.active.Load() {
		return false
	}
	if timeout <= 0 {
		select {
		case <-d.ready:
			d.wakeups.Add(1)
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-d.ready:
		d.wakeups.Add(1)
		return true
	case <-d.closed:
		return false
	case <-timer.C:
		d.timeouts.Add(1)
		return false
	}
}

// YieldFunc returns a bounded wakeup function directly compatible with
// scanout.ReaderLimits.Yield, scanout.MenuLimits.Yield, and computer.Limits.Yield.
// Each call wakes immediately when the doorbell fires, or returns after maxWait.
func (d *Doorbell) YieldFunc(maxWait time.Duration) func() {
	return func() {
		if maxWait <= 0 {
			select {
			case <-d.ready:
				d.wakeups.Add(1)
			default:
				runtime.Gosched()
			}
			return
		}
		if !d.active.Load() {
			runtime.Gosched()
			return
		}
		timer := time.NewTimer(maxWait)
		defer timer.Stop()
		select {
		case <-d.ready:
			d.wakeups.Add(1)
		case <-d.closed:
		case <-timer.C:
			d.timeouts.Add(1)
		}
	}
}

// YieldOrFallback returns a bounded yield function that wakes immediately when
// db fires or returns after maxWait, falling back to fallback (or runtime.Gosched
// when fallback is nil) whenever db is nil, closed, or maxWait <= 0.
func YieldOrFallback(db *Doorbell, maxWait time.Duration, fallback func()) func() {
	if fallback == nil {
		fallback = runtime.Gosched
	}
	if db == nil || maxWait <= 0 {
		return fallback
	}
	return func() {
		if !db.active.Load() {
			fallback()
			return
		}
		timer := time.NewTimer(maxWait)
		defer timer.Stop()
		select {
		case <-db.ready:
			db.wakeups.Add(1)
		case <-db.closed:
			fallback()
		case <-timer.C:
			db.timeouts.Add(1)
		}
	}
}

// Close masks and unregisters the SPI, waits for any in-flight IRQ handler and
// OnEvent callback to finish, releases the controller-wide line claim, and
// unblocks any callers parked in Wait or YieldFunc. Idempotent. Callbacks must
// not call Close synchronously.
func (d *Doorbell) Close() error {
	d.closeMu.Lock()
	defer d.closeMu.Unlock()

	d.irqMu.Lock()
	if !d.active.Swap(false) {
		d.irqMu.Unlock()
		return nil
	}
	d.gic.Disable(d.irq)
	d.gic.ClearPending(d.irq)
	d.gic.Register(d.irq, nil)
	d.ack = nil
	d.onEvent = nil
	close(d.closed)
	d.irqMu.Unlock()

	// Drain any in-flight handleIRQ (including count update, ready pulse, and
	// OnEvent callback) before releasing the line claim or returning.
	d.wg.Wait()

	d.disp.mu.Lock()
	if d.disp.lines[d.line] == d {
		delete(d.disp.lines, d.line)
	}
	claimsMu.Lock()
	if byLine := controllerClaims[d.gic]; byLine[d.line] == d {
		delete(byLine, d.line)
		if len(byLine) == 0 {
			delete(controllerClaims, d.gic)
		}
	}
	claimsMu.Unlock()
	d.disp.mu.Unlock()
	return nil
}

func (d *Doorbell) handleIRQ() {
	d.irqMu.Lock()
	if !d.active.Load() {
		d.irqMu.Unlock()
		return
	}
	ack := d.ack
	onEvent := d.onEvent
	if ack != nil {
		ack()
	}
	d.wg.Add(1)
	d.irqMu.Unlock()
	defer d.wg.Done()

	n := d.count.Add(1)
	select {
	case d.ready <- struct{}{}:
	default:
		d.coalesced.Add(1)
	}
	if onEvent != nil {
		onEvent(n)
	}
}
