// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
	"github.com/fes-system/fes/platform/embedded/fesos/fabricmodel"
)

type sst1TestCPU struct{ *coreV2ScopedBatchCPU }

func (c *sst1TestCPU) WithSST1Batch(send func(computer.IO) error) error {
	c.batches++
	return send(&fakeCoreV2Endpoint{})
}

func TestSST1Batch(t *testing.T) {
	cpu := &sst1TestCPU{&coreV2ScopedBatchCPU{bridgeGen: 12, macGen: 6}}
	port := &computerIO{cpu: cpu, want: BridgeSnapshot{Owner: 1, Generation: 12}, coreV2: true, standardScanout: true, c64MACGeneration: 6}
	p := &programService{computer: &ComputerSession{port: port}}
	p.view = ProgramServiceStatus{State: ProgramRunning, Generation: 7, Identity: fabricmodel.PackageIdentity{
		PackageID: sst1.BridgePackage, BuildID: sst1.BridgeBuild, CoreID: "fes.voodoo",
	}}
	service := &ProgramService{state: p}
	use := func(sst1.IO) error { return nil }
	send := func(g uint64, fn func(sst1.IO) error) error {
		return service.WithSST1Session(t.Context(), g, func(batch sst1.Batch) error { return batch(fn) })
	}
	if err := send(6, use); !errors.Is(err, sst1.ErrSession) {
		t.Fatal(err)
	}
	p.view.Held = true
	if err := send(7, use); !errors.Is(err, sst1.ErrSession) {
		t.Fatal(err)
	}
	p.view.Held = false
	p.view.Identity.BuildID = ""
	if err := send(7, use); !errors.Is(err, sst1.ErrSession) {
		t.Fatal(err)
	}
	p.view.Identity.BuildID = sst1.BridgeBuild
	if cpu.batches != 0 {
		t.Fatal("mapped stale session")
	}
	var saved sst1.Batch
	lease := func(batch sst1.Batch) error {
		saved = batch
		session := ProgramSession{service: p, generation: 7}
		if _, err := service.Return(t.Context(), session); !errors.Is(err, ErrProgramBusy) {
			t.Fatal(err)
		}
		if err := service.Execution(t.Context(), session, false); !errors.Is(err, ErrProgramBusy) {
			t.Fatal(err)
		}
		if err := service.WithSST1Session(t.Context(), 7, func(sst1.Batch) error { return nil }); !errors.Is(err, ErrProgramBusy) {
			t.Fatal(err)
		}
		return batch(use)
	}
	if err := service.WithSST1Session(t.Context(), 7, lease); err != nil || p.sst1Writer.Load() != nil || cpu.batches != 1 {
		t.Fatal(err)
	}
	if err := service.WithSST1Session(t.Context(), 7, func(sst1.Batch) error { return saved(use) }); !errors.Is(err, sst1.ErrSession) {
		t.Fatal("expired callback", err)
	}
	if err := send(7, func(sst1.IO) error { return sst1.ErrSession }); !errors.Is(err, sst1.ErrSession) || port.retired {
		t.Fatal(err)
	}
	cpu.macGen++
	if err := send(7, use); err == nil || !port.retired || cpu.batches != 2 {
		t.Fatal("stale network scope")
	}
}
