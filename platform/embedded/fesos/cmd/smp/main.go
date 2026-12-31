//go:build tamago && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math/bits"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/board"
	"github.com/fes-system/fes/platform/embedded/fesos/psci"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
)

type directMemoryWindow struct {
	addr uintptr
	buf  []byte
}

func (w *directMemoryWindow) Size() uint64                 { return uint64(len(w.buf)) }
func (w *directMemoryWindow) DirectBuffer() (uintptr, uint64) { return w.addr, uint64(len(w.buf)) }
func (w *directMemoryWindow) Write(offset uint64, src []byte) error {
	if offset > uint64(len(w.buf)) || uint64(len(src)) > uint64(len(w.buf))-offset {
		return fmt.Errorf("smp: write outside direct scanout window")
	}
	copy(w.buf[int(offset):], src)
	return nil
}
func (w *directMemoryWindow) Publish() error { return nil }

func main() {
	caps, err := board.PSCI().Probe()
	if err != nil {
		panic(fmt.Sprintf("PSCI Probe failed: %v", err))
	}
	if !caps.CPUOn {
		panic(fmt.Sprintf("PSCI did not advertise CPU_ON: %+v", caps))
	}
	region, err := board.InitDevices()
	if err != nil {
		panic(fmt.Sprintf("InitDevices failed: %v", err))
	}
	pool, err := board.OpenWorkerPool(4)
	if err != nil {
		panic(fmt.Sprintf("OpenWorkerPool failed: %v", err))
	}
	if pool.OnlineCount() != 3 {
		panic(fmt.Sprintf("OnlineCount=%d, want 3", pool.OnlineCount()))
	}

	primary := pool.Primary()
	workers := pool.Workers()
	seenMPIDR := map[uint64]bool{primary.MPIDR: true}
	for _, w := range workers {
		if !w.Info.Online || w.Info.MIDR == 0 || w.Info.BootEL != 1 || seenMPIDR[w.Info.MPIDR] {
			panic(fmt.Sprintf("unexpected worker identity/state: primary=%+v worker=%+v", primary, w))
		}
		seenMPIDR[w.Info.MPIDR] = true
		fmt.Printf("SMP worker=%d mpidr=%#x midr=%#x imp=%#x part=%#x el=%d\n",
			w.Index, w.Info.MPIDR, w.Info.MIDR, w.Info.Implementer, w.Info.Part, w.Info.BootEL)
	}

	// Verify CopyWords + Fill32 on secondary worker CPUs.
	srcWords := make([]uint32, 259)
	dstWords := make([]uint32, 259)
	for i := range srcWords {
		srcWords[i] = uint32(0x10200000 + i*17)
	}
	if err := pool.Dispatch(0, smp.KernelCopyWords(),
		uint64(uintptr(unsafe.Pointer(&dstWords[0]))),
		uint64(uintptr(unsafe.Pointer(&srcWords[0]))),
		uint64(len(srcWords)), 0); err != nil {
		panic(err)
	}
	if n, err := pool.Wait(0); err != nil || n != uint64(len(srcWords)) {
		panic(fmt.Sprintf("KernelCopyWords=(%d, %v)", n, err))
	}
	for i := range srcWords {
		if dstWords[i] != srcWords[i] {
			panic(fmt.Sprintf("CopyWords mismatch at %d: %#x != %#x", i, dstWords[i], srcWords[i]))
		}
	}
	if err := pool.Dispatch(1, smp.KernelFill32(),
		uint64(uintptr(unsafe.Pointer(&dstWords[0]))),
		0xa55a5aa5, uint64(len(dstWords)), 0); err != nil {
		panic(err)
	}
	if n, err := pool.Wait(1); err != nil || n != uint64(len(dstWords)) {
		panic(fmt.Sprintf("KernelFill32=(%d, %v)", n, err))
	}
	for i := range dstWords {
		if dstWords[i] != 0xa55a5aa5 {
			panic(fmt.Sprintf("Fill32 mismatch at %d: %#x", i, dstWords[i]))
		}
	}

	// Verify parallel NEON RGBA->XRGB scanout conversion into real uncached DMA memory.
	const w, h, stride = 1280, 720, 1280 * 4
	var fbAddr uintptr
	var fbBuf []byte
	if region != nil {
		addr, buf := region.Reserve(stride*h, 64)
		fbAddr, fbBuf = uintptr(addr), buf
	} else {
		fbBuf = make([]byte, stride*h)
		fbAddr = uintptr(unsafe.Pointer(&fbBuf[0]))
	}
	surface, err := scanout.New(w, h, stride, &directMemoryWindow{addr: fbAddr, buf: fbBuf})
	if err != nil {
		panic(err)
	}
	surface.SetBandConverter(pool)

	frame := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			frame.SetRGBA(x, y, color.RGBA{
				R: byte(x*3 + y),
				G: byte(y*5 + x),
				B: byte(x ^ y),
				A: byte(x + y),
			})
		}
	}
	if err := surface.Present(frame); err != nil {
		panic(fmt.Sprintf("surface.Present failed: %v", err))
	}
	verifyPixels(fbBuf, frame, image.Rect(0, 0, w, h))

	// Exercise odd-offset unaligned sub-rectangle (NEON + scalar tail) on Normal-NC memory.
	dirty := image.Rect(3, 5, 320, 211)
	for y := dirty.Min.Y; y < dirty.Max.Y; y++ {
		for x := dirty.Min.X; x < dirty.Max.X; x++ {
			frame.SetRGBA(x, y, color.RGBA{R: byte(255 - x), G: byte(y * 7), B: byte(x + y), A: 0x33})
		}
	}
	if err := surface.PresentRect(frame, dirty); err != nil {
		panic(fmt.Sprintf("surface.PresentRect failed: %v", err))
	}
	verifyPixels(fbBuf, frame, image.Rect(0, 0, w, h))

	// Exercise single-pass dual-target NEON RGBA->XRGB into uncached DMA + cached mirror.
	mirrorBuf := make([]byte, stride*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			frame.SetRGBA(x, y, color.RGBA{
				R: byte(x + y*3),
				G: byte(x*7 ^ y),
				B: byte(255 - (x + y)),
				A: byte(y),
			})
		}
	}
	if err := pool.ConvertRGBAToXRGBDual(
		uintptr(unsafe.Pointer(&frame.Pix[0])), frame.Stride,
		fbAddr, stride,
		uintptr(unsafe.Pointer(&mirrorBuf[0])), stride,
		w, h,
	); err != nil {
		panic(fmt.Sprintf("ConvertRGBAToXRGBDual full failed: %v", err))
	}
	verifyPixels(fbBuf, frame, image.Rect(0, 0, w, h))
	verifyPixels(mirrorBuf, frame, image.Rect(0, 0, w, h))

	// Odd-width / unaligned sub-rectangle for dual-target NEON + scalar tail.
	odd := image.Rect(3, 7, 318, 215)
	for y := odd.Min.Y; y < odd.Max.Y; y++ {
		for x := odd.Min.X; x < odd.Max.X; x++ {
			frame.SetRGBA(x, y, color.RGBA{R: byte(x * 11), G: byte(y * 13), B: byte(x ^ y ^ 0x55), A: 0x11})
		}
	}
	oddOff := odd.Min.Y*frame.Stride + odd.Min.X*4
	if err := pool.ConvertRGBAToXRGBDual(
		uintptr(unsafe.Pointer(&frame.Pix[oddOff])), frame.Stride,
		fbAddr+uintptr(odd.Min.Y*stride+odd.Min.X*4), stride,
		uintptr(unsafe.Pointer(&mirrorBuf[odd.Min.Y*stride+odd.Min.X*4])), stride,
		odd.Dx(), odd.Dy(),
	); err != nil {
		panic(fmt.Sprintf("ConvertRGBAToXRGBDual odd failed: %v", err))
	}
	verifyPixels(fbBuf, frame, image.Rect(0, 0, w, h))
	verifyPixels(mirrorBuf, frame, image.Rect(0, 0, w, h))

	// Verify Phase-1 App Core SlotSession (ADR 0020) on all 3 live QEMU ARM64 cores.
	verifyAppCoreSlots(pool, frame, fbAddr, fbBuf, stride, w, h)

	// Run one explicit scanout Present through a warm second round so worker 2 also participates.
	workers = pool.Workers()
	var totalJobs uint64
	for _, st := range workers {
		if st.JobsCompleted == 0 {
			panic(fmt.Sprintf("worker %d completed 0 jobs", st.Index))
		}
		totalJobs += st.JobsCompleted
	}
	if err := pool.Shutdown(); err != nil {
		panic(fmt.Sprintf("pool.Shutdown failed: %v", err))
	}
	if pool.OnlineCount() != 0 {
		panic(fmt.Sprintf("OnlineCount after Shutdown=%d, want 0", pool.OnlineCount()))
	}
	for _, st := range workers {
		aff, err := board.PSCI().AffinityInfo(st.Info.MPIDR, 0)
		if err != nil || aff != psci.AffinityOff {
			panic(fmt.Sprintf("worker %#x affinity after CPU_OFF=(%v, %v), want off", st.Info.MPIDR, aff, err))
		}
	}
	fmt.Printf("FES_SMP_PROBE PASS workers=%d jobs=%d\n", len(workers), totalJobs)
}

func verifyAppCoreSlots(pool *smp.Pool, frame *image.RGBA, fbAddr uintptr, fbBuf []byte, stride, w, h int) {
	// Case A: Default topology (perf1=hdmi_scanout, perf0=hdmi_helper, eff0=[usb_input, audio_fifo]).
	sess, err := pool.AcquireSlotSession(smp.DefaultTopologyConfig())
	if err != nil {
		panic(fmt.Sprintf("AcquireSlotSession default failed: %v", err))
	}
	if !sess.HasHDMIScanout() || !sess.HasHDMIHelper() || !sess.HasUSBInput() || !sess.HasAudioFIFO() {
		panic("default SlotSession missing expected routines")
	}
	// Feed pad + keyboard + Ctrl+Alt+Esc chord to eff0 and verify snapshot updates.
	if !sess.InputFeed().PushPad(0, 0x15) || !sess.InputFeed().PushKeyboard([8]byte{0x00, 0x00, 0x04}) {
		panic("InputFeed push failed")
	}
	var snap smp.InputSnapshot
	for tries := 0; tries < 50000; tries++ {
		snap = sess.InputSnapshot()
		if snap.PadButtons[0] == 0x15 && snap.KbdHID[2] == 0x04 {
			break
		}
	}
	if snap.Armed != 1 || snap.PadButtons[0] != 0x15 || snap.KbdHID[2] != 0x04 {
		panic(fmt.Sprintf("eff0 usb_input snapshot mismatch: %+v", snap))
	}
	if !sess.InputFeed().PushKeyboard([8]byte{0x05, 0x00, 0x29}) {
		panic("InputFeed chord push failed")
	}
	for tries := 0; tries < 50000; tries++ {
		snap = sess.InputSnapshot()
		if snap.Armed == 0 && snap.ChordFlags&smp.InputChordReturn != 0 {
			break
		}
	}
	if snap.Armed != 0 || snap.ChordFlags&smp.InputChordReturn == 0 {
		panic(fmt.Sprintf("eff0 chord did not disarm guest input: %+v", snap))
	}

	// Verify Pool.ConvertRGBAToXRGB succeeds on CPU 0 while all 3 workers are leased.
	if err := pool.ConvertRGBAToXRGB(
		uintptr(unsafe.Pointer(&frame.Pix[0])), frame.Stride,
		fbAddr, stride, w, h,
	); err != nil {
		panic(fmt.Sprintf("ConvertRGBAToXRGB while all workers leased failed: %v", err))
	}
	verifyPixels(fbBuf, frame, image.Rect(0, 0, w, h))

	stats := sess.Status()
	if len(stats) != 3 {
		panic(fmt.Sprintf("SlotSession status count=%d, want 3", len(stats)))
	}
	if err := sess.Stop(); err != nil {
		panic(fmt.Sprintf("SlotSession default Stop failed: %v", err))
	}

	// Case B: Single-HDMI override (perf1=hdmi_scanout, perf0=off, eff0=[usb_input]).
	beforePerf0 := pool.Workers()[1].JobsCompleted
	single := smp.TopologyConfig{
		Perf1: smp.SlotConfig{Mode: smp.SlotModeExclusive, Routines: []string{smp.BuiltinHDMIScanout}},
		Perf0: smp.SlotConfig{Mode: smp.SlotModeOff},
		Eff0:  smp.SlotConfig{Mode: smp.SlotModePipeline, Routines: []string{smp.BuiltinUSBInput}, MaxStepUS: 100},
	}
	sess2, err := pool.AcquireSlotSession(single)
	if err != nil {
		panic(fmt.Sprintf("AcquireSlotSession single failed: %v", err))
	}
	if sess2.IsSlotActive(smp.SlotPerf0) || sess2.HasHDMIHelper() {
		panic("perf0 should be unleased in single-HDMI override")
	}
	if err := sess2.Stop(); err != nil {
		panic(fmt.Sprintf("SlotSession single Stop failed: %v", err))
	}
	if afterPerf0 := pool.Workers()[1].JobsCompleted; afterPerf0 != beforePerf0 {
		panic(fmt.Sprintf("perf0 ran unexpectedly in single-HDMI override: %d -> %d", beforePerf0, afterPerf0))
	}
	g := board.GIC()
	if err := g.Init(); err != nil {
		panic(fmt.Sprintf("GIC Init failed: %v", err))
	}
	acRes, err := smp.SelfTestAppCoreOnHardware(pool, g)
	if err != nil || acRes.CasesPassed != 10 {
		panic(fmt.Sprintf("SelfTestAppCoreOnHardware failed: cases=%d err=%v", acRes.CasesPassed, err))
	}
	fmt.Printf("FES_NATIVE_APPCORE_SELFTEST status=pass cases=%d duration_us=%d\n",
		acRes.CasesPassed, acRes.DurationUS)
	fmt.Printf("FES_APPCORE_SLOTS PASS default_slots=%d\n", len(stats))
}

func verifyPixels(fb []byte, frame *image.RGBA, rect image.Rectangle) {
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		srcRow := frame.Pix[y*frame.Stride:]
		dstRow := fb[y*frame.Stride:]
		for x := rect.Min.X; x < rect.Max.X; x++ {
			off := x * 4
			rgba := binary.LittleEndian.Uint32(srcRow[off:])
			want := bits.ReverseBytes32(rgba)>>8 | 0xff000000
			if got := binary.LittleEndian.Uint32(dstRow[off:]); got != want {
				panic(fmt.Sprintf("pixel (%d,%d) got=%#x want=%#x", x, y, got, want))
			}
		}
	}
}
