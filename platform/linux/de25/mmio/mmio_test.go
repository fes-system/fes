// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package mmio

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/fes-system/fes/platform/de25runtime/generated"
)

type fakeMMIOOps struct {
	pageSize int
	pages    map[uint64][]byte
	opens    int
	maps     int
	unmaps   int
	closes   int
	closeErr error
}

func newFakeMMIOOps() *fakeMMIOOps {
	return &fakeMMIOOps{
		pageSize: 4096,
		pages:    make(map[uint64][]byte),
	}
}

func (f *fakeMMIOOps) PageSize() int { return f.pageSize }
func (f *fakeMMIOOps) Open() (int, error) {
	f.opens++
	return 10, nil
}
func (f *fakeMMIOOps) Close(int) error {
	f.closes++
	return f.closeErr
}
func (f *fakeMMIOOps) Map(_ int, page uint64, length int) ([]byte, error) {
	f.maps++
	buf := make([]byte, length)
	f.pages[page] = buf
	return buf, nil
}
func (f *fakeMMIOOps) Unmap([]byte) error {
	f.unmaps++
	return nil
}
func (f *fakeMMIOOps) Read32(mapping []byte, within int) (uint32, error) {
	return binary.LittleEndian.Uint32(mapping[within : within+4]), nil
}
func (f *fakeMMIOOps) Write32(mapping []byte, within int, value uint32) error {
	binary.LittleEndian.PutUint32(mapping[within:within+4], value)
	return nil
}

func TestMapperPageReuseAlignmentAndClose(t *testing.T) {
	ops := newFakeMMIOOps()
	m := NewMapperWithOps(ops)

	// Exercise NewMapper constructor path.
	prod := NewMapper()
	if err := prod.Close(); err != nil {
		t.Fatalf("prod.Close: %v", err)
	}

	if err := m.Write32(DE25LWH2FBase+0x100, 0x12345678); err != nil {
		t.Fatalf("Write32: %v", err)
	}
	v, err := m.Read32(DE25LWH2FBase + 0x100)
	if err != nil || v != 0x12345678 {
		t.Fatalf("Read32=(%#x,%v)", v, err)
	}
	// Same page reuses mapping.
	if err := m.Write32(DE25LWH2FBase+0x200, 0xabcdef01); err != nil {
		t.Fatalf("Write32 same page: %v", err)
	}
	if ops.opens != 1 || ops.maps != 1 {
		t.Fatalf("expected 1 open and 1 map, got opens=%d maps=%d", ops.opens, ops.maps)
	}
	// New page creates a second mapping.
	if err := m.Write32(DE25LWH2FBase+0x10300, 0xdeadbeef); err != nil {
		t.Fatalf("Write32 second page: %v", err)
	}
	if ops.maps != 2 {
		t.Fatalf("expected 2 maps, got %d", ops.maps)
	}
	// Unaligned access rejected.
	if _, err := m.Read32(DE25LWH2FBase + 2); !errors.Is(err, ErrUnaligned) {
		t.Fatalf("expected ErrUnaligned read, got %v", err)
	}
	if err := m.Write32(DE25LWH2FBase+1, 0); !errors.Is(err, ErrUnaligned) {
		t.Fatalf("expected ErrUnaligned write, got %v", err)
	}

	ops.closeErr = errors.New("boom")
	if err := m.Close(); err == nil {
		t.Fatal("expected close error")
	}
	if ops.unmaps != 2 || ops.closes != 1 {
		t.Fatalf("unmaps=%d closes=%d", ops.unmaps, ops.closes)
	}
	if _, err := m.Read32(DE25LWH2FBase + 0x100); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after close, got %v", err)
	}
	if err := m.Close(); err == nil {
		t.Fatal("expected sticky close error on second Close")
	}
}

func TestAdaptersAndAllowlists(t *testing.T) {
	ops := newFakeMMIOOps()
	m := NewMapperWithOps(ops)
	defer func() { _ = m.Close() }()

	// ComputerIO allows reads through FetchAddressOffset and writes only to GpoOffset.
	comp := NewComputerIO(m)
	if err := comp.Write32(generated.FesDe25ComputerGpoOffset, 0x42); err != nil {
		t.Fatalf("comp.Write32 GPO: %v", err)
	}
	if err := comp.Write32(generated.FesDe25ComputerIdOffset, 0); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for non-GPO write, got %v", err)
	}
	if v, err := comp.Read32(generated.FesDe25ComputerGpoOffset); err != nil || v != 0x42 {
		t.Fatalf("comp.Read32 GPO=(%#x,%v)", v, err)
	}
	if _, err := comp.Read32(generated.FesDe25ComputerFetchAddressOffset); err != nil {
		t.Fatalf("comp.Read32 FetchAddress: %v", err)
	}
	if _, err := comp.Read32(generated.FesDe25ComputerSpan); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for comp read past span, got %v", err)
	}

	// Model 3 & NDS loader adapters.
	m3 := NewModel3LoaderIO(m)
	if err := m3.Write32(generated.FesDe25Model3LoaderAddrOffset, 0x1111); err != nil {
		t.Fatalf("m3.Write32: %v", err)
	}
	if v, err := m3.Read32(generated.FesDe25Model3LoaderAddrOffset); err != nil || v != 0x1111 {
		t.Fatalf("m3.Read32=(%#x,%v)", v, err)
	}
	if err := m3.Write32(generated.FesDe25Model3LoaderSpan, 0); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for m3, got %v", err)
	}

	nds := NewNDSLoaderIO(m)
	if err := nds.Write32(generated.FesDe25NdsLoaderCmdOffset, 0x2222); err != nil {
		t.Fatalf("nds.Write32: %v", err)
	}
	if v, err := nds.Read32(generated.FesDe25NdsLoaderCmdOffset); err != nil || v != 0x2222 {
		t.Fatalf("nds.Read32=(%#x,%v)", v, err)
	}

	// PR bridge allowlist.
	prb := NewPRBridgeIO(m)
	if err := prb.Write32(0x08, 0x01); err != nil {
		t.Fatalf("prb.Write32(0x08,1): %v", err)
	}
	if err := prb.Write32(0x08, 0x02); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for prb(0x08,2), got %v", err)
	}
	if _, err := prb.Read32(0x28); err != nil {
		t.Fatalf("prb.Read32(0x28): %v", err)
	}
	if _, err := prb.Read32(0x20); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for prb read 0x20, got %v", err)
	}

	// PR control allowlist.
	prc := NewPRControlIO(m)
	if err := prc.Write32(generated.FesDe25PrControlArgumentOffset, 0x33); err != nil {
		t.Fatalf("prc.Write32 arg: %v", err)
	}
	if err := prc.Write32(generated.FesDe25PrControlIdOffset, 0); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for prc read-only write, got %v", err)
	}
	if _, err := prc.Read32(generated.FesDe25PrControlBuildId0Offset); err != nil {
		t.Fatalf("prc.Read32 BuildId0: %v", err)
	}
	if _, err := prc.Read32(generated.FesDe25PrControlArgumentOffset); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for prc write-only read, got %v", err)
	}

	// HPSWindowIO adapter.
	hwin := NewHPSWindowIO(m, DE25LWH2FBase+uint64(generated.FesDe25HpsWindowPeripheralOffset), generated.FesDe25HpsWindowControlSpan)
	hwin.Write32(generated.FesDe25HpsWindowCommandOffset, generated.FesDe25HpsWindowCommandGrant)
	if got := hwin.Read32(generated.FesDe25HpsWindowCommandOffset); got != generated.FesDe25HpsWindowCommandGrant {
		t.Fatalf("hwin.Read32=%#x", got)
	}
	if hwin.Err() != nil {
		t.Fatalf("unexpected hwin.Err(): %v", hwin.Err())
	}
	hwin.Write32(generated.FesDe25HpsWindowControlSpan, 1)
	if !errors.Is(hwin.Err(), ErrOutOfBounds) {
		t.Fatalf("expected sticky ErrOutOfBounds, got %v", hwin.Err())
	}
}

func TestMisterShellIO(t *testing.T) {
	ops := newFakeMMIOOps()
	m := NewMapperWithOps(ops)
	ms := NewMisterShellIO(m)

	if err := ms.Write32(generated.FesMisterShellGpoOffset, 0xa5a5); err != nil {
		t.Fatalf("ms.Write32 gpo: %v", err)
	}
	got, err := ms.Read32(generated.FesMisterShellGpoOffset)
	if err != nil || got != 0xa5a5 {
		t.Fatalf("ms.Read32 gpo = (%#x, %v), want 0xa5a5", got, err)
	}
	if _, err := ms.Read32(generated.FesMisterShellSpan); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds at span end, got %v", err)
	}
	if err := ms.Write32(generated.FesMisterShellGpoOffset+2, 1); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds for unaligned write, got %v", err)
	}
}
