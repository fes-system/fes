// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	stdimage "image"
	"image/color"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/shell"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/sources/software/protocol"
)

type testCaptureBackend struct {
	capSlot   []uint32
	scanSlot  []uint32
	seq       atomic.Uint32
	dims      atomic.Uint32
	magic     atomic.Uint32
	backSlot  uint8
	dispSeq   uint32
}

func newTestCaptureBackend(t *testing.T) *testCaptureBackend {
	t.Helper()
	b := &testCaptureBackend{
		capSlot:  make([]uint32, cpuhdmi.CaptureSlotBytes/4),
		scanSlot: make([]uint32, cpuhdmi.ScanoutSlotBytes/4),
	}
	for _, buf := range [][]uint32{b.capSlot, b.scanSlot} {
		p := unsafe.Pointer(&buf[0])
		smp.RegisterCpuHdmiHostBuffer(p, uintptr(len(buf))*4)
		t.Cleanup(func() { smp.UnregisterCpuHdmiHostBuffer(p) })
	}
	return b
}

func (b *testCaptureBackend) Open() (cpuhdmi.Mapping, error) {
	return cpuhdmi.Mapping{
		CaptureSlots: [cpuhdmi.CaptureSlotCount]uintptr{uintptr(unsafe.Pointer(&b.capSlot[0]))},
		ScanoutSlots: [cpuhdmi.ScanoutSlotCount]uintptr{uintptr(unsafe.Pointer(&b.scanSlot[0]))},
	}, nil
}
func (b *testCaptureBackend) Close()                                        {}
func (b *testCaptureBackend) ReadPalette(int, *[256]uint32)                 {}
func (b *testCaptureBackend) BackSlot() (uint8, error)                      { return b.backSlot, nil }
func (b *testCaptureBackend) SetScanoutCrop(bool) error                     { return nil }
func (b *testCaptureBackend) RefreshHz() uint32 { return 60 }
func (b *testCaptureBackend) SetPresenterSuppressed(bool) error             { return nil }
func (b *testCaptureBackend) CleanScanoutRange(int, uintptr)                {}
func (b *testCaptureBackend) WriteFence()                                   {}
func (b *testCaptureBackend) Now() time.Time                                { return time.Now() }
func (b *testCaptureBackend) PollScanout() (cpuhdmi.ScanoutInfo, error)     { return cpuhdmi.ScanoutInfo{DisplayedSequence: b.dispSeq}, nil }
func (b *testCaptureBackend) PublishScanoutSlot(uint8) (cpuhdmi.ScanoutInfo, error) {
	b.dispSeq++
	return cpuhdmi.ScanoutInfo{DisplayedSequence: b.dispSeq}, nil
}
func (b *testCaptureBackend) ReadTrailerWord(slot, wordIdx int) uint32 {
	if slot != 0 {
		return 0
	}
	switch wordIdx {
	case 0:
		return b.seq.Load()
	case 1:
		return b.dims.Load()
	case 4:
		return b.magic.Load()
	default:
		return 0
	}
}

func TestProgramServiceCaptureFrameStates(t *testing.T) {
	fc := shell.NewFrameCapture()
	menuImg := stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 1))
	menuImg.SetRGBA(0, 0, color.RGBA{R: 0x12, G: 0x34, B: 0x56, A: 0xFF})
	fc.SetLoopPaused(true, func() (*stdimage.RGBA, string) { return menuImg, "tenfoot" })

	svc := &ProgramService{state: &programService{}}
	setView := func(v ProgramServiceStatus) {
		svc.state.viewMu.Lock()
		svc.state.view = v
		svc.state.viewMu.Unlock()
	}
	setView(ProgramServiceStatus{State: ProgramReady})

	// Idle MENU: auto/display succeed, raw rejected.
	if _, err := svc.CaptureFrame(context.Background(), protocol.DisplayFrameSourceRaw, fc); err == nil || err.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected unsupported_operation for raw on idle MENU, got %+v", err)
	}
	menuFrame, err := svc.CaptureFrame(context.Background(), protocol.DisplayFrameSourceAuto, fc)
	if err != nil || menuFrame.Meta.Source != protocol.DisplayFrameSourceMenu || menuFrame.Data[0] != 0x12 {
		t.Fatalf("unexpected menu frame: meta=%+v err=%+v", menuFrame.Meta, err)
	}

	// Transitioning state returns CodeBusy.
	setView(ProgramServiceStatus{State: ProgramLoading})
	if _, err := svc.CaptureFrame(context.Background(), protocol.DisplayFrameSourceAuto, fc); err == nil || err.Code != protocol.CodeBusy {
		t.Fatalf("expected busy during ProgramLoading, got %+v", err)
	}

	// Running non-CPU-HDMI core returns unsupported_operation.
	setView(ProgramServiceStatus{State: ProgramRunning})
	if _, err := svc.CaptureFrame(context.Background(), protocol.DisplayFrameSourceAuto, fc); err == nil || err.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected unsupported_operation without cpuhdmi worker, got %+v", err)
	}

	// Running CPU-HDMI worker returns raw frame with core metadata without holding s.state.operation.
	backend := newTestCaptureBackend(t)
	worker := cpuhdmi.NewWorker(nil, backend)
	cfg := cpuhdmi.DefaultConfig()
	cfg.PollUS = 500
	if startErr := worker.Start(context.Background(), cfg); startErr != nil {
		t.Fatalf("worker Start: %v", startErr)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = worker.Stop(stopCtx)
	}()
	backend.capSlot[0] = 0x00AABBCC
	backend.dims.Store(2 | (1 << 16))
	backend.magic.Store(cpuhdmi.CaptureMagicBGRX)
	backend.seq.Store(5)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && worker.Status().FramesPresented < 1 {
		time.Sleep(time.Millisecond)
	}

	svc.state.cpuHdmi.worker = worker
	setView(ProgramServiceStatus{
		State:      ProgramRunning,
		Generation: 9,
		Identity:   fabricmodel.PackageIdentity{CoreID: "fes.c64", PackageID: "pkg-c64"},
	})
	svc.state.operation.Lock()
	got, apiErr := svc.CaptureFrame(context.Background(), protocol.DisplayFrameSourceRaw, fc)
	svc.state.operation.Unlock()
	if apiErr != nil {
		t.Fatalf("active cpuhdmi CaptureFrame: %+v", apiErr)
	}
	if got.Meta.Source != protocol.DisplayFrameSourceRaw || got.Meta.CaptureFormat != "fvc1" ||
		got.Meta.CoreID != "fes.c64" || got.Meta.PackageID != "pkg-c64" || got.Meta.Generation != 9 ||
		got.Data[0] != 0xAA || got.Data[1] != 0xBB || got.Data[2] != 0xCC {
		t.Fatalf("unexpected active cpuhdmi frame: meta=%+v data=%x", got.Meta, got.Data)
	}
}

func TestProgramServiceCaptureFrameRejectsBindingChange(t *testing.T) {
	svc := &ProgramService{state: &programService{}}
	setView := func(v ProgramServiceStatus) {
		svc.state.viewMu.Lock()
		svc.state.view = v
		svc.state.viewMu.Unlock()
	}
	origWorker := cpuhdmi.NewWorker(nil, newTestCaptureBackend(t))
	newWorker := cpuhdmi.NewWorker(nil, newTestCaptureBackend(t))
	before := displayFrameIdentity{
		coreID:     "fes.c64",
		packageID:  "pkg-c64",
		generation: 9,
		valid:      true,
	}
	sampleFrame := cpuhdmi.CapturedFrame{
		Source:        "raw",
		CaptureFormat: "fvc1",
		Width:         1,
		Height:        1,
		Stride:        3,
		Sequence:      1,
		RGB24:         []byte{0x01, 0x02, 0x03},
	}

	// (a) Core returns to MENU during capture -> reject instead of returning unbound frame.
	setView(ProgramServiceStatus{
		State:      ProgramRunning,
		Generation: 9,
		Identity:   fabricmodel.PackageIdentity{CoreID: "fes.c64", PackageID: "pkg-c64"},
	})
	svc.state.cpuHdmi.worker = origWorker
	_, _, apiErr := svc.captureFrameFromWorker(context.Background(), protocol.DisplayFrameSourceRaw, origWorker, before, func(context.Context, string) (cpuhdmi.CapturedFrame, error) {
		svc.state.cpuHdmi.mu.Lock()
		svc.state.cpuHdmi.worker = nil
		svc.state.cpuHdmi.mu.Unlock()
		setView(ProgramServiceStatus{State: ProgramReady})
		return sampleFrame, nil
	})
	if apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected busy when core returned to MENU during capture, got %+v", apiErr)
	}

	// (b) Core replaced by a different core/generation during capture -> reject stale frame.
	setView(ProgramServiceStatus{
		State:      ProgramRunning,
		Generation: 9,
		Identity:   fabricmodel.PackageIdentity{CoreID: "fes.c64", PackageID: "pkg-c64"},
	})
	svc.state.cpuHdmi.worker = origWorker
	_, _, apiErr = svc.captureFrameFromWorker(context.Background(), protocol.DisplayFrameSourceRaw, origWorker, before, func(context.Context, string) (cpuhdmi.CapturedFrame, error) {
		svc.state.cpuHdmi.mu.Lock()
		svc.state.cpuHdmi.worker = newWorker
		svc.state.cpuHdmi.mu.Unlock()
		setView(ProgramServiceStatus{
			State:      ProgramRunning,
			Generation: 10,
			Identity:   fabricmodel.PackageIdentity{CoreID: "fes.pc386", PackageID: "pkg-pc386"},
		})
		return sampleFrame, nil
	})
	if apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected busy when core replaced during capture, got %+v", apiErr)
	}

	// (c) Worker cleared before capture begins while returning -> busy.
	svc.state.cpuHdmi.worker = nil
	setView(ProgramServiceStatus{State: ProgramReturning})
	_, apiErr = svc.CaptureFrame(context.Background(), protocol.DisplayFrameSourceRaw, nil)
	if apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected busy while ProgramReturning with cleared worker, got %+v", apiErr)
	}
}
