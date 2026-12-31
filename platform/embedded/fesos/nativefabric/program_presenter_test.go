// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"testing"
	"unsafe"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
)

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
	_ = p.preparePresenterTopology(&topo)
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
	_ = p.preparePresenterTopology(&resetTopo)
	if resetTopo.PresenterScanoutSlots[0] != 0 || resetTopo.PresenterScanoutSlots[1] != 0 {
		t.Fatalf("expected scanout slots to remain 0 while F2SDRAM bridge is in reset, got %v", resetTopo.PresenterScanoutSlots)
	}
}
