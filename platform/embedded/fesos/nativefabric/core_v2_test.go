// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	eg "github.com/fes-system/fes/platform/embedded/fesos/embeddedcontrol/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/maccontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

type fakeCoreV2Endpoint struct {
	caps      uint64
	build     [16]byte
	gpo, gpi  uint32
	holds     int
	runs      int
	pads      int
	lastPad   uint16

	media0State     uint16
	media0Data      []byte
	media0Committed bool
	runsAtROMCommit int

	mediaState     [cg.FesCoreMediaUnitCount]uint16
	unit0Writable  bool
	mediaTotal     [cg.FesCoreMediaUnitCount]uint32
	mediaWantCRC   [cg.FesCoreMediaUnitCount]uint32
	mediaChunkOff  [cg.FesCoreMediaUnitCount]uint32
	mediaChunkLen  [cg.FesCoreMediaUnitCount]uint32
	mediaData      [cg.FesCoreMediaUnitCount][]byte
	mediaCommitted [cg.FesCoreMediaUnitCount]bool
	mediaEjected   [cg.FesCoreMediaUnitCount]bool
	mediaBegin     [cg.FesCoreMediaUnitCount][4]uint16
	mediaChunk     [cg.FesCoreMediaUnitCount][4]uint16
	lastChunkUnit  uint32

	kbdMode      uint16
	kbdRows      [9]uint16
	kbdEvents    int
	lastKbdUsage uint32
	lastKbdPress uint16
	analog       [16]uint16
	ptrRelCount  int
	lastPtrIdx   uint32
	wallClock    [4]uint16
	persistWords []uint16
	persistTag   uint16
	overlayState uint16
	snapBytes    [cg.FesCoreMediaUnitCount][]byte
	snapFlags    [cg.FesCoreMediaUnitCount]uint16
	snapOff      uint32
	snapLen      uint32
	snapUnit     uint32
}

func (f *fakeCoreV2Endpoint) Read32(offset uint32) (uint32, error) {
	switch offset {
	case cg.FesDe25ComputerIdOffset:
		return cg.FesDe25ComputerIdentity, nil
	case cg.FesDe25ComputerVersionOffset:
		return cg.FesDe25ComputerVersion, nil
	case cg.FesDe25ComputerStatusOffset:
		return cg.FesDe25ComputerStatusReady, nil
	case cg.FesDe25ComputerGpoOffset:
		return f.gpo, nil
	case cg.FesDe25ComputerGpiOffset:
		return f.gpi, nil
	default:
		return 0, nil
	}
}

func (f *fakeCoreV2Endpoint) Write32(offset, word uint32) error {
	if offset != cg.FesDe25ComputerGpoOffset {
		return nil
	}
	f.gpo = word
	ack := uint32(0)
	if word&cg.FesCoreRequestMask != 0 {
		ack = cg.FesCoreAckMask
	}
	op := (word & cg.FesCoreOpcodeMask) >> 24
	idx := (word & cg.FesCoreIndexMask) >> 16
	arg := uint16(word & cg.FesCoreArgumentMask)
	var resp uint16
	switch op {
	case cg.FesCoreOpcodeIdentity:
		switch idx {
		case cg.FesCoreIdentityMagic0Index:
			resp = uint16(cg.FesCoreIdentityMagic0)
		case cg.FesCoreIdentityMagic1Index:
			resp = uint16(cg.FesCoreIdentityMagic1)
		case cg.FesCoreIdentityTransportMajorIndex:
			resp = uint16(cg.FesCoreTransportMajor)
		case cg.FesCoreIdentityTransportMinorIndex:
			resp = uint16(cg.FesCoreTransportMinor)
		case cg.FesCoreIdentityAbiTagIndex:
			resp = uint16(cg.FesCoreAbiTag)
		case cg.FesCoreIdentityAbiMajorIndex:
			resp = uint16(cg.FesCoreAbiMajor)
		case cg.FesCoreIdentityAbiMinorIndex:
			resp = uint16(cg.FesCoreAbiMinor)
		case cg.FesCoreIdentityCapWordCountIndex:
			resp = uint16(cg.FesCoreIdentityCapWordCount)
		default:
			if idx >= cg.FesCoreIdentityBuildIDStartIndex && idx < cg.FesCoreIdentityBuildIDStartIndex+8 {
				i := int(idx - cg.FesCoreIdentityBuildIDStartIndex)
				resp = uint16(f.build[2*i]) | uint16(f.build[2*i+1])<<8
			} else if idx >= cg.FesCoreIdentityCapabilitiesStartIndex && idx < cg.FesCoreIdentityCapabilitiesStartIndex+4 {
				w := idx - cg.FesCoreIdentityCapabilitiesStartIndex
				resp = uint16(f.caps >> (w * 16))
			}
		}
	case cg.FesCoreOpcodeVideoInfo:
		switch idx {
		case cg.FesCoreVideoInfoWidthIndex:
			resp = 320
		case cg.FesCoreVideoInfoHeightIndex:
			resp = 240
		case cg.FesCoreVideoInfoStatusFlagsIndex:
			resp = uint16(cg.FesCoreVideoStatusReadyMask)
		}
	case cg.FesCoreOpcodeExecution:
		if arg == uint16(cg.FesCoreExecutionHoldReset) {
			f.holds++
		} else if arg == uint16(cg.FesCoreExecutionRelease) {
			f.runs++
		}
	case cg.FesCoreOpcodeGamepadButtons:
		f.pads++
		f.lastPad = arg
	case cg.FesCoreOpcodeGamepadAnalog:
		if idx < 16 {
			f.analog[idx] = arg
		}
	case cg.FesCoreOpcodeKeyboardHid:
		if idx < 9 {
			f.kbdRows[idx] = arg
		}
	case cg.FesCoreOpcodeKeyboardEvent:
		f.kbdEvents++
		f.lastKbdUsage = idx
		f.lastKbdPress = arg
		resp = uint16(cg.FesCoreKeyboardStatusAcceptedMask)
	case cg.FesCoreOpcodeKeyboardStatus:
		if idx == cg.FesCoreKeyboardStatusModeIndex {
			resp = f.kbdMode
		}
	case cg.FesCoreOpcodePointerRelative:
		f.ptrRelCount++
		f.lastPtrIdx = idx
	case cg.FesCoreOpcodeOverlayInfo:
		fb := uint32(1280 * 720 * 4)
		sb := uint32(4 << 20)
		vals := [14]uint16{1280, 720, 5120, uint16(fb), uint16(fb >> 16), uint16(sb), uint16(sb >> 16), 1, 2, f.overlayState, 0, 0, 0, 0}
		if int(idx) < len(vals) {
			resp = vals[idx]
		}
	case cg.FesCoreOpcodeOverlayConfigure:
		f.overlayState |= 1
	case cg.FesCoreOpcodeOverlayControl:
		if arg == 1 {
			f.overlayState = (f.overlayState &^ 8) | 2
		} else if arg == 0 {
			f.overlayState = (f.overlayState &^ 2) | 8
		}
	case cg.FesCoreOpcodePersistInfo:
		vals := [4]uint16{uint16(len(f.persistWords)), f.persistTag, 1, 0}
		if int(idx) < len(vals) {
			resp = vals[idx]
		}
	case cg.FesCoreOpcodePersistControl:
	case cg.FesCoreOpcodePersistRead:
		if int(idx) < len(f.persistWords) {
			resp = f.persistWords[idx]
		}
	case cg.FesCoreOpcodePersistWrite:
		if int(idx) < len(f.persistWords) {
			f.persistWords[idx] = arg
		}
	case cg.FesCoreOpcodeWallClock:
		if idx < 4 {
			f.wallClock[idx] = arg
		}
	case cg.FesCoreOpcodeMediaInfo:
		unit := idx / cg.FesCoreMediaInfoStride
		field := idx % cg.FesCoreMediaInfoStride
		if unit < cg.FesCoreMediaUnitCount {
			switch field {
			case cg.FesCoreMediaInfoMinLoField:
				resp = 1024
			case cg.FesCoreMediaInfoMaxLoField:
				resp = 0
			case cg.FesCoreMediaInfoMaxHiField:
				resp = 16 // 1 MiB
			case cg.FesCoreMediaInfoChunkMaxField:
				resp = uint16(cg.FesCoreMediaChunkMaxBytes)
			case cg.FesCoreMediaInfoStateField:
				if f.mediaState[unit] == 0 {
					f.mediaState[unit] = uint16(cg.FesCoreMediaStateEmpty)
				}
				resp = f.mediaState[unit]
			case cg.FesCoreMediaInfoFlagsField:
				if unit == 0 && !f.unit0Writable {
					resp = uint16(cg.FesCoreMediaFlagRomLoadOnlyMask)
				} else {
					resp = uint16(cg.FesCoreMediaFlagHotSwapMask | cg.FesCoreMediaFlagWritableMask)
				}
			}
		}
	case cg.FesCoreOpcodeMediaBegin:
		unit := idx / cg.FesCoreMediaHeaderStride
		w := idx % cg.FesCoreMediaHeaderStride
		if unit < cg.FesCoreMediaUnitCount {
			f.mediaBegin[unit][w] = arg
			if w == 3 {
				f.mediaTotal[unit] = uint32(f.mediaBegin[unit][0]) | uint32(f.mediaBegin[unit][1])<<16
				f.mediaWantCRC[unit] = uint32(f.mediaBegin[unit][2]) | uint32(f.mediaBegin[unit][3])<<16
				f.mediaData[unit] = make([]byte, f.mediaTotal[unit])
				f.mediaCommitted[unit] = false
				f.mediaState[unit] = uint16(cg.FesCoreMediaStateLoading)
				if unit == 0 {
					f.media0Committed = false
					f.media0Data = f.mediaData[0]
				}
			}
		}
	case cg.FesCoreOpcodeMediaChunk:
		unit := idx / cg.FesCoreMediaHeaderStride
		w := idx % cg.FesCoreMediaHeaderStride
		if unit < cg.FesCoreMediaUnitCount && w < 3 {
			f.mediaChunk[unit][w] = arg
			if w == 2 {
				f.lastChunkUnit = unit
				f.mediaChunkOff[unit] = uint32(f.mediaChunk[unit][0]) | uint32(f.mediaChunk[unit][1])<<16
				f.mediaChunkLen[unit] = uint32(f.mediaChunk[unit][2])
			}
		}
	case cg.FesCoreOpcodeMediaData:
		u := f.lastChunkUnit
		off := int(f.mediaChunkOff[u]) + int(idx)*2
		if off >= 0 && off < len(f.mediaData[u]) {
			f.mediaData[u][off] = byte(arg)
		}
		if off+1 >= 0 && off+1 < len(f.mediaData[u]) {
			f.mediaData[u][off+1] = byte(arg >> 8)
		}
	case cg.FesCoreOpcodeMediaCommit:
		if idx < cg.FesCoreMediaUnitCount && uint32(len(f.mediaData[idx])) == f.mediaTotal[idx] && crc32.ChecksumIEEE(f.mediaData[idx]) == f.mediaWantCRC[idx] {
			f.mediaCommitted[idx] = true
			f.mediaState[idx] = uint16(cg.FesCoreMediaStateReady)
			if idx == 0 {
				f.media0Committed = true
				f.runsAtROMCommit = f.runs
				f.media0Data = f.mediaData[0]
				f.media0State = uint16(cg.FesCoreMediaStateReady)
			}
		}
	case cg.FesCoreOpcodeMediaEject:
		if idx < cg.FesCoreMediaUnitCount {
			f.mediaEjected[idx] = true
			f.mediaCommitted[idx] = false
			f.mediaState[idx] = uint16(cg.FesCoreMediaStateEmpty)
			f.mediaData[idx] = nil
		}
	case cg.FesCoreOpcodeMediaSnapshotInfo:
		u := idx / cg.FesCoreMediaSnapshotInfoStride
		fnum := idx % cg.FesCoreMediaSnapshotInfoStride
		if u < cg.FesCoreMediaUnitCount && len(f.snapBytes[u]) > 0 {
			sz := uint32(len(f.snapBytes[u]))
			vals := [8]uint16{f.snapFlags[u], 1, 1, 0, uint16(sz), uint16(sz >> 16), uint16(cg.FesCoreMediaChunkMaxBytes), 1}
			resp = vals[fnum]
		} else {
			resp = 0
		}
	case cg.FesCoreOpcodeMediaSnapshotControl:
		if idx < cg.FesCoreMediaUnitCount {
			switch uint32(arg) {
			case cg.FesCoreMediaSnapshotFreeze:
				f.snapFlags[idx] |= uint16(cg.FesComputerMediaSnapshotFrozenMask)
			case cg.FesCoreMediaSnapshotResume:
				f.snapFlags[idx] &^= uint16(cg.FesComputerMediaSnapshotFrozenMask)
			case cg.FesCoreMediaSnapshotSaved:
				f.snapFlags[idx] &^= uint16(cg.FesComputerMediaSnapshotDirtyMask)
			}
		}
	case cg.FesCoreOpcodeMediaSnapshotChunk:
		u := idx / cg.FesCoreMediaHeaderStride
		w := idx % cg.FesCoreMediaHeaderStride
		if u < cg.FesCoreMediaUnitCount {
			if w == 0 {
				f.snapOff = uint32(arg)
			} else if w == 1 {
				f.snapOff |= uint32(arg) << 16
			} else if w == 2 {
				f.snapLen = uint32(arg)
				f.snapUnit = u
			}
		}
	case cg.FesCoreOpcodeMediaSnapshotData:
		u := f.snapUnit
		off := int(f.snapOff) + int(idx)*2
		if u < cg.FesCoreMediaUnitCount && off < len(f.snapBytes[u]) {
			if int(f.snapLen)-int(idx)*2 == 1 {
				resp = uint16(f.snapBytes[u][off])
			} else if off+1 < len(f.snapBytes[u]) {
				resp = uint16(f.snapBytes[u][off]) | uint16(f.snapBytes[u][off+1])<<8
			}
		}
	case cg.FesCoreOpcodeBlitControl, cg.FesCoreOpcodeHostAudio:
		resp = 0
	}
	f.gpi = cg.FesCoreSignature | ack | uint32(resp)
	return nil
}

type coreV2CPU struct {
	*reloadCPU
	ep       *fakeCoreV2Endpoint
	baseAddr uint64
}

func (c *coreV2CPU) ReadPhysical32(address uint64) (uint32, error) {
	if c.ep != nil && address >= c.baseAddr && address < c.baseAddr+uint64(cg.FesDe25ComputerSpan) {
		return c.ep.Read32(uint32(address - c.baseAddr))
	}
	return c.reloadCPU.ReadPhysical32(address)
}

func (c *coreV2CPU) WritePhysical32(address uint64, value uint32) error {
	if c.ep != nil && address >= c.baseAddr && address < c.baseAddr+uint64(cg.FesDe25ComputerSpan) {
		return c.ep.Write32(uint32(address-c.baseAddr), value)
	}
	return c.reloadCPU.WritePhysical32(address, value)
}

func TestDE25CoreV2ProgramServiceLaunch(t *testing.T) {
	testCoreV2Launch(t, false)
}

func TestDE25CoreV2NativeCapture(t *testing.T) {
	testCoreV2Launch(t, true)
}

func configureCoreCapture(t *testing.T, svc *ProgramService) []byte {
	t.Helper()
	mem := &fakeWindowMem{buf: make([]byte, cpuhdmi.CaptureWindowOffset+cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes)}
	slots := mem.buf[cpuhdmi.CaptureWindowOffset:]
	ptr := unsafe.Pointer(&slots[0])
	smp.RegisterCpuHdmiHostBuffer(ptr, uintptr(len(slots)))
	t.Cleanup(func() { smp.UnregisterCpuHdmiHostBuffer(ptr) })
	// A previous session may have left valid trailers in all three slots.
	for i := 0; i < cpuhdmi.CaptureSlotCount; i++ {
		publishCoreFrame(slots[i*cpuhdmi.CaptureSlotBytes:], uint32(80+i))
	}
	io := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := svc.SetHPSWindowOpener(func(ctx context.Context, gen, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(io, mem, hpswindow.GrantConfig{Base: 0x20000000, Span: uint64(len(mem.buf)), Generation: gen})
	}); err != nil {
		t.Fatal(err)
	}
	return slots
}

func publishCoreFrame(slot []byte, seq uint32) {
	binary.LittleEndian.PutUint32(slot, 0x07e0f800)
	binary.LittleEndian.PutUint32(slot[4*cpuhdmi.CaptureStrideWordsRGB565:], 0xffff001f)
	trailer := slot[cpuhdmi.CaptureTrailerOffset:]
	binary.LittleEndian.PutUint32(trailer[4:], 2<<16|2)
	binary.LittleEndian.PutUint32(trailer[16:], cpuhdmi.CaptureMagicRGB565)
	binary.LittleEndian.PutUint32(trailer, seq)
}

func checkCoreCapture(t *testing.T, ctx context.Context, svc *ProgramService, client *targetclient.Client, slots []byte, gen uint64) {
	t.Helper()
	if _, e := svc.CaptureFrame(ctx, protocol.DisplayFrameSourceRaw, nil); e == nil || e.Code != protocol.CodeBusy || e.Message != "no committed native frame" {
		t.Fatalf("previous generation's frames must be retired on load: %v", e)
	}
	publishCoreFrame(slots, ^uint32(0))
	publishCoreFrame(slots[cpuhdmi.CaptureSlotBytes:], 1)
	publishCoreFrame(slots[2*cpuhdmi.CaptureSlotBytes:], 0)
	svc.state.operation.Lock()
	_, busy := svc.CaptureFrame(ctx, protocol.DisplayFrameSourceRaw, nil)
	svc.state.operation.Unlock()
	if busy == nil || busy.Code != protocol.CodeBusy || busy.Message != "native core operation in progress" {
		t.Fatalf("read during transition: %v", busy)
	}
	for _, source := range []string{protocol.DisplayFrameSourceRaw, protocol.DisplayFrameSourceAuto} {
		frame, err := client.CaptureFrame(ctx, protocol.DisplayFrameOptions{Source: source, Format: protocol.DisplayFrameFormatRaw})
		if err != nil {
			t.Fatalf("capture %s: %v", source, err)
		}
		m := frame.Meta
		if m.Generation != gen || m.PackageID != svc.Status().Identity.PackageID || m.Source != protocol.DisplayFrameSourceRaw ||
			m.Width != 2 || m.Height != 2 || m.Stride != 6 || m.Sequence != 1 ||
			!bytes.Equal(frame.Data, []byte{255, 0, 0, 0, 255, 0, 0, 0, 255, 255, 255, 255}) {
			t.Fatalf("capture %s: %+v pixels=%x", source, m, frame.Data)
		}
	}
	if _, e := svc.CaptureFrame(ctx, protocol.DisplayFrameSourceDisplay, nil); e == nil || e.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("raw capture cannot supply scaled display pixels: %v", e)
	}
}

func testCoreV2Launch(t *testing.T, capture bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	loader, err = loader.WithDE25StandardScanout()
	if err != nil {
		t.Fatal(err)
	}

	const buildHex = "0123456789abcdef0123456789abcdef"
	buildBytes, _ := hex.DecodeString(buildHex)
	var build [16]byte
	copy(build[:], buildBytes)

	payload := bytes.Repeat([]byte{0x5a, 0xa5, 0x3c, 0xc3}, 128)
	desc := corepackage.Descriptor{
		Format: 6,
		Core:   corepackage.Core{ID: "fes.test-v2-svc", Name: "Core V2 Test", Description: "test", Version: "1.0.0"},
		Target: corepackage.Target{Platform: loader.platform.Platform, Device: loader.platform.Device, ProgrammingProfile: runtimeadmission.DE25CoreV2Profile},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: fmtSum256(payload)},
		ABI:    corepackage.Contract{ID: runtimeadmission.DE25CoreV2ABIID, Major: int64(runtimeadmission.DE25CoreV2ABIMajor), Minor: int64(runtimeadmission.DE25CoreV2ABIMinor)},
		Interfaces: []corepackage.Interface{
			{ID: cg.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceVideoOverlayID, Major: 1, Minor: 0, Required: true},
			{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
			{ID: cg.FesCoreInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceInputGamepadID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceStorageRomLoadID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceStorageRemovableID, Major: 1, Minor: 0, Required: true},
		},
		Media: &corepackage.MediaDeclaration{
			Slots: []corepackage.MediaSlotDescriptor{
				{ID: "cart", Kind: "cartridge", Transport: "rom-load", TargetIndex: 0, Required: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".col"}},
				{ID: "disk0", Kind: "disk", Transport: "removable", TargetIndex: 1, HotSwap: true, Writable: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".dsk"}},
				{ID: "disk5", Kind: "disk", Transport: "removable", TargetIndex: 5, HotSwap: true, Writable: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".dsk"}},
			},
		},
		Build: corepackage.Build{
			ID:           buildHex,
			Repository:   "https://example.invalid/fes.git",
			Revision:     strings.Repeat("b", 40),
			RecipeSHA256: strings.Repeat("c", 64),
			Toolchain:    "quartus-pro 26.3",
		},
	}
	var captureSlots []byte
	if capture {
		desc.Interfaces = append(desc.Interfaces,
			corepackage.Interface{ID: cg.FesCoreInterfaceMemoryHpsDdrID, Major: 1, Required: true},
			corepackage.Interface{ID: runtimeadmission.DE25HPSWindowInterfaceID, Major: 1, Required: true},
			corepackage.Interface{ID: runtimeadmission.DE25NativeCaptureID, Major: 1},
		)
		captureSlots = configureCoreCapture(t, r.f.s)
	}
	fcoreBytes, insp, err := corepackage.BuildFormat6Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}

	ep := &fakeCoreV2Endpoint{
		caps:  runtimeadmission.DE25CoreV2Capabilities(desc),
		build: build,
		gpi:   cg.FesCoreSignature,
	}
	cpu := &coreV2CPU{
		reloadCPU: r.f.cpu,
		ep:        ep,
		baseAddr:  r.f.loader.control.ArchitecturalLWBase + r.f.loader.control.BridgeBase + uint64(cg.FesDe25ComputerPeripheralOffset),
	}
	loader.boot.cpu = cpu
	r.f.s.state.loader = loader

	mapFS := make(fstest.MapFS)
	sharedStore, _ := newLibraryTestStore(t, r, mapFS)
	r.f.s.state.store = sharedStore

	nic, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	rt := &nonNilBodyTransport{rt: &c64ScopeEndpoint{Endpoint: agentapi.NewLinkEndpoint(nic.link, "02:00:00:00:00:12")}}
	cfg := agentapi.Provisioning{TargetID: "63e03f44-8b14-4d04-bea4-1f0707bb00fa", Token: "secret-v2", Port: 8284}
	if _, err := backend.NewControllableTargetService(rt.rt, cfg, r.f.s.Status().Owner, testProgramBootID, nil); err != nil {
		t.Fatal(err)
	}
	httpCli := &http.Client{Transport: rt}
	baseURL, _ := url.Parse("http://native.invalid")
	lease := targetclient.NewKitLease(baseURL, cfg.Token, httpCli, "test@host", "core-v2")
	defer func() { _ = lease.Close(context.Background()) }()
	client := targetclient.NewClient(baseURL, cfg.Token, httpCli).WithKitLease(lease)

	gotInsp, err := client.InspectCore(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes))
	if err != nil || !gotInsp.Compatible || gotInsp.PackageID != insp.PackageID {
		t.Fatalf("InspectCore(core-v2) = %+v err=%v", gotInsp, err)
	}
	st, err := client.LoadCore(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes))
	if err != nil || st.State != protocol.StateActive || st.CorePackage == nil || !st.CorePackage.Gamepad {
		t.Fatalf("LoadCore(core-v2) = %+v err=%v", st, err)
	}
	if ep.holds < 1 || ep.runs != 1 {
		t.Fatalf("expected Hold then Run during launch, got holds=%d runs=%d", ep.holds, ep.runs)
	}
	if capture {
		checkCoreCapture(t, ctx, r.f.s, client, captureSlots, st.CorePackage.Generation)
	} else if _, e := r.f.s.CaptureFrame(ctx, protocol.DisplayFrameSourceRaw, nil); e == nil || e.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("native capture without an interface: %v", e)
	}
	sess := ProgramSession{r.f.s.state, st.CorePackage.Generation}
	if r.f.s.Capabilities(sess) != 0 {
		t.Fatalf("expected fes.computer Capabilities(core-v2) == 0, got %#x", r.f.s.Capabilities(sess))
	}
	if !r.f.s.GamepadCapable(sess) {
		t.Fatal("expected GamepadCapable(core-v2) == true via fes.core capability bitmap")
	}
	if err := r.f.s.ControllerButtons(ctx, sess, 0, uint16(cg.FesCoreGamepadButtonA)); err != nil {
		t.Fatalf("ControllerButtons(core-v2): %v", err)
	}
	if ep.pads != 1 || ep.lastPad != uint16(cg.FesCoreGamepadButtonA) {
		t.Fatalf("expected gamepad button write, got pads=%d last=%#x", ep.pads, ep.lastPad)
	}
	if _, err := client.Stop(ctx); err != nil {
		t.Fatalf("Stop(core-v2): %v", err)
	}
	if ep.holds < 2 {
		t.Fatalf("expected Hold on Stop, got holds=%d", ep.holds)
	}
	if capture {
		if _, e := r.f.s.CaptureFrame(ctx, protocol.DisplayFrameSourceRaw, nil); e == nil {
			t.Fatal("returned core pixels after stop")
		}
		// Exercise the real network launch, including the second generation.
		// The reset-only cartridge must be committed before the second Run.
		cart := bytes.Repeat([]byte{1, 0x9c, 0x10, 0x82}, 15022)
		n, body, err := corepackage.ROMLoadStream(insp, fcoreBytes, cart, fmtSum256(cart))
		if err != nil {
			t.Fatal(err)
		}
		second, err := client.LoadLibraryCore(ctx, n, body, insp.PackageID)
		if err != nil || second.State != protocol.StateActive || !protocol.ROMLoadReady(second.CorePackage, int64(len(cart))) ||
			second.CorePackage.Generation <= st.CorePackage.Generation || second.CorePackage.PackageID != insp.PackageID {
			t.Fatalf("ROM-load launch: %+v, %v (holds=%d runs=%d state=%d size=%d word=%08x)", second.CorePackage, err,
				ep.holds, ep.runs, ep.mediaState[0], len(ep.media0Data), ep.gpo)
		}
		if ep.runsAtROMCommit != 1 || ep.runs != 2 || !ep.media0Committed || !bytes.Equal(ep.media0Data, cart) {
			t.Fatalf("commit at run %d of %d, received %d bytes", ep.runsAtROMCommit, ep.runs, len(ep.media0Data))
		}
		if _, err := client.Stop(ctx); err != nil {
			t.Fatal(err)
		}
		return
	}

	// Second launch with initial unit-0 cartridge media (1024 bytes).
	cartBytes := bytes.Repeat([]byte{0x43, 0x41, 0x52, 0x54}, 256)
	archive, err := corepackage.RetainArchive(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes))
	if err != nil {
		t.Fatal(err)
	}
	// Reject out-of-bounds initial media size in Preflight (slot min_bytes=1024).
	r.f.s.state.viewMu.Lock()
	gen := r.f.s.state.view.Generation
	r.f.s.state.viewMu.Unlock()
	if _, err := r.f.s.LaunchUploadedWithOptions(ctx, gen, packagestore.UploadedSelection{
		Archive: archive,
		Tape:    []byte{1, 2, 3},
	}, LibraryLaunchOptions{}); err == nil {
		t.Fatal("expected LaunchUploadedWithOptions to reject undersized fes.core 2.0 initial media")
	}

	ep.media0State = uint16(cg.FesCoreMediaStateEmpty)
	ep.media0Committed = false
	ep.media0Data = nil
	r.f.s.state.viewMu.Lock()
	gen = r.f.s.state.view.Generation
	r.f.s.state.viewMu.Unlock()
	sess2, err := r.f.s.LaunchUploadedWithOptions(ctx, gen, packagestore.UploadedSelection{
		Archive: archive,
		Tape:    cartBytes,
	}, LibraryLaunchOptions{})
	if err != nil {
		t.Fatalf("LaunchUploadedWithOptions(core-v2 + cart): %v", err)
	}
	if !ep.media0Committed || !bytes.Equal(ep.media0Data, cartBytes) {
		t.Fatalf("expected unit-0 cartridge committed with exact bytes, committed=%v len=%d", ep.media0Committed, len(ep.media0Data))
	}
	cps := buildCorePackageStatus(r.f.s, r.f.s.Status())
	if cps == nil || len(cps.MediaUnits) != 3 ||
		cps.MediaUnits[0].Unit != 0 || cps.MediaUnits[0].Interface != protocol.StorageRomLoadInterface() || cps.MediaUnits[0].State != protocol.MediaUnitReady ||
		cps.MediaUnits[1].Unit != 1 || cps.MediaUnits[1].Interface != protocol.StorageRemovableInterface() || cps.MediaUnits[1].State != protocol.MediaUnitEmpty ||
		cps.MediaUnits[2].Unit != 5 || cps.MediaUnits[2].Interface != protocol.StorageRemovableInterface() || cps.MediaUnits[2].State != protocol.MediaUnitEmpty {
		t.Fatalf("unexpected CoreV2 MediaUnits status: %+v", cps)
	}
	// Insert and eject removable disks on units 1 and 5 through the target API.
	diskBytes := bytes.Repeat([]byte{0x44, 0x49, 0x53, 0x4b}, 256)
	disk5Bytes := bytes.Repeat([]byte{0x44, 0x53, 0x4b, 0x35}, 256)
	target := controllableProgramTarget{
		programTarget: programTarget{service: r.f.s, owner: r.f.s.Status().Owner, bootID: testProgramBootID},
		backend:       backend,
	}
	backend.session = sess2
	backend.play = programPlay{
		ID:         "core-v2-media-test",
		Target:     "de25-nano",
		TargetID:   cfg.TargetID,
		PackageID:  insp.PackageID,
		Generation: sess2.Generation(),
	}
	bind1 := protocol.MediaUnitBinding{PackageID: insp.PackageID, Generation: sess2.Generation(), Unit: 1}
	if _, apiErr := target.InsertMedia(ctx, int64(len(diskBytes)), bytes.NewReader(diskBytes), bind1); apiErr != nil {
		t.Fatalf("target.InsertMedia(unit 1): %v", apiErr)
	}
	if !ep.mediaCommitted[1] || !bytes.Equal(ep.mediaData[1], diskBytes) {
		t.Fatalf("expected unit-1 removable disk committed, committed=%v len=%d", ep.mediaCommitted[1], len(ep.mediaData[1]))
	}
	cps = buildCorePackageStatus(r.f.s, r.f.s.Status())
	if cps.MediaUnits[1].State != protocol.MediaUnitReady {
		t.Fatalf("expected unit-1 ready after insert, got %+v", cps.MediaUnits[1])
	}
	bind5 := protocol.MediaUnitBinding{PackageID: insp.PackageID, Generation: sess2.Generation(), Unit: 5}
	if _, apiErr := target.InsertMedia(ctx, int64(len(disk5Bytes)), bytes.NewReader(disk5Bytes), bind5); apiErr != nil {
		t.Fatalf("target.InsertMedia(unit 5): %v", apiErr)
	}
	if !ep.mediaCommitted[5] || !bytes.Equal(ep.mediaData[5], disk5Bytes) {
		t.Fatalf("expected unit-5 removable disk committed, committed=%v len=%d", ep.mediaCommitted[5], len(ep.mediaData[5]))
	}
	cps = buildCorePackageStatus(r.f.s, r.f.s.Status())
	if cps.MediaUnits[2].State != protocol.MediaUnitReady {
		t.Fatalf("expected unit-5 ready after insert, got %+v", cps.MediaUnits[2])
	}
	liveUnits := r.f.s.MediaUnits()
	if len(liveUnits) != 3 || liveUnits[0].Unit != 0 || liveUnits[1].Unit != 1 || liveUnits[2].Unit != 5 {
		t.Fatalf("expected live MediaUnits() for units 0, 1, 5, got %+v", liveUnits)
	}
	if err := r.f.s.SwapMedia(ctx, sess2, 5, "", []byte{1, 2, 3}); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected computer.ErrArgument for undersized CoreV2 SwapMedia, got %v", err)
	}
	if st := r.f.s.Status(); st.State != ProgramRunning {
		t.Fatalf("expected CoreV2 session still running after ErrArgument SwapMedia, got %+v", st)
	}
	if saved, dirty, err := r.f.s.SaveMedia(ctx, sess2, 1); !errors.Is(err, block.ErrReadOnly) || dirty || len(saved) != 0 {
		t.Fatalf("expected block.ErrReadOnly for non-persistent CoreV2 SaveMedia(unit 1), got len=%d dirty=%v err=%v", len(saved), dirty, err)
	}
	r.f.s.state.skipPersistence = false
	if saved, dirty, err := r.f.s.SaveMedia(ctx, sess2, 1); err != nil || dirty || len(saved) != 0 {
		t.Fatalf("expected clean CoreV2 SaveMedia(unit 1) to succeed with dirty=false, got len=%d dirty=%v err=%v", len(saved), dirty, err)
	}
	if _, _, err := r.f.s.SaveMedia(ctx, sess2, 0); !errors.Is(err, computer.ErrArgument) {
		t.Fatalf("expected computer.ErrArgument for read-only CoreV2 SaveMedia(unit 0), got %v", err)
	}
	r.f.s.state.skipPersistence = true
	if _, apiErr := target.EjectMedia(ctx, bind1); apiErr != nil {
		t.Fatalf("target.EjectMedia(unit 1): %v", apiErr)
	}
	if !ep.mediaEjected[1] {
		t.Fatal("expected unit-1 ejected through CoreV2.EjectMedia")
	}
	cps = buildCorePackageStatus(r.f.s, r.f.s.Status())
	if cps.MediaUnits[1].State != protocol.MediaUnitEmpty {
		t.Fatalf("expected unit-1 empty after eject, got %+v", cps.MediaUnits[1])
	}
	if _, apiErr := target.EjectMedia(ctx, bind5); apiErr != nil {
		t.Fatalf("target.EjectMedia(unit 5): %v", apiErr)
	}
	if !ep.mediaEjected[5] {
		t.Fatal("expected unit-5 ejected through CoreV2.EjectMedia")
	}
	cps = buildCorePackageStatus(r.f.s, r.f.s.Status())
	if cps.MediaUnits[2].State != protocol.MediaUnitEmpty {
		t.Fatalf("expected unit-5 empty after eject, got %+v", cps.MediaUnits[2])
	}
	liveUnits = r.f.s.MediaUnits()
	if len(liveUnits) != 1 || liveUnits[0].Unit != 0 {
		t.Fatalf("expected only unit 0 mounted after ejecting 1 and 5, got %+v", liveUnits)
	}
	if _, err := r.f.s.Return(ctx, sess2); err != nil {
		t.Fatalf("Return(core-v2 + cart): %v", err)
	}
}

func TestCoreV2LiveMailboxWord(t *testing.T) {
	allowed := []uint32{
		cg.FesCoreOpcodeVideoInfo,
		cg.FesCoreOpcodeGamepadButtons,
		cg.FesCoreOpcodeOverlayControl,
		cg.FesCoreOpcodeBlitControl,
		cg.FesCoreOpcodeHostAudio,
		cg.FesCoreOpcodeMediaInfo,
		cg.FesCoreOpcodeMediaBegin,
		cg.FesCoreOpcodeMediaCommit,
		cg.FesCoreOpcodeMediaEject,
		cg.FesCoreOpcodeWallClock,
	}
	for _, op := range allowed {
		word := cg.FesCoreRequestMask | (op << 24)
		if !coreV2LiveMailboxWord(word) {
			t.Errorf("coreV2LiveMailboxWord(opcode 0x%x) = false, want true", op)
		}
	}
	disallowed := []uint32{
		cg.FesCoreOpcodeIdentity,
		cg.FesCoreOpcodeExecution,
		cg.FesCoreOpcodeOverlaySubmit,
		cg.FesCoreOpcodeMediaChunk,
		cg.FesCoreOpcodeMediaData,
	}
	for _, op := range disallowed {
		word := cg.FesCoreRequestMask | (op << 24)
		if coreV2LiveMailboxWord(word) {
			t.Errorf("coreV2LiveMailboxWord(opcode 0x%x) = true, want false", op)
		}
	}
}

func TestProgramServiceSetWatchdogKick(t *testing.T) {
	var nilSvc *ProgramService
	nilSvc.SetWatchdogKick(func() error { return nil })
	var kicks int
	s := &ProgramService{state: &programService{}}
	s.state.kickWatchdog()
	s.SetWatchdogKick(func() error {
		kicks++
		return nil
	})
	s.state.kickWatchdog()
	if kicks != 1 {
		t.Fatalf("kicks = %d, want 1", kicks)
	}
	s.SetWatchdogKick(nil)
	s.state.kickWatchdog()
	if kicks != 1 {
		t.Fatalf("kicks after nil clear = %d, want 1", kicks)
	}
}

type coreV2ScopedBatchCPU struct {
	*coreV2CPU
	batches    int
	bridgeGen  uint64
	macGen     uint64
	owner      uint64
}

func (c *coreV2ScopedBatchCPU) Invoke(req [7]uint64) ([4]uint64, error) {
	if req[0] == uint64(eg.FesEmbeddedC64ScopeCall) {
		tag := uint64(eg.FesEmbeddedC64ScopeTag) << 32
		return [4]uint64{uint64(eg.FesEmbeddedC64ScopeOK), tag, c.bridgeGen, c.macGen}, nil
	}
	return c.coreV2CPU.Invoke(req)
}

func (c *coreV2ScopedBatchCPU) WithCoreV2MediaBatch(base uint64, send func(computer.IO) error) error {
	c.batches++
	return send(&coreV2BatchPort{ep: c.ep})
}

type coreV2BatchPort struct{ ep *fakeCoreV2Endpoint }

func (p *coreV2BatchPort) Read32(off uint32) (uint32, error) { return p.ep.Read32(off) }
func (p *coreV2BatchPort) Write32(off, val uint32) error     { return p.ep.Write32(off, val) }

func TestCoreV2MediaKeepsScopedMACLiveWithBatch(t *testing.T) {
	r, _ := mixedMenuTest(t)
	ep := &fakeCoreV2Endpoint{
		caps: cg.FesCoreCapabilityVideoScanout | cg.FesCoreCapabilityStorageRomLoad | cg.FesCoreCapabilityStorageRemovable,
		gpi:  cg.FesCoreSignature,
	}
	ep.build[0] = 1
	want := BridgeSnapshot{
		Owner:            r.f.s.Status().Owner,
		Generation:       12,
		ResetMask:        eg.FesEmbeddedBridgeMask &^ (eg.FesEmbeddedBridgeControlMask | scanoutDataBridgeResetBit),
		MastersContained: false,
	}
	baseCPU := &coreV2CPU{reloadCPU: r.f.cpu, ep: ep}
	scopedCPU := &coreV2ScopedBatchCPU{coreV2CPU: baseCPU, bridgeGen: 12, macGen: 6, owner: want.Owner}
	port := &computerIO{
		cpu:              scopedCPU,
		bridges:          &FirmwareBridges{cpu: scopedCPU},
		want:             want,
		coreV2:           true,
		standardCore:     true,
		standardScanout:  true,
		c64MACGeneration: 0,
		coreV2MediaBatch: scopedCPU,
	}
	// Bypass ObserveBridges during OpenCoreV2/Run by setting scoped MAC active after Run.
	limits := computer.Limits{Timeout: time.Second, MaxPolls: 16, Now: time.Now, Yield: func() {}}
	v2, err := computer.OpenCoreV2(context.Background(), &coreV2BatchPort{ep: ep}, limits, computer.CoreV2Identity{
		Minor:        0,
		Capabilities: ep.caps,
		Build:        ep.build,
	})
	if err != nil {
		t.Fatalf("OpenCoreV2: %v", err)
	}
	if err := v2.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Verify SwapMedia / EjectMedia with active scoped MAC and coreV2MediaBatch do NOT pause/resume MAC.
	port.c64MACGeneration = 6
	lan, controller := newProgramNetwork(t)
	var macFlaps int
	lan.stop = func() { macFlaps++ }
	lan.start = func() { macFlaps++ }
	if err := controller.Claim(); err != nil {
		t.Fatal(err)
	}
	sess := &ComputerSession{port: port, coreV2: v2}
	svc := &ProgramService{state: &programService{
		computer: sess,
		network:  controller,
		menu: &programServiceMenu{
			networkInMenuOnly: true,
			standardMACReceipt: func() (maccontrol.Receipt, bool) {
				return maccontrol.Receipt{Owner: want.Owner, Generation: 6, Active: true, Confirmed: true}, true
			},
		},
		limits: limits,
	}}
	svc.state.view = ProgramServiceStatus{
		State:      ProgramRunning,
		Owner:      want.Owner,
		Generation: 3,
		Identity:   fabricmodel.PackageIdentity{ProgrammingProfile: runtimeadmission.DE25CoreV2Profile},
	}
	psess := ProgramSession{svc.state, 3}
	payload := bytes.Repeat([]byte{0xab}, 1024)
	if err := svc.SwapMedia(context.Background(), psess, 1, "", payload); err != nil {
		t.Fatalf("live CoreV2 SwapMedia(unit 1) failed: %v", err)
	}
	if !ep.mediaCommitted[1] || !bytes.Equal(ep.mediaData[1], payload) {
		t.Fatalf("unit 1 data mismatch after live SwapMedia")
	}
	if err := svc.EjectMedia(context.Background(), psess, 1); err != nil {
		t.Fatalf("live CoreV2 EjectMedia(unit 1) failed: %v", err)
	}
	if !ep.mediaEjected[1] {
		t.Fatal("expected unit 1 ejected")
	}
	if macFlaps != 0 {
		t.Fatalf("expected 0 MAC pause/resume flaps during live batched CoreV2 media ops, got %d", macFlaps)
	}
	if port.c64MACGeneration != 6 {
		t.Fatalf("expected scoped MAC generation unchanged (6), got %d", port.c64MACGeneration)
	}
	if err := port.WithLiveMediaChunkBatch(func(io computer.IO) error {
		return io.Write32(cg.FesDe25ComputerGpoOffset, cg.FesCoreRequestMask|(cg.FesCoreOpcodeMediaChunk<<24))
	}); err != nil {
		t.Fatalf("WithLiveMediaChunkBatch under active scoped MAC failed: %v", err)
	}
	if scopedCPU.batches != 1 {
		t.Fatalf("expected 1 batch call, got %d", scopedCPU.batches)
	}
}

func TestDE25CoreV2PrimitivesThroughProgramService(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	loader, err = loader.WithDE25StandardScanout()
	if err != nil {
		t.Fatal(err)
	}
	const buildHex = "fedcba9876543210fedcba9876543210"
	buildBytes, _ := hex.DecodeString(buildHex)
	var build [16]byte
	copy(build[:], buildBytes)
	payload := bytes.Repeat([]byte{0x33, 0xcc}, 256)
	desc := corepackage.Descriptor{
		Format:  6,
		Core:    corepackage.Core{ID: "fes.test-v2-prim", Name: "Core V2 Prim", Description: "test", Version: "1.0.0"},
		Target:  corepackage.Target{Platform: loader.platform.Platform, Device: loader.platform.Device, ProgrammingProfile: runtimeadmission.DE25CoreV2Profile},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: fmtSum256(payload)},
		ABI:     corepackage.Contract{ID: runtimeadmission.DE25CoreV2ABIID, Major: int64(runtimeadmission.DE25CoreV2ABIMajor), Minor: int64(runtimeadmission.DE25CoreV2ABIMinor)},
		Interfaces: []corepackage.Interface{
			{ID: cg.FesCoreInterfaceVideoScanoutID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceVideoOverlayID, Major: 1, Minor: 0, Required: true},
			{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25ScanoutInterfaceID, Major: 1, Minor: 3, Required: true},
			{ID: cg.FesCoreInterfaceAudioPcmS16Stereo48kID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceInputGamepadID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceInputKeyboardID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceInputPointerID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceStorageRemovableID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfacePersistStateID, Major: 1, Minor: 0, Required: true},
			{ID: cg.FesCoreInterfaceRtcWallClockID, Major: 1, Minor: 0, Required: true},
		},
		Media: &corepackage.MediaDeclaration{
			Slots: []corepackage.MediaSlotDescriptor{
				{ID: "disk0", Kind: "disk", Transport: "removable", TargetIndex: 0, HotSwap: true, Writable: true, MinBytes: 1024, MaxBytes: 1 << 20, Extensions: []string{".dsk"}},
			},
		},
		Build: corepackage.Build{
			ID:           buildHex,
			Repository:   "https://example.invalid/fes.git",
			Revision:     strings.Repeat("d", 40),
			RecipeSHA256: strings.Repeat("e", 64),
			Toolchain:    "quartus-pro 26.3",
		},
	}
	fcoreBytes, _, err := corepackage.BuildFormat6Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	ep := &fakeCoreV2Endpoint{
		caps:         runtimeadmission.DE25CoreV2Capabilities(desc),
		build:        build,
		gpi:          cg.FesCoreSignature,
		kbdMode:      3,
		persistWords: []uint16{0x1111, 0x2222},
		persistTag:    0x7777,
		overlayState:  8,
		unit0Writable: true,
	}
	cpu := &coreV2CPU{
		reloadCPU: r.f.cpu,
		ep:        ep,
		baseAddr:  r.f.loader.control.ArchitecturalLWBase + r.f.loader.control.BridgeBase + uint64(cg.FesDe25ComputerPeripheralOffset),
	}
	loader.boot.cpu = cpu
	r.f.s.state.loader = loader
	r.f.s.state.wallClockNow = func() time.Time { return time.Date(2026, time.December, 26, 6, 15, 0, 0, time.UTC) }

	mapFS := make(fstest.MapFS)
	sharedStore, _ := newLibraryTestStore(t, r, mapFS)
	r.f.s.state.store = sharedStore
	archive, err := corepackage.RetainArchive(ctx, int64(len(fcoreBytes)), bytes.NewReader(fcoreBytes))
	if err != nil {
		t.Fatal(err)
	}

	// Launch persistent HID-keyboard core: sets wall clock, initializes persist tracking.
	r.f.s.state.viewMu.Lock()
	gen := r.f.s.state.view.Generation
	r.f.s.state.viewMu.Unlock()
	sess, err := r.f.s.LaunchUploadedWithOptions(ctx, gen, packagestore.UploadedSelection{Archive: archive}, LibraryLaunchOptions{Persistent: true})
	if err != nil {
		t.Fatalf("LaunchUploadedWithOptions(prim HID): %v", err)
	}
	if ep.wallClock[0] != 2026 {
		t.Fatalf("expected wall clock year 2026, got %d", ep.wallClock[0])
	}
	if r.f.s.KeyboardUsesEvents(sess) {
		t.Fatal("expected KeyboardUsesEvents false for mode 3")
	}
	if !r.f.s.PointerCapable(sess) {
		t.Fatal("expected PointerCapable true")
	}
	if r.f.s.state.computer.SessionDisplay() == nil {
		t.Fatal("expected CoreV2 SessionDisplay() non-nil when overlay capability present")
	}
	var rows [9]uint16
	rows[0] = 0x0010
	if err := r.f.s.Keyboard(ctx, sess, rows); err != nil || ep.kbdRows[0] != 0x0010 {
		t.Fatalf("Keyboard(HID) err=%v row0=%#x", err, ep.kbdRows[0])
	}
	if err := r.f.s.MouseRelative(ctx, sess, 10, -4, 1); err != nil || ep.ptrRelCount != 1 {
		t.Fatalf("MouseRelative err=%v count=%d", err, ep.ptrRelCount)
	}
	if err := r.f.s.controllerInput(ctx, sess, 0, uint16(cg.FesCoreGamepadButtonA), [2]int8{40, -20}); err != nil {
		t.Fatalf("controllerInput(analog) err=%v", err)
	}
	wantY := int16(-20) * 256
	if ep.analog[0] != uint16(int16(40)*256) || ep.analog[1] != uint16(wantY) {
		t.Fatalf("unexpected analog axes: %#x %#x", ep.analog[0], ep.analog[1])
	}
	// Mutate persist words and mark writable removable unit 0 dirty, then return.
	baseDisk := bytes.Repeat([]byte{0x42, 0x41, 0x53, 0x45}, 256)
	dirtyDisk := bytes.Repeat([]byte{0x53, 0x41, 0x56, 0x45}, 256)
	if err := r.f.s.SwapMedia(ctx, sess, 0, "", baseDisk); err != nil {
		t.Fatalf("SwapMedia(baseDisk): %v", err)
	}
	ep.snapBytes[0] = dirtyDisk
	ep.snapFlags[0] = uint16(cg.FesComputerMediaSnapshotReadyMask | cg.FesComputerMediaSnapshotDirtyMask)
	ep.persistWords[0], ep.persistWords[1] = 0xabcd, 0xef01
	if _, err := r.f.s.Return(ctx, sess); err != nil {
		t.Fatalf("Return(prim HID): %v", err)
	}
	// Relaunch a rebuilt package (different PackageID, same CoreID & layout) with mode 2 and baseDisk:
	// both persisted state words and saved removable media must restore automatically.
	desc2 := desc
	desc2.Core.Version = "1.0.1"
	const buildHex2 = "1234567890abcdef1234567890abcdef"
	buildBytes2, _ := hex.DecodeString(buildHex2)
	copy(ep.build[:], buildBytes2)
	desc2.Build.ID = buildHex2
	payload2 := bytes.Repeat([]byte{0x44, 0xbb}, 256)
	desc2.Payload = corepackage.Payload{File: "core.rbf", Size: int64(len(payload2)), SHA256: fmtSum256(payload2)}
	fcoreBytes2, _, err := corepackage.BuildFormat6Archive(desc2, payload2)
	if err != nil {
		t.Fatal(err)
	}
	archive2, err := corepackage.RetainArchive(ctx, int64(len(fcoreBytes2)), bytes.NewReader(fcoreBytes2))
	if err != nil {
		t.Fatal(err)
	}
	ep.persistWords[0], ep.persistWords[1] = 0, 0
	ep.kbdMode = 2
	ep.snapBytes[0] = nil
	ep.snapFlags[0] = 0
	ep.mediaData[0] = nil
	ep.mediaCommitted[0] = false
	r.f.s.state.viewMu.Lock()
	gen = r.f.s.state.view.Generation
	r.f.s.state.viewMu.Unlock()
	sess2, err := r.f.s.LaunchUploadedWithOptions(ctx, gen, packagestore.UploadedSelection{Archive: archive2, Tape: baseDisk}, LibraryLaunchOptions{Persistent: true})
	if err != nil {
		t.Fatalf("LaunchUploadedWithOptions(prim events rebuilt pkg): %v", err)
	}
	if ep.persistWords[0] != 0xabcd || ep.persistWords[1] != 0xef01 {
		t.Fatalf("expected persisted words restored across PackageID rebuild, got %x", ep.persistWords)
	}
	if !bytes.Equal(ep.mediaData[0], dirtyDisk) {
		t.Fatalf("expected saved removable media restored on relaunch instead of baseDisk (len=%d prefix=%q)", len(ep.mediaData[0]), string(ep.mediaData[0][:min(4, len(ep.mediaData[0]))]))
	}
	// Also verify SwapMedia restores saved media instead of baseDisk when reinserted.
	ep.mediaData[0] = nil
	if err := r.f.s.SwapMedia(ctx, sess2, 0, "", baseDisk); err != nil {
		t.Fatalf("SwapMedia(reinsert baseDisk): %v", err)
	}
	if !bytes.Equal(ep.mediaData[0], dirtyDisk) {
		t.Fatalf("expected SwapMedia to restore saved removable media instead of baseDisk")
	}
	if !r.f.s.KeyboardUsesEvents(sess2) {
		t.Fatal("expected KeyboardUsesEvents true for mode 2")
	}
	if err := r.f.s.KeyboardEvents(ctx, sess2, rows); err != nil {
		t.Fatalf("KeyboardEvents err=%v", err)
	}
	if pending, err := r.f.s.ServiceKeyboard(ctx, sess2); err != nil || pending || ep.kbdEvents != 1 || ep.lastKbdUsage != 4 || ep.lastKbdPress != 1 {
		t.Fatalf("ServiceKeyboard pending=%v events=%d usage=%d press=%d err=%v", pending, ep.kbdEvents, ep.lastKbdUsage, ep.lastKbdPress, err)
	}
	if _, err := r.f.s.Return(ctx, sess2); err != nil {
		t.Fatalf("Return(prim events): %v", err)
	}
}
