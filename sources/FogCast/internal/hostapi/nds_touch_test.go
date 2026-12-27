package hostapi

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

func TestNDSTouchLauncherRequiresMatchingRuntime(t *testing.T) {
	id := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("c", 32),
		PackageID: strings.Repeat("f", 64), Generation: 11}
	p := &protocol.CorePackageStatus{CoreID: protocol.NDSCore, PackageID: id.PackageID, Generation: id.Generation,
		ProgrammingProfile: protocol.NDSProfile, ABI: protocol.RuntimeContract{ID: protocol.ComputerABIID, Major: 1}}
	for _, name := range []string{protocol.NDSLoaderInterface, "fes.memory.hps-ddr", "fes.fabric.de25-hps-window"} {
		p.ActiveInterfaces = append(p.ActiveInterfaces, protocol.RuntimeInterface{ID: name, Major: 1})
	}
	status := protocol.Status{State: protocol.StateActive, Development: true, RuntimeInput: &id, CorePackage: p}
	before := inputBindingForStatus(status)
	if !inputEligibleStatus(status) || before.ndsTouch != id {
		t.Fatal("missing touch binding")
	}
	id.RuntimeInstance = strings.Repeat("b", 32)
	if inputBindingForStatus(status) == before {
		t.Fatal("reused session after restart")
	}
	id.Generation++
	if inputEligibleStatus(status) || ndsTouchBinding(status).Generation != 0 {
		t.Fatal("stale generation")
	}
	e := remoteinput.Event{Device: remoteinput.DeviceNDSTouch, Kind: remoteinput.KindNDSTouch, Action: remoteinput.ActionAbsolute, Code: 1, Value: 719<<16 | 1279}
	if !launcherPlayHIDEvent(e) {
		t.Fatal("HDMI corner refused")
	}
	e.Value++
	if launcherPlayHIDEvent(e) {
		t.Fatal("out-of-range x")
	}
	e.Value = 720 << 16
	if launcherPlayHIDEvent(e) {
		t.Fatal("out-of-range y")
	}
	e.Value = 1
	e.Code = 0
	if launcherPlayHIDEvent(e) {
		t.Fatal("nonzero release")
	}
	e.Value = 0
	if !launcherPlayHIDEvent(e) {
		t.Fatal("neutral release refused")
	}
	e.Player = 1
	if launcherPlayHIDEvent(e) {
		t.Fatal("wrong player")
	}
}
