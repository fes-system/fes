package tenfoot

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// testIcon is a catalog-sized (320x200) RGBA family icon: a filled
// silhouette block on a transparent field, in a colour of its own. The
// official icons are catalog data and live with the catalog spec, not in
// this tree (ADR 0015).
func testIcon(t *testing.T, fill color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 320, 200))
	for y := 40; y < 160; y++ {
		for x := 40; x < 280; x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// recordCatalogIcons stores family icons for the four v1 computers, as the
// catalog manager does after downloading them, and returns the room image
// key each one draws under.
func recordCatalogIcons(t *testing.T, store *coreinfo.Store) map[string]string {
	t.Helper()
	files := map[string]string{"fes.zx81": "zx81.png", "fes.spectrum": "spectrum.png", "fes.atari-st": "atari-st.png", "fes.c64": "c64.png"}
	fills := map[string]color.RGBA{
		"fes.zx81": {0x20, 0x20, 0x20, 0xff}, "fes.spectrum": {0xd0, 0x30, 0x30, 0xff},
		"fes.atari-st": {0xc8, 0xc0, 0xa8, 0xff}, "fes.c64": {0x90, 0x78, 0x58, 0xff},
	}
	keys := map[string]string{}
	for id, name := range files {
		data := testIcon(t, fills[id])
		e, ok, err := store.Get(id)
		if err != nil || !ok {
			t.Fatalf("no catalog entry for %s: %v", id, err)
		}
		sum := sha256.Sum256(data)
		digest := hex.EncodeToString(sum[:])
		e.Core.Icon = &corecatalog.BlobRef{URL: "blobs/" + name, SHA256: digest, Size: int64(len(data))}
		if err := store.Put(e); err != nil {
			t.Fatal(err)
		}
		path, err := store.IconPath(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		keys[id] = "core-icon:" + id + "@" + digest
	}
	return keys
}

func TestHomeRendersFourV1FamilyCatalogIconsAtBothResolutions(t *testing.T) {
	cores := []localcores.Core{
		{PackageID: strings.Repeat("1", 64), CoreID: "fes.zx81", Name: "ZX81", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("2", 64), CoreID: "fes.spectrum", Name: "Spectrum", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("3", 64), CoreID: "fes.atari-st", Name: "Atari ST", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("4", 64), CoreID: "fes.c64", Name: "C64", Needs: "firmware"},
	}
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		host := newRoomHost(t)
		app := newTestApp(NewClient(host.server.URL, host.server.Client()), size.w, size.h, 50)
		iconKeys := recordCatalogIcons(t, app.coreInfo)
		app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
		app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
		app.SetHomeRooms(true)
		app.SetHomeRoom(defaultHomeID)
		app.SetKitLocal(&fakeLocalCores{cores: cores}, &fakePadFeed{})
		app.Start(t.Context())
		t.Cleanup(app.Stop)
		openKitHomeSystems(t, app)
		// Sinclair is the last maker on the wall: walking to it scrolls past
		// Atari and Commodore, so every icon has been drawn once.
		snap := focusSystemsTile(t, app, "ZX Spectrum", func(s Snapshot) bool {
			for _, key := range iconKeys {
				if s.Room.Images[key] == nil {
					return false
				}
			}
			return true
		})
		writeHomeScreenshot(t, snap, "v1-icons")
	}
}
