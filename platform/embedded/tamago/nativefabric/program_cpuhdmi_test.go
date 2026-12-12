// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	stdimage "image"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/tamago/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/tamago/smp"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

var _ agentapi.CpuHdmiController = controllableProgramTarget{}

type testCpuHdmiBackend struct {
	mu           sync.Mutex
	capSlots     [cpuhdmi.CaptureSlotCount][]uint32
	scanSlots    [cpuhdmi.ScanoutSlotCount][]uint32
	trailers     [cpuhdmi.CaptureSlotCount][16]atomic.Uint32
	backSlot     uint8
	suppressed   []bool
	cropped      []bool
	closed       bool
	publishCount atomic.Uint64
}

func newTestCpuHdmiBackend(t *testing.T) *testCpuHdmiBackend {
	t.Helper()
	b := &testCpuHdmiBackend{}
	for i := range b.capSlots {
		b.capSlots[i] = make([]uint32, cpuhdmi.CaptureSlotBytes/4)
		p := unsafe.Pointer(&b.capSlots[i][0])
		smp.RegisterCpuHdmiHostBuffer(p, uintptr(len(b.capSlots[i]))*4)
		t.Cleanup(func() { smp.UnregisterCpuHdmiHostBuffer(p) })
	}
	for i := range b.scanSlots {
		b.scanSlots[i] = make([]uint32, cpuhdmi.ScanoutSlotBytes/4)
		p := unsafe.Pointer(&b.scanSlots[i][0])
		smp.RegisterCpuHdmiHostBuffer(p, uintptr(len(b.scanSlots[i]))*4)
		t.Cleanup(func() { smp.UnregisterCpuHdmiHostBuffer(p) })
	}
	return b
}

func (b *testCpuHdmiBackend) Open() (cpuhdmi.Mapping, error) {
	var m cpuhdmi.Mapping
	for i := range b.capSlots {
		m.CaptureSlots[i] = uintptr(unsafe.Pointer(&b.capSlots[i][0]))
	}
	for i := range b.scanSlots {
		m.ScanoutSlots[i] = uintptr(unsafe.Pointer(&b.scanSlots[i][0]))
	}
	return m, nil
}
func (b *testCpuHdmiBackend) Close() { b.mu.Lock(); b.closed = true; b.mu.Unlock() }
func (b *testCpuHdmiBackend) ReadTrailerWord(slot, wordIdx int) uint32 {
	if slot < 0 || slot >= cpuhdmi.CaptureSlotCount || wordIdx < 0 || wordIdx >= 16 {
		return 0
	}
	return b.trailers[slot][wordIdx].Load()
}
func (b *testCpuHdmiBackend) ReadPalette(int, *[256]uint32) {}
func (b *testCpuHdmiBackend) BackSlot() (uint8, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.backSlot, nil
}
func (b *testCpuHdmiBackend) PublishScanoutSlot(slot uint8) (cpuhdmi.ScanoutInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.backSlot = slot ^ 1
	seq := uint32(b.publishCount.Add(1))
	return cpuhdmi.ScanoutInfo{DisplayedSequence: seq, SubmitUS: 100}, nil
}
func (b *testCpuHdmiBackend) PollScanout() (cpuhdmi.ScanoutInfo, error) {
	return cpuhdmi.ScanoutInfo{DisplayedSequence: uint32(b.publishCount.Load())}, nil
}
func (b *testCpuHdmiBackend) SetScanoutCrop(crop960 bool) error {
	b.mu.Lock()
	b.cropped = append(b.cropped, crop960)
	b.mu.Unlock()
	return nil
}
func (b *testCpuHdmiBackend) SetPresenterSuppressed(suppressed bool) error {
	b.mu.Lock()
	b.suppressed = append(b.suppressed, suppressed)
	b.mu.Unlock()
	return nil
}
func (b *testCpuHdmiBackend) CleanScanoutRange(int, uintptr) {}
func (b *testCpuHdmiBackend) WriteFence()                    {}
func (b *testCpuHdmiBackend) Now() time.Time                 { return time.Now() }

func TestProgramServiceCpuHdmiLifecycleAndOverlay(t *testing.T) {
	pkgID := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	backend := newTestCpuHdmiBackend(t)

	s := &ProgramService{state: &programService{
		view: ProgramServiceStatus{
			State:      ProgramRunning,
			Generation: 7,
			Identity: fabricmodel.PackageIdentity{
				CoreID:             "fes.pc386",
				PackageID:          pkgID,
				ProgrammingProfile: "de25-linux-computer-v1",
				ABI:                protocol.ComputerABIID,
				Major:              1,
				Minor:              1,
			},
		},
		activeDesc: corepackage.Descriptor{
			Interfaces: []corepackage.Interface{
				{ID: "fes.video.session-display", Major: 1, Minor: 0},
				{ID: "fes.capture.pc386-native", Major: 1, Minor: 0},
				{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
			},
		},
		cpuHdmiBackendOpen: func(context.Context, *programService, ProgramServiceStatus) (cpuhdmi.Backend, error) {
			return backend, nil
		},
	}}

	binding := protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: 7}
	ctx := context.Background()

	// Invalid action -> 400
	if _, apiErr := s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "bogus"}, binding); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("expected bad request, got %v", apiErr)
	}
	// Generation mismatch -> 409
	if _, apiErr := s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "status"}, protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: 8}); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected busy identity error, got %v", apiErr)
	}

	// Start worker via ProgramBackend RoundTrip (exercises Tenfoot /api/v1/session/cpu-hdmi + ActiveInterfaces).
	pb := &ProgramBackend{
		service: s,
		play:    programPlay{ID: "p1", Game: "doom", Target: "native", TargetID: "t1", PackageID: pkgID, Generation: 7},
	}
	snap := pb.snapshot()
	if snap["state"] != "active" {
		t.Fatalf("snapshot state=%v, want active", snap["state"])
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/session/cpu-hdmi",
		bytes.NewReader([]byte(`{"action":"start","mode":"frame","scale":"bilinear","crt":"none","poll_us":500}`)))
	req.Header.Set("Content-Type", "application/json")
	binding.SetHeaders(req.Header)
	resp, err := pb.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("RoundTrip start status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Present non-empty live overlay frame -> publishes overlay over black.
	ovFrame := stdimage.NewRGBA(stdimage.Rect(0, 0, cpuhdmi.OutWidth, cpuhdmi.OutHeight))
	ovFrame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+0] = 0xAA
	ovFrame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+1] = 0xBB
	ovFrame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+2] = 0xCC
	ovFrame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+3] = 0xFF
	if err := s.PresentOverlay(ctx, ovFrame); err != nil {
		t.Fatalf("PresentOverlay non-empty: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && backend.publishCount.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	if backend.publishCount.Load() == 0 {
		t.Fatalf("expected PresentOverlay to trigger overlay-over-black publication")
	}

	// Present empty transparent frame -> clears overlay cleanly.
	clear(ovFrame.Pix)
	if err := s.PresentOverlay(ctx, ovFrame); err != nil {
		t.Fatalf("PresentOverlay clear: %v", err)
	}

	// Teardown stops active worker cleanly and restores presenter suppression.
	if err := s.state.stopCpuHdmi(ctx); err != nil {
		t.Fatalf("stopCpuHdmi: %v", err)
	}
	backend.mu.Lock()
	sup := append([]bool(nil), backend.suppressed...)
	closed := backend.closed
	backend.mu.Unlock()
	if !closed || len(sup) < 2 || !sup[0] || sup[len(sup)-1] {
		t.Fatalf("unexpected backend teardown closed=%v suppressed=%v", closed, sup)
	}
}
