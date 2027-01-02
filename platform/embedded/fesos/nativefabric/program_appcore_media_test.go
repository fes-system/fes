// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/fabricmodel"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/sources/software/appcore"
	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestAppCoreMediaUnit0Lifecycle(t *testing.T) {
	p := &programService{}
	shared := make([]byte, 4096)

	// Empty unit 0 -> -ENODEV.
	st, n := p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		LBAOrOffset:     0,
		Len:             16,
		SharedBufOffset: 0x410,
	}, shared)
	if st != appCoreErrnoNoDev || n != 0 {
		t.Fatalf("empty unit0: got (%d, %d), want (%d, 0)", st, n, appCoreErrnoNoDev)
	}

	// Load raw payload.
	payload := []byte("HELLO_DREAMCAST_HOMEBREW_1ST_READ")
	p.setAppCoreUnit0Media(payload)
	// Mutate caller slice to verify defensive copy.
	payload[0] = 'X'

	// Size probe (Len == 0).
	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		Len:             0,
		SharedBufOffset: 0x410,
	}, shared)
	if st != 0 || int(n) != len(payload) {
		t.Fatalf("size probe: got (%d, %d), want (0, %d)", st, n, len(payload))
	}

	// Partial read at offset.
	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		LBAOrOffset:     6,
		Len:             9,
		SharedBufOffset: 0x420,
	}, shared)
	if st != 0 || n != 9 || !bytes.Equal(shared[0x420:0x429], []byte("DREAMCAST")) {
		t.Fatalf("partial read: got (%d, %d, %q)", st, n, shared[0x420:0x429])
	}

	// Read past EOF clamps cleanly.
	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		LBAOrOffset:     uint64(len(payload) - 4),
		Len:             64,
		SharedBufOffset: 0x440,
	}, shared)
	if st != 0 || n != 4 || !bytes.Equal(shared[0x440:0x444], []byte("READ")) {
		t.Fatalf("eof clamp: got (%d, %d, %q)", st, n, shared[0x440:0x444])
	}

	// Offset beyond EOF returns (0, 0).
	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		LBAOrOffset:     uint64(len(payload) + 10),
		Len:             16,
		SharedBufOffset: 0x440,
	}, shared)
	if st != 0 || n != 0 {
		t.Fatalf("beyond eof: got (%d, %d), want (0, 0)", st, n)
	}

	// Clear unit 0 -> -ENODEV again.
	p.setAppCoreUnit0Media(nil)
	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		Len:             4,
		SharedBufOffset: 0x410,
	}, shared)
	if st != appCoreErrnoNoDev || n != 0 {
		t.Fatalf("after clear: got (%d, %d), want (%d, 0)", st, n, appCoreErrnoNoDev)
	}
}

func TestAppCoreMediaBoundsAndOps(t *testing.T) {
	p := &programService{}
	p.setAppCoreUnit0Media([]byte("abcdefgh"))
	shared := make([]byte, 2048)

	for _, tc := range []struct {
		name string
		req  appcore.MediaReq
	}{
		{"offset_zero", appcore.MediaReq{Unit: 0, Op: appcore.MediaOpRead, Len: 4, SharedBufOffset: 0}},
		{"offset_in_touch_rect", appcore.MediaReq{Unit: 0, Op: appcore.MediaOpRead, Len: 4, SharedBufOffset: 0x400}},
		{"offset_overflow", appcore.MediaReq{Unit: 0, Op: appcore.MediaOpRead, Len: 64, SharedBufOffset: 2040}},
		{"bad_op_write", appcore.MediaReq{Unit: 0, Op: appcore.MediaOpWrite, Len: 4, SharedBufOffset: 0x410}},
		{"bad_unit", appcore.MediaReq{Unit: 99, Op: appcore.MediaOpRead, Len: 4, SharedBufOffset: 0x410}},
	} {
		st, n := p.handleAppCoreMediaReq(tc.req, shared)
		if st != appCoreErrnoInval || n != 0 {
			t.Fatalf("%s: got (%d, %d), want (%d, 0)", tc.name, st, n, appCoreErrnoInval)
		}
	}

	st, n := p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            0,
		Op:              appcore.MediaOpFlush,
		SharedBufOffset: 0x410,
	}, shared)
	if st != 0 || n != 0 {
		t.Fatalf("flush: got (%d, %d), want (0, 0)", st, n)
	}
}

func TestAppCoreMediaBIOSAndFlash(t *testing.T) {
	dir := t.TempDir()
	fwDir := filepath.Join(dir, FESData3MountPrefix, "firmware", "dc")
	if err := os.MkdirAll(fwDir, 0o755); err != nil {
		t.Fatal(err)
	}
	biosBytes := bytes.Repeat([]byte{0xA5, 0x5A, 0xDE, 0x25}, 64)
	flashBytes := []byte("DC_FLASH_DATA_TEST")
	if err := os.WriteFile(filepath.Join(fwDir, "dc_boot.bin"), biosBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := packagestore.New(os.DirFS(dir), &sharedTestLease{r: sdcontrol.Receipt{
		Owner:      1,
		Generation: 2,
		Active:     true,
		Prepared:   true,
		Shared:     true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	p := &programService{store: store}
	shared := make([]byte, 4096)

	// BIOS present -> reads properly.
	st, n := p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitBIOS,
		Op:              appcore.MediaOpRead,
		LBAOrOffset:     4,
		Len:             8,
		SharedBufOffset: 0x500,
	}, shared)
	if st != 0 || n != 8 || !bytes.Equal(shared[0x500:0x508], biosBytes[4:12]) {
		t.Fatalf("bios read: got (%d, %d, %x)", st, n, shared[0x500:0x508])
	}

	// Flash missing -> -ENOENT.
	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitFlash,
		Op:              appcore.MediaOpRead,
		Len:             8,
		SharedBufOffset: 0x500,
	}, shared)
	if st != appCoreErrnoNoEnt || n != 0 {
		t.Fatalf("missing flash: got (%d, %d), want (%d, 0)", st, n, appCoreErrnoNoEnt)
	}

	// Add flash and clear cache -> now succeeds.
	if err := os.WriteFile(filepath.Join(fwDir, "dc_flash.bin"), flashBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	p.clearAppCoreMedia()
	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitFlash,
		Op:              appcore.MediaOpRead,
		LBAOrOffset:     0,
		Len:             uint32(len(flashBytes)),
		SharedBufOffset: 0x600,
	}, shared)
	if st != 0 || int(n) != len(flashBytes) || !bytes.Equal(shared[0x600:0x600+len(flashBytes)], flashBytes) {
		t.Fatalf("flash read: got (%d, %d, %q)", st, n, shared[0x600:0x600+len(flashBytes)])
	}
}

func TestAppCoreMediaPollerStartStop(t *testing.T) {
	p := &programService{}
	sess := &smp.SlotSession{}
	desc := corepackage.Descriptor{CPU: &corepackage.CPUDeclaration{}}

	p.cpuHdmi.mu.Lock()
	p.startAppCoreMediaPollerLocked(sess, desc)
	stopCh, doneCh := p.cpuHdmi.mediaStopCh, p.cpuHdmi.mediaDoneCh
	p.cpuHdmi.mu.Unlock()
	if stopCh == nil || doneCh == nil {
		t.Fatal("expected poller channels to be initialized")
	}

	time.Sleep(2 * time.Millisecond)

	p.cpuHdmi.mu.Lock()
	s, d := p.takeAppCoreMediaPollerLocked()
	p.cpuHdmi.mu.Unlock()
	stopAppCoreMediaPoller(s, d)

	select {
	case <-doneCh:
	default:
		t.Fatal("expected poller goroutine to have exited")
	}

	// Also ensure clearAppCoreMedia handles nil context cleanly.
	_ = context.Background()
	p.clearAppCoreMedia()
}

func TestAppCoreMediaRemovableUnit0(t *testing.T) {
	ep := &fakeCoreV2Endpoint{
		caps: cg.FesCoreCapabilityVideoScanout | cg.FesCoreCapabilityStorageRemovable,
		gpi:  cg.FesCoreSignature,
	}
	ep.build[0] = 1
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

	p := &programService{
		computer: &ComputerSession{port: &computerIO{coreV2: true, standardCore: true}, coreV2: v2},
		limits:   limits,
		view: ProgramServiceStatus{
			State:      ProgramRunning,
			Owner:      1,
			Generation: 5,
			Identity:   fabricmodel.PackageIdentity{ProgrammingProfile: runtimeadmission.DE25CoreV2Profile},
		},
	}
	p.cpuHdmi.slotSess = &smp.SlotSession{}
	p.cpuHdmi.mediaStopCh = make(chan struct{})
	svc := &ProgramService{state: p}
	psess := ProgramSession{p, 5}

	// 64 KiB payload exceeds the 16 KiB FPGA core_mailbox window.
	large := bytes.Repeat([]byte{0x7F, 'E', 'L', 'F'}, 16384)
	if err := svc.SwapMedia(context.Background(), psess, 0, "", large); err != nil {
		t.Fatalf("SwapMedia(unit 0, 64KiB) failed: %v", err)
	}
	if ep.mediaCommitted[0] {
		t.Fatal("expected unit 0 removable SwapMedia to bypass FPGA core_mailbox")
	}
	if !p.mediaUnits[0].mounted || p.mediaUnits[0].bytes != len(large) || p.view.TapeBytes != len(large) {
		t.Fatalf("unexpected unit 0 state after SwapMedia: unit=%+v tapeBytes=%d", p.mediaUnits[0], p.view.TapeBytes)
	}

	shared := make([]byte, 70000)
	st, n := p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		Len:             0,
		SharedBufOffset: 0x410,
	}, shared)
	if st != 0 || int(n) != len(large) {
		t.Fatalf("size probe 64KiB: got (%d, %d), want (0, %d)", st, n, len(large))
	}

	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		LBAOrOffset:     65532,
		Len:             16,
		SharedBufOffset: 0x500,
	}, shared)
	if st != 0 || n != 4 || !bytes.Equal(shared[0x500:0x504], large[65532:65536]) {
		t.Fatalf("tail read 64KiB: got (%d, %d, %x)", st, n, shared[0x500:0x504])
	}

	if err := svc.EjectMedia(context.Background(), psess, 0); err != nil {
		t.Fatalf("EjectMedia(unit 0) failed: %v", err)
	}
	if ep.mediaEjected[0] {
		t.Fatal("expected unit 0 removable EjectMedia to bypass FPGA core_mailbox")
	}
	if p.mediaUnits[0].mounted || p.view.TapeBytes != 0 {
		t.Fatalf("unexpected unit 0 state after EjectMedia: unit=%+v tapeBytes=%d", p.mediaUnits[0], p.view.TapeBytes)
	}
	st, n = p.handleAppCoreMediaReq(appcore.MediaReq{
		Unit:            appCoreMediaUnitLive,
		Op:              appcore.MediaOpRead,
		Len:             4,
		SharedBufOffset: 0x500,
	}, shared)
	if st != appCoreErrnoNoDev || n != 0 {
		t.Fatalf("after eject: got (%d, %d), want (%d, 0)", st, n, appCoreErrnoNoDev)
	}
}
