// SPDX-License-Identifier: GPL-3.0-or-later
package smp

import (
	"bytes"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/psci"
)

func TestWorkerSlotOffsets(t *testing.T) {
	var s workerSlot
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"ttbr0", unsafe.Offsetof(s.ttbr0), 0x00},
		{"tcr", unsafe.Offsetof(s.tcr), 0x08},
		{"mair", unsafe.Offsetof(s.mair), 0x10},
		{"sctlr", unsafe.Offsetof(s.sctlr), 0x18},
		{"vbar", unsafe.Offsetof(s.vbar), 0x20},
		{"stackTop", unsafe.Offsetof(s.stackTop), 0x28},
		{"conduit", unsafe.Offsetof(s.conduit), 0x30},
		{"targetMPIDR", unsafe.Offsetof(s.targetMPIDR), 0x38},
		{"state", unsafe.Offsetof(s.state), 0x40},
		{"midr", unsafe.Offsetof(s.midr), 0x48},
		{"mpidr", unsafe.Offsetof(s.mpidr), 0x50},
		{"bootEL", unsafe.Offsetof(s.bootEL), 0x58},
		{"jobsCompleted", unsafe.Offsetof(s.jobsCompleted), 0x60},
		{"faultESR", unsafe.Offsetof(s.faultESR), 0x68},
		{"faultELR", unsafe.Offsetof(s.faultELR), 0x70},
		{"faultFAR", unsafe.Offsetof(s.faultFAR), 0x78},
		{"jobSeq", unsafe.Offsetof(s.jobSeq), 0x80},
		{"cmd", unsafe.Offsetof(s.cmd), 0x88},
		{"fn", unsafe.Offsetof(s.fn), 0x90},
		{"arg0", unsafe.Offsetof(s.arg0), 0x98},
		{"arg1", unsafe.Offsetof(s.arg1), 0xa0},
		{"arg2", unsafe.Offsetof(s.arg2), 0xa8},
		{"arg3", unsafe.Offsetof(s.arg3), 0xb0},
		{"doneSeq", unsafe.Offsetof(s.doneSeq), 0xc0},
		{"result", unsafe.Offsetof(s.result), 0xc8},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Fatalf("workerSlot.%s offset=%#x, want %#x", c.name, c.got, c.want)
		}
	}
	if size := unsafe.Sizeof(s); size != 0x100 {
		t.Fatalf("sizeof(workerSlot)=%#x, want 0x100", size)
	}
}

type fakeBackend struct {
	mu           sync.Mutex
	primary      CPUInfo
	slots        []*workerSlot
	stacks       []uintptr
	kernels      map[uint64]Kernel
	midrByTarget map[uint64]uint64
	bootEL       uint8
	cpuOnErr     map[uint64]error
	affStates    map[uint64]psci.AffinityState
	affErr       error
	cleanCalls   int
	sendEvents   int
	fences       int
	localCalls   int
	faultNext    map[uint64]bool
	bandRows     []int
	wg           sync.WaitGroup
}

func newFakeBackend(numSlots int, kernels map[uint64]Kernel) *fakeBackend {
	slots := make([]*workerSlot, numSlots)
	stacks := make([]uintptr, numSlots)
	for i := range slots {
		slots[i] = &workerSlot{}
		stacks[i] = uintptr(0x40000000 + (i+1)*0x4000)
	}
	return &fakeBackend{
		primary: CPUInfo{MPIDR: 0x0, MIDR: 0x412fd050, Implementer: ARMImplementer, Part: PartCortexA55, BootEL: 1, Online: true},
		slots:   slots,
		stacks:  stacks,
		kernels: kernels,
		midrByTarget: map[uint64]uint64{
			0x100: 0x412fd050,
			0x200: 0x413fd0b1,
			0x300: 0x413fd0b1,
			1:     0x410fd034,
			2:     0x410fd034,
			3:     0x410fd034,
		},
		bootEL:    1,
		cpuOnErr:  map[uint64]error{},
		affStates: map[uint64]psci.AffinityState{},
		faultNext: map[uint64]bool{},
		bandRows:  make([]int, 1024),
	}
}

func (b *fakeBackend) Primary() CPUInfo                  { return b.primary }
func (b *fakeBackend) Slots() ([]*workerSlot, []uintptr) { return b.slots, b.stacks }
func (b *fakeBackend) BootConfig() (uint64, uint64, uint64, uint64, uint64, uint64) {
	return 0x84004000, 0x200003519, 0x44ff00, 0x1005, 0x84020000, conduitHVC
}
func (b *fakeBackend) EntryPoint() uintptr { return 0x84021000 }
func (b *fakeBackend) CleanRange(uintptr, uintptr) {
	b.mu.Lock()
	b.cleanCalls++
	b.mu.Unlock()
}
func (b *fakeBackend) CPUOn(targetMPIDR, _, slotAddr uint64) error {
	b.mu.Lock()
	err := b.cpuOnErr[targetMPIDR]
	if err != nil {
		b.mu.Unlock()
		return err
	}
	var slot *workerSlot
	for _, s := range b.slots {
		if uint64(uintptr(unsafe.Pointer(s))) == slotAddr {
			slot = s
			break
		}
	}
	midr := b.midrByTarget[targetMPIDR]
	bootEL := b.bootEL
	b.affStates[targetMPIDR] = psci.AffinityOn
	b.mu.Unlock()

	if slot == nil {
		return errors.New("unknown slot")
	}

	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		atomic.StoreUint64(&slot.midr, midr)
		atomic.StoreUint64(&slot.mpidr, targetMPIDR)
		atomic.StoreUint64(&slot.bootEL, uint64(bootEL))
		slot.state.Store(StateOnline)

		var handled uint64
		for {
			next := slot.jobSeq.Load()
			if next == handled {
				time.Sleep(50 * time.Microsecond)
				continue
			}
			cmd := slot.cmd
			if cmd == cmdShutdown {
				slot.state.Store(StateOffline)
				b.mu.Lock()
				b.affStates[targetMPIDR] = psci.AffinityOff
				b.mu.Unlock()
				return
			}
			b.mu.Lock()
			shouldFault := b.faultNext[targetMPIDR]
			b.faultNext[targetMPIDR] = false
			b.mu.Unlock()
			if shouldFault {
				atomic.StoreUint64(&slot.faultESR, 0x96000004)
				atomic.StoreUint64(&slot.faultELR, 0x84021234)
				atomic.StoreUint64(&slot.faultFAR, 0xdeadbeef)
				slot.state.Store(StateFaulted)
				return
			}
			var res uint64
			if cmd == cmdRun {
				if k, ok := b.kernels[slot.fn]; ok && k.HostFunc != nil {
					res = k.HostFunc(slot.arg0, slot.arg1, slot.arg2, slot.arg3)
				}
			}
			atomic.StoreUint64(&slot.result, res)
			slot.jobsCompleted.Add(1)
			handled = next
			slot.doneSeq.Store(handled)
		}
	}()
	return nil
}
func (b *fakeBackend) AffinityInfo(targetMPIDR uint64) (psci.AffinityState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.affErr != nil {
		return 0, b.affErr
	}
	st, ok := b.affStates[targetMPIDR]
	if !ok {
		return psci.AffinityOff, nil
	}
	return st, nil
}
func (b *fakeBackend) SendEvent() {
	b.mu.Lock()
	b.sendEvents++
	b.mu.Unlock()
}
func (b *fakeBackend) WaitEvent() { time.Sleep(50 * time.Microsecond) }
func (b *fakeBackend) WindowWriteFence() {
	b.mu.Lock()
	b.fences++
	b.mu.Unlock()
}
func (b *fakeBackend) ExecLocal(k Kernel, a0, a1, a2, a3 uint64) uint64 {
	b.mu.Lock()
	b.localCalls++
	hk := k.HostFunc
	if hk == nil {
		if registered, ok := b.kernels[uint64(k.Entry)]; ok {
			hk = registered.HostFunc
		}
	}
	b.mu.Unlock()
	if hk == nil {
		return 0
	}
	return hk(a0, a1, a2, a3)
}
func (b *fakeBackend) Now() time.Time { return time.Now() }

func TestPoolStartParallelBandsRGBAScanoutAndShutdown(t *testing.T) {
	var bandMask [64]atomic.Uint32
	fillKernel := Kernel{
		Name:  "band_fill",
		Entry: 1,
		HostFunc: func(yBegin, yEnd, tag, _ uint64) uint64 {
			for y := yBegin; y < yEnd; y++ {
				bandMask[y].Store(uint32(tag))
			}
			return yEnd - yBegin
		},
	}
	var argSeen atomic.Uint64
	rgbaCheckKernel := Kernel{
		Name:  "rgba_stub",
		Entry: 0,
		HostFunc: func(a0, _, _, _ uint64) uint64 {
			if a0 != 0 {
				argSeen.Add(1)
			}
			return 1
		},
	}
	b := newFakeBackend(MaxWorkers, map[uint64]Kernel{
		1: fillKernel,
		0: rgbaCheckKernel,
	})
	b.bootEL = 2 // simulate Agilex 5 BL31 EL2 drop
	pool, err := NewPool(b)
	if err != nil {
		t.Fatal(err)
	}
	n, err := pool.Start(DE25NanoTargets(0x81000000))
	if err != nil || n != 3 {
		t.Fatalf("Start=(%d, %v), want 3 online workers", n, err)
	}
	if pri := pool.Primary(); !pri.Online || pri.Part != PartCortexA55 {
		t.Fatalf("unexpected primary info: %+v", pri)
	}
	if a76 := pool.CortexA76Workers(); !reflect.DeepEqual(a76, []int{0, 1}) {
		t.Fatalf("CortexA76Workers=%v, want [0 1]", a76)
	}
	if got := pool.Workers(); len(got) != 3 || got[0].Info.BootEL != 2 || got[2].Info.Part != PartCortexA55 {
		t.Fatalf("unexpected workers snapshot: %+v", got)
	}

	// Verify Dispatch + Wait on a worker.
	if err := pool.Dispatch(0, fillKernel, 0, 8, 99, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := pool.Wait(0); err != nil || got != 8 {
		t.Fatalf("Wait(0)=(%d, %v)", got, err)
	}
	for y := 0; y < 8; y++ {
		if bandMask[y].Load() != 99 {
			t.Fatalf("Dispatch did not fill row %d", y)
		}
	}

	// Verify ParallelBands spans [0, 64) across CPU 0 + all 3 workers.
	bandID := uint64(1)
	var idMu sync.Mutex
	err = pool.ParallelBands(64, 16, func(yBegin, yEnd int) (Kernel, uint64, uint64, uint64, uint64) {
		idMu.Lock()
		tag := bandID
		bandID++
		idMu.Unlock()
		return fillKernel, uint64(yBegin), uint64(yEnd), tag, 0
	})
	if err != nil {
		t.Fatalf("ParallelBands: %v", err)
	}
	seenTags := map[uint32]bool{}
	for y := 0; y < 64; y++ {
		v := bandMask[y].Load()
		if v < 1 || v > 4 {
			t.Fatalf("row %d tag=%d, want 1..4", y, v)
		}
		seenTags[v] = true
	}
	if len(seenTags) != 4 || b.fences == 0 || b.localCalls == 0 {
		t.Fatalf("expected 4 parallel bands with fence and local work: tags=%v fences=%d local=%d", seenTags, b.fences, b.localCalls)
	}

	// Exercise ConvertRGBAToXRGB single-worker Cortex-A76 dispatch (no concurrent CPU 0 write bursts).
	srcRGBA := make([]byte, 32*64*4)
	dstXRGB := make([]byte, 32*64*4)
	if err := pool.ConvertRGBAToXRGB(
		uintptr(unsafe.Pointer(&srcRGBA[0])), 32*4,
		uintptr(unsafe.Pointer(&dstXRGB[0])), 32*4,
		32, 64,
	); err != nil {
		t.Fatalf("ConvertRGBAToXRGB: %v", err)
	}
	if argSeen.Load() != 1 {
		t.Fatalf("ConvertRGBAToXRGB dispatched %d workers, want 1", argSeen.Load())
	}
	for _, bandRows := range []int{16, 120} {
		beforeSeen := argSeen.Load()
		bandBuf := make([]byte, 32*bandRows*4)
		if err := pool.ConvertRGBAToXRGB(
			uintptr(unsafe.Pointer(&bandBuf[0])), 32*4,
			uintptr(unsafe.Pointer(&bandBuf[0])), 32*4,
			32, bandRows,
		); err != nil {
			t.Fatalf("ConvertRGBAToXRGB(%d rows): %v", bandRows, err)
		}
		if argSeen.Load() != beforeSeen+1 {
			t.Fatalf("ConvertRGBAToXRGB(%d rows) did not dispatch to a single worker: got %d", bandRows, argSeen.Load()-beforeSeen)
		}
	}
	workers := pool.Workers()
	if workers[0].JobsCompleted != 4 || workers[1].JobsCompleted != 2 || workers[2].JobsCompleted != 1 {
		t.Fatalf("unexpected worker job counts after ParallelBands + ConvertRGBAToXRGB: [%d,%d,%d]",
			workers[0].JobsCompleted, workers[1].JobsCompleted, workers[2].JobsCompleted)
	}
	runtimeKeep := len(srcRGBA) + len(dstXRGB)
	if runtimeKeep == 0 {
		t.Fatal("unreachable")
	}

	if err := pool.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	b.wg.Wait()
	if got := pool.OnlineCount(); got != 0 {
		t.Fatalf("OnlineCount after Shutdown=%d, want 0", got)
	}
	if err := pool.Dispatch(0, fillKernel, 0, 0, 0, 0); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("Dispatch after Shutdown=%v, want ErrPoolClosed", err)
	}
}

func TestPoolGracefulSingleCoreDeniedAndFaultDetection(t *testing.T) {
	// Firmware denying secondary CPUs returns (0, nil) and falls back locally.
	var localRan atomic.Int32
	noopKernel := Kernel{
		Name:  "noop",
		Entry: 1,
		HostFunc: func(a0, a1, _, _ uint64) uint64 {
			localRan.Add(1)
			return a1 - a0
		},
	}
	b := newFakeBackend(MaxWorkers, map[uint64]Kernel{1: noopKernel})
	b.cpuOnErr[0x300] = psci.ErrDenied
	b.cpuOnErr[0x200] = psci.ErrDenied
	b.cpuOnErr[0x100] = psci.ErrDenied
	pool, err := NewPool(b)
	if err != nil {
		t.Fatal(err)
	}
	n, err := pool.Start(DE25NanoTargets(0))
	if err != nil || n != 0 {
		t.Fatalf("Start with PSCI denied = (%d, %v), want (0, nil)", n, err)
	}
	if err := pool.ParallelBands(32, 16, func(yBegin, yEnd int) (Kernel, uint64, uint64, uint64, uint64) {
		return noopKernel, uint64(yBegin), uint64(yEnd), 0, 0
	}); err != nil {
		t.Fatal(err)
	}
	if localRan.Load() != 1 {
		t.Fatalf("single-core fallback ran %d times, want 1", localRan.Load())
	}

	// Fault on worker 0 surfaces ESR/ELR/FAR during Wait.
	b2 := newFakeBackend(1, map[uint64]Kernel{1: noopKernel})
	p2, err := NewPool(b2)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := p2.Start([]uint64{1}); err != nil || n != 1 {
		t.Fatalf("Start=(%d, %v)", n, err)
	}
	b2.mu.Lock()
	b2.faultNext[1] = true
	b2.mu.Unlock()
	if err := p2.Dispatch(0, noopKernel, 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p2.Wait(0); err == nil {
		t.Fatal("Wait succeeded on faulted worker")
	}
	if st := p2.Workers()[0]; st.FaultESR != 0x96000004 || st.FaultELR != 0x84021234 || st.FaultFAR != 0xdeadbeef {
		t.Fatalf("unexpected fault telemetry: %+v", st)
	}
	b2.wg.Wait()
}

func TestBuiltInKernelDescriptors(t *testing.T) {
	if KernelCopyWords().Name != "copy_words" || KernelFill32().Name != "fill32" || KernelRGBAToXRGB().Name != "rgba_to_xrgb" || KernelRGBAToXRGBDual().Name != "rgba_to_xrgb_dual" {
		t.Fatal("unexpected built-in kernel descriptor name")
	}
}

func TestRGBAToXRGBDualArgsOffsets(t *testing.T) {
	var a RGBAToXRGBDualArgs
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"Src", unsafe.Offsetof(a.Src), 0},
		{"Dst", unsafe.Offsetof(a.Dst), 8},
		{"Mirror", unsafe.Offsetof(a.Mirror), 16},
		{"SrcStride", unsafe.Offsetof(a.SrcStride), 24},
		{"DstStride", unsafe.Offsetof(a.DstStride), 32},
		{"MirrorStride", unsafe.Offsetof(a.MirrorStride), 40},
		{"Width", unsafe.Offsetof(a.Width), 48},
		{"Height", unsafe.Offsetof(a.Height), 56},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Fatalf("RGBAToXRGBDualArgs.%s offset=%d, want %d", c.name, c.got, c.want)
		}
	}
	if size := unsafe.Sizeof(a); size != 64 {
		t.Fatalf("sizeof(RGBAToXRGBDualArgs)=%d, want 64", size)
	}
}

func TestPoolConvertRGBAToXRGBDual(t *testing.T) {
	// Non-multiple-of-8 width and padded strides to exercise tail and strides.
	const w, h = 13, 16
	const srcStride, dstStride, mirStride = w*4 + 8, w*4 + 12, w*4 + 16
	src := make([]byte, h*srcStride)
	dst := make([]byte, h*dstStride)
	mir := make([]byte, h*mirStride)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*srcStride + x*4
			src[off], src[off+1], src[off+2], src[off+3] = byte(x*7+y), byte(y*3+x), byte(x^y), byte(0x20+x)
		}
	}
	srcBase := uint64(uintptr(unsafe.Pointer(&src[0])))
	dstBase := uint64(uintptr(unsafe.Pointer(&dst[0])))
	mirBase := uint64(uintptr(unsafe.Pointer(&mir[0])))

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var calls atomic.Int32
	var mu sync.Mutex
	var lastArgs RGBAToXRGBDualArgs
	var pool *Pool
	dualHostKernel := Kernel{
		Name:  "rgba_dual_stub",
		Entry: 0,
		HostFunc: func(a0, _, _, _ uint64) uint64 {
			if a0 == 0 || pool == nil || a0 != uint64(uintptr(unsafe.Pointer(&pool.rgbaDualArgs))) {
				return 0
			}
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(200 * time.Microsecond)
			args := pool.rgbaDualArgs
			mu.Lock()
			lastArgs = args
			mu.Unlock()
			calls.Add(1)
			sOff0 := int(args.Src - srcBase)
			dOff0 := int(args.Dst - dstBase)
			mOff0 := int(args.Mirror - mirBase)
			for y := 0; y < int(args.Height); y++ {
				srcRow := src[sOff0+y*int(args.SrcStride):]
				dstRow := dst[dOff0+y*int(args.DstStride):]
				mirRow := mir[mOff0+y*int(args.MirrorStride):]
				for x := 0; x < int(args.Width); x++ {
					off := x * 4
					r, g, bl := srcRow[off], srcRow[off+1], srcRow[off+2]
					dstRow[off], dstRow[off+1], dstRow[off+2], dstRow[off+3] = bl, g, r, 0xff
					mirRow[off], mirRow[off+1], mirRow[off+2], mirRow[off+3] = bl, g, r, 0xff
				}
			}
			inFlight.Add(-1)
			return args.Width * args.Height
		},
	}

	// 1. DE25-shaped pool (A76 on slots 0/1, A55 on slot 2): must run 1 worker at a time
	//    round-robin on A76 cores only with zero CPU 0 DDR work.
	b := newFakeBackend(MaxWorkers, map[uint64]Kernel{
		uint64(KernelRGBAToXRGBDual().Entry): dualHostKernel,
	})
	var err error
	pool, err = NewPool(b)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := pool.Start(DE25NanoTargets(0)); err != nil || n != 3 {
		t.Fatalf("Start=(%d, %v)", n, err)
	}
	for call := 0; call < 6; call++ {
		if err := pool.ConvertRGBAToXRGBDual(
			uintptr(unsafe.Pointer(&src[0])), srcStride,
			uintptr(unsafe.Pointer(&dst[0])), dstStride,
			uintptr(unsafe.Pointer(&mir[0])), mirStride,
			w, h,
		); err != nil {
			t.Fatalf("ConvertRGBAToXRGBDual call %d: %v", call, err)
		}
	}
	if calls.Load() != 6 || maxInFlight.Load() != 1 || b.localCalls != 0 || lastArgs.Height != h {
		t.Fatalf("unexpected DE25 dual pacing: calls=%d maxInFlight=%d local=%d height=%d",
			calls.Load(), maxInFlight.Load(), b.localCalls, lastArgs.Height)
	}
	workers := pool.Workers()
	if workers[0].JobsCompleted != 3 || workers[1].JobsCompleted != 3 || workers[2].JobsCompleted != 0 {
		t.Fatalf("expected round-robin on A76 workers [3,3,0], got [%d,%d,%d]",
			workers[0].JobsCompleted, workers[1].JobsCompleted, workers[2].JobsCompleted)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sOff := y*srcStride + x*4
			dOff := y*dstStride + x*4
			mOff := y*mirStride + x*4
			want := [4]byte{src[sOff+2], src[sOff+1], src[sOff], 0xff}
			if [4]byte(dst[dOff:dOff+4]) != want || [4]byte(mir[mOff:mOff+4]) != want {
				t.Fatalf("pixel (%d,%d) dst=%v mir=%v want=%v", x, y, dst[dOff:dOff+4], mir[mOff:mOff+4], want)
			}
		}
	}

	// Invalid arguments must fail without dispatching.
	if err := pool.ConvertRGBAToXRGBDual(0, srcStride, uintptr(unsafe.Pointer(&dst[0])), dstStride, uintptr(unsafe.Pointer(&mir[0])), mirStride, w, h); err == nil {
		t.Fatal("expected error for zero srcBase")
	}
	if err := pool.ConvertRGBAToXRGBDual(uintptr(unsafe.Pointer(&src[0])), srcStride, uintptr(unsafe.Pointer(&dst[0])), dstStride, 0, mirStride, w, h); err == nil {
		t.Fatal("expected error for zero mirrorBase")
	}
	if err := pool.ConvertRGBAToXRGBDual(uintptr(unsafe.Pointer(&src[0])), w*4-4, uintptr(unsafe.Pointer(&dst[0])), dstStride, uintptr(unsafe.Pointer(&mir[0])), mirStride, w, h); err == nil {
		t.Fatal("expected error for short srcStride")
	}
	if err := pool.ConvertRGBAToXRGBDual(uintptr(unsafe.Pointer(&src[0])), srcStride, uintptr(unsafe.Pointer(&dst[0])), dstStride, uintptr(unsafe.Pointer(&mir[0])), w*4-4, w, h); err == nil {
		t.Fatal("expected error for short mirrorStride")
	}

	if err := pool.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	b.wg.Wait()
	if err := pool.ConvertRGBAToXRGBDual(uintptr(unsafe.Pointer(&src[0])), srcStride, uintptr(unsafe.Pointer(&dst[0])), dstStride, uintptr(unsafe.Pointer(&mir[0])), mirStride, w, h); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("ConvertRGBAToXRGBDual after Shutdown=%v, want ErrPoolClosed", err)
	}

	// 2. Non-A76 worker fallback (QEMU-shaped A53 targets): still runs 1 worker round-robin.
	b2 := newFakeBackend(MaxWorkers, map[uint64]Kernel{
		uint64(KernelRGBAToXRGBDual().Entry): dualHostKernel,
	})
	pool, err = NewPool(b2)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := pool.Start(QEMUVirtTargets(0, 4)); err != nil || n != 3 {
		t.Fatalf("QEMU Start=(%d, %v)", n, err)
	}
	for call := 0; call < 3; call++ {
		if err := pool.ConvertRGBAToXRGBDual(
			uintptr(unsafe.Pointer(&src[0])), srcStride,
			uintptr(unsafe.Pointer(&dst[0])), dstStride,
			uintptr(unsafe.Pointer(&mir[0])), mirStride,
			w, h,
		); err != nil {
			t.Fatalf("QEMU ConvertRGBAToXRGBDual call %d: %v", call, err)
		}
	}
	w2 := pool.Workers()
	if w2[0].JobsCompleted != 1 || w2[1].JobsCompleted != 1 || w2[2].JobsCompleted != 1 || b2.localCalls != 0 {
		t.Fatalf("expected round-robin across A53 workers [1,1,1], got %+v local=%d", w2, b2.localCalls)
	}
	_ = pool.Shutdown()
	b2.wg.Wait()

	// 3. Zero-online-workers fallback: executes locally on CPU 0 with fence.
	b3 := newFakeBackend(MaxWorkers, map[uint64]Kernel{
		uint64(KernelRGBAToXRGBDual().Entry): dualHostKernel,
	})
	pool, err = NewPool(b3)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.ConvertRGBAToXRGBDual(
		uintptr(unsafe.Pointer(&src[0])), srcStride,
		uintptr(unsafe.Pointer(&dst[0])), dstStride,
		uintptr(unsafe.Pointer(&mir[0])), mirStride,
		w, h,
	); err != nil {
		t.Fatalf("single-core ConvertRGBAToXRGBDual: %v", err)
	}
	if b3.localCalls != 1 || b3.fences != 1 {
		t.Fatalf("expected single-core ExecLocal+fence (1,1), got (%d,%d)", b3.localCalls, b3.fences)
	}
}

func TestPoolCopyBytes(t *testing.T) {
	src := make([]byte, 512)
	dst := make([]byte, 512)
	for i := range src {
		src[i] = byte(i*13 + 7)
	}
	srcBase := uint64(uintptr(unsafe.Pointer(&src[0])))
	dstBase := uint64(uintptr(unsafe.Pointer(&dst[0])))

	var copyCalls atomic.Int32
	copyKernel := Kernel{
		Name:  "copy_stub",
		Entry: 1,
		HostFunc: func(d, s, words, _ uint64) uint64 {
			copyCalls.Add(1)
			sOff := int(s - srcBase)
			dOff := int(d - dstBase)
			copy(dst[dOff:dOff+int(words)*4], src[sOff:sOff+int(words)*4])
			return words
		},
	}

	b := newFakeBackend(MaxWorkers, map[uint64]Kernel{
		uint64(KernelCopyWords().Entry): copyKernel,
	})
	pool, err := NewPool(b)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := pool.Start(DE25NanoTargets(0)); err != nil || n != 3 {
		t.Fatalf("Start=(%d, %v)", n, err)
	}
	if err := pool.CopyBytes(uintptr(dstBase), uintptr(srcBase), 0); err != nil {
		t.Fatalf("CopyBytes(0): %v", err)
	}
	if copyCalls.Load() != 0 {
		t.Fatalf("CopyBytes(0) unexpectedly ran kernel %d times", copyCalls.Load())
	}
	if err := pool.CopyBytes(uintptr(dstBase), uintptr(srcBase), 6); err == nil {
		t.Fatal("expected error for non-word-multiple copy size")
	}
	if err := pool.CopyBytes(0, uintptr(srcBase), 16); err == nil {
		t.Fatal("expected error for zero dst")
	}
	if err := pool.CopyBytes(uintptr(dstBase), uintptr(srcBase), len(src)); err != nil {
		t.Fatalf("CopyBytes: %v", err)
	}
	if copyCalls.Load() != 1 || b.localCalls != 0 || !bytes.Equal(dst, src) {
		t.Fatalf("CopyBytes mismatch: calls=%d local=%d equal=%t", copyCalls.Load(), b.localCalls, bytes.Equal(dst, src))
	}
	workers := pool.Workers()
	if workers[0].JobsCompleted != 1 || workers[1].JobsCompleted != 0 || workers[2].JobsCompleted != 0 {
		t.Fatalf("expected Cortex-A76 worker dispatch [1,0,0], got [%d,%d,%d]",
			workers[0].JobsCompleted, workers[1].JobsCompleted, workers[2].JobsCompleted)
	}
	if err := pool.Shutdown(); err != nil {
		t.Fatal(err)
	}
	b.wg.Wait()
	if err := pool.CopyBytes(uintptr(dstBase), uintptr(srcBase), len(src)); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("CopyBytes after Shutdown=%v, want ErrPoolClosed", err)
	}

	// Zero-worker fallback runs locally with write fence.
	dst2 := make([]byte, 64)
	dst2Base := uint64(uintptr(unsafe.Pointer(&dst2[0])))
	b2 := newFakeBackend(MaxWorkers, map[uint64]Kernel{
		uint64(KernelCopyWords().Entry): Kernel{
			Name:  "copy_stub_local",
			Entry: 1,
			HostFunc: func(d, s, words, _ uint64) uint64 {
				sOff := int(s - srcBase)
				dOff := int(d - dst2Base)
				copy(dst2[dOff:dOff+int(words)*4], src[sOff:sOff+int(words)*4])
				return words
			},
		},
	})
	pool2, err := NewPool(b2)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool2.CopyBytes(uintptr(dst2Base), uintptr(srcBase), len(dst2)); err != nil {
		t.Fatalf("single-core CopyBytes: %v", err)
	}
	if b2.localCalls != 1 || b2.fences != 1 || !bytes.Equal(dst2, src[:len(dst2)]) {
		t.Fatalf("single-core CopyBytes mismatch: local=%d fences=%d equal=%t", b2.localCalls, b2.fences, bytes.Equal(dst2, src[:len(dst2)]))
	}
}
