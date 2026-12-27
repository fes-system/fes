// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	stdimage "image"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"unsafe"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

type fakeSessionDisplayBackend struct {
	mu       sync.Mutex
	openPic  stdimage.Rectangle
	opens    int
	presents int
	closes   int
	lastPix  uint32
}

func (b *fakeSessionDisplayBackend) Open(context.Context) (stdimage.Rectangle, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.opens++
	return b.openPic, nil
}

func (b *fakeSessionDisplayBackend) Present(_ context.Context, frame *stdimage.RGBA, pool *smp.Pool) error {
	if err := validateOverlayFrame(frame); err != nil {
		return err
	}
	dst := make([]uint32, cpuhdmi.OutWidth*cpuhdmi.OutHeight)
	dstPtr := unsafe.Pointer(&dst[0])
	smp.RegisterCpuHdmiHostBuffer(dstPtr, uintptr(len(dst))*4)
	defer smp.UnregisterCpuHdmiHostBuffer(dstPtr)
	var mask [cpuhdmi.OutHeight]uint8
	if _, _, _, err := convertRGBAToPremultARGB(pool, frame, dst, &mask); err != nil {
		return err
	}
	b.mu.Lock()
	b.presents++
	b.lastPix = dst[0]
	b.mu.Unlock()
	return nil
}

func (b *fakeSessionDisplayBackend) Close(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closes++
	return nil
}

func postSessionDisplayRequest(pb *ProgramBackend, sessionID string, target, targetID, pkgID string, gen uint64, body string) (*http.Response, error) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/session/display", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	if sessionID != "" {
		req.Header.Set(protocol.HostSessionIDHeader, sessionID)
	}
	protocol.DevelopmentMediaBinding{
		PackageID:  pkgID,
		Generation: gen,
		Target:     target,
		TargetID:   targetID,
	}.SetHeaders(req.Header)
	return pb.RoundTrip(req)
}

func TestProgramServiceSessionDisplayDirectAndCpuHdmiCoexistence(t *testing.T) {
	t.Run("spectrum", func(t *testing.T) { testSessionDisplayCoexistence(t, "spectrum", 0) })
	t.Run("c64", func(t *testing.T) { testSessionDisplayCoexistence(t, "c64", 1) })
}

func testSessionDisplayCoexistence(t *testing.T, machine string, minor uint16) {
	coreID := "fes." + machine
	pkgID := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	nativePic := stdimage.Rect(312, 90, 968, 630)
	cpuPic := stdimage.Rect(smp.CpuHdmiPictureLeft, 0, smp.CpuHdmiPictureLeft+smp.CpuHdmiPictureWidth, smp.CpuHdmiOutHeight)
	directBackend := &fakeSessionDisplayBackend{openPic: nativePic}
	cpuBackend := newTestCpuHdmiBackend(t)

	s := &ProgramService{state: &programService{
		view: ProgramServiceStatus{
			State:      ProgramRunning,
			Generation: 7,
			Identity: fabricmodel.PackageIdentity{
				CoreID:             coreID,
				PackageID:          pkgID,
				ProgrammingProfile: "de25-linux-computer-v1",
				ABI:                protocol.ComputerABIID,
				Major:              1,
				Minor:              minor,
			},
		},
		activeDesc: corepackage.Descriptor{
			Interfaces: []corepackage.Interface{
				{ID: "fes.video.session-display", Major: 1, Minor: 0},
				{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0},
				{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
				{ID: "fes.memory.hps-ddr", Major: 1, Minor: 0},
				{ID: "fes.capture.de25-native", Major: 1, Minor: 0},
			},
		},
		cpuHdmiBackendOpen: func(context.Context, *programService, ProgramServiceStatus) (cpuhdmi.Backend, error) {
			return cpuBackend, nil
		},
		sessionDisplayBackendOpen: func(context.Context, *programService, ProgramServiceStatus) (sessionDisplayBackend, error) {
			return directBackend, nil
		},
	}}
	pb := &ProgramBackend{
		service: s,
		play:    programPlay{ID: "play-7", Game: "manic", Target: "de25-nano", TargetID: "t1", PackageID: pkgID, Generation: 7},
	}

	// Bad requests and mismatched session identity are rejected.
	for _, badBody := range []string{`{}`, `{"visible":true,"unknown":1}`, `{"visible":true,"focus":""}`} {
		resp, err := postSessionDisplayRequest(pb, "play-7", "de25-nano", "t1", pkgID, 7, badBody)
		if err != nil || resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("body %s got status=%v err=%v, want 400", badBody, resp, err)
		}
		_ = resp.Body.Close()
	}
	resp, err := postSessionDisplayRequest(pb, "wrong-session", "de25-nano", "t1", pkgID, 7, `{"visible":true}`)
	if err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("wrong session status=%v err=%v, want 409", resp, err)
	}
	_ = resp.Body.Close()

	// Shown transition opens direct session-display backend and publishes picture rect.
	resp, err = postSessionDisplayRequest(pb, "play-7", "de25-nano", "t1", pkgID, 7, `{"visible":true,"focus":"machine"}`)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("shown status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	if s.SessionDisplay() != protocol.SessionDisplayShown || s.SessionDisplayFocused() {
		t.Fatalf("state=%+v, want Shown", s.SessionDisplay())
	}
	if got := s.SessionDisplayPicture(); got != nativePic {
		t.Fatalf("picture=%v, want %v", got, nativePic)
	}

	frame := stdimage.NewRGBA(stdimage.Rect(0, 0, cpuhdmi.OutWidth, cpuhdmi.OutHeight))
	frame.Pix[0], frame.Pix[1], frame.Pix[2], frame.Pix[3] = 0x11, 0x22, 0x33, 0xFF
	ctx := context.Background()
	if err := s.PresentSessionDisplay(ctx, frame, 0, tenfoot.ProgrammingKeyboard{}); err != nil {
		t.Fatalf("PresentSessionDisplay direct: %v", err)
	}
	directBackend.mu.Lock()
	opens, presents, lastPix := directBackend.opens, directBackend.presents, directBackend.lastPix
	directBackend.mu.Unlock()
	if opens != 1 || presents != 1 || lastPix != 0xFF112233 {
		t.Fatalf("direct opens=%d presents=%d lastPix=%#x", opens, presents, lastPix)
	}

	// Focused transition preserves open direct backend and toggles focus.
	resp, err = postSessionDisplayRequest(pb, "play-7", "de25-nano", "t1", pkgID, 7, `{"visible":true,"focus":"launcher"}`)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("focused status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	if !s.SessionDisplayFocused() {
		t.Fatal("expected SessionDisplayFocused true")
	}

	// Starting CpuHdmi closes the direct backend while preserving SessionDisplay state and picture.
	cpuReq := httptest.NewRequest(http.MethodPost, "/api/v1/session/cpu-hdmi",
		bytes.NewReader([]byte(`{"action":"start","mode":"frame","scale":"bilinear","crt":"none","poll_us":500}`)))
	cpuReq.Header.Set("Content-Type", "application/json")
	protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: 7, Target: "de25-nano", TargetID: "t1"}.SetHeaders(cpuReq.Header)
	cpuResp, err := pb.RoundTrip(cpuReq)
	if err != nil || cpuResp.StatusCode != http.StatusOK {
		t.Fatalf("cpu-hdmi start status=%v err=%v", cpuResp, err)
	}
	_ = cpuResp.Body.Close()
	directBackend.mu.Lock()
	closesAfterCpuStart := directBackend.closes
	directBackend.mu.Unlock()
	if closesAfterCpuStart != 1 || !s.SessionDisplayFocused() {
		t.Fatalf("expected direct close on CpuHdmi start and preserved focus: closes=%d state=%+v", closesAfterCpuStart, s.SessionDisplay())
	}
	if got := s.SessionDisplayPicture(); got != cpuPic {
		t.Fatalf("cpu-hdmi picture=%v, want %v", got, cpuPic)
	}

	// PresentSessionDisplay now composites onto the active CpuHdmi worker.
	frame.Pix[(10*cpuhdmi.OutWidth+cpuhdmi.PictureLeft+5)*4+3] = 0xFF
	if err := s.PresentSessionDisplay(ctx, frame, 0, tenfoot.ProgrammingKeyboard{}); err != nil {
		t.Fatalf("PresentSessionDisplay cpu-hdmi overlay: %v", err)
	}
	if !s.state.cpuHdmi.hasOverlay {
		t.Fatal("expected CpuHdmi overlay active")
	}

	// A dock is accepted only for the active package with machine focus.
	dock := tenfoot.ProgrammingKeyboard{Machine: machine, PackageID: pkgID, Generation: 7}
	picture := cpuhdmi.ProgrammingPicture(coreID)
	if got := s.ProgrammingPicture(coreID, pkgID, 7); picture.Empty() || got != picture ||
		!s.ProgrammingPicture("fes.zx81", pkgID, 7).Empty() ||
		!s.ProgrammingPicture(coreID, pkgID, 8).Empty() {
		t.Fatal("wrong programming capability", got)
	}
	revision := uint64(1)
	present := func(d tenfoot.ProgrammingKeyboard, want stdimage.Rectangle) {
		t.Helper()
		if err := s.PresentSessionDisplay(ctx, frame, revision, d); err != nil {
			t.Fatal(err)
		}
		if got := s.state.cpuHdmi.lastView.Picture; got != want {
			t.Fatalf("picture = %v, want %v", got, want)
		}
	}
	present(dock, stdimage.Rectangle{})
	resp, err = postSessionDisplayRequest(pb, "play-7", "de25-nano", "t1", pkgID, 7, `{"visible":true,"focus":"machine"}`)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("resume status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	stale := dock
	stale.Generation++
	present(stale, stdimage.Rectangle{})
	other := dock
	other.Machine = "zx81"
	present(other, stdimage.Rectangle{})
	other = dock
	other.PackageID = "f" + pkgID[1:]
	present(other, stdimage.Rectangle{})
	present(dock, picture)
	slot := s.state.cpuHdmi.overlaySlot
	present(dock, picture)
	if s.state.cpuHdmi.overlaySlot != slot {
		t.Fatal("idle dock was republished")
	}
	revision++
	dock.Held[1] = 8
	present(dock, picture)
	if s.state.cpuHdmi.overlaySlot == slot {
		t.Fatal("key change was not published")
	}
	present(tenfoot.ProgrammingKeyboard{}, stdimage.Rectangle{})
	present(dock, picture)

	// Stopping CpuHdmi while Visible re-opens direct backend automatically.
	stopReq := httptest.NewRequest(http.MethodPost, "/api/v1/session/cpu-hdmi", bytes.NewReader([]byte(`{"action":"stop"}`)))
	stopReq.Header.Set("Content-Type", "application/json")
	protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: 7, Target: "de25-nano", TargetID: "t1"}.SetHeaders(stopReq.Header)
	stopResp, err := pb.RoundTrip(stopReq)
	if err != nil || stopResp.StatusCode != http.StatusOK {
		t.Fatalf("cpu-hdmi stop status=%v err=%v", stopResp, err)
	}
	_ = stopResp.Body.Close()
	directBackend.mu.Lock()
	reopens := directBackend.opens
	directBackend.mu.Unlock()
	if reopens != 2 {
		t.Fatalf("expected direct backend reopen on CpuHdmi stop, opens=%d", reopens)
	}
	if got := s.SessionDisplayPicture(); got != nativePic {
		t.Fatalf("restored native picture=%v, want %v", got, nativePic)
	}

	if !s.ProgrammingPicture(coreID, pkgID, 7).Empty() || s.state.cpuHdmi.hasOverlay {
		t.Fatal("dock survived worker stop")
	}
	present(dock, stdimage.Rectangle{})
	if directBackend.presents != 1 {
		t.Fatal("dock reached fixed scanout")
	}

	// Closed transition closes the direct backend.
	resp, err = postSessionDisplayRequest(pb, "play-7", "de25-nano", "t1", pkgID, 7, `{"visible":false,"focus":"machine"}`)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("close status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	directBackend.mu.Lock()
	closesAfterOff := directBackend.closes
	directBackend.mu.Unlock()
	if closesAfterOff != 2 || s.SessionDisplay() != protocol.SessionDisplayClosed {
		t.Fatalf("closes=%d state=%+v", closesAfterOff, s.SessionDisplay())
	}

	// Re-open then stopSessionDisplay (simulating Return/Park teardown) cleans up cleanly.
	resp, err = postSessionDisplayRequest(pb, "play-7", "de25-nano", "t1", pkgID, 7, `{"visible":true}`)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("reopen status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	if err := s.state.stopSessionDisplay(ctx); err != nil {
		t.Fatalf("stopSessionDisplay: %v", err)
	}
	if s.SessionDisplay() != protocol.SessionDisplayClosed || !s.SessionDisplayPicture().Empty() {
		t.Fatalf("expected reset after stopSessionDisplay, state=%+v pic=%v", s.SessionDisplay(), s.SessionDisplayPicture())
	}
	_ = s.state.stopCpuHdmi(ctx)
}

func TestProgramMultiInputPlatformFocusedOverlayRouting(t *testing.T) {
	f, b, c := backendFixture(t)
	src := newFakeMultiSource()
	base := &programInputBase{}
	p, err := NewProgramMultiInputPlatform(base, b, src, multiTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Grant fes.spectrum-like SessionDisplayCapable non-multimedia core identity.
	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatal(err)
	}
	b.service.state.viewMu.Lock()
	b.service.state.view.Identity.ABI = protocol.ComputerABIID
	b.service.state.view.Identity.Major = 1
	b.service.state.scanoutDMAReady = true
	b.service.state.activeDesc = corepackage.Descriptor{
		Interfaces: []corepackage.Interface{
			{ID: cg.FesComputerInterfaceVideoSessionDisplayID, Major: 1, Minor: 0},
			{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0},
			{ID: cg.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0},
			{ID: runtimeadmission.DE25ScanoutInterfaceID, Major: 1, Minor: 3},
		},
	}
	b.service.state.viewMu.Unlock()

	src.enumerated = true
	if frame, err := p.Next(ctx); err != nil || len(frame.Commands) != 0 {
		t.Fatalf("initial arming tick: frame=%+v err=%v", frame, err)
	}

	// 1. F12 during running non-multimedia SessionDisplayCapable core emits CmdHome.
	src.keys([8]byte{0, 0, 0x45, 0, 0, 0, 0, 0}, [8]byte{})
	multiNext(t, p, "F12 opens overlay", tenfoot.CmdHome)

	// 2. When SessionDisplayFocused is true, inputs held across the boundary stay
	// fenced until neutral, then keys and gamepad navigate Tenfoot without touching
	// the FPGA keyboard rows.
	src.keys([8]byte{0, 0, 0x28, 0, 0, 0, 0, 0}) // Enter held during gameplay before focus transition
	src.pads(usbhub.GamepadUpdate{State: usb.GamepadState{Buttons: 1, Hat: -1}})
	if _, err := p.Next(ctx); err != nil {
		t.Fatal(err)
	}
	b.service.state.sessionDisplay.mu.Lock()
	b.service.state.sessionDisplay.state = protocol.SessionDisplayFocused
	b.service.state.sessionDisplay.mu.Unlock()
	if frame, err := p.Next(ctx); err != nil || len(frame.Commands) != 0 {
		t.Fatalf("held gameplay inputs fired menu commands on focus entry: frame=%+v err=%v", frame, err)
	}
	src.keys(
		[8]byte{},                          // neutral -> arms
		[8]byte{0, 0, 0x52, 0, 0, 0, 0, 0}, // Up arrow
		[8]byte{0, 0, 0x28, 0, 0, 0, 0, 0}, // Enter -> Select
		[8]byte{},
	)
	src.pads(
		usbhub.GamepadUpdate{State: usb.GamepadState{Hat: -1}},             // neutral -> arms
		usbhub.GamepadUpdate{State: usb.GamepadState{Buttons: 2, Hat: -1}}, // Back
		usbhub.GamepadUpdate{State: usb.GamepadState{Hat: -1}},
	)
	multiNext(t, p, "focused overlay input", tenfoot.CmdUp, tenfoot.CmdSelect, tenfoot.CmdBack)
	if f.cpu.keyboardRows != ([9]uint16{}) {
		t.Fatalf("focused overlay leaked input to core keyboard rows: %v", f.cpu.keyboardRows)
	}

	// 3. Leaving focus closes the release fence until neutral before forwarding keys.
	b.service.state.sessionDisplay.mu.Lock()
	b.service.state.sessionDisplay.state = protocol.SessionDisplayShown
	b.service.state.sessionDisplay.mu.Unlock()
	src.keys(
		[8]byte{0, 0, 0x04, 0, 0, 0, 0, 0}, // held across focus loss -> blocked
	)
	if frame, err := p.Next(ctx); err != nil || len(frame.Commands) != 0 {
		t.Fatalf("expected held key blocked across overlay exit, frame=%+v err=%v", frame, err)
	}
	if f.cpu.keyboardRows != ([9]uint16{}) {
		t.Fatalf("held key reached core after overlay exit: %v", f.cpu.keyboardRows)
	}
	src.keys([8]byte{}, [8]byte{0, 0, 0x04, 0, 0, 0, 0, 0}) // neutral -> arms, then 'a'
	if _, err := p.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if f.cpu.keyboardRows[0] != 1<<4 {
		t.Fatalf("expected 'a' to reach core after release+press, rows=%v", f.cpu.keyboardRows)
	}
	_ = p
}

func TestProgramPreferencesResolveAllCores(t *testing.T) {
	var nilPrefs *ProgramPreferences
	if !nilPrefs.ResolveAllCores(true) || nilPrefs.ResolveAllCores(false) {
		t.Fatal("nil ResolveAllCores did not honor defaultVal")
	}

	missing := &ProgramPreferences{}
	if !missing.ResolveAllCores(true) {
		t.Fatal("missing prefs should keep default true")
	}

	sentinel := &ProgramPreferences{data: []byte(`{"home":"library","attract_enabled":false}`)}
	if !sentinel.ResolveAllCores(true) {
		t.Fatal("unconfigured SD sentinel should keep default true")
	}

	off := &ProgramPreferences{}
	if err := off.WritePreferences([]byte(`{"all_cores":false,"safe_area_pct":95}`)); err != nil {
		t.Fatal(err)
	}
	if off.ResolveAllCores(true) {
		t.Fatal("expected saved all_cores=false")
	}

	omitted := &ProgramPreferences{}
	raw, _ := json.Marshal(map[string]any{"safe_area_pct": 95})
	if err := omitted.WritePreferences(raw); err != nil {
		t.Fatal(err)
	}
	if omitted.ResolveAllCores(true) {
		t.Fatal("expected omitted all_cores in user-saved prefs JSON to resolve false")
	}

	on := &ProgramPreferences{}
	if err := on.WritePreferences([]byte(`{"all_cores":true}`)); err != nil {
		t.Fatal(err)
	}
	if !on.ResolveAllCores(false) {
		t.Fatal("expected saved all_cores=true")
	}
}

func TestProgramSessionDisplayControlOnlyGating(t *testing.T) {
	f, b, c := backendFixture(t)
	src := newFakeMultiSource()
	base := &programInputBase{}
	p, err := NewProgramMultiInputPlatform(base, b, src, multiTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatal(err)
	}
	view := b.service.Status()
	b.service.state.viewMu.Lock()
	b.service.state.view.Identity.ABI = protocol.ComputerABIID
	b.service.state.view.Identity.Major = 1
	b.service.state.scanoutDMAReady = false
	b.service.state.activeDesc = corepackage.Descriptor{
		Interfaces: []corepackage.Interface{
			{ID: cg.FesComputerInterfaceVideoSessionDisplayID, Major: 1, Minor: 0},
			{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0},
			{ID: runtimeadmission.DE25ScanoutInterfaceID, Major: 1, Minor: 3},
			{ID: "fes.capture.de25-native", Major: 1, Minor: 0},
		},
	}
	b.service.state.viewMu.Unlock()

	cps := buildCorePackageStatus(b.service, b.service.Status())
	if protocol.SessionDisplayCapable(cps) || protocol.CpuHdmiCapable(cps) {
		t.Fatalf("expected SessionDisplay/CpuHdmi suppressed while F2SDRAM held in reset, got %+v", cps.ActiveInterfaces)
	}

	b.service.state.viewMu.Lock()
	sessionID := b.play.ID
	target := b.play.Target
	targetID := b.play.TargetID
	b.service.state.viewMu.Unlock()
	if sessionID == "" {
		b.play = programPlay{ID: "play-control-only", Game: "manic", Target: "de25-nano", TargetID: "t1", PackageID: view.Identity.PackageID, Generation: view.Generation}
		sessionID, target, targetID = b.play.ID, b.play.Target, b.play.TargetID
	}

	beforeCalls := f.cpu.calls
	resp, err := postSessionDisplayRequest(b, sessionID, target, targetID, view.Identity.PackageID, view.Generation, `{"visible":true,"focus":"machine"}`)
	if err != nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for control-only SessionDisplay, got status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	if b.service.Status().State != ProgramRunning || f.cpu.calls != beforeCalls {
		t.Fatalf("control-only SessionDisplay rejection should not touch computer or retire service: state=%v calls=%d/%d", b.service.Status().State, f.cpu.calls, beforeCalls)
	}
	if _, bErr := defaultOpenDE25SessionDisplayBackend(ctx, b.service.state, b.service.Status()); bErr == nil || f.cpu.calls != beforeCalls {
		t.Fatalf("expected defaultOpenDE25SessionDisplayBackend error without mailbox I/O: err=%v calls=%d/%d", bErr, f.cpu.calls, beforeCalls)
	}

	src.enumerated = true
	if frame, err := p.Next(ctx); err != nil || len(frame.Commands) != 0 {
		t.Fatalf("initial arming tick: frame=%+v err=%v", frame, err)
	}
	src.keys([8]byte{0, 0, 0x45, 0, 0, 0, 0, 0}, [8]byte{})
	if frame, err := p.Next(ctx); err != nil || len(frame.Commands) != 0 {
		t.Fatalf("F12 on control-only core must not emit CmdHome: frame=%+v err=%v", frame, err)
	}

	// Releasing F2SDRAM (scanoutDMAReady=true) restores SessionDisplayCapable + CmdHome.
	b.service.state.viewMu.Lock()
	b.service.state.scanoutDMAReady = true
	b.service.state.viewMu.Unlock()
	cps = buildCorePackageStatus(b.service, b.service.Status())
	if !protocol.SessionDisplayCapable(cps) {
		t.Fatalf("expected SessionDisplayCapable when scanoutDMAReady=true, got %+v", cps.ActiveInterfaces)
	}
	src.keys([8]byte{0, 0, 0x45, 0, 0, 0, 0, 0}, [8]byte{})
	multiNext(t, p, "F12 with F2SDRAM ready opens overlay", tenfoot.CmdHome)

	// Ctrl+Alt+Escape still returns cleanly to MENU.
	src.keys([8]byte{0x05, 0, 0x29, 0, 0, 0, 0, 0}, [8]byte{})
	multiNext(t, p, "Ctrl+Alt+Escape returns to menu", tenfoot.CmdStop)
}

func TestControllableProgramTargetSetSessionDisplay(t *testing.T) {
	ctx := context.Background()
	_, b, c := backendFixture(t)
	directBackend := &fakeSessionDisplayBackend{openPic: stdimage.Rect(312, 90, 968, 630)}
	b.service.state.viewMu.Lock()
	b.service.state.sessionDisplayBackendOpen = func(context.Context, *programService, ProgramServiceStatus) (sessionDisplayBackend, error) {
		return directBackend, nil
	}
	b.service.state.viewMu.Unlock()

	bootID := "boot-session-display-test"
	idleOwner := b.service.Status().Owner
	target := controllableProgramTarget{
		programTarget: programTarget{service: b.service, owner: idleOwner, bootID: bootID},
		backend:       b,
	}

	binding := protocol.DevelopmentMediaBinding{
		PackageID:  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Generation: 1,
		Target:     "de25-nano",
		TargetID:   "t-sd",
	}

	// Idle session must reject with SessionDisplayIdentityError (CodeBusy -> 409).
	if st, apiErr := target.SetSessionDisplay(ctx, protocol.SessionDisplayFocused, binding); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("idle SetSessionDisplay = (%+v, %+v), want CodeBusy", st, apiErr)
	}

	// Launch into active development session with SessionDisplayCapable interfaces.
	if _, err := c.Launch(ctx, "native-0"); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	v := b.service.Status()
	target.owner = v.Owner
	b.service.state.viewMu.Lock()
	b.service.state.devMode = true
	b.service.state.scanoutDMAReady = true
	b.service.state.view.Identity.ABI = "fes.application"
	b.service.state.view.Identity.Major = 1
	b.service.state.view.Identity.Minor = 0
	b.service.state.activeDesc = corepackage.Descriptor{
		Interfaces: []corepackage.Interface{
			{ID: cg.FesComputerInterfaceVideoSessionDisplayID, Major: 1, Minor: 0},
			{ID: cg.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0},
			{ID: "fes.fabric.video.display-plane", Major: 1, Minor: 0},
			{ID: runtimeadmission.DE25ScanoutInterfaceID, Major: 1, Minor: 3},
		},
	}
	b.service.state.viewMu.Unlock()

	activeBinding := protocol.DevelopmentMediaBinding{
		PackageID:  v.Identity.PackageID,
		Generation: v.Generation,
		Target:     "de25-nano",
		TargetID:   "t-sd",
	}

	// Wrong generation fails identity check cleanly.
	wrongGen := activeBinding
	wrongGen.Generation++
	if _, apiErr := target.SetSessionDisplay(ctx, protocol.SessionDisplayFocused, wrongGen); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("wrong generation = %+v, want CodeBusy", apiErr)
	}

	// Valid binding opens session display and returns Status with InputAgentInstance.
	st, apiErr := target.SetSessionDisplay(ctx, protocol.SessionDisplayFocused, activeBinding)
	if apiErr != nil {
		t.Fatalf("active SetSessionDisplay focused failed: %+v", apiErr)
	}
	if st.State != protocol.StateActive || st.InputAgentInstance != InputAgentInstanceID(bootID) {
		t.Fatalf("unexpected status after SetSessionDisplay: %+v", st)
	}
	if !b.service.SessionDisplayFocused() {
		t.Fatal("expected SessionDisplayFocused() to be true")
	}

	st, apiErr = target.SetSessionDisplay(ctx, protocol.SessionDisplayClosed, activeBinding)
	if apiErr != nil {
		t.Fatalf("active SetSessionDisplay closed failed: %+v", apiErr)
	}
	if b.service.SessionDisplay() != protocol.SessionDisplayClosed || directBackend.closes != 1 {
		t.Fatalf("expected closed display (closes=%d, state=%+v)", directBackend.closes, b.service.SessionDisplay())
	}
}

var _ = slices.Equal[[]tenfoot.Command, tenfoot.Command]
