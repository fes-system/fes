package nativefabric

import (
	"testing"

	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/platform/embedded/fesos/input/controllers"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestMisterPadSticks(t *testing.T) {
	st := usbhub.GamepadPadState{LeftX: 32767, LeftY: 4000, RightX: 0, RightY: -32768}
	if got, want := misterPadSticks(st), ([4]int8{127, 15, 0, -127}); got[0] != want[0] || got[2] != want[2] || got[3] != want[3] || got[1] <= 0 {
		t.Fatalf("sticks %v, want about %v", got, want)
	}
	if got := misterPadSticks(usbhub.GamepadPadState{LeftX: 3000, LeftY: -2000, RightX: -2500, RightY: 1500}); got != ([4]int8{}) {
		t.Fatalf("resting sticks moved: %v", got)
	}
	if got := misterPadSticks(usbhub.GamepadPadState{ID: RemoteGamepadBaseID, LeftX: 3000, LeftY: -2000}); got != ([4]int8{11, -7}) {
		t.Fatalf("a remote pad's small movement: %v", got)
	}
}

func TestStickPadButtonsLeaveLearnedOnesAlone(t *testing.T) {
	learned := &multiPadProfile{hasMapping: true, sources: map[string]remoteinput.Code{"b6": remoteinput.ButtonStart}}
	if got := stickPadButtons(controllers.ButtonL2|controllers.ButtonR2, learned); got != mistershell.PadR2 {
		t.Fatalf("buttons %#x, want R2 alone", got)
	}
}

// Only a core with sticks gets the triggers and stick clicks, and only there
// does the left stick stop pressing the D-pad.
func TestMisterSticksAndTriggersNeedTheInterface(t *testing.T) {
	states := []usbhub.GamepadPadState{{
		ID: 1, Player: 1, LeftX: 32767, LeftY: 0, RawAxes: [6]int16{32767},
		Buttons: controllers.ButtonL2 | controllers.ButtonR2 | controllers.ButtonL3 | controllers.ButtonR3,
	}}
	p := &ProgramMultiInputPlatform{nativeControllers: true, misterShell: true}
	if got := p.effectiveControllerPortsFromStates([usbhub.MaxPlayerPorts]uint8{}, states)[0]; got != mistershell.PadRight {
		t.Fatalf("plain core: %#x, want the D-pad's right alone", got)
	}
	p.misterSticked = true
	want := mistershell.PadL2 | mistershell.PadR2 | mistershell.PadL3 | mistershell.PadR3
	if got := p.effectiveControllerPortsFromStates([usbhub.MaxPlayerPorts]uint8{}, states)[0]; got != want {
		t.Fatalf("core with sticks: %#x, want %#x", got, want)
	}
}
