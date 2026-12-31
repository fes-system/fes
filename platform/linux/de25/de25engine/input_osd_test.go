// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
)

func TestMultiPortControllerAnalogKeyboardAndOSD(t *testing.T) {
	fpga := newFakeFPGA()
	shell := &fakeShell{}
	var kbCalls int
	var kbPending bool
	eng, err := New(Config{
		FPGA:           fpga,
		SkipBoardCheck: true,
		ReadFile:       func(string) ([]byte, error) { return []byte("rbf"), nil },
		BuildOverlay:   func() ([]byte, error) { return []byte("dtbo"), nil },
		OpenShell:      func(context.Context) (ShellSession, error) { return shell, nil },
		ServiceKeyboard: func(_ context.Context, k *mistershell.Keyboard, _ uint64, _ time.Time) error {
			kbCalls++
			kbPending = k.Pending()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()
	if resp := eng.LoadDevelopmentRBF(ctx, "/tmp/test.rbf"); !resp.OK {
		t.Fatalf("LoadDevelopmentRBF: %+v", resp.Error)
	}

	// Ports 0..3 succeed; port 4 is rejected.
	for port := uint8(0); port < 4; port++ {
		mask := uint16(1 << port)
		if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: port, Buttons: mask}); !resp.OK {
			t.Fatalf("set_controller port %d: %+v", port, resp.Error)
		}
		if shell.portButtons[port] != mask {
			t.Fatalf("port %d buttons=%#x want %#x", port, shell.portButtons[port], mask)
		}
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: 4, Buttons: 1}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("port 4 = %+v want invalid_request", resp)
	}

	// Analog stick forwards delta and suppresses duplicate writes.
	lx, ly := int8(50), int8(-20)
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: 1, LeftX: &lx, LeftY: &ly}); !resp.OK {
		t.Fatalf("set_controller analog: %+v", resp.Error)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: 1, LeftX: &lx, LeftY: &ly}); !resp.OK {
		t.Fatalf("set_controller analog dup: %+v", resp.Error)
	}
	if shell.analogCalls != 1 || shell.analog[1] != [4]int8{50, -20, 0, 0} {
		t.Fatalf("analog calls=%d state=%v", shell.analogCalls, shell.analog[1])
	}

	// set_keyboard invokes ServiceKeyboard with pending key edges.
	var matrix [9]uint16
	matrix[0] = 1 << 4
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_keyboard", Matrix: matrix}); !resp.OK {
		t.Fatalf("set_keyboard: %+v", resp.Error)
	}
	if kbCalls != 1 || !kbPending {
		t.Fatalf("keyboard kbCalls=%d kbPending=%v", kbCalls, kbPending)
	}

	// set_osd toggles OSD flag.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_osd", Open: true}); !resp.OK || !shell.osdOpen || shell.osdCalls != 1 {
		t.Fatalf("set_osd(true) = %+v open=%v calls=%d", resp, shell.osdOpen, shell.osdCalls)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_osd", Open: false}); !resp.OK || shell.osdOpen || shell.osdCalls != 2 {
		t.Fatalf("set_osd(false) = %+v open=%v calls=%d", resp, shell.osdOpen, shell.osdCalls)
	}

	// Stop clears session; subsequent set_osd fails cleanly.
	if resp := eng.Stop(ctx); !resp.OK {
		t.Fatalf("Stop: %+v", resp.Error)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_osd", Open: true}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("set_osd after stop = %+v", resp)
	}
}
