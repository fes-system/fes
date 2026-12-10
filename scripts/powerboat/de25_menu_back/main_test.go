package main

import "testing"

// The MENU's automatic discovery (nativeKindFromKeys in
// sources/FogCast/ui/tenfoot/linuxfb_device_mapping_linux.go) classifies a
// device as a keyboard only when it advertises KEY_A (30), KEY_Z (44) and
// KEY_ENTER (28).
func TestAdvertisesMenuKeyboardCapabilities(t *testing.T) {
	have := map[uintptr]bool{}
	for _, key := range advertisedKeys {
		have[key] = true
	}
	for _, key := range []uintptr{keyEsc, 28, 30, 44} {
		if !have[key] {
			t.Errorf("device does not advertise key code %d", key)
		}
	}
}
