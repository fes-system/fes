// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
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
	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesPc386Mpu401WindowOffset)+int(cg.FesPc386Mpu401WindowBytes))}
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

	// Shift+F12 asks for the next disk instead.
	src.keys([8]byte{0x02, 0, 0x45, 0, 0, 0, 0, 0}, [8]byte{})
	frame, err = plat.Next(ctx)
	if err != nil {
		t.Fatalf("Next Shift+F12 failed: %v", err)
	}
	if len(frame.Commands) != 1 || frame.Commands[0] != tenfoot.CmdNextDisk {
		t.Fatalf("expected Shift+F12 to emit CmdNextDisk, got %+v", frame.Commands)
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

type orderedWindowIO struct {
	*fakeWindowIO
	t            *testing.T
	cpu          *reloadCPU
	clearedWhile uint32
	clears       int
}

func (o *orderedWindowIO) Read32(off uint32) uint32 {
	if o.cpu.state.ResetMask&2 != 0 {
		o.t.Errorf("HPS window Read32(0x%x) after LWHPS2FPGA closed (ResetMask=%d)", off, o.cpu.state.ResetMask)
	}
	return o.fakeWindowIO.Read32(off)
}

func (o *orderedWindowIO) Write32(off uint32, val uint32) {
	if o.cpu.state.ResetMask&2 != 0 {
		o.t.Errorf("HPS window Write32(0x%x, 0x%x) after LWHPS2FPGA closed (ResetMask=%d)", off, val, o.cpu.state.ResetMask)
	}
	if off == cg.FesDe25HpsWindowCommandOffset && val == cg.FesDe25HpsWindowCommandClear {
		o.clears++
		o.clearedWhile = o.cpu.state.ResetMask
	}
	o.fakeWindowIO.Write32(off, val)
}

func TestHPSWindowReleasedBeforeBridgeClosure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		retire bool
	}{
		{name: "return"},
		{name: "retire", retire: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			r.f.cpu.port = newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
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
			winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesPc386Mpu401WindowOffset)+int(cg.FesPc386Mpu401WindowBytes))}
			winIO := &orderedWindowIO{
				t:   t,
				cpu: r.f.cpu,
				fakeWindowIO: &fakeWindowIO{regs: map[uint32]uint32{
					cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
					cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
					cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
				}},
			}
			if err := svc.SetHPSWindowOpener(func(ctx context.Context, gen uint64, span uint64) (*hpswindow.Window, error) {
				return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
					Base:       0x2000_0000,
					Span:       uint64(len(winMem.buf)),
					Generation: gen,
				})
			}); err != nil {
				t.Fatal(err)
			}

			backend, err := NewProgramBackend(svc, []ProgramEntry{{ID: "pc386-win", Title: "PC/386", Request: req}})
			if err != nil {
				t.Fatal(err)
			}
			launchReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/launch", strings.NewReader(`{"game_id":"pc386-win"}`))
			resp, err := backend.RoundTrip(launchReq)
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("Launch failed: resp=%v err=%v", resp, err)
			}

			if tc.retire {
				if err := svc.Retire(errors.New("simulated failure")); err != nil && !errors.Is(err, ErrProgramRetired) {
					t.Fatalf("unexpected Retire err=%v", err)
				}
			} else {
				stopReq, _ := http.NewRequest(http.MethodPost, "http://native.invalid/api/v1/session/stop", strings.NewReader(`{}`))
				stopResp, stopErr := backend.RoundTrip(stopReq)
				if stopErr != nil || stopResp.StatusCode != 200 {
					t.Fatalf("Stop failed: resp=%v err=%v", stopResp, stopErr)
				}
			}
			if winIO.clears != 1 || winIO.clearedWhile&2 != 0 {
				t.Fatalf("expected single HPS window CommandClear while LWHPS2FPGA open, clears=%d resetMask=%d", winIO.clears, winIO.clearedWhile)
			}
		})
	}
}
