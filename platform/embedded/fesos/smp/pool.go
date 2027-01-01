// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/psci"
)

var (
	// ErrPoolClosed is returned after Shutdown has retired the worker pool.
	ErrPoolClosed = errors.New("smp: worker pool is closed")
	// ErrWorkerRange is returned when a caller addresses an invalid worker slot.
	ErrWorkerRange = errors.New("smp: worker index out of range")
	// ErrWorkerOffline is returned when dispatching to an offline worker.
	ErrWorkerOffline = errors.New("smp: worker is offline")
	// ErrWorkerBusy is returned when dispatching while a previous job is in flight.
	ErrWorkerBusy = errors.New("smp: worker already has a pending job")
)

const (
	defaultBootTimeout     = 250 * time.Millisecond
	defaultShutdownTimeout = 250 * time.Millisecond
)

// WorkerStatus reports the state and counters of one worker CPU slot.
type WorkerStatus struct {
	Index         int
	Info          CPUInfo
	JobsCompleted uint64
	FaultESR      uint64
	FaultELR      uint64
	FaultFAR      uint64
}

// Backend supplies low-level hardware or host-test primitives for a Pool.
type Backend interface {
	Primary() CPUInfo
	Slots() ([]*workerSlot, []uintptr)
	BootConfig() (ttbr0, tcr, mair, sctlr, vbar, conduit uint64)
	EntryPoint() uintptr
	CleanRange(addr, size uintptr)
	CPUOn(targetMPIDR, entryPoint, slotAddr uint64) error
	AffinityInfo(targetMPIDR uint64) (psci.AffinityState, error)
	SendEvent()
	WindowWriteFence()
	ExecLocal(k Kernel, arg0, arg1, arg2, arg3 uint64) uint64
	Now() time.Time
}

// Pool coordinates CPU 0 and up to MaxWorkers bare-metal worker CPUs.
type Pool struct {
	mu      sync.Mutex
	backend Backend
	primary CPUInfo
	slots   []*workerSlot
	stacks  []uintptr
	pending []uint64
	active   []bool
	leased   []bool
	booted   []bool
	closed   bool
	activeSlots *SlotSession
	rgbaArgs        RGBAToXRGBArgs
	rgbaDualArgs    RGBAToXRGBDualArgs
	overlayConvArgs CpuHdmiOverlayConvertArgs
	compositeArgs   CpuHdmiCompositeBandArgs
	compositeArgsB  CpuHdmiCompositeBandArgs
	dualNextWorker  uint64

	bootTimeout     time.Duration
	shutdownTimeout time.Duration
}

// NewPool creates an unstarted Pool over backend.
func NewPool(backend Backend) (*Pool, error) {
	if backend == nil {
		return nil, errors.New("smp: nil backend")
	}
	slots, stacks := backend.Slots()
	if len(slots) == 0 || len(slots) != len(stacks) || len(slots) > MaxWorkers {
		return nil, errors.New("smp: invalid worker slot configuration")
	}
	return &Pool{
		backend:         backend,
		primary:         backend.Primary(),
		slots:           slots,
		stacks:          stacks,
		pending:         make([]uint64, len(slots)),
		active:          make([]bool, len(slots)),
		leased:          make([]bool, len(slots)),
		booted:          make([]bool, len(slots)),
		bootTimeout:     defaultBootTimeout,
		shutdownTimeout: defaultShutdownTimeout,
	}, nil
}

// Start powers on secondary CPUs for targets via PSCI_CPU_ON. Firmware rejections
// such as ErrDenied, ErrUnsupported, or ErrInvalidParameters skip the target
// cleanly so single-core profiles continue without error. Returns online worker count.
func (p *Pool) Start(targets []uint64) (int, error) {
	if p == nil {
		return 0, errors.New("smp: nil pool")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, ErrPoolClosed
	}

	ttbr0, tcr, mair, sctlr, vbar, conduit := p.backend.BootConfig()
	entry := uint64(p.backend.EntryPoint())
	primaryAff := p.primary.MPIDR & mpidrAffMask

	slotIdx := p.OnlineCount()
	for _, rawTarget := range targets {
		if slotIdx >= len(p.slots) {
			break
		}
		target := rawTarget & mpidrAffMask
		if target == primaryAff || p.hasTargetLocked(target) {
			continue
		}
		slot := p.slots[slotIdx]
		*slot = workerSlot{
			ttbr0:       ttbr0,
			tcr:         tcr,
			mair:        mair,
			sctlr:       sctlr,
			vbar:        vbar,
			stackTop:    uint64(p.stacks[slotIdx]),
			conduit:     conduit,
			targetMPIDR: target,
		}
		slotAddr := uintptr(unsafe.Pointer(slot))
		p.backend.CleanRange(slotAddr, unsafe.Sizeof(*slot))

		if err := p.backend.CPUOn(target, entry, uint64(slotAddr)); err != nil {
			if errors.Is(err, psci.ErrDenied) || errors.Is(err, psci.ErrUnsupported) ||
				errors.Is(err, psci.ErrInvalidParameters) || errors.Is(err, psci.ErrAlreadyOn) ||
				errors.Is(err, psci.ErrOnPending) {
				*slot = workerSlot{}
				continue
			}
			return p.OnlineCount(), fmt.Errorf("smp: CPU_ON %#x: %w", target, err)
		}

		p.booted[slotIdx] = true
		p.pending[slotIdx] = 0
		if err := p.waitOnlineLocked(slotIdx); err != nil {
			return p.OnlineCount(), err
		}
		p.active[slotIdx] = true
		slotIdx++
	}
	return p.OnlineCount(), nil
}

func (p *Pool) hasTargetLocked(aff uint64) bool {
	for i, s := range p.slots {
		if p.active[i] && s.targetMPIDR&mpidrAffMask == aff {
			return true
		}
	}
	return false
}

func (p *Pool) waitOnlineLocked(idx int) error {
	slot := p.slots[idx]
	deadline := p.backend.Now().Add(p.bootTimeout)
	for {
		switch slot.state.Load() {
		case StateOnline:
			return nil
		case StateFaulted:
			return fmt.Errorf("smp: worker %d (%#x) faulted during boot: ESR=%#x ELR=%#x FAR=%#x",
				idx, slot.targetMPIDR, slot.faultESR, slot.faultELR, slot.faultFAR)
		}
		if !p.backend.Now().Before(deadline) {
			return fmt.Errorf("smp: timed out waiting for worker %d (%#x) to come online",
				idx, slot.targetMPIDR)
		}
		runtime.Gosched()
	}
}

// Primary returns CPU 0 identity observed at pool creation.
func (p *Pool) Primary() CPUInfo {
	if p == nil {
		return CPUInfo{}
	}
	return p.primary
}

// OnlineCount returns the number of currently online secondary worker CPUs.
func (p *Pool) OnlineCount() int {
	if p == nil {
		return 0
	}
	n := 0
	for _, slot := range p.slots {
		if slot.state.Load() == StateOnline {
			n++
		}
	}
	return n
}

// Workers returns a snapshot of every configured worker slot.
func (p *Pool) Workers() []WorkerStatus {
	if p == nil {
		return nil
	}
	out := make([]WorkerStatus, len(p.slots))
	for i, slot := range p.slots {
		st := slot.state.Load()
		midr := atomic.LoadUint64(&slot.midr)
		mpidr := atomic.LoadUint64(&slot.mpidr) & mpidrAffMask
		bootEL := atomic.LoadUint64(&slot.bootEL)
		imp, part := DecodeMIDR(midr)
		out[i] = WorkerStatus{
			Index: i,
			Info: CPUInfo{
				MPIDR:       mpidr,
				MIDR:        midr,
				Implementer: imp,
				Part:        part,
				BootEL:      uint8(bootEL),
				Online:      st == StateOnline,
			},
			JobsCompleted: slot.jobsCompleted.Load(),
			FaultESR:      atomic.LoadUint64(&slot.faultESR),
			FaultELR:      atomic.LoadUint64(&slot.faultELR),
			FaultFAR:      atomic.LoadUint64(&slot.faultFAR),
		}
	}
	return out
}

// CortexA76Workers returns the indices of online workers advertising Cortex-A76 (0x41/0xD0B).
func (p *Pool) CortexA76Workers() []int {
	if p == nil {
		return nil
	}
	var out []int
	for i, slot := range p.slots {
		if slot.state.Load() == StateOnline && IsCortexA76(atomic.LoadUint64(&slot.midr)) {
			out = append(out, i)
		}
	}
	return out
}

// Dispatch submits a single non-blocking kernel job to workerIdx.
func (p *Pool) Dispatch(workerIdx int, k Kernel, arg0, arg1, arg2, arg3 uint64) error {
	if p == nil || p.closed {
		return ErrPoolClosed
	}
	if workerIdx < 0 || workerIdx >= len(p.slots) {
		return ErrWorkerRange
	}
	slot := p.slots[workerIdx]
	switch slot.state.Load() {
	case StateOnline:
	case StateFaulted:
		return fmt.Errorf("smp: worker %d faulted: ESR=%#x ELR=%#x FAR=%#x",
			workerIdx, slot.faultESR, slot.faultELR, slot.faultFAR)
	default:
		return ErrWorkerOffline
	}
	nextSeq := p.pending[workerIdx] + 1
	if slot.doneSeq.Load() != p.pending[workerIdx] {
		return ErrWorkerBusy
	}
	slot.cmd = cmdRun
	slot.fn = uint64(k.Entry)
	slot.arg0 = arg0
	slot.arg1 = arg1
	slot.arg2 = arg2
	slot.arg3 = arg3
	p.pending[workerIdx] = nextSeq
	slot.jobSeq.Store(nextSeq)
	p.backend.SendEvent()
	return nil
}

// Wait blocks until the outstanding job submitted to workerIdx completes or faults.
// It polls: a WFE here would stop all of FesOS until the job is done, because
// every goroutine runs on CPU 0.
func (p *Pool) Wait(workerIdx int) (uint64, error) {
	if p == nil {
		return 0, ErrPoolClosed
	}
	if workerIdx < 0 || workerIdx >= len(p.slots) {
		return 0, ErrWorkerRange
	}
	slot := p.slots[workerIdx]
	want := p.pending[workerIdx]
	for {
		if slot.doneSeq.Load() == want {
			return atomic.LoadUint64(&slot.result), nil
		}
		if slot.state.Load() == StateFaulted {
			return 0, fmt.Errorf("smp: worker %d faulted: ESR=%#x ELR=%#x FAR=%#x",
				workerIdx, atomic.LoadUint64(&slot.faultESR),
				atomic.LoadUint64(&slot.faultELR), atomic.LoadUint64(&slot.faultFAR))
		}
		runtime.Gosched()
	}
}

// ParallelBands partitions [0, totalRows) across online workers plus CPU 0,
// runs band 0 synchronously on CPU 0, and waits for every dispatched worker.
// When no secondary workers are online or totalRows < minRowsPerWorker*2, the
// entire range executes on CPU 0.
func (p *Pool) ParallelBands(totalRows, minRowsPerWorker int, makeJob func(yBegin, yEnd int) (Kernel, uint64, uint64, uint64, uint64)) error {
	if totalRows <= 0 {
		return nil
	}
	if p == nil {
		return ErrPoolClosed
	}
	if makeJob == nil {
		return errors.New("smp: nil band job constructor")
	}
	if minRowsPerWorker < 1 {
		minRowsPerWorker = 1
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	return p.parallelBandsLocked(totalRows, minRowsPerWorker, makeJob)
}

func (p *Pool) parallelBandsLocked(totalRows, minRowsPerWorker int, makeJob func(yBegin, yEnd int) (Kernel, uint64, uint64, uint64, uint64)) error {
	if p.closed {
		return ErrPoolClosed
	}

	online := make([]int, 0, len(p.slots))
	for i, slot := range p.slots {
		if slot.state.Load() == StateOnline && !p.leased[i] {
			online = append(online, i)
		}
	}

	workers := len(online)
	if workers == 0 || totalRows < minRowsPerWorker*2 {
		k, a0, a1, a2, a3 := makeJob(0, totalRows)
		p.backend.ExecLocal(k, a0, a1, a2, a3)
		p.backend.WindowWriteFence()
		return nil
	}

	maxWorkers := totalRows/minRowsPerWorker - 1
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	if workers > maxWorkers {
		workers = maxWorkers
	}
	bands := workers + 1

	dispatched := make([]int, 0, workers)
	for b := 1; b < bands; b++ {
		yBegin := (b * totalRows) / bands
		yEnd := ((b + 1) * totalRows) / bands
		if yEnd <= yBegin {
			continue
		}
		k, a0, a1, a2, a3 := makeJob(yBegin, yEnd)
		idx := online[b-1]
		if err := p.Dispatch(idx, k, a0, a1, a2, a3); err != nil {
			// Finish any already dispatched workers before returning.
			for _, w := range dispatched {
				_, _ = p.Wait(w)
			}
			return err
		}
		dispatched = append(dispatched, idx)
	}

	y0End := totalRows / bands
	k, a0, a1, a2, a3 := makeJob(0, y0End)
	p.backend.ExecLocal(k, a0, a1, a2, a3)
	p.backend.WindowWriteFence()

	var firstErr error
	for _, idx := range dispatched {
		if _, err := p.Wait(idx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ConvertRGBAToXRGB converts a width x height RGBA8888 rectangle at srcBase
// into opaque little-endian XRGB8888 at dstBase using a single online worker
// CPU (Cortex-A76 preferred, round-robin) while CPU 0 waits quietly so
// concurrent DDR writes never starve FPGA HDMI scanout bursts.
func (p *Pool) ConvertRGBAToXRGB(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, width, height int) error {
	if p == nil {
		return ErrPoolClosed
	}
	if width <= 0 || height <= 0 {
		return nil
	}
	if srcBase == 0 || dstBase == 0 || srcStride < width*4 || dstStride < width*4 {
		return errors.New("smp: invalid RGBA conversion geometry or buffer")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rgbaArgs = RGBAToXRGBArgs{
		Src:       uint64(srcBase),
		Dst:       uint64(dstBase),
		SrcStride: uint64(srcStride),
		DstStride: uint64(dstStride),
		Width:     uint64(width),
		Height:    uint64(height),
	}
	err := p.runSingleWorkerLocked(KernelRGBAToXRGB(), uint64(uintptr(unsafe.Pointer(&p.rgbaArgs))))
	runtime.KeepAlive(p)
	return err
}

// CopyBytes copies n bytes (n must be a non-negative 4-byte word multiple) from
// src to dst using a single online worker CPU (Cortex-A76 preferred, round-robin)
// while CPU 0 waits quietly so concurrent DDR traffic never starves scanout.
func (p *Pool) CopyBytes(dst, src uintptr, n int) error {
	if p == nil {
		return ErrPoolClosed
	}
	if n == 0 {
		return nil
	}
	if dst == 0 || src == 0 || n < 0 || n&3 != 0 {
		return errors.New("smp: invalid word-multiple copy geometry or buffer")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	words := uint64(n / 4)
	if target := p.pickDualWorkerLocked(); target >= 0 {
		if err := p.Dispatch(target, KernelCopyWords(), uint64(dst), uint64(src), words, 0); err != nil {
			return err
		}
		_, err := p.Wait(target)
		return err
	}
	p.backend.ExecLocal(KernelCopyWords(), uint64(dst), uint64(src), words, 0)
	p.backend.WindowWriteFence()
	return nil
}

func (p *Pool) runSingleWorkerLocked(kernel Kernel, arg0 uint64) error {
	if p.closed {
		return ErrPoolClosed
	}
	var err error
	if target := p.pickDualWorkerLocked(); target >= 0 {
		if err = p.Dispatch(target, kernel, arg0, 0, 0, 0); err == nil {
			_, err = p.Wait(target)
		}
	} else {
		p.backend.ExecLocal(kernel, arg0, 0, 0, 0)
		p.backend.WindowWriteFence()
	}
	return err
}

func (p *Pool) pickDualWorkerLocked() int {
	a76 := make([]int, 0, len(p.slots))
	online := make([]int, 0, len(p.slots))
	for i, slot := range p.slots {
		if slot.state.Load() != StateOnline || p.leased[i] {
			continue
		}
		online = append(online, i)
		if IsCortexA76(atomic.LoadUint64(&slot.midr)) {
			a76 = append(a76, i)
		}
	}
	if len(a76) > 0 {
		idx := a76[p.dualNextWorker%uint64(len(a76))]
		p.dualNextWorker++
		return idx
	}
	if len(online) > 0 {
		idx := online[p.dualNextWorker%uint64(len(online))]
		p.dualNextWorker++
		return idx
	}
	return -1
}

func (p *Pool) pickWorkerPairLocked() (int, int) {
	a76 := make([]int, 0, len(p.slots))
	others := make([]int, 0, len(p.slots))
	for i, slot := range p.slots {
		if slot.state.Load() != StateOnline || p.leased[i] {
			continue
		}
		if IsCortexA76(atomic.LoadUint64(&slot.midr)) {
			a76 = append(a76, i)
		} else {
			others = append(others, i)
		}
	}
	combined := append(a76, others...)
	if len(combined) == 0 {
		return -1, -1
	}
	if len(combined) == 1 {
		return combined[0], -1
	}
	return combined[0], combined[1]
}

// ConvertRGBAToXRGBDual converts a width x height RGBA8888 rectangle at srcBase
// into opaque little-endian XRGB8888 in both dstBase and mirrorBase in one pass
// using a single online worker CPU (Cortex-A76 preferred, round-robin) while
// CPU 0 waits quietly so concurrent DDR writes never starve HDMI scanout.
func (p *Pool) ConvertRGBAToXRGBDual(srcBase uintptr, srcStride int, dstBase uintptr, dstStride int, mirrorBase uintptr, mirrorStride int, width, height int) error {
	if p == nil {
		return ErrPoolClosed
	}
	if width <= 0 || height <= 0 {
		return nil
	}
	if srcBase == 0 || dstBase == 0 || mirrorBase == 0 || srcStride < width*4 || dstStride < width*4 || mirrorStride < width*4 {
		return errors.New("smp: invalid dual RGBA conversion geometry or buffer")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPoolClosed
	}
	p.rgbaDualArgs = RGBAToXRGBDualArgs{
		Src:          uint64(srcBase),
		Dst:          uint64(dstBase),
		Mirror:       uint64(mirrorBase),
		SrcStride:    uint64(srcStride),
		DstStride:    uint64(dstStride),
		MirrorStride: uint64(mirrorStride),
		Width:        uint64(width),
		Height:       uint64(height),
	}
	err := p.runSingleWorkerLocked(KernelRGBAToXRGBDual(), uint64(uintptr(unsafe.Pointer(&p.rgbaDualArgs))))
	runtime.KeepAlive(p)
	return err
}

// Shutdown instructs all online worker CPUs to execute PSCI_CPU_OFF and waits
// until they report StateOffline (and PSCI AffinityOff where supported).
func (p *Pool) Shutdown() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	sess := p.activeSlots
	p.mu.Unlock()
	if sess != nil {
		_ = sess.Stop()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true

	var firstErr error
	for i, slot := range p.slots {
		if slot.state.Load() != StateOnline {
			continue
		}
		nextSeq := p.pending[i] + 1
		slot.cmd = cmdShutdown
		slot.fn = 0
		p.pending[i] = nextSeq
		slot.jobSeq.Store(nextSeq)
		p.backend.SendEvent()

		deadline := p.backend.Now().Add(p.shutdownTimeout)
		for slot.state.Load() == StateOnline {
			if !p.backend.Now().Before(deadline) {
				if firstErr == nil {
					firstErr = fmt.Errorf("smp: timed out shutting down worker %d (%#x)", i, slot.targetMPIDR)
				}
				break
			}
			runtime.Gosched()
		}
		deadline = p.backend.Now().Add(p.shutdownTimeout)
		for {
			aff, err := p.backend.AffinityInfo(slot.targetMPIDR)
			if errors.Is(err, psci.ErrUnsupported) || (err == nil && aff == psci.AffinityOff) {
				break
			}
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				break
			}
			if !p.backend.Now().Before(deadline) {
				if firstErr == nil {
					firstErr = fmt.Errorf("smp: worker %d (%#x) did not reach PSCI OFF", i, slot.targetMPIDR)
				}
				break
			}
			runtime.Gosched()
		}
	}
	return firstErr
}
