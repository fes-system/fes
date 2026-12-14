package protocol

import (
	"strings"
	"testing"
)

func TestNativeCaptureRequiresExactActiveInterface(t *testing.T) {
	p := CorePackageStatus{CoreID: "fes.pc386", ProgrammingProfile: "fes-gp-v1", ABI: RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1}}
	if NativeCaptureCapable(nil) || NativeCaptureCapable(&p) {
		t.Fatal("absent active capture interface admitted")
	}
	for _, i := range []RuntimeInterface{{ID: "fes.pc386.machine", Major: 1}, {ID: "fes.capture.pc386-native", Major: 2}, {ID: "fes.capture.pc386-native", Major: 1, Minor: 1}} {
		p.ActiveInterfaces = []RuntimeInterface{i}
		if NativeCaptureCapable(&p) {
			t.Fatalf("unexpected capture interface accepted: %+v", i)
		}
	}
	p.ActiveInterfaces = []RuntimeInterface{{ID: "fes.capture.pc386-native", Major: 1}}
	if !NativeCaptureCapable(&p) {
		t.Fatal("pc386 with active capture 1.0 rejected")
	}
	renamed := p
	renamed.CoreID = "community.dos-pc"
	if !NativeCaptureCapable(&renamed) {
		t.Fatal("capture rejected under another core id")
	}
	d25 := p
	d25.ProgrammingProfile = "de25-linux-computer-v1"
	if !NativeCaptureCapable(&d25) {
		t.Fatal("standard DE25 pc386 with active capture 1.0 rejected")
	}
	d25.ActiveInterfaces = nil
	if NativeCaptureCapable(&d25) {
		t.Fatal("DE25 pc386 without active capture 1.0 accepted")
	}
	for _, change := range []func(*CorePackageStatus){
		func(p *CorePackageStatus) { p.CoreID = "" },
		func(p *CorePackageStatus) { p.ProgrammingProfile = "fes-de25-computer-v1" },
		func(p *CorePackageStatus) { p.ABI.ID = "fes.application" },
		func(p *CorePackageStatus) { p.ABI.Minor = 0 },
	} {
		wrong := p
		change(&wrong)
		if NativeCaptureCapable(&wrong) {
			t.Fatal("accepted capture interface on an ineligible package")
		}
	}
}

func TestNativeCaptureRequestBindsValidDigest(t *testing.T) {
	req := NativeCaptureRequest{Action: "status", CaptureID: strings.Repeat("c", 64), PackageID: strings.Repeat("1", 64), CoreGeneration: 1}
	if !req.Valid() {
		t.Fatal("valid package digest rejected")
	}
	for _, invalid := range []string{"", "fes.pc386", strings.Repeat("Z", 64), strings.Repeat("1", 63)} {
		req.PackageID = invalid
		if req.Valid() {
			t.Fatal("accepted invalid package digest")
		}
	}
}

func TestNativeCaptureSourceClockSelection(t *testing.T) {
	if !ValidCaptureSourceClock("de10") || !ValidCaptureSourceClock("de25-486sx") ||
		!ValidCaptureSourceClock("de25-486dx") || !ValidCaptureSourceClock("de25-pcp5") ||
		ValidCaptureSourceClock("de25-unknown") {
		t.Fatal("unexpected ValidCaptureSourceClock result")
	}
	if got := NativeCaptureSourceClock("fes-gp-v1", "fes.pc386", ""); got != "de10" {
		t.Fatalf("de10 clock = %q", got)
	}
	if got := NativeCaptureSourceClock("de25-linux-computer-v1", "fes.pcp5", "DE25 Pentium-class PC"); got != "de25-pcp5" {
		t.Fatalf("pcp5 clock = %q", got)
	}
	if got := NativeCaptureSourceClock("de25-linux-computer-v1", "fes.pc386", "Standard DE25 pc386: the i486DX"); got != "de25-486dx" {
		t.Fatalf("486dx clock = %q", got)
	}
	if got := NativeCaptureSourceClock("de25-linux-computer-v1", "fes.pc386", "Standard DE25 pc386: fes_i386_cpu as a 486SX"); got != "de25-486sx" {
		t.Fatalf("486sx clock = %q", got)
	}
	if got := NativeCaptureSourceClock("de25-linux-computer-v1", "fes.pc386", "486SX and 486DX"); got != "" {
		t.Fatalf("ambiguous description returned %q", got)
	}
	if got := NativeCaptureSourceClock("de25-linux-computer-v1", "fes.pc386", "generic x86"); got != "" {
		t.Fatalf("unknown description returned %q", got)
	}
}
