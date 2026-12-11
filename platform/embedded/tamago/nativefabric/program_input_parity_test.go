// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/tamago/computer"
	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/hpswindow"
	"github.com/fes-system/fes/platform/embedded/tamago/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/platform/embedded/tamago/runtimeadmission"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

func TestProgramInputParityKeyboardEventsMouseAndMediaPicker(t *testing.T) {
	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	pc386Spec, ok := runtimeadmission.FindDE25StandardCore("fes.pc386")
	if !ok {
		t.Fatal("missing fes.pc386 spec")
	}
	req, files, _, _ := standardPackageFixture(t, loader, pc386Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	for k, v := range files {
		r.f.files.files[k] = &fstest.MapFile{Data: v}
	}
	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	mockPort := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	r.f.cpu.port = mockPort
	r.f.loader.boot.cpu = r.f.cpu
	svc := r.f.s
	svc.state.loader = loader
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	sharedStore, err := packagestore.New(r.f.files.files, sl)
	if err != nil {
		t.Fatal(err)
	}
	svc.state.store = sharedStore
	winMem := &fakeWindowMem{buf: make([]byte, 64<<10)}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := svc.SetHPSWindowOpener(func(ctx context.Context, gen uint64, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base:       0x2000_0000,
			Span:       uint64(len(winMem.buf)),
			Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(svc, []ProgramEntry{{ID: "pc386-input", Title: "PC/386", Request: req}})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	src := newFakeMultiSource()
	src.enumerated = true
	base := &programInputBase{}
	plat, err := NewProgramMultiInputPlatform(base, backend, src, multiTestConfig())
	if err != nil {
		t.Fatalf("NewProgramMultiInputPlatform failed: %v", err)
	}

	launchReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/launch", strings.NewReader(`{"game_id":"pc386-input"}`))
	resp, err := backend.RoundTrip(launchReq)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("Launch failed: resp=%v err=%v", resp, err)
	}

	// 1. Bind keyboard + send 'A' (HID usage 0x04) + mouse delta -> verify KeyboardEvents path & mouse routing.
	src.keys([8]byte{0, 0, 0x04, 0, 0, 0, 0, 0})
	src.mice(usbhub.MouseUpdate{DX: 5, DY: -3, Buttons: 1})
	if _, err := plat.Next(ctx); err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if !plat.keyboard.state.useEvents || mockPort.kbEvents < 1 {
		t.Fatalf("expected fes.keyboard.events routing (useEvents=%v kbEvents=%d)", plat.keyboard.state.useEvents, mockPort.kbEvents)
	}
	if !plat.nativeMouse || !plat.multiMedia {
		t.Fatalf("expected nativeMouse and multiMedia enabled, got mouse=%v media=%v", plat.nativeMouse, plat.multiMedia)
	}

	// 2. Press F12 -> neutralizes core and emits CmdHome (media picker trigger).
	src.keys([8]byte{0, 0, 0x45, 0, 0, 0, 0, 0}, [8]byte{})
	frame, err := plat.Next(ctx)
	if err != nil {
		t.Fatalf("Next F12 failed: %v", err)
	}
	if len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdHome {
		t.Fatalf("expected F12 to emit CmdHome, got %+v", frame.Commands)
	}

	// 3. Press Ctrl+Alt+M (modifiers 0x05 = LCtrl|LAlt, usage 0x10 = M) -> emits CmdHome.
	src.keys([8]byte{0x05, 0, 0x10, 0, 0, 0, 0, 0}, [8]byte{})
	frame, err = plat.Next(ctx)
	if err != nil {
		t.Fatalf("Next Ctrl+Alt+M failed: %v", err)
	}
	if len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdHome {
		t.Fatalf("expected Ctrl+Alt+M to emit CmdHome, got %+v", frame.Commands)
	}

	// 4. Press 'A' again then clean Disconnect -> releases 'A' via KeyboardEvents.
	src.keys([8]byte{0, 0, 0x04, 0, 0, 0, 0, 0})
	if _, err := plat.Next(ctx); err != nil {
		t.Fatalf("Next before disconnect failed: %v", err)
	}
	before := mockPort.kbEvents
	if err := plat.keyboard.Disconnect(ctx); err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	if mockPort.kbEvents == before {
		t.Fatalf("expected Disconnect to send neutral KeyboardEvents fence")
	}
}
