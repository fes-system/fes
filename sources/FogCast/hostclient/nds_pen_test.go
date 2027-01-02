// SPDX-License-Identifier: GPL-3.0-or-later
package hostclient

import (
	"image"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestNDSPenCoordinates(t *testing.T) {
	for y := 0; y < 192; y++ {
		for x := 0; x < 256; x++ {
			e := ndsPen(image.Pt(x, y), true)
			if !remoteinput.ValidNDSTouch(e) || e.Code != 1 || (int(e.Value&65535)-400)*256/480 != x || (int(e.Value>>16)-360)*192/360 != y {
				t.Fatalf("%d,%d: %+v", x, y, e)
			}
		}
	}
}

func TestNDSButtonRoutes(t *testing.T) {
	var got remoteinput.Event
	writes := 0
	in := NDSInput{ctx: t.Context(), write: func(e remoteinput.Event) error {
		got = e
		writes++
		return nil
	}}
	button := remoteinput.Event{Device: remoteinput.DeviceGamepad, Kind: remoteinput.KindButton, Action: remoteinput.ActionPress}
	for _, code := range []remoteinput.Code{
		remoteinput.ButtonDPadUp, remoteinput.ButtonDPadDown, remoteinput.ButtonDPadLeft, remoteinput.ButtonDPadRight,
		remoteinput.ButtonA, remoteinput.ButtonB, remoteinput.ButtonSelect, remoteinput.ButtonStart,
	} {
		button.Code = code
		if err := in.Button(button, false); err != nil || got != button {
			t.Fatalf("pad %v got %+v %v", code, got, err)
		}
	}
	for _, code := range []remoteinput.Code{remoteinput.ButtonX, remoteinput.ButtonY, remoteinput.ButtonL, remoteinput.ButtonR, remoteinput.ButtonL3, remoteinput.ButtonR3} {
		button.Code = code
		if in.Button(button, false) != ErrNDSPenSession {
			t.Fatal("missing HID", code)
		}
	}
	for _, tc := range []struct {
		code  remoteinput.Code
		usage remoteinput.Code
	}{{remoteinput.ButtonX, 22}, {remoteinput.ButtonY, 4}, {remoteinput.ButtonL3, 15}, {remoteinput.ButtonR3, 16}} {
		for _, act := range []remoteinput.Action{remoteinput.ActionPress, remoteinput.ActionRelease} {
			button.Code, button.Action = tc.code, act
			if err := in.Button(button, true); err != nil || got.Device != remoteinput.DeviceKeyboard || got.Kind != remoteinput.KindKey || got.Code != hidkeys.Base+tc.usage || got.Action != act {
				t.Fatal("DS X, Y, lid or microphone", tc, got, err)
			}
		}
	}
	button.Code = remoteinput.ButtonC
	if in.Button(button, true) != ErrNDSPenSession || writes != 16 {
		t.Fatal("unexpected control sent", got, writes)
	}
}
