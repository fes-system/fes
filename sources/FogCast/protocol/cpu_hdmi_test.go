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
	shell := testCpuHdmiPackage()
	shell.CoreID = "mister.nes"
	shell.ProgrammingProfile = "de25-mister-shell-v1"
	shell.ABI = RuntimeContract{ID: "fes.mister-shell", Major: 1, Minor: 3}
	shell.ActiveInterfaces[1] = RuntimeInterface{ID: "fes.capture.de25-native", Major: 1, Minor: 0}
	if !CpuHdmiCapable(shell) {
		t.Fatal("expected DE25 fes.mister-shell 1.3 package to be CPU HDMI capable")
	}
	shell.ProgrammingProfile = ""
	if !CpuHdmiCapable(shell) {
		t.Fatal("expected omitted hostclient profile for fes.mister-shell 1.3 to be capable")
	}
	shell.ProgrammingProfile = "de25-mister-shell-v1"
	shell.ABI.Minor = 2
	if CpuHdmiCapable(shell) {
		t.Fatal("expected fes.mister-shell 1.2 without window capture to disable CPU HDMI")
	}
	shell.ABI.Minor = 3
	shell.ProgrammingProfile = "de25-linux-computer-v1"
	if CpuHdmiCapable(shell) {
		t.Fatal("expected mismatched programming profile for fes.mister-shell to disable CPU HDMI")
	}
	shell.ProgrammingProfile = "de25-mister-shell-v1"
	shell.ActiveInterfaces[1].ID = "fes.capture.pc386-native"
	if CpuHdmiCapable(shell) {
		t.Fatal("expected fes.mister-shell to require fes.capture.de25-native, not pc386-native")
	}
	for _, tc := range []struct {
		name    string
		coreID  string
		abi     RuntimeContract
		capture string
		want    bool
	}{
		{"pr computer 1.1 pc386-native", "fes.pc386", RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 1}, "fes.capture.pc386-native", true},
		{"pr computer 1.0 de25-native", "fes.zx81", RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 0}, "fes.capture.de25-native", true},
		{"pr application de25-native", "fes.coleco", RuntimeContract{ID: "fes.application", Major: 1, Minor: 0}, "fes.capture.de25-native", true},
		{"pr simple-computer de25-native", "fes.sms", RuntimeContract{ID: "fes.simple-computer", Major: 1, Minor: 0}, "fes.capture.de25-native", true},
		{"pr simple-game de25-native", "fes.pong", RuntimeContract{ID: "fes.simple-game", Major: 1, Minor: 0}, "fes.capture.de25-native", true},
		{"pr application rejects pc386-native", "fes.coleco", RuntimeContract{ID: "fes.application", Major: 1, Minor: 0}, "fes.capture.pc386-native", false},
		{"pr simple-computer rejects pc386-native", "fes.sms", RuntimeContract{ID: "fes.simple-computer", Major: 1, Minor: 0}, "fes.capture.pc386-native", false},
		{"pr simple-game rejects pc386-native", "fes.pong", RuntimeContract{ID: "fes.simple-game", Major: 1, Minor: 0}, "fes.capture.pc386-native", false},
	} {
		pr := testCpuHdmiPackage()
		pr.CoreID = tc.coreID
		pr.ProgrammingProfile = "de25-hdmi-pr-shell-v1"
		pr.ABI = tc.abi
		pr.ActiveInterfaces[1] = RuntimeInterface{ID: tc.capture, Major: 1, Minor: 0}
		if got := CpuHdmiCapable(pr); got != tc.want {
			t.Fatalf("%s: CpuHdmiCapable = %v, want %v", tc.name, got, tc.want)
		}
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
	dc := &CorePackageStatus{
		CoreID:             "org.dreamcast-alt",
		ProgrammingProfile: DreamcastProfile,
		ABI:                RuntimeContract{ID: "fes.application", Major: 1, Minor: 0},
		ActiveInterfaces: []RuntimeInterface{
			{ID: "fes.video.session-display", Major: 1, Minor: 0},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
			{ID: "fes.capture.de25-native", Major: 1, Minor: 0},
		},
	}
	if !CpuHdmiCapable(dc) {
		t.Fatal("expected arbitrary Dreamcast profile core ID with required interfaces to be CPU HDMI capable")
	}
	dc.CoreID = ""
	if CpuHdmiCapable(dc) {
		t.Fatal("expected empty core ID to be rejected for Dreamcast CPU HDMI")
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
