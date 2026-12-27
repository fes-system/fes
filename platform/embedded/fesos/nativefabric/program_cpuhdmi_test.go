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

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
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
func (b *testCpuHdmiBackend) RefreshHz() uint32 { return 60 }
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

	s.state.sessionDisplay.state = protocol.SessionDisplayShown
	// Present non-empty live overlay frame -> publishes overlay over black.
	ovFrame := stdimage.NewRGBA(stdimage.Rect(0, 0, cpuhdmi.OutWidth, cpuhdmi.OutHeight))
	ovFrame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+0] = 0xAA
	ovFrame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+1] = 0xBB
	ovFrame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+2] = 0xCC
	ovFrame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+3] = 0xFF
	if err := s.PresentSessionDisplay(ctx, ovFrame, 0, tenfoot.ProgrammingKeyboard{}); err != nil {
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
	if err := s.PresentSessionDisplay(ctx, ovFrame, 0, tenfoot.ProgrammingKeyboard{}); err != nil {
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

type fakeGPDisplayIO struct {
	mu         sync.Mutex
	gpo        uint32
	gpi        uint32
	words      [17]uint16
	flags      uint16
	suppressed bool
}

func newFakeGPDisplayIO(build [16]byte, capBits uint32) *fakeGPDisplayIO {
	io := &fakeGPDisplayIO{
		gpi:   cg.FesComputerSignature,
		flags: 8, // quiesced at core boot
	}
	io.words[cg.FesComputerIdentityMagic0Index] = uint16(cg.FesComputerIdentityMagic0)
	io.words[cg.FesComputerIdentityMagic1Index] = uint16(cg.FesComputerIdentityMagic1)
	io.words[cg.FesComputerIdentityTransportMajorIndex] = uint16(cg.FesComputerTransportMajor)
	io.words[cg.FesComputerIdentityTransportMinorIndex] = uint16(cg.FesComputerTransportMinor)
	io.words[cg.FesComputerIdentityAbiTagIndex] = uint16(cg.FesComputerAbiTag)
	io.words[cg.FesComputerIdentityAbiMajorIndex] = uint16(cg.FesComputerAbiMajor)
	io.words[cg.FesComputerIdentityAbiMinorIndex] = 1
	io.words[cg.FesComputerIdentityCapabilitiesIndex] = uint16(capBits)
	io.words[cg.FesComputerIdentityCapabilitiesHighIndex] = uint16(capBits >> 16)
	for i := 0; i < 8; i++ {
		io.words[int(cg.FesComputerIdentityBuildIDStartIndex)+i] = uint16(build[2*i]) | uint16(build[2*i+1])<<8
	}
	return io
}

func (f *fakeGPDisplayIO) Read32(off uint32) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch off {
	case cg.FesDe25ComputerIdOffset:
		return cg.FesDe25ComputerIdentity, nil
	case cg.FesDe25ComputerVersionOffset:
		return cg.FesDe25ComputerVersion, nil
	case cg.FesDe25ComputerGpoOffset:
		return f.gpo, nil
	case cg.FesDe25ComputerGpiOffset:
		return f.gpi, nil
	case cg.FesDe25ComputerStatusOffset:
		return cg.FesDe25ComputerStatusReady, nil
	default:
		return 0, nil
	}
}

func (f *fakeGPDisplayIO) Write32(off, val uint32) error {
	if off != cg.FesDe25ComputerGpoOffset {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gpo = val
	f.gpi = cg.FesComputerSignature
	if val&cg.FesComputerRequestMask != 0 {
		f.gpi |= cg.FesComputerAckMask
	}
	op := (val >> 24) & 0x7f
	idx := uint8((val >> 16) & 0xff)
	arg := uint16(val & 0xffff)
	switch op {
	case cg.FesComputerOpcodeIdentity:
		if int(idx) < len(f.words) {
			f.gpi |= uint32(f.words[idx])
		}
	case cg.FesComputerOpcodeMenuInfo:
		const frameBytes = uint32(1280 * 720 * 4)
		const slotBytes = uint32(4 << 20)
		info := [18]uint16{
			1280, 720, 5120,
			uint16(frameBytes & 0xffff), uint16(frameBytes >> 16),
			uint16(slotBytes & 0xffff), uint16(slotBytes >> 16),
			2, 2, f.flags, 0, 0, 0, 0, 160, 0, 960, 720,
		}
		if int(idx) < len(info) {
			f.gpi |= uint32(info[idx])
		}
	case cg.FesComputerOpcodeMenuConfigure:
		f.flags |= 1 // configured
	case cg.FesComputerOpcodeMenuControl:
		if idx == 0 {
			if arg == 1 {
				f.flags = (f.flags &^ 8) | 2 // enable, clear quiesced
			} else {
				f.flags = (f.flags &^ 2) | 8 // quiesce
				f.suppressed = false
			}
		} else if idx == 1 {
			if arg == 0 {
				f.suppressed = false
			} else if f.flags&8 != 0 {
				f.gpi |= cg.FesComputerErrorMask | cg.FesComputerErrorInvalidState
			} else {
				f.suppressed = true
			}
		}
	}
	return nil
}

type fakeScanoutCSR struct {
	mu            sync.Mutex
	build         [4]uint32
	failOpen      bool
	status        uint32
	staged        [7]uint32
	frozenStatus  uint32
	frozenGenLo   uint32
	frozenGenHi   uint32
	frozenAccSeq  uint32
	frozenDispSeq uint32
	frozenSlots   uint32
	frozenGrantLo uint32
	frozenSpan    uint32
	snapSerial    uint32
	grantBase     uint32
	grantSpan     uint32
	generation    uint64
	acceptedSeq   uint32
	dispSeq       uint32
	dispSlot      uint32
}

func (f *fakeScanoutCSR) Read32(off uint32) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOpen && off == cg.FesDe25ScanoutIdOffset {
		return 0xdeadbeef, nil
	}
	switch off {
	case cg.FesDe25ScanoutIdOffset:
		return cg.FesDe25ScanoutIdentity, nil
	case cg.FesDe25ScanoutVersionOffset:
		return cg.FesDe25ScanoutVersion, nil
	case cg.FesDe25ScanoutBuildId0Offset:
		return f.build[0], nil
	case cg.FesDe25ScanoutBuildId1Offset:
		return f.build[1], nil
	case cg.FesDe25ScanoutBuildId2Offset:
		return f.build[2], nil
	case cg.FesDe25ScanoutBuildId3Offset:
		return f.build[3], nil
	case cg.FesDe25ScanoutStatusOffset:
		return f.status, nil
	case cg.FesDe25ScanoutSnapshotSerialOffset:
		return f.snapSerial, nil
	case cg.FesDe25ScanoutSnapshotStatusOffset:
		return f.frozenStatus, nil
	case cg.FesDe25ScanoutSnapshotGenerationLoOffset:
		return f.frozenGenLo, nil
	case cg.FesDe25ScanoutSnapshotGenerationHiOffset:
		return f.frozenGenHi, nil
	case cg.FesDe25ScanoutSnapshotAcceptedSequenceOffset:
		return f.frozenAccSeq, nil
	case cg.FesDe25ScanoutSnapshotDisplayedSequenceOffset:
		return f.frozenDispSeq, nil
	case cg.FesDe25ScanoutSnapshotSlotsOffset:
		return f.frozenSlots, nil
	case cg.FesDe25ScanoutSnapshotGrantLoOffset:
		return f.frozenGrantLo, nil
	case cg.FesDe25ScanoutSnapshotGrantSpanOffset:
		return f.frozenSpan, nil
	default:
		return 0, nil
	}
}

func (f *fakeScanoutCSR) Write32(off, val uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch off {
	case cg.FesDe25ScanoutGrantLoOffset:
		f.staged[0] = val
	case cg.FesDe25ScanoutGrantHiOffset:
		f.staged[1] = val
	case cg.FesDe25ScanoutGrantSpanOffset:
		f.staged[2] = val
	case cg.FesDe25ScanoutGenerationLoOffset:
		f.staged[3] = val
	case cg.FesDe25ScanoutGenerationHiOffset:
		f.staged[4] = val
	case cg.FesDe25ScanoutSequenceOffset:
		f.staged[5] = val
	case cg.FesDe25ScanoutSlotOffset:
		f.staged[6] = val
	case cg.FesDe25ScanoutCommandOffset:
		switch val {
		case cg.FesDe25ScanoutCommandSubmit:
			cfg := f.status&cg.FesDe25ScanoutStatusConfigured != 0
			if f.staged[5] == 0 || (cfg && f.staged[5] <= f.acceptedSeq) || (f.staged[6]&1) == f.dispSlot {
				f.status |= cg.FesDe25ScanoutStatusFault
				return nil
			}
			f.grantBase = f.staged[0]
			f.grantSpan = f.staged[2]
			f.generation = uint64(f.staged[4])<<32 | uint64(f.staged[3])
			f.acceptedSeq = f.staged[5]
			f.dispSeq = f.staged[5]
			f.dispSlot = f.staged[6] & 1
			f.status = cg.FesDe25ScanoutStatusConfigured | cg.FesDe25ScanoutStatusRunning | cg.FesDe25ScanoutStatusDrained
		case cg.FesDe25ScanoutCommandSnapshot:
			f.snapSerial++
			f.frozenStatus = f.status
			f.frozenGenLo = uint32(f.generation)
			f.frozenGenHi = uint32(f.generation >> 32)
			f.frozenAccSeq = f.acceptedSeq
			f.frozenDispSeq = f.dispSeq
			f.frozenSlots = (f.dispSlot & 1) << cg.FesDe25ScanoutDisplayedSlotShift
			f.frozenGrantLo = f.grantBase
			f.frozenSpan = f.grantSpan
		case cg.FesDe25ScanoutCommandStop:
			f.status &^= cg.FesDe25ScanoutStatusRunning | cg.FesDe25ScanoutStatusPending
			f.status |= cg.FesDe25ScanoutStatusDrained
		}
	}
	return nil
}

func TestDE25CpuHdmiBackendInitializesAndReopensSessionDisplay(t *testing.T) {
	buildWords := [4]uint32{0x11111111, 0x22222222, 0x33333333, 0x44444444}
	var buildBytes [16]byte
	for i := 0; i < 4; i++ {
		buildBytes[4*i+0] = byte(buildWords[i])
		buildBytes[4*i+1] = byte(buildWords[i] >> 8)
		buildBytes[4*i+2] = byte(buildWords[i] >> 16)
		buildBytes[4*i+3] = byte(buildWords[i] >> 24)
	}
	caps := cg.FesComputerCapabilityVideoFixed720p60 | cg.FesComputerCapabilityVideoSessionDisplay
	gpIO := newFakeGPDisplayIO(buildBytes, caps)
	comp, err := computer.Open(context.Background(), gpIO, computer.Limits{
		Timeout:  time.Second,
		MaxPolls: 64,
		Now:      time.Now,
		Yield:    func() {},
	}, computer.Identity{
		Minor:        1,
		Capabilities: caps,
		Build:        buildBytes,
	})
	if err != nil {
		t.Fatal(err)
	}

	scanCSR := &fakeScanoutCSR{
		build:    buildWords,
		failOpen: true,
		status:   cg.FesDe25ScanoutStatusDrained | cg.FesDe25ScanoutStatusDisplayReady,
	}
	b := &de25CpuHdmiBackend{
		comp:      comp,
		capSlice:  make([]byte, cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes),
		scanBytes: make([]byte, cg.FesDe25ScanoutAllocationBytes),
		limits:    computer.Limits{Timeout: time.Second, MaxPolls: 64, Now: time.Now, Yield: func() {}},
		scanCfg: scanout.SessionScanoutConfig{
			IO:         scanCSR,
			BuildID:    buildWords,
			GrantBase:  0x95000000,
			GrantSpan:  cg.FesDe25ScanoutAllocationBytes,
			Generation: 5,
			Now:        time.Now,
			Yield:      func() {},
			Timeout:    time.Second,
			MaxPolls:   32,
		},
	}

	// Failed OpenSessionScanout after enabling display must quiesce display plane cleanly.
	if _, err := b.Open(); err == nil {
		t.Fatalf("expected Open failure when scanout ID mismatches")
	}
	if gpIO.flags&8 == 0 {
		t.Fatalf("expected display plane to be quiesced on Open failure (flags=%#x)", gpIO.flags)
	}

	// Fix scanout CSR and open -> Configure + Enable -> PresenterSuppressed succeeds.
	scanCSR.failOpen = false
	if _, err := b.Open(); err != nil {
		t.Fatalf("first Open failed: %v", err)
	}
	if err := b.SetPresenterSuppressed(true); err != nil {
		t.Fatalf("SetPresenterSuppressed(true) failed: %v", err)
	}
	if !gpIO.suppressed || gpIO.flags&2 == 0 || gpIO.flags&8 != 0 {
		t.Fatalf("unexpected GP display state after Open+Suppress: flags=%#x sup=%v", gpIO.flags, gpIO.suppressed)
	}
	slot, err := b.BackSlot()
	if err != nil || slot != 1 {
		t.Fatalf("first BackSlot=%d err=%v, want 1", slot, err)
	}
	info, err := b.PublishScanoutSlot(slot)
	if err != nil || info.DisplayedSequence != 1 || scanCSR.dispSlot != 1 {
		t.Fatalf("first PublishScanoutSlot = %+v dispSlot=%d err=%v", info, scanCSR.dispSlot, err)
	}

	// Close unsuppresses, stops scanout, and quiesces display plane cleanly.
	b.Close()
	if gpIO.suppressed || gpIO.flags&8 == 0 {
		t.Fatalf("expected unsuppressed + quiesced on Close: flags=%#x sup=%v", gpIO.flags, gpIO.suppressed)
	}

	// Reopen on the same session: re-enables display, recovers scanout slot 1 & seq 1 -> next is slot 0, seq 2.
	if _, err := b.Open(); err != nil {
		t.Fatalf("second Open failed: %v", err)
	}
	if err := b.SetPresenterSuppressed(true); err != nil {
		t.Fatalf("second SetPresenterSuppressed(true) failed: %v", err)
	}
	slot2, err := b.BackSlot()
	if err != nil || slot2 != 0 {
		t.Fatalf("reopened BackSlot=%d err=%v, want 0", slot2, err)
	}
	info2, err := b.PublishScanoutSlot(slot2)
	if err != nil || info2.DisplayedSequence != 2 || scanCSR.dispSlot != 0 {
		t.Fatalf("reopened PublishScanoutSlot = %+v dispSlot=%d err=%v", info2, scanCSR.dispSlot, err)
	}
	b.Close()
}
