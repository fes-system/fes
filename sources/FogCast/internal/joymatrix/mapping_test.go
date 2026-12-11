package joymatrix

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/zx81keys"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestDesired(t *testing.T) {
	pressed := []remoteinput.Code{remoteinput.ButtonDPadUp, remoteinput.ButtonDPadRight, remoteinput.ButtonDPadDown, remoteinput.ButtonDPadLeft, remoteinput.ButtonA, remoteinput.ButtonB, remoteinput.ButtonStart, remoteinput.ButtonSelect}
	got := Desired(Joystick, remoteinput.Snapshot{Pressed: pressed})
	want := []remoteinput.Code{zx81keys.KeyShift, zx81keys.Letter('Z'), zx81keys.Letter('X'), zx81keys.Letter('C'), zx81keys.Letter('V')}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for _, key := range want {
		if !got[key] {
			t.Fatalf("missing %d", key)
		}
	}
	if got := Desired(None, remoteinput.Snapshot{Pressed: pressed}); len(got) != 0 {
		t.Fatalf("no layout mapped %v", got)
	}
}

func TestDeclared(t *testing.T) {
	for _, tc := range []struct {
		interfaces []corepackage.Interface
		want       Layout
	}{
		{nil, None},
		{[]corepackage.Interface{{ID: "fes.keyboard", Major: 1, Required: true}}, None},
		{[]corepackage.Interface{{ID: InterfaceID, Major: 1}}, Joystick},
		{[]corepackage.Interface{{ID: InterfaceID, Major: 1, Minor: 3}}, Joystick},
		{[]corepackage.Interface{{ID: InterfaceID, Major: 2}}, None},
	} {
		if got := Declared(tc.interfaces); got != tc.want {
			t.Errorf("%+v: %d, want %d", tc.interfaces, got, tc.want)
		}
	}
}

func TestAxisDeadzone(t *testing.T) {
	for _, value := range []int16{-8000, 0, 8000} {
		if got := Desired(Joystick, remoteinput.Snapshot{Axes: map[remoteinput.Code]int16{remoteinput.AxisLeftX: value}}); len(got) != 0 {
			t.Fatalf("%d: %v", value, got)
		}
	}
	for _, test := range []struct {
		axis  remoteinput.Code
		value int16
		key   remoteinput.Code
	}{
		{remoteinput.AxisLeftX, -8001, zx81keys.Letter('C')},
		{remoteinput.AxisLeftX, 8001, zx81keys.Letter('Z')},
		{remoteinput.AxisLeftY, -8001, zx81keys.KeyShift},
		{remoteinput.AxisLeftY, 8001, zx81keys.Letter('X')},
	} {
		got := Desired(Joystick, remoteinput.Snapshot{Axes: map[remoteinput.Code]int16{test.axis: test.value}})
		if len(got) != 1 || !got[test.key] {
			t.Fatalf("%+v: %v", test, got)
		}
	}
}
