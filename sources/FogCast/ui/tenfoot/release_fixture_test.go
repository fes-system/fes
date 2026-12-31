package tenfoot

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func testRoomBudget() rooms.Budget {
	return rooms.Budget{Load: 2 * time.Second, Frame: 2 * time.Second, Input: 2 * time.Second}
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

// recordReleaseFixture records the catalog entries of the first-party cores
// (config/catalog-v2/official.toml) in store, as a kit does after installing
// from the catalog.
func recordReleaseFixture(store *coreinfo.Store) {
	for _, core := range coreinfotest.Cores() {
		if err := store.Put(coreinfo.Entry{SourceID: corecatalog.OfficialSourceID, Core: core}); err != nil {
			panic(err)
		}
	}
}

// newTestApp is NewApp with the release plan recorded, so the default view
// lists the v1 and v2 cores.
func newTestApp(client *Client, width, height int) *App {
	app := NewApp(client, width, height)
	app.roomBudget = testRoomBudget()
	// The bottom bar's own requests would come in between those that a test
	// counts or answers one by one. Its test starts them.
	app.background.pollAt = time.Now().Add(time.Hour)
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
	app.roomBudget = testRoomBudget()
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
	app := NewApp(nil, 1280, 720)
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

// firmwareFixture is each first-party core's catalog firmware_file.
var firmwareFixture = func() map[string]string {
	files := map[string]string{}
	for _, core := range coreinfotest.Cores() {
		files[core.CoreID] = core.MediaProfile.FirmwareFile
	}
	return files
}()
