package rooms

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// catalogFamilyIcons gives the four v1 computers distinct 320x200 catalog
// icons, as a kit has them after the catalog manager downloads them.
func catalogFamilyIcons(t *testing.T) (Options, map[string]string) {
	t.Helper()
	ids := []string{"fes.zx81", "fes.spectrum", "fes.atari-st", "fes.c64"}
	data, keys := map[string][]byte{}, map[string]string{}
	for i, id := range ids {
		im := image.NewRGBA(image.Rect(0, 0, 320, 200))
		draw.Draw(im, image.Rect(20*i, 20, 200+20*i, 180), image.NewUniform(color.RGBA{uint8(60 * i), 90, 200, 255}), image.Point{}, draw.Src)
		var buf bytes.Buffer
		if err := png.Encode(&buf, im); err != nil {
			t.Fatal(err)
		}
		data[id] = buf.Bytes()
		sum := sha256.Sum256(buf.Bytes())
		keys[id] = coreIconPrefix + id + "@" + hex.EncodeToString(sum[:])
	}
	presented := func() []corecatalog.CoreV2 {
		cores := coreinfotest.Cores()
		for i := range cores {
			if b, ok := data[cores[i].CoreID]; ok {
				sum := sha256.Sum256(b)
				cores[i].Icon = &corecatalog.BlobRef{URL: "blobs/icon.png", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
			}
		}
		coreinfo.SortPresented(cores)
		return cores
	}
	icon := func(id string) ([]byte, bool) {
		b, ok := data[id]
		return b, ok
	}
	return Options{CorePresentations: presented, CoreIcon: icon}, keys
}

func TestV1ScreensRenderFamilyIconsWithPreservedAspect(t *testing.T) {
	base, iconKeys := catalogFamilyIcons(t)
	wantKeys := []string{iconKeys["fes.zx81"], iconKeys["fes.spectrum"], iconKeys["fes.atari-st"], iconKeys["fes.c64"]}
	withIcons := func(o Options) Options {
		o.CorePresentations, o.CoreIcon = base.CorePresentations, base.CoreIcon
		return o
	}
	checkOps := func(t *testing.T, name string, f Frame, maxOps int, wantKeys ...string) {
		t.Helper()
		seen := map[string]Op{}
		for _, op := range f.Ops {
			if op.Kind != OpImage {
				continue
			}
			if op.W <= 0 || op.H <= 0 || op.X < 0 || op.Y < 0 {
				t.Fatalf("%s invalid image op %+v", name, op)
			}
			ratio := op.W / op.H
			if ratio < 1.55 || ratio > 1.65 {
				t.Fatalf("%s stretched icon %s ratio=%.2f (%gx%g)", name, op.Image, ratio, op.W, op.H)
			}
			seen[op.Image] = op
		}
		for _, k := range wantKeys {
			if _, ok := seen[k]; !ok {
				t.Fatalf("%s missing icon %q (got ops=%v)", name, k, seen)
			}
		}
		if maxOps > 0 && len(f.Ops) > maxOps {
			t.Fatalf("%s drew %d ops (want <= %d)", name, len(f.Ops), maxOps)
		}
	}

	// Welcome draws each machine on the kit with its icon.
	svc := &homeServices{fakeServices: fakeServices{games: []hostclient.Game{
		machineEntry("zx81", "fes.zx81", ""), machineEntry("spectrum", "fes.spectrum", ""),
		machineEntry("atari-st", "fes.atari-st", ""), machineEntry("c64", "fes.c64", ""),
	}}}
	svc.computers = []hostclient.ShelfComputer{
		computerEntry("zx81", "fes.zx81", ""), computerEntry("spectrum", "fes.spectrum", ""),
		computerEntry("atari-st", "fes.atari-st", ""), computerEntry("c64", "fes.c64", ""),
	}
	welcome := newRoom(t, examplePack(t, "example.welcome"), withIcons(Options{Services: svc, ReleaseOnly: true, Released: testReleased, Setup: Setup{Step: 1, Steps: 4}}))
	if err := welcome.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(welcome.Close)
	f := stepUntil(t, welcome, func(f Frame) bool { return countKinds(f)[OpImage] >= len(wantKeys) })
	checkOps(t, "welcome", f, 0, wantKeys...)

	// The Games folders rows draw the icons they show without stretching.
	folders := newRoom(t, examplePack(t, "example.setup-folders"), withIcons(Options{Services: &homeServices{}, ReleaseOnly: true, Released: testReleased}))
	if err := folders.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(folders.Close)
	f = stepUntil(t, folders, func(f Frame) bool {
		return strings.Contains(frameText(f), "WHERE ARE YOUR GAMES?") && countKinds(f)[OpImage] > 0
	})
	checkOps(t, "setup-folders", f, 0)

	for _, tc := range []struct {
		coreID, iconKey string
	}{
		{"fes.zx81", iconKeys["fes.zx81"]},
		{"fes.spectrum", iconKeys["fes.spectrum"]},
		{"fes.atari-st", iconKeys["fes.atari-st"]},
		{"fes.c64", iconKeys["fes.c64"]},
	} {
		core := loadCoreScreen(t, &homeServices{}, "", tc.coreID, withIcons(Options{ReleaseOnly: true, Released: testReleased}))
		cf := stepUntil(t, core, func(f Frame) bool { return countKinds(f)[OpImage] > 0 })
		core.Close()
		found := false
		for _, op := range cf.Ops {
			if op.Kind == OpImage && op.Image == tc.iconKey {
				found = true
			}
		}
		if !found {
			t.Fatalf("core %s did not emit icon %s", tc.coreID, tc.iconKey)
		}
	}
}

func TestHomeNotReadyFamilyStatesHaveActionableCopy(t *testing.T) {
	// Checking state must not emit title-specific CheckingStatus copy.
	rChecking := newRoom(t, familiesProbePack(t), Options{
		Services: &homeServices{}, Local: &fakeLocalCores{listErr: localcores.ErrWarming}, ReleaseOnly: true, Released: testReleased,
	})
	if err := rChecking.Load(); err != nil {
		t.Fatal(err)
	}
	defer rChecking.Close()
	rChecking.Step(time.Now())
	if d := rChecking.Destination(); d.Kind != KindFamily || d.Availability != AvailChecking || strings.Contains(d.Status, "this title") {
		t.Fatalf("checking family copy = %+v", d)
	}

	// Settled blocked, firmware, and kit-error states keep plain human wording.
	svc := &homeServices{fakeServices: fakeServices{
		games: []hostclient.Game{machineEntry("c64", "fes.c64", "")},
	}}
	local := &fakeLocalCores{cores: []localcores.Core{
		{PackageID: coreZXID, CoreID: "fes.zx81", Needs: "parts", Block: "Needs a video part"},
		{PackageID: strings.Repeat("b", 64), CoreID: "fes.spectrum", Needs: "other", Block: "In use"},
		{PackageID: strings.Repeat("c", 64), CoreID: "fes.c64", Needs: "firmware"},
	}}
	r := loadHome(t, Options{Services: svc, Local: local, ReleaseOnly: true, Released: testReleased})
	defer r.Close()
	f := stepUntil(t, r, func(f Frame) bool {
		return strings.Contains(frameText(f), "Display setup incomplete") && r.Destination().Availability != AvailChecking
	})
	text := frameText(f)
	if strings.Contains(text, "Needs a video part") {
		t.Fatalf("tile kept internal label 'Needs a video part':\n%s", text)
	}
	if !strings.Contains(text, "Display setup incomplete") {
		t.Fatalf("tile missing Display setup incomplete:\n%s", text)
	}
	d := r.Destination()
	if d.Status != "Display setup incomplete" || !strings.Contains(d.Action, "Details") {
		t.Fatalf("blocked zx81 copy = %+v", d)
	}

	// Kit error state reports human-readable error.
	rErr := loadHome(t, Options{
		Services: &homeServices{}, Local: &fakeLocalCores{listErr: errors.New("boom")}, ReleaseOnly: true, Released: testReleased,
	})
	defer rErr.Close()
	stepUntil(t, rErr, func(f Frame) bool {
		return strings.Contains(frameText(f), "Can't check this kit") && rErr.Destination().Availability != AvailChecking
	})
	if d := rErr.Destination(); d.Availability != AvailUnavailable || d.Status != "Can't check this kit" || d.Action == "" {
		t.Fatalf("kit error copy = %+v", d)
	}
}
