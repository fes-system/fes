// SPDX-License-Identifier: GPL-3.0-or-later

package usbstorage

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
)

type mockMSCBus struct {
	mu          sync.Mutex
	mps         uint16
	disk        []byte
	readOnly    bool
	unitAttnCnt int
	noSyncCache bool
	stallNextIn  bool
	stallNextCSW bool
	stallNextOt  bool
	phaseErrNxt bool

	clearHaltCnt int
	resetCnt     int

	// Active BOT protocol state machine.
	inQueue  [][]byte
	outBuf   []byte
	outStage bool
	outTag   uint32
	outWant  uint32
	outLBA   uint32
	outCount uint16
	senseKey byte
	senseASC byte

	inEP  usb.EndpointDescriptor
	outEP usb.EndpointDescriptor
}

func newMockMSCBus(t *testing.T, mps uint16, disk []byte) (*mockMSCBus, usb.BusDevice) {
	t.Helper()
	b := &mockMSCBus{
		mps:   mps,
		disk:  disk,
		inEP:  usb.EndpointDescriptor{Address: 0x81, TransferType: usb.TransferBulk, MaxPacketSize: mps},
		outEP: usb.EndpointDescriptor{Address: 0x02, TransferType: usb.TransferBulk, MaxPacketSize: mps},
	}
	dev := usb.BusDevice{
		Address: 3,
		Speed:   usb.SpeedHigh,
		Descriptor: usb.DeviceDescriptor{
			VendorID:  0xabcd,
			ProductID: 0x1234,
		},
		Config: usb.FullConfiguration{
			Value: 1,
			Interfaces: []usb.InterfaceDescriptor{{
				Number:    0,
				Class:     ClassMassStorage,
				SubClass:  SubClassSCSI,
				Protocol:  ProtocolBOT,
				Endpoints: []usb.EndpointDescriptor{b.inEP, b.outEP},
			}},
		},
	}
	if mps == 64 {
		dev.Speed = usb.SpeedFull
	}
	return b, dev
}

func (b *mockMSCBus) enqueueDataPackets(data []byte) {
	mps := int(b.mps)
	for off := 0; off < len(data); off += mps {
		end := min(off+mps, len(data))
		cp := append([]byte(nil), data[off:end]...)
		b.inQueue = append(b.inQueue, cp)
	}
}

func (b *mockMSCBus) enqueueCSW(tag uint32, residue uint32, status byte) {
	if b.phaseErrNxt {
		b.phaseErrNxt = false
		status = cswStatusPhaseError
	}
	var csw [cswSize]byte
	binary.LittleEndian.PutUint32(csw[0:4], cswSignature)
	binary.LittleEndian.PutUint32(csw[4:8], tag)
	binary.LittleEndian.PutUint32(csw[8:12], residue)
	csw[12] = status
	b.inQueue = append(b.inQueue, csw[:])
}

func (b *mockMSCBus) handleCBW(cbw []byte) {
	if len(cbw) != cbwSize || binary.LittleEndian.Uint32(cbw[0:4]) != cbwSignature {
		return
	}
	tag := binary.LittleEndian.Uint32(cbw[4:8])
	cdbLen := int(cbw[14])
	cdb := cbw[15 : 15+cdbLen]
	op := cdb[0]

	switch op {
	case scsiInquiry:
		var inq [36]byte
		copy(inq[8:16], "FES     ")
		copy(inq[16:32], "USBFLASH        ")
		copy(inq[32:36], "1.00")
		b.enqueueDataPackets(inq[:])
		b.enqueueCSW(tag, 0, cswStatusPassed)
	case scsiTestUnitReady:
		if b.unitAttnCnt > 0 {
			b.unitAttnCnt--
			b.senseKey, b.senseASC = senseUnitAttention, 0x28
			b.enqueueCSW(tag, 0, cswStatusFailed)
			return
		}
		b.enqueueCSW(tag, 0, cswStatusPassed)
	case scsiRequestSense:
		var s [18]byte
		s[0] = 0x70
		s[2] = b.senseKey
		s[12] = b.senseASC
		b.senseKey, b.senseASC = 0, 0
		b.enqueueDataPackets(s[:])
		b.enqueueCSW(tag, 0, cswStatusPassed)
	case scsiReadCapacity:
		var capBuf [8]byte
		lastLBA := uint32(len(b.disk)/block.SectorSize - 1)
		binary.BigEndian.PutUint32(capBuf[0:4], lastLBA)
		binary.BigEndian.PutUint32(capBuf[4:8], block.SectorSize)
		b.enqueueDataPackets(capBuf[:])
		b.enqueueCSW(tag, 0, cswStatusPassed)
	case scsiRead10:
		lba := binary.BigEndian.Uint32(cdb[2:6])
		cnt := binary.BigEndian.Uint16(cdb[7:9])
		start := int(lba) * block.SectorSize
		end := start + int(cnt)*block.SectorSize
		b.enqueueDataPackets(b.disk[start:end])
		b.enqueueCSW(tag, 0, cswStatusPassed)
	case scsiWrite10:
		b.outStage = true
		b.outTag = tag
		b.outLBA = binary.BigEndian.Uint32(cdb[2:6])
		b.outCount = binary.BigEndian.Uint16(cdb[7:9])
		b.outWant = uint32(b.outCount) * block.SectorSize
		b.outBuf = b.outBuf[:0]
	case scsiSyncCache10:
		if b.noSyncCache {
			b.senseKey, b.senseASC = senseIllegalRequest, 0x20
			b.enqueueCSW(tag, 0, cswStatusFailed)
			return
		}
		b.enqueueCSW(tag, 0, cswStatusPassed)
	default:
		b.senseKey, b.senseASC = senseIllegalRequest, 0x20
		b.enqueueCSW(tag, 0, cswStatusFailed)
	}
}

func (b *mockMSCBus) Service() error                 { return nil }
func (b *mockMSCBus) NextEvent() (usb.HostEvent, bool) { return usb.HostEvent{}, false }
func (b *mockMSCBus) Devices() []usb.BusDevice       { return nil }
func (b *mockMSCBus) Ready() <-chan struct{}         { return nil }

func (b *mockMSCBus) ControlTransfer(_ uint8, reqType, req byte, _, _ uint16, _ []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if reqType == 0x02 && req == 0x01 {
		b.clearHaltCnt++
	}
	if reqType == 0x21 && req == 0xff {
		b.resetCnt++
		b.outStage = false
		b.outBuf = nil
		b.inQueue = nil
	}
	return 0, nil
}

func (b *mockMSCBus) OpenPipe(addr uint8, ep usb.EndpointDescriptor) (usb.Pipe, error) {
	return &mockMSCPipe{bus: b, addr: addr, ep: ep}, nil
}

type mockMSCPipe struct {
	bus    *mockMSCBus
	addr   uint8
	ep     usb.EndpointDescriptor
	closed bool
}

func (p *mockMSCPipe) DeviceAddress() uint8             { return p.addr }
func (p *mockMSCPipe) Endpoint() usb.EndpointDescriptor { return p.ep }
func (p *mockMSCPipe) SetIntervalOverride(time.Duration) {}
func (p *mockMSCPipe) Close() error {
	p.closed = true
	return nil
}

func (p *mockMSCPipe) PollInto(dst []byte) (int, error) {
	p.bus.mu.Lock()
	defer p.bus.mu.Unlock()
	if p.bus.stallNextIn {
		p.bus.stallNextIn = false
		for len(p.bus.inQueue) > 1 {
			p.bus.inQueue = p.bus.inQueue[1:]
		}
		return 0, usb.ErrStall
	}
	if len(p.bus.inQueue) == 0 {
		return 0, nil
	}
	if p.bus.stallNextCSW && len(p.bus.inQueue[0]) == cswSize {
		p.bus.stallNextCSW = false
		return 0, usb.ErrStall
	}
	pkt := p.bus.inQueue[0]
	p.bus.inQueue = p.bus.inQueue[1:]
	return copy(dst, pkt), nil
}

func (p *mockMSCPipe) Write(data []byte) error {
	p.bus.mu.Lock()
	defer p.bus.mu.Unlock()
	if p.bus.stallNextOt {
		p.bus.stallNextOt = false
		return usb.ErrStall
	}
	if p.bus.outStage {
		p.bus.outBuf = append(p.bus.outBuf, data...)
		if uint32(len(p.bus.outBuf)) >= p.bus.outWant {
			if p.bus.readOnly {
				p.bus.senseKey, p.bus.senseASC = senseDataProtect, 0x27
				p.bus.enqueueCSW(p.bus.outTag, p.bus.outWant, cswStatusFailed)
			} else {
				start := int(p.bus.outLBA) * block.SectorSize
				copy(p.bus.disk[start:], p.bus.outBuf[:p.bus.outWant])
				p.bus.enqueueCSW(p.bus.outTag, 0, cswStatusPassed)
			}
			p.bus.outStage = false
			p.bus.outBuf = nil
		}
		return nil
	}
	p.bus.handleCBW(data)
	return nil
}

func (p *mockMSCPipe) WriteDone() (bool, error) { return true, nil }

func makeFAT32DiskBytes(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("mformat"); err != nil {
		t.Skip("mformat not installed")
	}
	dir := t.TempDir()
	img := filepath.Join(dir, "usb.img")
	f, err := os.Create(img)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(40 << 20); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if out, err := exec.Command("mformat", "-i", img, "-F", "-v", "USBSTICK", "::").CombinedOutput(); err != nil {
		t.Fatalf("mformat: %v\n%s", err, out)
	}
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestUSBStorageHSAndFSAndRecovery(t *testing.T) {
	for _, mps := range []uint16{512, 64} {
		disk := make([]byte, 64*block.SectorSize)
		bus, busDev := newMockMSCBus(t, mps, disk)
		bus.unitAttnCnt = 1
		bus.noSyncCache = true

		dev, err := OpenDevice(bus, busDev, time.Now)
		if err != nil {
			t.Fatalf("mps=%d OpenDevice: %v", mps, err)
		}
		if dev.Vendor() != "FES" || dev.Product() != "USBFLASH" {
			t.Fatalf("mps=%d unexpected inquiry: %q %q", mps, dev.Vendor(), dev.Product())
		}

		// Write + read back multi-sector payload (spans multiple 64B and 512B packets).
		payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x12, 0x34}, 512) // 2 KiB = 4 sectors
		if err := dev.WriteSectors(2, payload); err != nil {
			t.Fatalf("mps=%d WriteSectors: %v", mps, err)
		}
		got := make([]byte, len(payload))
		if err := dev.ReadSectors(2, got); err != nil {
			t.Fatalf("mps=%d ReadSectors: %v", mps, err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("mps=%d readback mismatch", mps)
		}
		// Flush tolerates ILLEGAL REQUEST.
		if err := dev.Flush(); err != nil {
			t.Fatalf("mps=%d Flush (noSyncCache): %v", mps, err)
		}

		// Bulk-IN data-stage STALL clears halt, reads CSW, and reports short read; next read succeeds.
		bus.mu.Lock()
		bus.stallNextIn = true
		bus.mu.Unlock()
		if err := dev.ReadSectors(2, got[:512]); !errors.Is(err, ErrProtocol) {
			t.Fatalf("mps=%d expected ErrProtocol on data-stage stall, got %v", mps, err)
		}
		// Bulk-IN CSW-stage STALL recovers transparently.
		bus.mu.Lock()
		bus.stallNextCSW = true
		bus.mu.Unlock()
		if err := dev.ReadSectors(2, got[:512]); err != nil {
			t.Fatalf("mps=%d expected CSW stall recovery, got %v", mps, err)
		}
		if bus.clearHaltCnt < 4 {
			t.Fatalf("mps=%d expected CLEAR_FEATURE on stall recovery, got %d", mps, bus.clearHaltCnt)
		}

		// Phase error triggers Bulk-Only Mass Storage Reset.
		bus.mu.Lock()
		bus.phaseErrNxt = true
		bus.mu.Unlock()
		if err := dev.ReadSectors(2, got[:512]); !errors.Is(err, ErrProtocol) {
			t.Fatalf("mps=%d expected ErrProtocol on phase error, got %v", mps, err)
		}
		if bus.resetCnt != 1 {
			t.Fatalf("mps=%d expected BOT reset count 1, got %d", mps, bus.resetCnt)
		}

		// Read-only DATA PROTECT handling.
		bus.mu.Lock()
		bus.readOnly = true
		bus.mu.Unlock()
		if err := dev.WriteSectors(2, payload[:512]); !errors.Is(err, block.ErrReadOnly) {
			t.Fatalf("mps=%d expected block.ErrReadOnly, got %v", mps, err)
		}
		if !dev.ReadOnly() {
			t.Fatalf("mps=%d expected ReadOnly()=true", mps)
		}
		_ = dev.Close()
	}
}

func TestManagerHotplugMountEjectReattach(t *testing.T) {
	disk := makeFAT32DiskBytes(t)
	bus, busDev := newMockMSCBus(t, 512, disk)
	events := make(chan string, 8)
	mgr := NewManager(bus, Config{
		OnEvent: func(ev string, _ DriveStatus) {
			events <- ev
		},
	})
	defer mgr.Close()

	waitEvent := func(want string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("event = %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for event %q", want)
		}
	}

	// Attach -> mounts FAT32 volume.
	mgr.HandleBusEvent(usb.HostEvent{Kind: usb.DeviceAttached, Device: busDev})
	waitEvent("mounted")

	vol, ok := mgr.MountedVolume()
	if !ok {
		t.Fatal("expected mounted FAT32 volume")
	}
	st := mgr.Status()
	if !st.Mounted || st.Label != "USBSTICK" || !st.Writable {
		t.Fatalf("unexpected status: %+v", st)
	}
	ctx := context.Background()
	if err := vol.ReplaceFile(ctx, "HELLO.TXT", []byte("from-usb0")); err != nil {
		t.Fatalf("ReplaceFile: %v", err)
	}

	// Eject -> unmounts and stays ignored until detached.
	if err := mgr.Eject(ctx); err != nil {
		t.Fatalf("Eject: %v", err)
	}
	waitEvent("ejected")
	if _, ok := mgr.MountedVolume(); ok {
		t.Fatal("expected volume unmounted after eject")
	}
	mgr.HandleBusEvent(usb.HostEvent{Kind: usb.DeviceAttached, Device: busDev})
	if st := mgr.Status(); st.Mounted {
		t.Fatal("ejected drive must not remount before physical detach")
	}

	// Detach + re-attach -> remounts with written file preserved.
	mgr.HandleBusEvent(usb.HostEvent{Kind: usb.DeviceDetached, Device: busDev})
	waitEvent("detached")
	mgr.HandleBusEvent(usb.HostEvent{Kind: usb.DeviceAttached, Device: busDev})
	waitEvent("mounted")

	vol2, ok := mgr.MountedVolume()
	if !ok {
		t.Fatal("expected remounted volume")
	}
	got, err := vol2.ReadFile("HELLO.TXT")
	if err != nil || string(got) != "from-usb0" {
		t.Fatalf("ReadFile after remount = (%q, %v), want from-usb0", string(got), err)
	}
}

func TestManagerEjectDrainsInFlightAndIgnoresZeroWallClock(t *testing.T) {
	disk := makeFAT32DiskBytes(t)
	bus, busDev := newMockMSCBus(t, 512, disk)
	events := make(chan string, 8)
	mgr := NewManager(bus, Config{
		// WallNow returns zero time (unsynced boot); transport timeouts must still use time.Now.
		WallNow: func() time.Time { return time.Time{} },
		OnEvent: func(ev string, _ DriveStatus) {
			events <- ev
		},
	})
	defer mgr.Close()

	mgr.HandleBusEvent(usb.HostEvent{Kind: usb.DeviceAttached, Device: busDev})
	select {
	case got := <-events:
		if got != "mounted" {
			t.Fatalf("event = %q, want mounted", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for mount with zero WallNow")
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	opDone := make(chan error, 1)
	go func() {
		opDone <- mgr.RunWithMount(context.Background(), func(ctx context.Context, vol *fat.Volume) error {
			close(entered)
			<-release
			return vol.ReplaceFile(ctx, "INFLIGHT.TXT", []byte("complete"))
		})
	}()
	<-entered

	ejectDone := make(chan error, 1)
	go func() {
		ejectDone <- mgr.Eject(context.Background())
	}()

	// Eject must block until the admitted RunWithMount finishes, and new ops must fail immediately.
	select {
	case err := <-ejectDone:
		t.Fatalf("Eject returned before in-flight RunWithMount completed: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	if err := mgr.RunWithMount(context.Background(), func(context.Context, *fat.Volume) error { return nil }); !errors.Is(err, ErrDetached) {
		t.Fatalf("new RunWithMount during eject = %v, want ErrDetached", err)
	}

	close(release)
	if err := <-opDone; err != nil {
		t.Fatalf("in-flight RunWithMount failed: %v", err)
	}
	if err := <-ejectDone; err != nil {
		t.Fatalf("Eject failed: %v", err)
	}
}
