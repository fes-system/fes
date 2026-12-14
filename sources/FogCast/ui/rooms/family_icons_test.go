package rooms

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func TestWelcomePreparesOnlyInstalledFamilyIconsBeforeDraw(t *testing.T) {
	pack := examplePack(t, "example.welcome")
	for _, want := range []int{0, 4} {
		opts := Options{}
		if want == 0 {
			opts.CorePresentations = func() []corecatalog.CoreV2 { return nil }
		}
		r := newRoom(t, pack, opts)
		// Give this room cold decoders even when a previous test warmed
		// the process cache. No unused icon should reach texture upload.
		var decoded atomic.Int32
		icons := r.stdlibImages
		r.stdlibImages = make(map[string]*stdlibIcon)
		for key, icon := range icons {
			decode := sync.OnceValue(func() Image {
				im := icon.decode()
				decoded.Add(1)
				return im
			})
			r.stdlibImages[key] = &stdlibIcon{decode: decode}
		}
		if err := r.Load(); err != nil {
			t.Fatal(err)
		}
		if got := int(decoded.Load()); got != want || len(r.Images()) != 0 {
			t.Fatalf("load decoded %d, published %d, want %d and 0", got, len(r.Images()), want)
		}
		f := r.Step(time.Now())
		if got := int(decoded.Load()); r.Err() != nil || got != want || countKinds(f)[OpImage] != want {
			t.Fatalf("first draw decoded %d total, drew %d, want %d: %v", got, countKinds(f)[OpImage], want, r.Err())
		}
	}
}

func TestStdlibFamilyIconsDecodeDistinctAndValidatePaths(t *testing.T) {
	src := `
local zx81 = image.stdlib("icons/zx81.png")
local spec = image.stdlib("icons/spectrum.png")
local st = image.stdlib("icons/atari-st.png")
local c64 = image.stdlib("icons/c64.png")
local miss = image.stdlib("icons/missing.png")
local ok_bad_path = pcall(function() return image.stdlib("../stdlib.lua") end)
function load()
  if ok_bad_path then error("traversal should fail") end
  if not zx81.ready or zx81.err or zx81.w ~= 320 or zx81.h ~= 200 then error("bad zx81") end
  if not spec.ready or spec.err or spec.w ~= 320 or spec.h ~= 200 then error("bad spectrum") end
  if not st.ready or st.err or st.w ~= 320 or st.h ~= 200 then error("bad atari-st") end
  if not c64.ready or c64.err or c64.w ~= 320 or c64.h ~= 200 then error("bad c64") end
  if miss.ready or not miss.err then error("missing should set err") end
end
function draw()
  gfx.clear("#F4F0E8")
  gfx.image(zx81, 0, 0, 160, 100)
  gfx.image(spec, 160, 0, 160, 100)
  gfx.image(st, 0, 100, 160, 100)
  gfx.image(c64, 160, 100, 160, 100)
end
`
	r := newRoom(t, memPack(t, "test.stdlib-icons", src, nil), Options{Width: 640, Height: 400})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	f := stepUntil(t, r, func(f Frame) bool { return countKinds(f)[OpImage] == 4 })
	imgs := r.Images()
	seen := map[string]string{}
	for _, op := range f.Ops {
		if op.Kind != OpImage {
			continue
		}
		rgba := imgs[op.Image]
		if rgba == nil || rgba.Bounds().Dx() != 320 || rgba.Bounds().Dy() != 200 {
			t.Fatalf("image %s = %v", op.Image, rgba)
		}
		var nonZero int
		for i := 3; i < len(rgba.Pix); i += 4 {
			if rgba.Pix[i] != 0 {
				nonZero++
			}
		}
		if nonZero < 1000 {
			t.Fatalf("image %s appears empty (%d opaque pixels)", op.Image, nonZero)
		}
		sum := sha256.Sum256(rgba.Pix)
		digest := hex.EncodeToString(sum[:])
		if prev, dup := seen[digest]; dup {
			t.Fatalf("image %s identical to %s", op.Image, prev)
		}
		seen[digest] = op.Image
	}
}

func TestV1ScreensRenderFamilyIconsWithPreservedAspect(t *testing.T) {
	wantKeys := []string{
		"stdlib:icons/zx81.png",
		"stdlib:icons/spectrum.png",
		"stdlib:icons/atari-st.png",
		"stdlib:icons/c64.png",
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
	welcome := newRoom(t, examplePack(t, "example.welcome"), Options{Services: svc, ReleaseOnly: true, Released: testReleased, Setup: Setup{Step: 1, Steps: 4}})
	if err := welcome.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(welcome.Close)
	f := stepUntil(t, welcome, func(f Frame) bool { return countKinds(f)[OpImage] >= len(wantKeys) })
	checkOps(t, "welcome", f, 0, wantKeys...)

	// The Games folders rows draw the icons they show without stretching.
	folders := newRoom(t, examplePack(t, "example.setup-folders"), Options{Services: &homeServices{}, ReleaseOnly: true, Released: testReleased})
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
		{"fes.zx81", "stdlib:icons/zx81.png"},
		{"fes.spectrum", "stdlib:icons/spectrum.png"},
		{"fes.atari-st", "stdlib:icons/atari-st.png"},
		{"fes.c64", "stdlib:icons/c64.png"},
	} {
		core := loadCoreScreen(t, &homeServices{}, "", tc.coreID, Options{ReleaseOnly: true, Released: testReleased})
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
