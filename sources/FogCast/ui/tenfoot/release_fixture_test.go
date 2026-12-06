package tenfoot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/DeanoC/FogCast/corecatalog"
	"github.com/DeanoC/FogCast/internal/coreinfo"
)

// releaseFixture is the release plan as the official catalog publishes it
// (config/catalog-v2/official.toml). Tests that expect the default view to
// list release cores record these entries, as a kit does after installing
// from the catalog.
var releaseFixture = map[string]corecatalog.ReleaseScope{
	"fes.zx81": corecatalog.ReleaseV1, "fes.zx80": corecatalog.ReleaseV1,
	"fes.ts1000": corecatalog.ReleaseV1, "fes.ts1500": corecatalog.ReleaseV1,
	"fes.spectrum": corecatalog.ReleaseV1, "fes.spectrum128": corecatalog.ReleaseV1,
	"fes.spectrum-plus3": corecatalog.ReleaseV1, "fes.pentagon": corecatalog.ReleaseV1,
	"fes.c64": corecatalog.ReleaseV1, "fes.atari-st": corecatalog.ReleaseV1,
	"fes.pc386": corecatalog.ReleaseV2, "fes.pcxt-dos": corecatalog.ReleaseV2,
}

var releaseFixtureDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tenfoot-release-fixture-*")
	if err != nil {
		panic(err)
	}
	releaseFixtureDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// recordReleaseFixture records the release plan in store.
func recordReleaseFixture(store *coreinfo.Store) {
	for id, scope := range releaseFixture {
		if err := store.Put(coreinfo.Entry{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: id, ReleaseScope: scope}}); err != nil {
			panic(err)
		}
	}
}

// newTestApp is NewApp with the release plan recorded, so the default view
// lists the v1 and v2 cores.
func newTestApp(client *Client, width, height, maxGames int) *App {
	app := NewApp(client, width, height, maxGames)
	dir, err := os.MkdirTemp(releaseFixtureDir, "app-*")
	if err != nil {
		panic(err)
	}
	app.coreInfo = coreinfo.New(filepath.Join(dir, "core-info"))
	recordReleaseFixture(app.coreInfo)
	return app
}

// configuredTestApp is configuredApp with the release plan recorded in the
// app's own store.
func configuredTestApp(opts Options) (*App, error) {
	app, err := configuredApp(opts)
	if err != nil || app == nil {
		return app, err
	}
	if app.coreInfo == nil {
		dir, err := os.MkdirTemp(releaseFixtureDir, "app-*")
		if err != nil {
			return nil, err
		}
		app.coreInfo = coreinfo.New(filepath.Join(dir, "core-info"))
	}
	recordReleaseFixture(app.coreInfo)
	return app, nil
}

func TestStrictReleaseScopeHidesCoresWithoutEntries(t *testing.T) {
	app := NewApp(nil, 1280, 720, 10)
	t.Cleanup(app.Stop)
	if !app.coreReleased("fes.zx81") || !app.coreReleased("fes.sms") {
		t.Fatal("an app with no catalog store (TamaGo) filtered its cores")
	}
	app.coreInfo = coreinfo.New(t.TempDir())
	if app.coreReleased("fes.zx81") {
		t.Fatal("a core with no saved entry was listed by default")
	}
	recordReleaseFixture(app.coreInfo)
	if !app.coreReleased("fes.zx81") || app.coreReleased("fes.sms") {
		t.Fatal("saved entries did not decide release scope")
	}
}
