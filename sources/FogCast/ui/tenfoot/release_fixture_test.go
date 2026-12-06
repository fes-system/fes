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

// labelFixture is each first-party core's catalog label.
var labelFixture = map[string]string{
	"fes.zx81": "Sinclair ZX81", "fes.zx80": "Sinclair ZX80",
	"fes.ts1000": "Timex Sinclair 1000", "fes.ts1500": "Timex Sinclair 1500",
	"fes.c64": "Commodore 64", "fes.c64-early-ntsc": "Commodore 64 (early NTSC)",
	"fes.c64-pal-n": "Drean Commodore 64 (PAL-N)", "fes.c64-ntsc": "Commodore 64 (NTSC)",
	"fes.c64c": "Commodore 64C (PAL)", "fes.c64c-ntsc": "Commodore 64C (NTSC)",
	"fes.spectrum": "ZX Spectrum 48K", "fes.spectrum128": "ZX Spectrum 128K",
	"fes.spectrum-plus3": "ZX Spectrum +3", "fes.pentagon": "Pentagon 128",
	"fes.apple2": "Apple II", "fes.atari-st": "Atari ST",
	"fes.pcxt-dos": "PC/XT", "fes.pc386": "PC 386",
	"fes.coleco": "ColecoVision", "fes.sms": "Sega Master System",
	"fes.sg1000": "Sega SG-1000", "fes.pong": "Pong",
	"fes.ramtest": "RAM Tester", "fes.riscv": "RISC-V",
}

// zx81Fixture is the catalog family data of the machines built from the
// ZX81 shell: detail line (description) and standing.
var zx81Fixture = map[string][2]string{
	"fes.zx81":   {"PAL · 8 KiB BASIC · 1 KiB RAM", "supported"},
	"fes.zx80":   {"PAL · 4 KiB BASIC · 1 KiB RAM", "experimental"},
	"fes.ts1000": {"NTSC · 8 KiB BASIC · 2 KiB RAM", "experimental"},
	"fes.ts1500": {"NTSC · 8 KiB BASIC · 16 KiB RAM", "experimental"},
}

const c64FirmwareFile = "one 36 KiB image: BASIC, KERNAL and character ROMs, then the 1541 drive ROM"

// firmwareFixture is each core's catalog firmware_file: the file a user
// supplies when FES cannot ship the firmware.
var firmwareFixture = map[string]string{
	"fes.zx81":           "an 8 KiB ZX81 BASIC ROM",
	"fes.zx80":           "a 4 KiB ZX80 BASIC ROM",
	"fes.ts1000":         "an 8 KiB ZX81 or TS1000 ROM",
	"fes.ts1500":         "an 8 KiB TS1500 ROM",
	"fes.spectrum":       "a 16 KiB 48K ROM",
	"fes.spectrum128":    "a 32 KiB 128K or +2 ROM (ROM 0, then ROM 1)",
	"fes.spectrum-plus3": "a 64 KiB +2A or +3 ROM (ROMs 0 to 3)",
	"fes.pentagon":       "a 48 KiB image: the 128K ROMs, then TR-DOS",
	"fes.c64":            c64FirmwareFile,
	"fes.c64-pal-n":      c64FirmwareFile,
	"fes.c64-ntsc":       c64FirmwareFile,
	"fes.c64-early-ntsc": c64FirmwareFile,
	"fes.c64c":           c64FirmwareFile,
	"fes.c64c-ntsc":      c64FirmwareFile,
	"fes.atari-st":       "a 192 KiB TOS image",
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

// recordReleaseFixture records the catalog entries (label, release scope and
// ZX81 family data) of the first-party cores in store.
func recordReleaseFixture(store *coreinfo.Store) {
	for id, label := range labelFixture {
		scope := releaseFixture[id]
		if scope == "" {
			scope = corecatalog.ReleaseHeldBack
		}
		core := corecatalog.CoreV2{CoreID: id, Label: label, ReleaseScope: scope}
		core.MediaProfile.FirmwareFile = firmwareFixture[id]
		if zx81, ok := zx81Fixture[id]; ok {
			core.FamilyID, core.Description, core.Standing = zx81FamilyID, zx81[0], corecatalog.CoreStanding(zx81[1])
		}
		if err := store.Put(coreinfo.Entry{SourceID: corecatalog.OfficialSourceID, Core: core}); err != nil {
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
