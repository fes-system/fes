// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"testing"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
)

type fakePresenterDisplayEndpoint struct {
	info            computer.SessionDisplayInfo
	configured      int
	enabled         int
	quiesced        int
	suppressCalls   int
	cropCalls       int
}

func (f *fakePresenterDisplayEndpoint) ReadSessionDisplayInfo(context.Context) (computer.SessionDisplayInfo, error) {
	return f.info, nil
}
func (f *fakePresenterDisplayEndpoint) ConfigureSessionDisplay(context.Context) error {
	f.configured++
	f.info.Configured = true
	return nil
}
func (f *fakePresenterDisplayEndpoint) EnableSessionDisplay(context.Context) error {
	f.enabled++
	f.info.Enabled = true
	f.info.Quiesced = false
	return nil
}
func (f *fakePresenterDisplayEndpoint) SubmitSessionDisplay(context.Context, uint8, uint32) error {
	return nil
}
func (f *fakePresenterDisplayEndpoint) QuiesceSessionDisplay(context.Context) (computer.SessionDisplayInfo, error) {
	f.quiesced++
	f.info.Enabled = false
	f.info.Quiesced = true
	return f.info, nil
}
func (f *fakePresenterDisplayEndpoint) SetSessionDisplayPresenterSuppressed(context.Context, bool) error {
	f.suppressCalls++
	return errors.New("unexpected MENU_CONTROL(index=1) presenter suppress call")
}
func (f *fakePresenterDisplayEndpoint) SetSessionDisplayScanoutCrop(context.Context, bool) error {
	f.cropCalls++
	return errors.New("unexpected MENU_CONTROL(index=1) scanout crop call")
}

type fakeScanoutIO struct {
	regs map[uint32]uint32
}

func (io *fakeScanoutIO) Read32(off uint32) (uint32, error) {
	return io.regs[off], nil
}
func (io *fakeScanoutIO) Write32(off, val uint32) error {
	io.regs[off] = val
	return nil
}

func TestPreparePresenterTopologyWithoutHPSWindow(t *testing.T) {
	scanBytes := make([]byte, cg.FesDe25ScanoutAllocationBytes)
	boot := &HPSContextVerifier{
		readerMemoryRegion: &Region{Bytes: scanBytes},
		menuMemory: &menuMemoryMap{
			ArenaBytes: uint64(cg.FesDe25ScanoutAllocationBytes),
			BusBase:    0x80000000,
		},
	}
	p := &programService{
		loader:   &ProgramLoader{boot: boot},
		computer: &ComputerSession{port: &computerIO{}},
		window:   nil, // fes.appcore-bench does not declare fes.hps.window
	}
	var topo smp.TopologyConfig
	_ = p.preparePresenterTopology(&topo, false)
	if !topo.Perf1ScanoutPresenter {
		t.Fatal("expected Perf1ScanoutPresenter to be true")
	}
	want0 := uintptr(unsafe.Pointer(&scanBytes[0]))
	want1 := uintptr(unsafe.Pointer(&scanBytes[cpuhdmi.ScanoutSlotBytes]))
	if topo.PresenterScanoutSlots[0] != want0 || topo.PresenterScanoutSlots[1] != want1 {
		t.Fatalf("unexpected scanout slots: got [%#x, %#x], want [%#x, %#x]",
			topo.PresenterScanoutSlots[0], topo.PresenterScanoutSlots[1], want0, want1)
	}
	for i, capPtr := range topo.PresenterCaptureSlots {
		if capPtr != 0 {
			t.Fatalf("expected capture slot %d to be 0 without HPS window, got %#x", i, capPtr)
		}
	}

	// Verify F2SDRAM bridge reset mask still blocks scanout slot binding.
	p.computer.port.want.ResetMask = scanoutDataBridgeResetBit
	var resetTopo smp.TopologyConfig
	_ = p.preparePresenterTopology(&resetTopo, false)
	if resetTopo.PresenterScanoutSlots[0] != 0 || resetTopo.PresenterScanoutSlots[1] != 0 {
		t.Fatalf("expected scanout slots to remain 0 while F2SDRAM bridge is in reset, got %v", resetTopo.PresenterScanoutSlots)
	}
}

func TestPresenterAdapterSkipsCpuHdmiControlsWhenNotCapable(t *testing.T) {
	ep := &fakePresenterDisplayEndpoint{
		info: computer.SessionDisplayInfo{Configured: true, Enabled: false, Quiesced: true},
	}
	buildID := [4]uint32{0x11111111, 0x22222222, 0x33333333, 0x44444444}
	io := &fakeScanoutIO{
		regs: map[uint32]uint32{
			cg.FesDe25ScanoutIdOffset:       cg.FesDe25ScanoutIdentity,
			cg.FesDe25ScanoutVersionOffset:  cg.FesDe25ScanoutVersion,
			cg.FesDe25ScanoutBuildId0Offset: buildID[0],
			cg.FesDe25ScanoutBuildId1Offset: buildID[1],
			cg.FesDe25ScanoutBuildId2Offset: buildID[2],
			cg.FesDe25ScanoutBuildId3Offset: buildID[3],
			cg.FesDe25ScanoutStatusOffset:   cg.FesDe25ScanoutStatusDisplayReady | cg.FesDe25ScanoutStatusDrained,
		},
	}
	a := &de25PresenterAdapter{
		comp:              ep,
		suppressPresenter: false,
		scanCfg: scanout.SessionScanoutConfig{
			IO:         io,
			BuildID:    buildID,
			GrantBase:  0x80000000,
			GrantSpan:  cg.FesDe25ScanoutAllocationBytes,
			Generation: 1,
			Now:        time.Now,
			Yield:      func() {},
			MaxPolls:   8,
		},
	}
	if err := a.Open(); err != nil {
		t.Fatalf("Open() with suppressPresenter=false failed: %v", err)
	}
	if ep.suppressCalls != 0 {
		t.Fatalf("expected 0 suppress calls on Open, got %d", ep.suppressCalls)
	}
	if err := a.SetScanoutCrop(true); !errors.Is(err, cpuhdmi.ErrCropUnsupported) {
		t.Fatalf("expected ErrCropUnsupported for crop960=true, got %v", err)
	}
	if err := a.SetScanoutCrop(false); err != nil {
		t.Fatalf("expected nil for crop960=false, got %v", err)
	}
	if ep.cropCalls != 0 {
		t.Fatalf("expected 0 crop calls, got %d", ep.cropCalls)
	}
	a.Close()
	if ep.suppressCalls != 0 {
		t.Fatalf("expected 0 suppress calls on Close, got %d", ep.suppressCalls)
	}
	if ep.quiesced != 1 {
		t.Fatalf("expected QuiesceSessionDisplay on Close, got %d", ep.quiesced)
	}
}
