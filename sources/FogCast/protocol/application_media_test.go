package protocol

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestApplicationMediaComposition(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		blob, stream, optional bool
		profile                string
		major, minor           int64
		want                   int64
		wantMin                int64
	}{
		{name: "video only", major: 1},
		{name: "blob", blob: true, major: 1, want: 16384},
		{name: "stream", blob: true, stream: true, major: 1, want: 32768},
		{name: "Game Boy", profile: "mister-gameboy-v1", blob: true, stream: true, major: 1, want: 65536, wantMin: 32768},
		{name: "PC Engine", profile: "mister-pce-v1", blob: true, stream: true, major: 1, want: 1 << 20, wantMin: 8 << 10},
		{name: "NES", profile: "mister-nes-v1", blob: true, stream: true, major: 1, want: 16 + 40*1024, wantMin: 16 + 24*1024},
		{name: "SNES", profile: "mister-snes-v1", blob: true, stream: true, major: 1, want: 4 << 20, wantMin: 32768},
		{name: "Mega Drive", profile: "mister-megadrive-v1", blob: true, stream: true, major: 1, want: 4 << 20},
		{name: "stream without blob", stream: true, major: 1},
		{name: "optional blob", blob: true, optional: true, major: 1},
		{name: "future major", blob: true, major: 2},
		{name: "future minor", blob: true, major: 1, minor: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := corepackage.Descriptor{Core: corepackage.Core{ID: "example.palette"},
				Target: corepackage.Target{ProgrammingProfile: tc.profile},
				ABI:    corepackage.Contract{ID: "fes.application", Major: tc.major, Minor: tc.minor},
				Interfaces: []corepackage.Interface{{ID: "fes.video.fixed-720p60", Major: 1, Required: true},
					{ID: "fes.gamepad", Major: 1, Required: true}}}
			if tc.blob {
				d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: "fes.media.blob", Major: 1, Required: !tc.optional})
			}
			if tc.stream {
				d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: "fes.media.blob-stream", Major: 1, Required: true})
			}
			caps := DeclaredCoreMediaCapabilities(d)
			if tc.want == 0 {
				if len(caps) != 0 || RequiresCoreMedia(d) {
					t.Fatalf("unsupported composition: %+v", caps)
				}
				return
			}
			transport := "fes-application-mailbox-v1"
			if tc.stream {
				transport = "fes-application-mailbox-stream-v1"
			}
			minimum := max(int64(1), tc.wantMin)
			if len(caps) != 1 || caps[0].MinBytes != minimum || caps[0].MaxBytes != tc.want || caps[0].Transport != transport || !RequiresCoreMedia(d) {
				t.Fatalf("capabilities=%+v required=%v", caps, RequiresCoreMedia(d))
			}
		})
	}
}

// A MiSTer port behind the shell declares the blob and its stream, at any
// shell minor, and takes a file up to the stream's own limit.
func TestMisterShellPortMedia(t *testing.T) {
	d := corepackage.Descriptor{Core: corepackage.Core{ID: "mister.nes"},
		Target: corepackage.Target{Platform: "de25_nano", ProgrammingProfile: "de25-mister-shell-v1"},
		ABI:    corepackage.Contract{ID: "fes.mister-shell", Major: 1, Minor: 2},
		Interfaces: []corepackage.Interface{{ID: "fes.video.fixed-720p60", Major: 1, Required: true},
			{ID: "fes.media.blob", Major: 1, Required: true}, {ID: "fes.media.blob-stream", Major: 1, Required: true}}}
	caps := DeclaredCoreMediaCapabilities(d)
	if len(caps) != 1 || caps[0].MinBytes != 1 || caps[0].MaxBytes != MaxMediaStreamBytes ||
		caps[0].Transport != "fes-mister-shell-file-io-stream-v1" || RequiresCoreMedia(d) {
		t.Fatalf("capabilities=%+v required=%v", caps, RequiresCoreMedia(d))
	}
	d.Interfaces = d.Interfaces[:1]
	if caps := DeclaredCoreMediaCapabilities(d); len(caps) != 0 {
		t.Fatalf("a port without files has media: %+v", caps)
	}
	d.ABI.Major = 2
	d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: "fes.media.blob", Major: 1, Required: true})
	if caps := DeclaredCoreMediaCapabilities(d); len(caps) != 0 {
		t.Fatalf("another shell major has media: %+v", caps)
	}
}

func TestApplicationMediaBindingRequiresActiveInterfaceAndExactGeneration(t *testing.T) {
	binding := DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 7}
	s := Status{State: StateActive, Development: true, CorePackage: &CorePackageStatus{
		PackageID: binding.PackageID, Generation: binding.Generation,
		ABI:              RuntimeContract{ID: "fes.application", Major: 1},
		ActiveInterfaces: []RuntimeInterface{{ID: "fes.media.blob", Major: 1}},
	}}
	if !binding.Matches(s) || !binding.AcceptsSize(s, 16384) || binding.AcceptsSize(s, 16385) {
		t.Fatal("valid application blob binding rejected or oversized blob accepted")
	}
	s.CorePackage.Generation++
	if binding.Matches(s) {
		t.Fatal("stale generation accepted")
	}
	s.CorePackage.Generation--
	s.CorePackage.ActiveInterfaces = nil
	if binding.Matches(s) {
		t.Fatal("video-only application accepted media")
	}
}
