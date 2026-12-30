package protocol

import (
	"testing"
)

func TestActiveGamepadInterface(t *testing.T) {
	for _, id := range []string{"fes.gamepad", "fes.gamepad.ports", "fes.input.gamepad"} {
		pad := RuntimeInterface{ID: id, Major: 1}
		if !pad.IsGamepad() {
			t.Errorf("missing active %s 1.0", id)
		}
		for _, other := range []RuntimeInterface{{ID: id, Major: 2}, {ID: id, Major: 1, Minor: 1}} {
			if other.IsGamepad() {
				t.Errorf("unexpected gamepad capability for %+v", other)
			}
		}
	}
	for _, id := range []string{"fes.input.keypad", "fes.keyboard", GamepadAnalogInterfaceID} {
		if (RuntimeInterface{ID: id, Major: 1}).IsGamepad() {
			t.Errorf("unrelated interface %s enabled gamepad input", id)
		}
	}
}

func TestControllerPorts(t *testing.T) {
	status := func(abi string, interfaces ...string) *CorePackageStatus {
		core := &CorePackageStatus{ABI: RuntimeContract{ID: abi, Major: 1}}
		for _, id := range interfaces {
			core.ActiveInterfaces = append(core.ActiveInterfaces, RuntimeInterface{ID: id, Major: 1})
		}
		return core
	}
	for _, tc := range []struct {
		name          string
		core          *CorePackageStatus
		ports, keypad bool
	}{
		{"none", nil, false, false},
		{"ports", status("fes.application", "fes.gamepad.ports"), true, false},
		{"keypad ports", status("fes.application", "fes.gamepad.ports", "fes.keypad.ports"), true, true},
		{"single gamepad", status("fes.application", "fes.gamepad"), false, false},
		{"MiSTer shell", status(MisterShellABIID, "fes.gamepad"), true, false},
		{"MiSTer shell without a gamepad", status(MisterShellABIID), false, false},
	} {
		if ports, keypad := ControllerPorts(tc.core); ports != tc.ports || keypad != tc.keypad {
			t.Errorf("%s: ports=%v keypad=%v", tc.name, ports, keypad)
		}
	}
}
