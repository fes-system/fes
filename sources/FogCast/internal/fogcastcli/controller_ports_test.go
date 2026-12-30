package fogcastcli

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestControllerPortsMatchInspectedPackage(t *testing.T) {
	inspection := corepackage.Inspection{PackageID: strings.Repeat("a", 64), Descriptor: corepackage.Descriptor{ABI: corepackage.Contract{ID: "fes.application", Major: 1}, Interfaces: []corepackage.Interface{{ID: "fes.gamepad.ports", Major: 1, Required: true}}}}
	inspection.Descriptor.Build.ID = strings.Repeat("b", 32)
	status := &protocol.CorePackageStatus{PackageID: inspection.PackageID, Generation: 1, ABI: protocol.RuntimeContract{ID: "fes.application", Major: 1}, BuildID: inspection.Descriptor.Build.ID, ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.gamepad.ports", Major: 1}}, Gamepad: true}
	if !corePackageMatchesInspection(status, inspection) {
		t.Fatal("negotiated ports rejected")
	}
	status.Gamepad = false
	if corePackageMatchesInspection(status, inspection) {
		t.Fatal("missing gamepad projection accepted")
	}
}

func TestCoreV2GamepadMatchesInspectedPackage(t *testing.T) {
	pad := protocol.CoreInputGamepadInterface()
	inspection := corepackage.Inspection{PackageID: strings.Repeat("a", 64)}
	inspection.Descriptor.ABI = corepackage.Contract{ID: protocol.CoreV2ABIID, Major: 2}
	inspection.Descriptor.Build.ID = strings.Repeat("b", 32)
	inspection.Descriptor.Interfaces = []corepackage.Interface{{ID: pad.ID, Major: 1, Required: true}}
	status := &protocol.CorePackageStatus{
		PackageID: inspection.PackageID, BuildID: inspection.Descriptor.Build.ID, Generation: 1,
		ABI:              protocol.RuntimeContract{ID: protocol.CoreV2ABIID, Major: 2},
		ActiveInterfaces: []protocol.RuntimeInterface{protocol.RuntimeInterface(pad)}, Gamepad: true,
	}
	if !corePackageMatchesInspection(status, inspection) {
		t.Fatal("negotiated fes.core gamepad rejected")
	}
	status.Gamepad = false
	if corePackageMatchesInspection(status, inspection) {
		t.Fatal("missing fes.core gamepad flag accepted")
	}
}
