package tenfoot

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// recordCatalogIcons stores the official family icons for the four v1
// computers, as the catalog manager does after downloading them, and returns
// the room image key each one draws under.
func recordCatalogIcons(t *testing.T, store *coreinfo.Store) map[string]string {
	t.Helper()
	files := map[string]string{"fes.zx81": "zx81.png", "fes.spectrum": "spectrum.png", "fes.atari-st": "atari-st.png", "fes.c64": "c64.png"}
	keys := map[string]string{}
	for id, name := range files {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "config", "catalog-v2", "icons", name))
		if err != nil {
			t.Fatal(err)
		}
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
