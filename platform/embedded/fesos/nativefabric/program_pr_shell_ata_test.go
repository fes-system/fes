// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/fesos/atapaged"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type testPRAtaMemory struct{ region []byte }

func (m *testPRAtaMemory) Slice(offset, length uint64) ([]byte, error) {
	if offset == uint64(cg.FesDe25SaveMemoryWindowOffset) {
		return make([]byte, length), nil // cleared before the grant
	}
	if offset != uint64(cg.FesDe25AtaPagedWindowOffset) || length != uint64(len(m.region)) {
		return nil, fmt.Errorf("unexpected ATA grant")
	}
	return m.region, nil
}
func (*testPRAtaMemory) Barrier() {}

type testPRAtaWindow struct{ win *hpswindow.Window }

func (w testPRAtaWindow) IsOpen() bool                               { return w.win.Ready() }
func (w testPRAtaWindow) Open(context.Context, [4]uint32) error      { return nil }
func (w testPRAtaWindow) ZeroPc386GuestMemory(context.Context) error { return nil }
func (w testPRAtaWindow) ReleaseAfterQuiesce(context.Context) error  { return nil }
func (w testPRAtaWindow) PagedAtaWindow() (*hpswindow.Window, error) { return w.win, nil }

type testPRAtaDelta struct {
	state    atapaged.CommittedState
	hasState bool
	failSave bool
	loads    int
	chunks   map[uint32][]byte
}

func (d *testPRAtaDelta) LoadChunk(_ context.Context, i uint32) ([]byte, bool, error) {
	d.loads++
	b, ok := d.chunks[i]
	return bytes.Clone(b), ok, nil
}
func (d *testPRAtaDelta) SaveChunk(_ context.Context, i uint32, b []byte) error {
	if d.failSave {
		return fmt.Errorf("injected delta failure")
	}
	d.chunks[i] = bytes.Clone(b)
	return nil
}
func (d *testPRAtaDelta) LoadCommitted(context.Context) (atapaged.CommittedState, bool, error) {
	return d.state, d.hasState, nil
}
func (d *testPRAtaDelta) SaveCommitted(_ context.Context, s atapaged.CommittedState) error {
	d.state, d.hasState = s, true
	return nil
}

type testPRAtaBridge struct {
	gpo, gpi        uint32
	words           [8]uint16
	prepare, commit int
	controls        []uint16
}

func (b *testPRAtaBridge) Read32(off uint32) (uint32, error) {
	switch off {
	case 0:
		return b.gpo, nil
	case 4:
		return b.gpi, nil
	case 8:
		return 5, nil
	default:
		return 0, fmt.Errorf("unexpected bridge read")
	}
}
func (b *testPRAtaBridge) Write32(off, v uint32) error {
	if off != 0 {
		return fmt.Errorf("unexpected bridge write")
	}
	b.gpo = v
	op, index, arg := (v&cg.FesComputerOpcodeMask)>>24, (v&cg.FesComputerIndexMask)>>16, uint16(v)
	var response uint16
	if op == cg.FesComputerOpcodeDiskCommit && index < 8 {
		b.words[index] = arg
	}
	if op == cg.FesComputerOpcodeDiskControl {
		b.controls = append(b.controls, arg)
		if uint32(arg) == cg.FesComputerDiskControlPrepare {
			b.prepare++
		}
		if uint32(arg) == cg.FesComputerDiskControlCommit {
			b.commit++
		}
	}
	if op == cg.FesComputerOpcodeDiskInfo && index == cg.FesComputerDiskInfoStateField {
		response = uint16(cg.FesComputerMediaStateReady)
	}
	b.gpi = cg.FesComputerSignature | uint32(response)
	if v&cg.FesComputerRequestMask != 0 {
		b.gpi |= cg.FesComputerAckMask
	}
	return nil
}

// Exercise the real paged server through a held PR persona: commit, a guest
// sector write, stop, and a fresh server reading that sector from the delta.
func TestPRShellAtaCommitSaveAndRelaunch(t *testing.T) {
	ctx := context.Background()
	io := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	mem := &testPRAtaMemory{region: make([]byte, cg.FesDe25AtaPagedWindowBytes)}
	win, err := hpswindow.Open(io, mem, hpswindow.GrantConfig{Base: 0x40000000, Span: uint64(cg.FesDe25HpsWindowSpan), Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer win.Release()
	bridge := &testPRAtaBridge{gpi: cg.FesComputerSignature}
	gp, err := prshell.NewBridgeGP(prshell.BridgeGPConfig{IO: bridge, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	disk := protocol.StagedDisk{SHA256: strings.Repeat("a", 64), Size: 1 << 20,
		Geometry: protocol.DiskGeometry{Cylinders: 2, Heads: 16, SectorsPerTrack: 63, Translation: 1}}
	base := atapaged.BytesBaseImage{Data: make([]byte, disk.Size)}
	delta := &testPRAtaDelta{chunks: make(map[uint32][]byte)}
	var desc corepackage.Descriptor
	desc.Core.ID = "fes.pc286"
	start := func() *prShellAtaMedia {
		m := &prShellAtaMedia{disk: disk, base: base, store: delta}
		if err := m.Prepare(ctx, desc, cg.FesComputerCapabilityMediaAtaDisk, gp, testPRAtaWindow{win}); err != nil {
			t.Fatal(err)
		}
		// Pause the worker so the mock guest can issue deterministic requests.
		if err := m.server.Stop(ctx); err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := start()
	if delta.loads != 1 {
		t.Fatalf("boot sector was not prepared while held: loads=%d", delta.loads)
	}
	if bridge.prepare != 1 || bridge.commit != 1 || bridge.words != [8]uint16{2048, 0, 2, 16, 63, 0, 0, 1} {
		t.Fatalf("disk commit prepare=%d commit=%d words=%v", bridge.prepare, bridge.commit, bridge.words)
	}
	copy(mem.region[cg.FesDe25AtaPagedDataOffset:], bytes.Repeat([]byte{0x5a}, atapaged.SectorBytes))
	binary.LittleEndian.PutUint64(mem.region[cg.FesDe25AtaPagedRequestOffset:], uint64(1)|(uint64(1)<<32)|(uint64(7)<<36))
	if handled, err := first.server.ServiceOnce(ctx); err != nil || !handled {
		t.Fatalf("write handled=%t err=%v", handled, err)
	}
	copy(mem.region[cg.FesDe25AtaPagedDataOffset:], bytes.Repeat([]byte{0x7c}, atapaged.SectorBytes))
	binary.LittleEndian.PutUint64(mem.region[cg.FesDe25AtaPagedRequestOffset:], uint64(2)|(uint64(1)<<32))
	if handled, err := first.server.ServiceOnce(ctx); err != nil || !handled {
		t.Fatalf("boot sector write handled=%t err=%v", handled, err)
	}
	// Execution hold does not set the window's Held bit. Save must fence
	// disk writes and persist the delta while the PR slot is still running.
	io.mu.Lock()
	io.regs[cg.FesDe25HpsWindowStatusOffset] = cg.FesDe25HpsWindowStatusGranted | cg.FesDe25HpsWindowStatusDrained
	io.mu.Unlock()
	if err := first.Save(ctx, gp); err != nil {
		t.Fatal(err)
	}
	if got := bridge.controls; len(got) != 4 || got[2] != uint16(cg.FesComputerDiskControlFreeze) || got[3] != uint16(cg.FesComputerDiskControlSaved) || len(delta.chunks) != 1 {
		t.Fatalf("disk must freeze, save its delta, then mark saved: controls=%v chunks=%d", got, len(delta.chunks))
	}
	io.mu.Lock()
	io.regs[cg.FesDe25HpsWindowStatusOffset] |= cg.FesDe25HpsWindowStatusHeld
	io.mu.Unlock()
	if err := first.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if !delta.hasState || delta.state.BaseSHA256 != disk.SHA256 || len(delta.chunks) != 1 {
		t.Fatalf("missing saved delta: %+v", delta.state)
	}

	second := start()
	loadsAfterPrepare := delta.loads
	binary.LittleEndian.PutUint64(mem.region[cg.FesDe25AtaPagedRequestOffset:], uint64(1))
	if handled, err := second.server.ServiceOnce(ctx); err != nil || !handled {
		t.Fatalf("boot sector read handled=%t err=%v", handled, err)
	}
	if delta.loads != loadsAfterPrepare || !bytes.Equal(mem.region[cg.FesDe25AtaPagedDataOffset:int(cg.FesDe25AtaPagedDataOffset)+atapaged.SectorBytes], bytes.Repeat([]byte{0x7c}, atapaged.SectorBytes)) {
		t.Fatal("relaunch did not serve the prepared saved boot sector")
	}
	binary.LittleEndian.PutUint64(mem.region[cg.FesDe25AtaPagedRequestOffset:], uint64(2)|(uint64(7)<<36))
	if handled, err := second.server.ServiceOnce(ctx); err != nil || !handled {
		t.Fatalf("read handled=%t err=%v", handled, err)
	}
	if !bytes.Equal(mem.region[cg.FesDe25AtaPagedDataOffset:int(cg.FesDe25AtaPagedDataOffset)+atapaged.SectorBytes], bytes.Repeat([]byte{0x5a}, atapaged.SectorBytes)) {
		t.Fatal("relaunch did not restore the guest-written sector")
	}
	copy(mem.region[cg.FesDe25AtaPagedDataOffset:], bytes.Repeat([]byte{0x6b}, atapaged.SectorBytes))
	binary.LittleEndian.PutUint64(mem.region[cg.FesDe25AtaPagedRequestOffset:], uint64(3)|(uint64(1)<<32)|(uint64(7)<<36))
	if handled, err := second.server.ServiceOnce(ctx); err != nil || !handled {
		t.Fatalf("second write handled=%t err=%v", handled, err)
	}
	delta.failSave = true
	before := len(bridge.controls)
	if err := second.Save(ctx, gp); err == nil {
		t.Fatal("failed delta write must fail the save")
	}
	if got := bridge.controls[before:]; len(got) != 1 || got[0] != uint16(cg.FesComputerDiskControlFreeze) {
		t.Fatalf("failed save must leave disk frozen and must not mark it saved: %v", got)
	}
	if err := second.Stop(ctx); err == nil {
		t.Fatal("failed delta write must remain visible during retirement")
	}
}

func TestPRShellAtaStatusReportsTheBoundDisk(t *testing.T) {
	var desc corepackage.Descriptor
	desc.Core.ID = "fes.pc286"
	desc.ABI.ID, desc.ABI.Major, desc.ABI.Minor = cg.FesComputerABIID, 1, 1
	desc.Interfaces = []corepackage.Interface{
		{ID: cg.FesComputerInterfaceMediaAtaDiskID, Major: 1},
		{ID: "fes.fabric.de25-ata-paged", Major: 1},
	}
	sha := strings.Repeat("a", 64)
	p := &programService{prShellActive: true, prShellRunning: true, prShellDesc: desc,
		prShellPackageID: strings.Repeat("b", 64), prShellGen: 7,
		prShellAtaState: programMediaUnitState{mounted: true, persistent: true, gameID: "dos", baseSHA256: sha,
			sha256: sha, revision: protocol.MediaRecordAbsent, format: "ata-disk", bytes: 1 << 20}}
	s := &ProgramService{state: p}
	cps, ok := s.prShellPackageStatus()
	if !ok || cps.PersistenceMode != "persistent" || len(cps.MediaUnits) != 1 || cps.MediaUnits[0].State != protocol.MediaUnitReady ||
		cps.MediaUnits[0].Persistence == nil || cps.MediaUnits[0].Persistence.GameID != "dos" || cps.MediaUnits[0].Persistence.BaseMediaID != sha {
		t.Fatalf("bad mounted-disk status: %+v", cps)
	}
	if units := s.MediaUnits(); len(units) != 1 || units[0].Bytes != 1<<20 {
		t.Fatalf("bad mounted-disk snapshot: %+v", units)
	}
	p.prShellAtaState = programMediaUnitState{}
	cps, ok = s.prShellPackageStatus()
	if !ok || cps.PersistenceMode != "volatile" || len(cps.MediaUnits) != 1 || cps.MediaUnits[0].State != protocol.MediaUnitEmpty {
		t.Fatalf("bad empty-disk status: %+v", cps)
	}
}
