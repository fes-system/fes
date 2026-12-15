// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	stdimage "image"
	"maps"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"

	g "github.com/fes-system/fes/platform/embedded/tamago/embeddedcontrol/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/scanout"
)

// Actual retained packages, service, drivers and secure C publication decoder;
// only MMIO, secure calls and the SD lease are modeled. Endpoint changes follow
// the published descriptor and configuration completion, never a test command.
type programMenuCPU struct {
	*selectedMenuCPU
	activate func(programRole)
}

func (c *programMenuCPU) Invoke(a [7]uint64) ([4]uint64, error) {
	if a[0] == uint64(g.FesEmbeddedBridgeCall) && (a[1] == uint64(g.FesEmbeddedBridgePrepareConfiguration) || a[1] == uint64(g.FesEmbeddedBridgeRearmConfiguration)) {
		raw := c.configuration.memory[len(c.configuration.memory)-ProgramMetadataBytes:]
		role := programRole(binary.LittleEndian.Uint32(raw[programRoleOffset:]))
		c.configuration.role = role
		c.configuration.activate = func() { c.activate(role) }
	}
	return c.selectedMenuCPU.Invoke(a)
}

type programMenuFixture struct {
	networkInMenuOnly bool
	configureC64      func(*ProgramMenuOptions)
	r                 *romProgramFixture
	menu              *menuFixture
	cpu               *programMenuCPU
	s                 *ProgramService
	request           packagestore.Request
	reserves          int
	fault             string
	observations      []ProgramMenuObservation
}

func newProgramMenuFixture(t *testing.T, startupFault string) *programMenuFixture {
	return newProgramMenuFixtureContext(t, context.Background(), startupFault)
}

func newProgramMenuFixtureContext(t *testing.T, ctx context.Context, startupFault string, beforeMenu ...func(*programMenuFixture)) *programMenuFixture {
	t.Helper()
	r := romProgramFixtureFor(t, NativeComputerProfile, false)
	l, err := addCompiledMenu(t, r.f.loader, compiledMenuFor(t, r.f.loader))
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = l
	f := newMenuFixture(t)
	f.cpu.computerCPU = *r.f.cpu.computerCPU
	r.f.cpu.computerCPU = &f.cpu.computerCPU
	port := &selectedRoleCPU{romProgramCPU: r.cpu}
	cpu := &programMenuCPU{selectedMenuCPU: &selectedMenuCPU{menuCPU: f.cpu, configuration: port}}
	l.boot.cpu = cpu
	fixture := &programMenuFixture{r: r, menu: f, cpu: cpu, fault: startupFault}
	registers := maps.Clone(f.cpu.registers)
	cpu.activate = func(role programRole) {
		cpu.kind = role
		if role == programRoleMenu {
			f.cpu.registers = maps.Clone(registers)
			f.cpu.accepted, f.cpu.displayed, f.cpu.slot, f.cpu.lastDrainCookie = 0, 0, 0, 0
			// The endpoint exposes the completed publication's selected build.
			raw := port.memory[len(port.memory)-ProgramMetadataBytes:]
			for i := range 4 {
				f.cpu.registers[g.FesEmbeddedRegBuild0+uint32(i)*4] = binary.BigEndian.Uint32(raw[116-i*4:])
			}
			if fixture.fault == "menu-identity" {
				f.cpu.registers[g.FesEmbeddedRegAbi] ^= 1
			}
			if fixture.fault == "frame" {
				f.cpu.fault = "frame-command"
			}
		} else {
			for i := range 8 {
				word := uint16(r.f.cpu.wire.source[0]) * 0x11
				r.f.cpu.words[8+i] = word | word<<8
			}
			if fixture.fault == "computer-identity" {
				r.f.cpu.words[8] ^= 1
			}
		}
	}
	request, _, _ := addMenuSelection(t, r, 0)
	fixture.request = request
	reserve := func(data []byte) (*Region, error) {
		region, err := r.f.arena.Reserve(data)
		if err == nil {
			r.f.cpu.wire = &transferWire{t: t, source: bytes.Clone(data), region: region}
			if fixture.fault == "arena" {
				l.boot.readerMemoryRegion.Bytes[(8<<20)-1] ^= 1
			}
			if fixture.fault == "write" {
				r.f.cpu.wire.fault = "write"
			}
		}
		return region, err
	}
	opts := ProgramMenuOptions{Request: request, Limits: scanout.MenuLimits{ReaderLimits: windowReadLimits(), PublicationTimeout: 4 * time.Second},
		Observe: func(observation ProgramMenuObservation) error {
			if r.f.lease.r.Active {
				t.Fatal("menu evidence escaped its contained storage scope")
			}
			fixture.observations = append(fixture.observations, observation)
			if fixture.fault == "observe-"+observation.Event {
				return errors.New("trace output failed")
			}
			return nil
		},
		Reserve: func(data []byte) (*Region, error) {
			fixture.reserves++
			return &Region{Address: 0x95000000, Bytes: bytes.Clone(data), Release: func() error { f.cpu.releases++; return nil }, OrderFrameStores: func() error { return nil }}, nil
		}}
	for _, setup := range beforeMenu {
		setup(fixture)
	}
	opts.Request = fixture.request
	opts.NetworkInMenuOnly = fixture.networkInMenuOnly
	if fixture.configureC64 != nil {
		fixture.configureC64(&opts)
	}
	fixture.s, err = NewProgramServiceWithMenu(ctx, fixture.r.f.loader, r.f.store, reserve, computerLimits(), opts)
	if startupFault == "" && err != nil {
		t.Fatal(err)
	}
	if startupFault != "" && err == nil {
		t.Fatal("startup fault not exercised")
	}
	return fixture
}

func (f *programMenuFixture) frame(t *testing.T, red byte) {
	t.Helper()
	if err := f.s.PresentMenu(context.Background(), menuFrame(red)); err != nil {
		t.Fatal(err)
	}
}

func (f *programMenuFixture) assertFrame(t *testing.T, red byte) {
	t.Helper()
	region := f.r.f.loader.boot.readerMemoryRegion
	start := int(f.menu.cpu.slot) * (4 << 20)
	if region == nil || !bytes.Equal(region.Bytes[start:start+4], []byte{0xa7, 0x3a, red, 0xff}) {
		t.Fatal("actual scanout lost the launcher frame")
	}
}

func TestMenuProgramServiceOwnsRepeatedDisplayLaunchAndReturn(t *testing.T) {
	f := newProgramMenuFixture(t, "")
	boot := f.r.f.loader.boot
	id, digest := boot.Identity(), boot.digest
	if f.s.Status().State != ProgramReady || f.menu.cpu.displayed != 1 || f.r.f.lease.r.Active {
		t.Fatal("Ready did not own an initial displayed menu")
	}
	f.frame(t, 0x42)
	f.assertFrame(t, 0x42)
	var prior ProgramSession
	for i := range 3 {
		request, _, _ := addROMProgram(t, f.r, i, 8192)
		session, err := f.s.Launch(context.Background(), f.s.Status().Generation, request)
		if err != nil {
			t.Fatal(i, err)
		}
		if f.s.Status().State != ProgramRunning || f.r.f.lease.r.Active || f.cpu.kind != programRoleComputer {
			t.Fatal("core did not take exclusive ownership")
		}
		calls, opens := f.r.cpu.calls, f.r.f.files.opens
		if f.s.Execution(context.Background(), prior, true) == nil {
			t.Fatal("stale session controlled core")
		}
		if _, err := f.s.Launch(context.Background(), 0, request); err == nil {
			t.Fatal("concurrent launch admitted")
		}
		if err := f.s.PresentMenu(context.Background(), menuFrame(0x99)); err != nil {
			t.Fatal(err)
		}
		if calls != f.r.cpu.calls || opens != f.r.f.files.opens {
			t.Fatal("stale request or running UI performed I/O")
		}
		if _, err = f.s.Return(context.Background(), session); err != nil {
			t.Fatal(i, err)
		}
		if f.s.Status().State != ProgramReady || f.s.Status().Generation != uint64(2*i+2) || f.r.f.lease.r.Active || f.cpu.kind != programRoleMenu || f.menu.cpu.displayed != 1 {
			t.Fatal("return published before menu restoration", f.s.Status())
		}
		f.assertFrame(t, 0x42)
		f.frame(t, 0x42) // The finished load request must not expire the new session.
		prior = session
	}
	if f.reserves != 1 || f.menu.cpu.releases != 0 || boot.Identity() != id || boot.digest != digest || f.r.f.cpu.configurations != 7 {
		t.Fatal("cycle changed immutable boot, lost arena or omitted a load")
	}
	if err := f.s.ParkMenu(context.Background()); err != nil {
		t.Fatal(err)
	}
	calls := f.r.cpu.calls
	if f.s.Status().State != ProgramParked || f.r.f.lease.r.Active || f.s.PresentMenu(context.Background(), menuFrame(1)) == nil || f.s.ParkMenu(context.Background()) == nil || calls != f.r.cpu.calls {
		t.Fatal("park reopened the menu or storage")
	}
}

func TestMenuProgramServiceRejectedContentRestoresDisplay(t *testing.T) {
	f := newProgramMenuFixture(t, "")
	f.frame(t, 0x33)
	for _, request := range []packagestore.Request{{Path: "missing"}, f.request} {
		before := f.s.Status()
		if _, err := f.s.Launch(context.Background(), before.Generation, request); err == nil {
			t.Fatal("invalid playable selection admitted")
		}
		if f.s.Status().State != ProgramReady || f.s.Status().Generation != before.Generation || f.r.f.lease.r.Active {
			t.Fatal("rejection did not restore owned display")
		}
		f.assertFrame(t, 0x33)
	}
	if f.r.f.cpu.configurations != 3 || f.reserves != 1 {
		t.Fatal("rejection did not freshly load the menu")
	}
	request, _, _ := addROMProgram(t, f.r, 0, 8192)
	if _, err := f.s.Launch(context.Background(), f.s.Status().Generation, request); err != nil {
		t.Fatal(err)
	}
}

func TestMenuProgramServiceStartupAndTransitionFailuresDoNotReplay(t *testing.T) {
	for _, fault := range []string{"menu-identity", "frame", "write"} {
		t.Run("startup-"+fault, func(t *testing.T) {
			f := newProgramMenuFixture(t, fault)
			assertMenuRetired(t, f)
		})
	}
	for _, fault := range []string{"menu-stop", "computer-identity", "write", "arena", "core-close", "menu-identity", "frame", "frontend"} {
		t.Run(fault, func(t *testing.T) {
			f := newProgramMenuFixture(t, "")
			request, _, _ := addROMProgram(t, f.r, 0, 8192)
			if fault == "frontend" {
				if err := f.s.Retire(errors.New("input disappeared")); err == nil {
					t.Fatal("frontend fault hidden")
				}
			} else {
				if fault == "menu-stop" {
					f.menu.cpu.fault = "master-stop"
				}
				if fault == "computer-identity" || fault == "write" || fault == "arena" {
					f.fault = fault
				}
				session, err := f.s.Launch(context.Background(), 0, request)
				if fault == "menu-stop" || fault == "computer-identity" || fault == "write" || fault == "arena" {
					if err == nil {
						t.Fatal("launch fault hidden")
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					if fault == "core-close" {
						f.r.f.cpu.loseClose = true
					} else {
						f.fault = fault
					}
					if _, err = f.s.Return(context.Background(), session); err == nil {
						t.Fatal("return fault hidden")
					}
				}
			}
			assertMenuRetired(t, f)
		})
	}
}

func assertMenuRetired(t *testing.T, f *programMenuFixture) {
	t.Helper()
	if f.s == nil || f.s.Status().State != ProgramRebootRequired || f.r.f.lease.r.Active || f.menu.cpu.releases != 0 {
		t.Fatal("uncertain transition lost containment", f.s.Status())
	}
	calls := f.r.cpu.calls
	_, _ = f.s.Launch(context.Background(), f.s.Status().Generation, f.request)
	_ = f.s.PresentMenu(context.Background(), menuFrame(1))
	_ = f.s.ParkMenu(context.Background())
	_ = f.s.Retire(errors.New("second frontend fault"))
	if calls != f.r.cpu.calls {
		t.Fatal("terminal transition replayed hardware")
	}
}

func TestMenuProgramFrameValidationAndBusyPresentation(t *testing.T) {
	f := newProgramMenuFixture(t, "")
	calls := f.r.cpu.calls
	for _, frame := range []*stdimage.RGBA{nil, stdimage.NewRGBA(stdimage.Rect(0, 0, 1, 1)), {Rect: stdimage.Rect(0, 0, 1280, 720), Stride: 1 << 30}} {
		if err := f.s.PresentMenu(context.Background(), frame); err == nil {
			t.Fatal("invalid frame accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(f.s.PresentMenu(ctx, menuFrame(1)), context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	f.s.state.operation.Lock()
	err := f.s.PresentMenu(context.Background(), menuFrame(1))
	f.s.state.operation.Unlock()
	if err != nil || calls != f.r.cpu.calls || f.s.Status().State != ProgramReady {
		t.Fatal("invalid or busy frame touched hardware")
	}
}

func TestMenuProgramRequestCancellationDoesNotExpireRestoredDisplay(t *testing.T) {
	load, cancelLoad := context.WithTimeout(context.Background(), time.Minute)
	f := newProgramMenuFixtureContext(t, load, "")
	cancelLoad()
	f.frame(t, 0x15)
	request, _, _ := addROMProgram(t, f.r, 0, 8192)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.menu.cpu.after = func(string) {
		if f.menu.cpu.quiesces > 0 {
			f.menu.cpu.after = nil
			cancel()
		}
	}
	if _, err := f.s.Launch(ctx, 0, request); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled launch was not rejected", err)
	}
	if f.s.Status().State != ProgramReady || f.s.Status().Generation != 0 || f.r.f.lease.r.Active {
		t.Fatal("cancelled request lost the restored menu")
	}
	f.assertFrame(t, 0x15)
	f.frame(t, 0x21)
	if _, err := f.s.Launch(context.Background(), 0, request); err != nil {
		t.Fatal(err)
	}
}

func TestProgramServiceLaunchWaitsForInFlightPresentMenu(t *testing.T) {
	f := newProgramMenuFixture(t, "")
	request, _, _ := addROMProgram(t, f.r, 0, 8192)

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	presentDone := make(chan error, 1)
	go func() {
		presentDone <- f.s.presentMenu(context.Background(), menuFrame(0x31), func(context.Context) error {
			once.Do(func() {
				close(entered)
				<-release
			})
			return nil
		})
	}()
	<-entered

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancelErr := make(chan error, 1)
	go func() {
		_, err := f.s.Launch(cancelCtx, 0, request)
		cancelErr <- err
	}()
	// Give Launch a brief moment to block on presentDone before cancelling.
	time.Sleep(10 * time.Millisecond)
	cancel()
	if err := <-cancelErr; !errors.Is(err, context.Canceled) {
		close(release)
		t.Fatalf("expected context.Canceled while waiting on presentMenu, got %v", err)
	}

	launchDone := make(chan error, 1)
	go func() {
		_, err := f.s.Launch(context.Background(), 0, request)
		launchDone <- err
	}()
	// Launch must wait for presentMenu rather than failing with ErrProgramBusy.
	select {
	case err := <-launchDone:
		close(release)
		t.Fatalf("Launch returned early while presentMenu held operation lock: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	close(release)
	if err := <-presentDone; err != nil {
		t.Fatalf("presentMenu failed: %v", err)
	}
	if err := <-launchDone; err != nil {
		t.Fatalf("Launch failed after presentMenu completed: %v", err)
	}
	if f.s.Status().State != ProgramRunning {
		t.Fatalf("expected ProgramRunning, got %+v", f.s.Status())
	}
}

func TestProgramServiceLaunchDoesNotStarveUnderTightPresentMenuLoop(t *testing.T) {
	prevProcs := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prevProcs)

	f := newProgramMenuFixture(t, "")
	request, _, _ := addROMProgram(t, f.r, 0, 8192)
	frame := menuFrame(0x41)

	started := make(chan struct{})
	stop := make(chan struct{})
	loopDone := make(chan error, 1)
	go func() {
		var once sync.Once
		for {
			select {
			case <-stop:
				loopDone <- nil
				return
			default:
			}
			if err := f.s.presentMenu(context.Background(), frame, func(context.Context) error {
				once.Do(func() { close(started) })
				time.Sleep(time.Millisecond)
				return nil
			}); err != nil {
				select {
				case <-stop:
					loopDone <- nil
				default:
					loopDone <- err
				}
				return
			}
		}
	}()
	defer func() {
		close(stop)
		if err := <-loopDone; err != nil {
			t.Fatalf("presentMenu loop failed: %v", err)
		}
	}()
	<-started

	launchCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := f.s.Launch(launchCtx, 0, request); err != nil {
		t.Fatalf("Launch starved under tight presentMenu loop: %v", err)
	}
	if f.s.Status().State != ProgramRunning {
		t.Fatalf("expected ProgramRunning, got %+v", f.s.Status())
	}
}

func TestParkMenuWithStorageResumesClosedBridgeSDAndQuiesces(t *testing.T) {
	f := newProgramMenuFixture(t, "")
	if f.r.f.lease.r.Active {
		t.Fatal("expected closed-bridge SD quiesced while MENU is active")
	}
	ran := false
	var sawActiveSD bool
	err := f.s.ParkMenuWithStorage(context.Background(), func(ctx context.Context) error {
		ran = true
		sawActiveSD = f.r.f.lease.r.Active
		return nil
	})
	if err != nil {
		t.Fatalf("ParkMenuWithStorage failed: %v", err)
	}
	if !ran || !sawActiveSD {
		t.Fatalf("expected action to run with active SD lease: ran=%t sawActiveSD=%t", ran, sawActiveSD)
	}
	if f.r.f.lease.r.Active || f.s.Status().State != ProgramParked {
		t.Fatalf("expected SD quiesced and ProgramParked, got active=%t state=%+v", f.r.f.lease.r.Active, f.s.Status())
	}

	fFail := newProgramMenuFixture(t, "")
	wantErr := errors.New("bootconfig write failed")
	err = fFail.s.ParkMenuWithStorage(context.Background(), func(ctx context.Context) error {
		if !fFail.r.f.lease.r.Active {
			return errors.New("SD not active")
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected action error %v, got %v", wantErr, err)
	}
	if fFail.r.f.lease.r.Active || fFail.s.Status().State != ProgramRebootRequired {
		t.Fatalf("expected SD quiesced and ProgramRebootRequired on action failure, got active=%t state=%+v",
			fFail.r.f.lease.r.Active, fFail.s.Status())
	}
}

func TestRunWithStoragePausesNetworkClosesMenuResumesAndRestores(t *testing.T) {
	f := newProgramMenuFixture(t, "")
	n, control := newProgramNetwork(t)
	if err := f.s.AttachNetwork(control); err != nil {
		t.Fatalf("AttachNetwork failed: %v", err)
	}
	if f.r.f.lease.r.Active {
		t.Fatal("expected closed-bridge SD quiesced while MENU is active")
	}
	ran := false
	var sawActiveSD bool
	err := f.s.RunWithStorage(context.Background(), func(ctx context.Context) error {
		ran = true
		sawActiveSD = f.r.f.lease.r.Active
		return nil
	})
	if err != nil {
		t.Fatalf("RunWithStorage failed: %v", err)
	}
	if !ran || !sawActiveSD {
		t.Fatalf("expected action to run with active SD lease: ran=%t sawActiveSD=%t", ran, sawActiveSD)
	}
	if f.r.f.lease.r.Active || f.s.Status().State != ProgramReady {
		t.Fatalf("expected SD quiesced and ProgramReady after RunWithStorage, got active=%t state=%+v",
			f.r.f.lease.r.Active, f.s.Status())
	}
	if n.stops != 1 || n.starts != 1 {
		t.Fatalf("expected RunWithStorage to pause and resume network once, got stops=%d starts=%d", n.stops, n.starts)
	}
}

type copyCapableConverter struct {
	copyCalls int
	lastDst   uintptr
	lastSrc   uintptr
	lastBytes int
}

func (*copyCapableConverter) ConvertRGBAToXRGB(uintptr, int, uintptr, int, int, int) error {
	return nil
}

func (c *copyCapableConverter) CopyBytes(dst, src uintptr, n int) error {
	c.copyCalls++
	c.lastDst = dst
	c.lastSrc = src
	c.lastBytes = n
	return nil
}

func TestPresentMenuUsesBandConverterCopyBytesWhenAvailable(t *testing.T) {
	conv := &copyCapableConverter{}
	f := newProgramMenuFixtureContext(t, context.Background(), "", func(fix *programMenuFixture) {
		origConfigure := fix.configureC64
		fix.configureC64 = func(opts *ProgramMenuOptions) {
			if origConfigure != nil {
				origConfigure(opts)
			}
			opts.BandConverter = conv
		}
	})
	frame := menuFrame(0x55)
	if err := f.s.PresentMenu(context.Background(), frame); err != nil {
		t.Fatal(err)
	}
	wantSrc := uintptr(unsafe.Pointer(&frame.Pix[0]))
	runtime.KeepAlive(frame.Pix)
	if conv.copyCalls != 1 || conv.lastBytes != 5120*720 || conv.lastDst == 0 || conv.lastSrc != wantSrc {
		t.Fatalf("expected PresentMenu to offload full-frame copy via CopyBytes, got calls=%d bytes=%d dst=%#x src=%#x wantSrc=%#x",
			conv.copyCalls, conv.lastBytes, conv.lastDst, conv.lastSrc, wantSrc)
	}
}

func TestMenuBeginBulkTransferSuppressesPresentUntilReleased(t *testing.T) {
	f := newProgramMenuFixture(t, "")
	f.frame(t, 0x11)
	f.assertFrame(t, 0x11)
	baseDisplayed := f.menu.cpu.displayed

	release1 := f.s.BeginBulkTransfer()
	release2 := f.s.BeginBulkTransfer()

	if err := f.s.PresentMenu(context.Background(), menuFrame(0x22)); err != nil {
		t.Fatalf("PresentMenu during bulk transfer failed: %v", err)
	}
	f.assertFrame(t, 0x11)
	if f.menu.cpu.displayed != baseDisplayed {
		t.Fatalf("expected PresentMenu suppressed while bulk transfer active, displayed=%d want=%d",
			f.menu.cpu.displayed, baseDisplayed)
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.s.PresentMenu(cancelCtx, menuFrame(0x22)); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled context error during bulk transfer, got %v", err)
	}

	release1()
	release1() // Idempotent double-release must not drop nested release2.
	if err := f.s.PresentMenu(context.Background(), menuFrame(0x33)); err != nil {
		t.Fatalf("PresentMenu while second bulk transfer active failed: %v", err)
	}
	f.assertFrame(t, 0x11)
	if f.menu.cpu.displayed != baseDisplayed {
		t.Fatalf("expected PresentMenu still suppressed with nested bulk transfer, displayed=%d want=%d",
			f.menu.cpu.displayed, baseDisplayed)
	}

	release2()
	f.frame(t, 0x44)
	f.assertFrame(t, 0x44)
	if f.menu.cpu.displayed <= baseDisplayed {
		t.Fatalf("expected PresentMenu to resume after bulk transfer release, displayed=%d base=%d",
			f.menu.cpu.displayed, baseDisplayed)
	}
}
