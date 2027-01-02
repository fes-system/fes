package tenfoot

import (
	"image"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

func TestModelSurroundFollowsRunningSession(t *testing.T) {
	for _, tc := range []struct {
		core        string
		model       uint16
		art, family string
	}{
		{"zx81", 0, "zx81", ""}, {"zx81", 1, "zx80", ""},
		{"zx81", 2, "ts1000", ""}, {"zx81", 3, "ts1500", ""}, {"zx81", 4, "", ""},
		{"spectrum", 0, "spectrum", "spectrum"}, {"spectrum", 1, "spectrum", "spectrum"},
		{"spectrum", 2, "spectrum-plus3", "spectrum"}, {"spectrum", 3, "spectrum", "spectrum"},
		{"c64", 0, "c64", "c64"}, {"c64", 3, "c64", "c64"},
		{"c64", 4, "c64c", "c64"}, {"c64", 5, "c64c", "c64"}, {"c64", 6, "c64", "c64"},
		{"other", 2, "", ""},
	} {
		s := programmingSession(tc.core)
		a := &App{session: s, nativeSessionDisplay: true, gpuParked: true, sessionDisplay: protocol.SessionDisplayShown}
		p := s.CorePackage
		core, pkg, gen := p.CoreID, p.PackageID, p.Generation
		a.SetRunningMachineModel(func(id, packageID string, generation uint64) (uint16, bool) {
			return tc.model, id == core && packageID == pkg && generation == gen
		})
		check := func(want string) {
			t.Helper()
			if got := a.surroundSnapshotLocked().Machine; got != want {
				t.Fatalf("%s model %d: surround %q, want %q", core, tc.model, got, want)
			}
		}
		check(tc.art)
		if got := a.guestKeyboardMachineLocked(); got != tc.family {
			t.Fatalf("case %s changed keyboard to %q", tc.art, got)
		}
		p.Generation++
		check(tc.family)
		p.Generation = gen
		p.PackageID = "other"
		check(tc.family)
		p.PackageID = pkg
		a.SetRunningMachineModel(nil)
		check(tc.family)
	}
}

func TestModelSurroundMounts(t *testing.T) {
	for _, tc := range []struct {
		art, format, medium string
		iface               protocol.RuntimeContract
		unit                uint8
		minBytes, maxBytes  int64
	}{
		{"ts1500", "", "zx81-tape", protocol.Zx81TapeInterface(), protocol.Zx81TapeUnit, 1, 16375},
		{"zx80", "", "zx81-tape", protocol.Zx81TapeInterface(), protocol.Zx81TapeUnit, 1, 16375},
		{"c64c", "c64-d64", "d64", protocol.C64DiskInterface(), protocol.C64DiskUnit, 174848, 174848},
		{"spectrum-plus3", "spectrum-dsk", "disk", protocol.SpectrumDiskInterface(), protocol.SpectrumDiskUnit, protocol.SpectrumDiskMinBytes, protocol.SpectrumDiskMaxBytes},
	} {
		s := machineDisplaySession()
		s.CorePackage.ActiveInterfaces[0] = hostclient.SessionCoreInterface{ID: tc.iface.ID, Major: tc.iface.Major, Minor: tc.iface.Minor}
		s.MountedMedia = []hostclient.MountedMedium{{Mounted: true, Format: tc.format, Unit: tc.unit}}
		s.CorePackage.MediaUnits = nil
		if got := mountedArt(s, tc.art); got != tc.medium {
			t.Fatalf("%s mount = %q", tc.art, got)
		}
		s.CorePackage.MediaUnits = []protocol.MediaUnitStatus{{
			Unit: tc.unit, Interface: tc.iface, MinBytes: uint32(tc.minBytes), MaxBytes: uint32(tc.maxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady,
		}}
		if got := mountedArt(s, tc.art); got != tc.medium {
			t.Fatalf("%s live = %q", tc.art, got)
		}
		s.CorePackage.MediaUnits[0].State = protocol.MediaUnitEmpty
		if got := mountedArt(s, tc.art); got != "" {
			t.Fatalf("%s stale mount after eject = %q", tc.art, got)
		}
	}
}

func TestModelSurroundRepaint(t *testing.T) {
	dev, err := gfx.NewSoftware(menudisplay.Width, menudisplay.Height)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	painter := &revisionPainter{Software: dev}
	cache := gfx.NewFrameCache(painter)
	s := Snapshot{Surround: SurroundSnapshot{Active: true, Picture: image.Rect(160, 0, 1120, 720)}}
	for _, tc := range []struct{ art, medium string }{
		{"zx81", "zx81-tape"}, {"zx80", "zx81-tape"}, {"ts1000", "zx81-tape"}, {"ts1500", "zx81-tape"},
		{"spectrum-plus3", "tape+disk"}, {"c64c", "d64"},
	} {
		s.Surround.Machine = tc.art
		for _, medium := range []string{"", "", tc.medium, tc.medium, ""} {
			s.Surround.Medium = medium
			drawSurround(cache, s, nil)
		}
		rev := painter.revisions
		n := len(rev)
		r := rev[n-5:]
		if n > 5 && rev[n-6] == r[0] || r[0] != r[1] || r[1] == r[2] || r[2] != r[3] || r[3] == r[4] {
			t.Fatalf("%s model, idle, insert, idle, eject revisions %v", tc.art, r)
		}
	}
}

func TestModelSurroundNativeCassette(t *testing.T) {
	// FesOS omits format for the ZX81 unit and reports mounts at session
	// level, separate from the live control interfaces.
	s, err := hostclient.DecodeSession(200, []byte(`{
		"state":"active",
		"core_package":{"core_id":"fes.zx81","active_interfaces":[{"id":"fes.media.zx81-tape","major":1,"minor":0}]},
		"media_units":[{"unit":0,"mounted":true,"bytes":123}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, art := range []string{"zx80", "zx81", "ts1000", "ts1500"} {
		if got := mountedArt(s, art); got != "zx81-tape" {
			t.Fatalf("%s native tape = %q", art, got)
		}
	}
	for _, art := range []string{"spectrum-plus3", "c64c"} {
		if got := mountedArt(s, art); got != "" {
			t.Fatalf("%s misidentified an unlabelled mount as %q", art, got)
		}
	}
	s.MountedMedia[0].Unit = 1
	if got := mountedArt(s, "zx81"); got != "" {
		t.Fatalf("wrong unit showed %q", got)
	}
	s.MountedMedia[0].Unit = 0
	s.CorePackage.ActiveInterfaces = nil
	if got := mountedArt(s, "zx81"); got != "" {
		t.Fatalf("missing tape interface showed %q", got)
	}
}
