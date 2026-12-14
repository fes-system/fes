package protocol

import (
	"strings"
	"testing"
)

func testCpuHdmiPackage() *CorePackageStatus {
	return &CorePackageStatus{
		CoreID:             "fes.pc386",
		PackageID:          strings.Repeat("a", 64),
		Generation:         3,
		ProgrammingProfile: "de25-linux-computer-v1",
		ABI:                RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 1},
		ActiveInterfaces: []RuntimeInterface{
			{ID: "fes.video.session-display", Major: 1, Minor: 0},
			{ID: "fes.capture.pc386-native", Major: 1, Minor: 0},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		},
	}
}

func TestCpuHdmiCapableRequiresExactDE25CaptureContracts(t *testing.T) {
	p := testCpuHdmiPackage()
	if !CpuHdmiCapable(p) {
		t.Fatal("expected DE25 pc386 capture package to be CPU HDMI capable")
	}
	spec := testCpuHdmiPackage()
	spec.CoreID = "fes.spectrum"
	spec.ABI = RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 0}
	spec.ActiveInterfaces[1] = RuntimeInterface{ID: "fes.capture.de25-native", Major: 1, Minor: 0}
	if !CpuHdmiCapable(spec) {
		t.Fatal("expected DE25 fes.spectrum fes.capture.de25-native package to be CPU HDMI capable")
	}
	p.ProgrammingProfile = ""
	if !CpuHdmiCapable(p) {
		t.Fatal("expected omitted hostclient profile with DE25 scanout 1.3 + capture to be capable")
	}
	p.ProgrammingProfile = "fes-gp-v1"
	if CpuHdmiCapable(p) {
		t.Fatal("DE10 fes-gp-v1 must not be CPU HDMI capable")
	}
	p.ProgrammingProfile = "de25-linux-computer-v1"
	for _, iface := range []string{"fes.video.session-display", "fes.capture.pc386-native", "fes.fabric.de25-scanout"} {
		bad := testCpuHdmiPackage()
		var filtered []RuntimeInterface
		for _, item := range bad.ActiveInterfaces {
			if item.ID != iface {
				filtered = append(filtered, item)
			}
		}
		bad.ActiveInterfaces = filtered
		if CpuHdmiCapable(bad) {
			t.Fatalf("expected missing %s to disable CPU HDMI", iface)
		}
	}
}

func TestCpuHdmiRequestValidation(t *testing.T) {
	cpu := 3
	rt := true
	valid := []CpuHdmiRequest{
		{Action: "status"},
		{Action: "stop"},
		{Action: "start"},
		{Action: "start", Mode: "beam", Scale: "bilinear", CRT: "crt_full", Stripes: 8, CPU: &cpu, Realtime: &rt, PollUS: 100},
	}
	for _, req := range valid {
		if !req.Valid() {
			t.Fatalf("expected valid request: %+v", req)
		}
	}
	badCPU := 64
	invalid := []CpuHdmiRequest{
		{},
		{Action: "bogus"},
		{Action: "stop", Mode: "beam"},
		{Action: "status", Stripes: 4},
		{Action: "start", Mode: "fast"},
		{Action: "start", Scale: "cubic"},
		{Action: "start", CRT: "lcd"},
		{Action: "start", Stripes: 17},
		{Action: "start", CPU: &badCPU},
		{Action: "start", PollUS: 9},
		{Action: "start", PollUS: 5001},
	}
	for _, req := range invalid {
		if req.Valid() {
			t.Fatalf("expected invalid request: %+v", req)
		}
	}
}

func TestMatchesCpuHdmiChecksBindingAndStatus(t *testing.T) {
	pkg := testCpuHdmiPackage()
	b := DevelopmentMediaBinding{PackageID: pkg.PackageID, Generation: pkg.Generation, Target: "de25"}
	status := Status{State: StateActive, Development: true, CorePackage: pkg}
	if !b.MatchesCpuHdmi(status) {
		t.Fatal("expected matching status")
	}
	if (DevelopmentMediaBinding{PackageID: pkg.PackageID, Generation: 9, Target: "de25"}).MatchesCpuHdmi(status) {
		t.Fatal("generation mismatch must fail")
	}
	status.Recovery = "recovering"
	if b.MatchesCpuHdmi(status) {
		t.Fatal("recovering runtime must fail")
	}
}
