// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/pc386net"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type stubPC386NetHost struct{}

func (stubPC386NetHost) OpenUDP(uint16) (pc386net.UDPSocket, error) {
	return nil, net.ErrClosed
}
func (stubPC386NetHost) DialTCP(context.Context, netip.AddrPort) (net.Conn, error) {
	return nil, net.ErrClosed
}
func (stubPC386NetHost) ResolveIPv4(context.Context, string) ([]netip.Addr, error) {
	return nil, net.ErrClosed
}
func (stubPC386NetHost) DNSServers() []netip.Addr {
	return []netip.Addr{netip.MustParseAddr("1.1.1.1")}
}
func (stubPC386NetHost) ExchangeICMP(_ context.Context, _ netip.Addr, _, _ uint16, payload []byte) ([]byte, bool, error) {
	return append([]byte(nil), payload...), true, nil
}

func TestPC386NetAdmissionNatAndStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu

	store, _ := newLibraryTestStore(t, r, fstest.MapFS{})
	if err := store.SetLibraryDataRoots(packagestore.FESData3CoreDataRoot, packagestore.FESData3MediaDataRoot, packagestore.FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	r.f.s.state.store = store

	pc386Spec, _ := runtimeadmission.FindDE25StandardCore("fes.pc386")
	fwSize := 0
	if len(pc386Spec.FirmwareBytes) > 0 {
		fwSize = int(pc386Spec.FirmwareBytes[0])
	}
	buildPkg := func(spec runtimeadmission.DE25StandardCore) (packagestore.Request, []byte) {
		req, files, _, _ := standardPackageFixture(t, loader, spec, fwSize, packagestore.TapeRequest{}, packagestore.TapeRequest{})
		romIn := files[req.Path]
		if len(req.Sources) > 0 {
			var werr error
			romIn, werr = corepackage.WriteROMInput(corepackage.ROMInput{Package: romIn, ROM: files[req.Sources[0].Path]})
			if werr != nil {
				t.Fatal(werr)
			}
		}
		return req, romIn
	}
	reqNoNet, romNoNet := buildPkg(pc386Spec)

	pc386NetSpec := pc386Spec
	pc386NetSpec.Interfaces = append(append([]runtimeadmission.DE25StandardInterface(nil), pc386Spec.Interfaces...), runtimeadmission.DE25StandardInterface{
		ID:       protocol.Pc386NetInterfaceID,
		Major:    1,
		Minor:    0,
		Required: false,
	})
	reqWithNet, romWithNet := buildPkg(pc386NetSpec)

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	pc386Port := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	pc386Port.fwExpectedBytes = uint32(fwSize)
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pc386Port.dataTag = uint16(cg.FesComputerPc386MachineTag)
	pc386Port.dataMajor = computer.Pc386MachineLayout.Major
	pc386Port.dataMinor = computer.Pc386MachineLayout.Minor
	r.f.cpu.port = pc386Port
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: pc386Port}

	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesPc386NetWindowOffset)+int(cg.FesPc386NetWindowBytes))}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := r.f.s.SetHPSWindowOpener(func(ctx context.Context, gen, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base: 0x2000_0000, Span: uint64(len(winMem.buf)), Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}

	_, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}

	netOff := cg.FesPc386NetWindowOffset
	loadU64 := func(off uint32) uint64 {
		return atomic.LoadUint64((*uint64)(unsafe.Pointer(&winMem.buf[off])))
	}
	storeU64 := func(off uint32, v uint64) {
		atomic.StoreUint64((*uint64)(unsafe.Pointer(&winMem.buf[off])), v)
	}

	// 1. Package without fes.fabric.pc386-net rejects active mode.
	r.f.s.SetPC386NetHost(func() pc386net.HostNet { return stubPC386NetHost{} })
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romNoNet)), bytes.NewReader(romNoNet), reqNoNet.PackageID, protocol.LibraryMachineBinding{
		GameID: "doom-net",
		Net:    &protocol.NetSettings{Mode: "nat"},
	}); apiErr == nil || apiErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected CodeUnsupportedOperation without pc386-net interface, got %+v", apiErr)
	}

	// 2. Missing host network rejects active mode with CodeUnavailable.
	r.f.s.SetPC386NetHost(nil)
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romWithNet)), bytes.NewReader(romWithNet), reqWithNet.PackageID, protocol.LibraryMachineBinding{
		GameID: "doom-net",
		Net:    &protocol.NetSettings{Mode: "nat"},
	}); apiErr == nil || apiErr.Code != protocol.CodeUnavailable {
		t.Fatalf("expected CodeUnavailable without host network, got %+v", apiErr)
	}

	// 3. Mode "off" succeeds and leaves HostCtl zero.
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romWithNet)), bytes.NewReader(romWithNet), reqWithNet.PackageID, protocol.LibraryMachineBinding{
		GameID: "doom-net",
		Net:    &protocol.NetSettings{Mode: "off"},
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(net off): %+v", apiErr)
	}
	if ctl := loadU64(netOff + cg.FesPc386NetHostCtlOffset); ctl != 0 {
		t.Fatalf("expected HostCtl=0 when net mode is off, got %#x", ctl)
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}

	// 4. Active NAT mode starts pc386net service, answers ARP + DHCP, and clears HostCtl on Stop.
	r.f.s.SetPC386NetHost(func() pc386net.HostNet { return stubPC386NetHost{} })
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romWithNet)), bytes.NewReader(romWithNet), reqWithNet.PackageID, protocol.LibraryMachineBinding{
		GameID: "doom-net",
		Net:    &protocol.NetSettings{Mode: "nat", Mac: "02:fe:53:12:34:56"},
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(net nat): %+v", apiErr)
	}
	ctl := loadU64(netOff + cg.FesPc386NetHostCtlOffset)
	gen := uint16(ctl >> 32)
	wantBits := uint32(cg.FesPc386NetHostCtlEnableBit | cg.FesPc386NetHostCtlLinkUpBit)
	if uint32(ctl) != cg.FesPc386NetMagic || gen == 0 || uint32(ctl>>48)&wantBits != wantBits {
		t.Fatalf("unexpected HostCtl=%#x", ctl)
	}

	pushTx := func(seq uint32, frame []byte) {
		slot := seq % cg.FesPc386NetTxRingSlots
		off := netOff + cg.FesPc386NetTxRingOffset + slot*cg.FesPc386NetTxRingSlotBytes
		storeU64(off, uint64(len(frame))|(uint64(seq)<<32))
		copy(winMem.buf[off+8:], frame)
		storeU64(netOff+cg.FesPc386NetCoreTxProducedOffset, uint64(seq+1)|(uint64(gen)<<32))
	}
	var rxConsumed uint32
	waitRx := func(wantDesc string, match func([]byte) bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			prod := loadU64(netOff + cg.FesPc386NetHostRxProducedOffset)
			if uint16(prod>>32) == gen && uint32(prod) > rxConsumed {
				slot := rxConsumed % cg.FesPc386NetRxRingSlots
				off := netOff + cg.FesPc386NetRxRingOffset + slot*cg.FesPc386NetRxRingSlotBytes
				hdr := loadU64(off)
				n := int(hdr & 0xFFFF)
				frame := append([]byte(nil), winMem.buf[off+8:off+8+uint32(n)]...)
				rxConsumed++
				storeU64(netOff+cg.FesPc386NetCoreRxConsumedOffset, uint64(rxConsumed)|(uint64(gen)<<32))
				if match(frame) {
					return
				}
				continue
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", wantDesc)
	}

	// Push guest ARP request for gateway 10.0.2.2.
	gmac := []byte{0x02, 0xfe, 0x53, 0x12, 0x34, 0x56}
	arp := make([]byte, 60)
	for i := 0; i < 6; i++ {
		arp[i] = 0xFF
	}
	copy(arp[6:12], gmac)
	binary.BigEndian.PutUint16(arp[12:14], 0x0806)
	binary.BigEndian.PutUint16(arp[14:16], 1)
	binary.BigEndian.PutUint16(arp[16:18], 0x0800)
	arp[18], arp[19] = 6, 4
	binary.BigEndian.PutUint16(arp[20:22], 1)
	copy(arp[22:28], gmac)
	copy(arp[28:32], pc386net.NatGuestIP[:])
	copy(arp[38:42], pc386net.NatGatewayIP[:])
	pushTx(0, arp)
	waitRx("ARP reply", func(f []byte) bool {
		return len(f) >= 42 && f[12] == 0x08 && f[13] == 0x06 && f[21] == 2
	})

	// Push guest DHCP DISCOVER.
	dhcp := make([]byte, 314)
	for i := 0; i < 6; i++ {
		dhcp[i] = 0xFF
	}
	copy(dhcp[6:12], gmac)
	binary.BigEndian.PutUint16(dhcp[12:14], 0x0800)
	dhcp[14] = 0x45
	binary.BigEndian.PutUint16(dhcp[16:18], 300)
	dhcp[22], dhcp[23] = 64, 17
	copy(dhcp[30:34], []byte{255, 255, 255, 255})
	binary.BigEndian.PutUint16(dhcp[34:36], 68)
	binary.BigEndian.PutUint16(dhcp[36:38], 67)
	binary.BigEndian.PutUint16(dhcp[38:40], 280)
	dhcp[42], dhcp[43], dhcp[44] = 1, 1, 6
	copy(dhcp[70:76], gmac)
	binary.BigEndian.PutUint32(dhcp[42+236:42+240], 0x63825363)
	dhcp[42+240], dhcp[42+241], dhcp[42+242], dhcp[42+243] = 53, 1, 1, 255
	pushTx(1, dhcp)
	waitRx("DHCP OFFER", func(f []byte) bool {
		return len(f) >= 42+243 && f[42+242] == 2 && bytes.Equal(f[42+16:42+20], pc386net.NatGuestIP[:])
	})

	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
	if afterCtl := loadU64(netOff + cg.FesPc386NetHostCtlOffset); afterCtl != 0 {
		t.Fatalf("expected HostCtl zeroed on Stop, got %#x", afterCtl)
	}
}
