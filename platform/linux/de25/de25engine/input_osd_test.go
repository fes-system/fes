// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
)

func TestMultiPortControllerAnalogKeyboardAndOSD(t *testing.T) {
	fpga := newFakeFPGA()
	shell := &fakeShell{}
	var kbMu sync.Mutex
	var kbCalls int
	kbDrained := make(chan struct{}, 1)
	eng, err := New(Config{
		FPGA:           fpga,
		SkipBoardCheck: true,
		ReadFile:       func(string) ([]byte, error) { return []byte("rbf"), nil },
		BuildOverlay:   func() ([]byte, error) { return []byte("dtbo"), nil },
		OpenShell:      func(context.Context) (ShellSession, error) { return shell, nil },
		ServiceKeyboard: func(_ context.Context, k *mistershell.Keyboard, _ uint64, _ time.Time) error {
			kbMu.Lock()
			kbCalls++
			call := kbCalls
			kbMu.Unlock()
			if call >= 2 {
				// Simulate FIFO drain clearing pending state on the background retry.
				k.Reset()
				select {
				case kbDrained <- struct{}{}:
				default:
				}
			}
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
		if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: uint16(port), Buttons: mask}); !resp.OK {
			t.Fatalf("set_controller port %d: %+v", port, resp.Error)
		}
		if shell.portButtons[port] != mask {
			t.Fatalf("port %d buttons=%#x want %#x", port, shell.portButtons[port], mask)
		}
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: 4, Buttons: 1}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("port 4 = %+v want invalid_request", resp)
	}

	// Axes use FogCast's [4]int16 (-32767..32767) wire format; -32768 is rejected.
	badAxes := [4]int16{-32768, 0, 0, 0}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: 1, Axes: &badAxes}); resp.OK || resp.Error.Code != "invalid_request" {
		t.Fatalf("axes -32768 = %+v want invalid_request", resp)
	}
	axes := [4]int16{32767, -16384, 0, -32767}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: 1, Axes: &axes}); !resp.OK {
		t.Fatalf("set_controller axes: %+v", resp.Error)
	}
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_controller", Port: 1, Axes: &axes}); !resp.OK {
		t.Fatalf("set_controller axes dup: %+v", resp.Error)
	}
	wantAnalog := [4]int8{127, -63, 0, -127}
	if shell.analogCalls != 1 || shell.analog[1] != wantAnalog {
		t.Fatalf("analog calls=%d state=%v want %v", shell.analogCalls, shell.analog[1], wantAnalog)
	}

	// set_keyboard_hid uses "rows" and schedules background drain while Pending().
	var rows [9]uint16
	rows[0] = 1 << 4
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "set_keyboard_hid", Rows: rows}); !resp.OK {
		t.Fatalf("set_keyboard_hid: %+v", resp.Error)
	}
	select {
	case <-kbDrained:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for background keyboard FIFO drain")
	}
	kbMu.Lock()
	gotCalls := kbCalls
	kbMu.Unlock()
	if gotCalls < 2 {
		t.Fatalf("expected background drain retry, kbCalls=%d", gotCalls)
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
