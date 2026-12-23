package protocol

import (
	"strings"
	"testing"
)

func TestHdmiPrShellRequestValidation(t *testing.T) {
	disk := &StagedDisk{SHA256: strings.Repeat("a", 64), Size: 1 << 20,
		Geometry: DiskGeometry{Cylinders: 2, Heads: 16, SectorsPerTrack: 63}}
	valid := []HdmiPrShellRequest{
		{Action: "status"},
		{Action: "start"},
		{Action: "start", BundlePath: "/tmp/de25-shell"},
		{Action: "start", PackageID: strings.Repeat("a", 64)},
		{Action: "start", BundlePath: "/tmp/de25-shell", PackageID: strings.Repeat("a", 64)},
		{Action: "switch", Persona: "zx81"},
		{Action: "switch", Persona: "spectrum", FirmwarePath: "/tmp/spectrum-48k.rom"},
		{Action: "switch", Persona: "486sx", RequiresHpsWindow: true},
		{Action: "switch", Persona: "fes.pc386"},
		{Action: "switch", Persona: "pc286", GameID: "dos", ATADisk: disk},
		{Action: "stop_to_idle"},
		{Action: "shutdown"},
	}
	for _, req := range valid {
		if !req.Valid() {
			t.Fatalf("expected valid request: %+v", req)
		}
	}

	invalid := []HdmiPrShellRequest{
		{},
		{Action: "bogus"},
		{Action: "status", Persona: "zx81"},
		{Action: "status", PackageID: strings.Repeat("a", 64)},
		{Action: "status", RequiresHpsWindow: true},
		{Action: "status", FirmwarePath: "/tmp/spec.rom"},
		{Action: "start", BundlePath: "/tmp/x", FirmwarePath: "/tmp/spec.rom"},
		{Action: "switch", Persona: "spectrum", FirmwarePath: "relative/spec.rom"},
		{Action: "switch", Persona: "spectrum", FirmwarePath: "/"},
		{Action: "stop_to_idle", BundlePath: "/tmp/x"},
		{Action: "shutdown", Persona: "idle"},
		{Action: "start", BundlePath: "relative/path"},
		{Action: "start", BundlePath: "/"},
		{Action: "start", BundlePath: "/tmp/\x00bad"},
		{Action: "start", PackageID: "bad-id"},
		{Action: "start", BundlePath: "/tmp/x", RequiresHpsWindow: true},
		{Action: "switch"},
		{Action: "switch", Persona: "bad persona"},
		{Action: "switch", Persona: "zx81", BundlePath: "/tmp/x"},
		{Action: "switch", Persona: "zx81", PackageID: strings.Repeat("a", 64)},
		{Action: "switch", Persona: "pc286", GameID: "dos"},
		{Action: "switch", Persona: "pc286", ATADisk: disk},
		{Action: "start", GameID: "dos", ATADisk: disk},
		{Action: "switch", Persona: strings.Repeat("a", 129)},
	}
	for _, req := range invalid {
		if req.Valid() {
			t.Fatalf("expected invalid request: %+v", req)
		}
	}
}

func TestHdmiPrShellStatusValidation(t *testing.T) {
	if !(HdmiPrShellStatus{Supported: true, Active: true, ScanoutActive: true, ActivePersona: "486sx"}).Valid() {
		t.Fatal("expected active shell status to be valid")
	}
	if (HdmiPrShellStatus{Active: false, Poisoned: false, CoreRunning: true}).Valid() {
		t.Fatal("inactive unpoisoned status cannot have core_running=true")
	}
	if (HdmiPrShellStatus{Active: true, ActivePersona: "bad persona"}).Valid() {
		t.Fatal("invalid persona name must be rejected")
	}
}
