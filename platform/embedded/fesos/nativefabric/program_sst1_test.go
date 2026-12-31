// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
	"github.com/fes-system/fes/platform/embedded/fesos/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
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
		return service.WithSST1Session(t.Context(), g, func(batch sst1.Batch, _ sst1.Stage) error { return batch(fn) })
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
	lease := func(batch sst1.Batch, _ sst1.Stage) error {
		saved = batch
		session := ProgramSession{service: p, generation: 7}
		if _, err := service.Return(t.Context(), session); !errors.Is(err, ErrProgramBusy) {
			t.Fatal(err)
		}
		if err := service.Execution(t.Context(), session, false); !errors.Is(err, ErrProgramBusy) {
			t.Fatal(err)
		}
		if err := service.WithSST1Session(t.Context(), 7, func(sst1.Batch, sst1.Stage) error { return nil }); !errors.Is(err, ErrProgramBusy) {
			t.Fatal(err)
		}
		return batch(use)
	}
	if err := service.WithSST1Session(t.Context(), 7, lease); err != nil || p.sst1Writer.Load() != nil || cpu.batches != 1 {
		t.Fatal(err)
	}
	if err := service.WithSST1Session(t.Context(), 7, func(sst1.Batch, sst1.Stage) error { return saved(use) }); !errors.Is(err, sst1.ErrSession) {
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

type commandStore struct {
	offset   uint64
	barriers int
	data     [16]byte
}

func (c *commandStore) Slice(off, n uint64) ([]byte, error) {
	if off == uint64(cg.FesDe25SaveMemoryWindowOffset) {
		return make([]byte, n), nil
	}
	c.offset = off
	return c.data[:n], nil
}
func (c *commandStore) Barrier() { c.barriers++ }

func TestSST1CommandWindow(t *testing.T) {
	ctrl := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	memory := &commandStore{}
	w, err := hpswindow.Open(ctrl, memory, hpswindow.GrantConfig{Base: 0x20000000, Span: uint64(cg.FesDe25HpsWindowSpan), Generation: 7})
	if err != nil {
		t.Fatal(err)
	}
	p := &programService{computer: &ComputerSession{port: &computerIO{}}, window: w}
	p.view = ProgramServiceStatus{State: ProgramRunning, Generation: 7, Identity: fabricmodel.PackageIdentity{
		PackageID: sst1.BridgePackage, BuildID: sst1.BridgeBuild, CoreID: "fes.voodoo",
	}}
	service := &ProgramService{state: p}
	var old sst1.Stage
	records := []byte{0x28, 1, 0, 0, 1, 0, 0, 0}
	before := memory.barriers
	memory.data[8], memory.data[15] = 0xff, 0xff
	err = service.WithSST1Session(t.Context(), 7, func(_ sst1.Batch, stage sst1.Stage) error {
		old = stage
		for _, bad := range [][]byte{nil, records[:7]} {
			if !errors.Is(stage(bad), sst1.ErrSession) {
				t.Fatal("bad size")
			}
		}
		return stage(records)
	})
	if err != nil || memory.offset != 64<<20 || !bytes.Equal(memory.data[:8], records) ||
		!bytes.Equal(memory.data[8:], make([]byte, 8)) || memory.barriers != before+1 {
		t.Fatal(err, memory)
	}
	if !errors.Is(old(records), sst1.ErrSession) {
		t.Fatal("expired stage")
	}
	p.view.Generation = 8
	if err := service.WithSST1Session(t.Context(), 8, func(_ sst1.Batch, stage sst1.Stage) error { return stage(records) }); !errors.Is(err, sst1.ErrSession) {
		t.Fatal("stale window", err)
	}
}
