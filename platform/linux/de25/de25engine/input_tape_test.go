// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeComputerInput struct {
	matrix  uint64
	gotKey  bool
	dx, dy  int16
	buttons uint8
	gotMice bool
}

func (f *fakeComputerInput) SetKeyboardMatrix(_ context.Context, matrix uint64) error {
	f.matrix = matrix
	f.gotKey = true
	return nil
}

func (f *fakeComputerInput) SendMouseRelative(_ context.Context, dx, dy int16, buttons uint8) error {
	f.dx, f.dy, f.buttons = dx, dy, buttons
	f.gotMice = true
	return nil
}

type fakeNDSTouch struct {
	x, y uint16
	down bool
	got  bool
}

func (f *fakeNDSTouch) SetTouch(_ context.Context, x, y uint16, down bool) error {
	f.x, f.y, f.down = x, y, down
	f.got = true
	return nil
}

type fakeZX81Tape struct {
	data  []byte
	acked bool
}

func (f *fakeZX81Tape) CaptureZX81Tape(context.Context) ([]byte, error) {
	return f.data, nil
}

func (f *fakeZX81Tape) AcknowledgeZX81Tape(context.Context) error {
	f.acked = true
	return nil
}

func newM9TestEngine(t *testing.T, input ComputerInput, touch NDSTouch, tape ZX81Tape) (*Engine, string, string) {
	t.Helper()
	instanceID := strings.Repeat("a", 32)
	pkgID := strings.Repeat("b", 64)
	eng, err := New(Config{
		FPGA:              &fakeFPGA{},
		RuntimeInstanceID: instanceID,
		SkipBoardCheck:    true,
		ComputerInput:     input,
		NDSTouch:          touch,
		ZX81Tape:          tape,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	eng.mu.Lock()
	eng.state = "running_development"
	eng.generation = 3
	eng.activePackage = &ActivePackage{PackageID: pkgID}
	eng.mu.Unlock()
	return eng, instanceID, pkgID
}

func ptrU64(v uint64) *uint64 { return &v }
func ptrI64(v int64) *int64   { return &v }
func ptrBool(v bool) *bool    { return &v }

func TestM9InputRPCs(t *testing.T) {
	ctx := context.Background()
	ci := &fakeComputerInput{}
	nds := &fakeNDSTouch{}
	eng, inst, pkg := newM9TestEngine(t, ci, nds, nil)

	// set_keyboard validation and happy path.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_keyboard", RuntimeInstance: "bad", PackageID: pkg, Matrix: ptrU64(0)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad instance = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_keyboard", RuntimeInstance: inst, PackageID: pkg, Matrix: ptrU64(zx81KeyboardMatrixMax + 1)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("oversize matrix = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_keyboard", RuntimeInstance: inst, PackageID: pkg, ExpectedGeneration: 0, Matrix: ptrU64(0x1234)}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("zero gen set_keyboard = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_keyboard", RuntimeInstance: inst, PackageID: pkg, ExpectedGeneration: 99, Matrix: ptrU64(0x1234)}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("stale gen = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_keyboard", RuntimeInstance: inst, ExpectedGeneration: 3, Matrix: ptrU64(0xabcdef)}); !resp.OK || !ci.gotKey || ci.matrix != 0xabcdef {
		t.Fatalf("valid set_keyboard = %+v ci=%+v", resp, ci)
	}

	// send_mouse_relative validation and happy path.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "send_mouse_relative", PackageID: pkg, ExpectedGeneration: 0, DX: ptrI64(1), DY: ptrI64(1)}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("zero gen mouse = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "send_mouse_relative", PackageID: pkg, DX: ptrI64(32768), DY: ptrI64(0)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad mouse dx = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "send_mouse_relative", PackageID: pkg, DX: ptrI64(0), DY: ptrI64(0), Buttons: 4}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad mouse buttons = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "send_mouse_relative", PackageID: pkg, ExpectedGeneration: 3, DX: ptrI64(-12), DY: ptrI64(34), Buttons: 3}); !resp.OK || !ci.gotMice || ci.dx != -12 || ci.dy != 34 || ci.buttons != 3 {
		t.Fatalf("valid send_mouse_relative = %+v ci=%+v", resp, ci)
	}

	// set_nds_touch validation and happy path.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_nds_touch", RuntimeInstance: inst, PackageID: pkg, X: ptrI64(1280), Y: ptrI64(0), Down: ptrBool(true)}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad nds x = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_nds_touch", RuntimeInstance: inst, PackageID: pkg, ExpectedGeneration: 0, X: ptrI64(1), Y: ptrI64(1), Down: ptrBool(true)}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("zero gen nds touch = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_nds_touch", RuntimeInstance: inst, PackageID: pkg, ExpectedGeneration: 3, X: ptrI64(640), Y: ptrI64(360), Down: ptrBool(true)}); !resp.OK || !nds.got || nds.x != 640 || nds.y != 360 || !nds.down {
		t.Fatalf("valid set_nds_touch = %+v nds=%+v", resp, nds)
	}

	// Inactive backends return unsupported_interface.
	bare, inst2, pkg2 := newM9TestEngine(t, nil, nil, nil)
	if resp := bare.Handle(ctx, Request{Protocol: 2, Operation: "set_keyboard", RuntimeInstance: inst2, PackageID: pkg2, ExpectedGeneration: 3, Matrix: ptrU64(0)}); resp.OK || resp.Error.Code != "unsupported_interface" {
		t.Fatalf("bare set_keyboard = %+v", resp)
	}
	if resp := bare.Handle(ctx, Request{Protocol: 2, Operation: "send_mouse_relative", PackageID: pkg2, ExpectedGeneration: 3, DX: ptrI64(1), DY: ptrI64(1)}); resp.OK || resp.Error.Code != "unsupported_interface" {
		t.Fatalf("bare mouse = %+v", resp)
	}
	if resp := bare.Handle(ctx, Request{Protocol: 2, Operation: "set_nds_touch", RuntimeInstance: inst2, PackageID: pkg2, ExpectedGeneration: 3, X: ptrI64(1), Y: ptrI64(1), Down: ptrBool(false)}); resp.OK || resp.Error.Code != "unsupported_interface" {
		t.Fatalf("bare nds touch = %+v", resp)
	}
}

func TestM9ZX81TapeRPCs(t *testing.T) {
	ctx := context.Background()
	want := []byte("zx81-program-bytes")
	tape := &fakeZX81Tape{data: want}
	eng, _, pkg := newM9TestEngine(t, nil, nil, tape)

	// Reject bad prefix/filename.
	tmp := t.TempDir()
	badDir := filepath.Join(tmp, "wrong-prefix")
	if err := os.Mkdir(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "capture_zx81_tape", ExpectedPackageID: pkg, ExpectedGeneration: 3, Path: filepath.Join(badDir, "program.p")}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("bad prefix capture = %+v", resp)
	}

	// Reject non-0700 dir.
	looseDir := filepath.Join(tmp, "fogcast-zx81-tape-loose")
	if err := os.Mkdir(looseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(looseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "capture_zx81_tape", ExpectedPackageID: pkg, ExpectedGeneration: 3, Path: filepath.Join(looseDir, "program.p")}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("loose mode capture = %+v", resp)
	}

	// Happy path writes exclusive 0600 file.
	goodDir := filepath.Join(tmp, "fogcast-zx81-tape-ok")
	if err := os.Mkdir(goodDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(goodDir, "program.p")
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "capture_zx81_tape", ExpectedPackageID: pkg, ExpectedGeneration: 0, Path: outPath}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("zero gen capture = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "capture_zx81_tape", ExpectedPackageID: pkg, ExpectedGeneration: 3, Path: outPath}); !resp.OK {
		t.Fatalf("valid capture failed: %+v", resp)
	}
	got, err := os.ReadFile(outPath)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("captured bytes = (%q, %v), want %q", got, err, want)
	}
	// Second capture must fail (O_EXCL).
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "capture_zx81_tape", ExpectedPackageID: pkg, ExpectedGeneration: 3, Path: outPath}); resp.OK || resp.Error.Code != "save_failed" {
		t.Fatalf("duplicate capture = %+v", resp)
	}

	// Acknowledge happy path and zero/stale check.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "acknowledge_zx81_tape", ExpectedPackageID: pkg, ExpectedGeneration: 0}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("zero gen ack = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "acknowledge_zx81_tape", ExpectedPackageID: pkg, ExpectedGeneration: 99}); resp.OK || resp.Error.Code != "stale_revision" {
		t.Fatalf("stale ack = %+v", resp)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "acknowledge_zx81_tape", ExpectedPackageID: pkg, ExpectedGeneration: 3}); !resp.OK || !tape.acked {
		t.Fatalf("valid ack = %+v acked=%v", resp, tape.acked)
	}
}
