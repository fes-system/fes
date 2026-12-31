// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"net"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/de25runtime/pc386serial"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type stubPC386SerialTransport struct {
	onListen func(uint16) (net.Listener, error)
}

func (stubPC386SerialTransport) DialTCP(context.Context, string, uint16) (net.Conn, error) {
	return nil, net.ErrClosed
}
func (s stubPC386SerialTransport) ListenTCP(port uint16) (net.Listener, error) {
	if s.onListen != nil {
		return s.onListen(port)
	}
	return nil, net.ErrClosed
}

func TestPC386SerialAdmissionModemAndStop(t *testing.T) {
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
	reqNoSerial, romNoSerial := buildPkg(pc386Spec)

	pc386SerialSpec := pc386Spec
	pc386SerialSpec.Interfaces = append(append([]runtimeadmission.DE25StandardInterface(nil), pc386Spec.Interfaces...), runtimeadmission.DE25StandardInterface{
		ID:       protocol.Pc386SerialInterfaceID,
		Major:    1,
		Minor:    0,
		Required: false,
	})
	reqWithSerial, romWithSerial := buildPkg(pc386SerialSpec)

	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	pc386Port := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	pc386Port.fwExpectedBytes = uint32(fwSize)
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pc386Port.dataTag = uint16(cg.FesComputerPc386MachineTag)
	pc386Port.dataMajor = computer.Pc386MachineLayout.Major
	pc386Port.dataMinor = computer.Pc386MachineLayout.Minor
	r.f.cpu.port = pc386Port
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: pc386Port}

	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesPc386SerialWindowOffset)+int(cg.FesPc386SerialWindowBytes))}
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

	link, controller := newProgramNetwork(t)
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

	serOff := cg.FesPc386SerialWindowOffset
	loadU64 := func(off uint32) uint64 {
		return atomic.LoadUint64((*uint64)(unsafe.Pointer(&winMem.buf[off])))
	}
	storeU64 := func(off uint32, v uint64) {
		atomic.StoreUint64((*uint64)(unsafe.Pointer(&winMem.buf[off])), v)
	}

	// 1. Package without fes.fabric.pc386-serial rejects active mode.
	r.f.s.SetPC386SerialTransport(func() pc386serial.Transport { return stubPC386SerialTransport{} })
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romNoSerial)), bytes.NewReader(romNoSerial), reqNoSerial.PackageID, protocol.LibraryMachineBinding{
		GameID: "dos-bbs",
		Serial: &protocol.SerialSettings{Mode: "modem"},
	}); apiErr == nil || apiErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected CodeUnsupportedOperation without pc386-serial interface, got %+v", apiErr)
	}

	// 2. Missing transport rejects active mode with CodeUnavailable.
	r.f.s.SetPC386SerialTransport(nil)
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romWithSerial)), bytes.NewReader(romWithSerial), reqWithSerial.PackageID, protocol.LibraryMachineBinding{
		GameID: "dos-bbs",
		Serial: &protocol.SerialSettings{Mode: "modem"},
	}); apiErr == nil || apiErr.Code != protocol.CodeUnavailable {
		t.Fatalf("expected CodeUnavailable without serial transport, got %+v", apiErr)
	}

	// 3. Mode "off" succeeds and leaves HostCtl zero.
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romWithSerial)), bytes.NewReader(romWithSerial), reqWithSerial.PackageID, protocol.LibraryMachineBinding{
		GameID: "dos-bbs",
		Serial: &protocol.SerialSettings{Mode: "off"},
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(serial off): %+v", apiErr)
	}
	if ctl := loadU64(serOff + cg.FesPc386SerialHostCtlOffset); ctl != 0 {
		t.Fatalf("expected HostCtl=0 when serial mode is off, got %#x", ctl)
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}

	// 4. Active modem mode initializes HostCtl, responds to AT\r with OK\r\n, and clears HostCtl on Stop.
	r.f.s.SetPC386SerialTransport(func() pc386serial.Transport { return stubPC386SerialTransport{} })
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romWithSerial)), bytes.NewReader(romWithSerial), reqWithSerial.PackageID, protocol.LibraryMachineBinding{
		GameID: "dos-bbs",
		Serial: &protocol.SerialSettings{Mode: "modem"},
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(serial modem): %+v", apiErr)
	}
	ctl := loadU64(serOff + cg.FesPc386SerialHostCtlOffset)
	gen := uint16(ctl >> 32)
	if uint32(ctl) != cg.FesPc386SerialMagic || gen == 0 || uint32(ctl>>48)&cg.FesPc386SerialHostCtlEnableBit == 0 {
		t.Fatalf("unexpected HostCtl=%#x", ctl)
	}

	// Push "AT\r" into guest TX ring.
	for i, b := range []byte("AT\r") {
		slot := uint32(i) % cg.FesPc386SerialTxRingSlots
		off := serOff + cg.FesPc386SerialTxRingOffset + slot*8
		storeU64(off, uint64(b)|(uint64(uint32(i)+1)<<32))
	}
	storeU64(serOff+cg.FesPc386SerialCoreTxProducedOffset, uint64(3)|(uint64(gen)<<32)|(uint64(cg.FesPc386SerialCoreTxProducedDtrBit)<<48))

	// Wait for modem echo + OK in host RX ring.
	deadline := time.Now().Add(2 * time.Second)
	var rx []byte
	for time.Now().Before(deadline) {
		prod := loadU64(serOff + cg.FesPc386SerialHostRxProducedOffset)
		count := uint32(prod)
		if count > uint32(len(rx)) {
			for i := uint32(len(rx)); i < count; i++ {
				slot := i % cg.FesPc386SerialRxRingSlots
				word := loadU64(serOff + cg.FesPc386SerialRxRingOffset + slot*8)
				rx = append(rx, byte(word))
			}
			storeU64(serOff+cg.FesPc386SerialCoreRxConsumedOffset, uint64(count)|(uint64(gen)<<32))
		}
		if bytes.Contains(rx, []byte("OK\r\n")) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !bytes.Contains(rx, []byte("OK\r\n")) {
		t.Fatalf("expected modem OK reply in RX ring, got %q", string(rx))
	}

	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
	if afterCtl := loadU64(serOff + cg.FesPc386SerialHostCtlOffset); afterCtl != 0 {
		t.Fatalf("expected HostCtl=0 after Stop, got %#x", afterCtl)
	}

	// 5. tcp_listen defers ListenTCP until launchWithRetainer has resumed the network.
	var listenCalled atomic.Bool
	var listenAvailErr atomic.Value
	var ln net.Listener
	r.f.s.SetPC386SerialTransport(func() pc386serial.Transport {
		return stubPC386SerialTransport{onListen: func(port uint16) (net.Listener, error) {
			listenCalled.Store(true)
			if err := link.link.Available(); err != nil {
				listenAvailErr.Store(err)
			}
			var lErr error
			ln, lErr = net.Listen("tcp", "127.0.0.1:0")
			return ln, lErr
		}}
	})
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romWithSerial)), bytes.NewReader(romWithSerial), reqWithSerial.PackageID, protocol.LibraryMachineBinding{
		GameID: "dos-bbs",
		Serial: &protocol.SerialSettings{Mode: "tcp_listen", ListenPort: 2323},
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(serial tcp_listen): %+v", apiErr)
	}
	if !listenCalled.Load() {
		t.Fatal("expected ListenTCP to be called after launch resumed the network")
	}
	if err := listenAvailErr.Load(); err != nil {
		t.Fatalf("network link was unavailable (paused) when ListenTCP ran: %v", err)
	}
	if listenCtl := loadU64(serOff + cg.FesPc386SerialHostCtlOffset); uint32(listenCtl) != cg.FesPc386SerialMagic || uint32(listenCtl>>48)&cg.FesPc386SerialHostCtlEnableBit == 0 {
		t.Fatalf("expected active HostCtl after tcp_listen launch, got %#x", listenCtl)
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
	if afterCtl := loadU64(serOff + cg.FesPc386SerialHostCtlOffset); afterCtl != 0 {
		t.Fatalf("expected HostCtl=0 after tcp_listen Stop, got %#x", afterCtl)
	}
}
