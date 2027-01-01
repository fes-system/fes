package tenfoot

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// Home, the system view and Game info credit each core to the project it comes
// from, read from the source its catalog entry records. Set
// FES_ROOM_SCREENSHOT_DIR to keep the PNGs.
func TestCoresAreCreditedToTheProjectTheyComeFrom(t *testing.T) {
	port := func(id, family, label, system, upstream string, class corecatalog.CoreClass) corecatalog.CoreV2 {
		return corecatalog.CoreV2{
			CoreID: id, FamilyID: family, Label: label, System: system, CoreClass: class,
			Origin: corecatalog.OriginMiSTerPort, ReleaseScope: "v2",
			Source:       &corecatalog.SourceV2{Repo: "https://github.com/fes-system/fork", UpstreamRepo: "https://github.com/" + upstream},
			MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{"." + system}, RequiresMedia: true},
			Presentation: &corecatalog.PresentationV2{FamilyLabel: label, Media: "Cartridge"},
		}
	}
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		host := newRoomHost(t)
		host.noCovers = true
		host.games = append(newHomeGames(), hostclient.Game{ID: "mixed", Title: "Elite", System: "nes", GameKey: "elite", State: "available", RootOnline: true, Launchable: true})
		dir := t.TempDir()
		app := newTestApp(NewClient(host.server.URL, host.server.Client()), size.w, size.h)
		for _, c := range []corecatalog.CoreV2{
			port("mister.nes", "nes", "NES", "nes", "MiSTer-devel/NES_MiSTer", corecatalog.ClassConsole),
			port("mister.jtcps1", "arcade", "Capcom CPS-1", "arcade", "jotego/jtcores", corecatalog.ClassArcade),
			port("mister.fes-pce", "pce", "PC Engine", "pce", "fes-system/fes-pce", corecatalog.ClassConsole),
			// A port among the FES models of one machine.
			port("mister.zx-spectrum", "spectrum", "ZX Spectrum", "spectrum", "MiSTer-devel/ZX-Spectrum_MiSTer", corecatalog.ClassComputer),
		} {
			if err := app.coreInfo.Put(coreinfo.Entry{SourceID: corecatalog.OfficialSourceID, Core: c}); err != nil {
				t.Fatal(err)
			}
		}
		startCreditedHome(t, app, dir, "mister.nes", "mister.jtcps1", "mister.fes-pce")

		snap := waitFor(t, app, "Elite's systems", func(s Snapshot) bool {
			return roomTextHas(s, "NES MiSTer")
		})
		writeHomeScreenshot(t, snap, "origin-games")
		app.HandleCommand(CmdSelect, time.Now())
		snap = waitFor(t, app, "Game info", func(s Snapshot) bool {
			return s.Room.ID == gameInfoRoomID && roomTextHas(s, "MiSTer") && roomTextHas(s, "FES")
		})
		writeHomeScreenshot(t, snap, "origin-gameinfo")
		app.HandleCommand(CmdBack, time.Now())

		openKitHomeSystems(t, app)
		// The wall opens on Computers; the rail steps to the other classes.
		for i, class := range []struct {
			name string
			want []string
		}{{"computers", []string{"FES"}}, {"consoles", []string{"FES", "MiSTer"}}, {"arcade", []string{"JTCORES"}}} {
			if i > 0 {
				app.HandleCommand(CmdLeft, time.Now())
				for range i { // Handhelds sit between Consoles and Arcade.
					app.HandleCommand(CmdDown, time.Now())
				}
			}
			snap = waitFor(t, app, class.name, func(s Snapshot) bool {
				texts := creditTexts(s)
				return !slices.ContainsFunc(class.want, func(w string) bool { return !slices.Contains(texts, w) })
			})
			writeHomeScreenshot(t, snap, "origin-"+class.name)
		}
		for range 3 {
			app.HandleCommand(CmdUp, time.Now())
		}
		waitFor(t, app, "back on Computers", func(s Snapshot) bool { return roomTextHas(s, "COMMODORE") })
		app.HandleCommand(CmdRight, time.Now())
		// A tile whose models come from two projects says there is more than one.
		snap = focusSystemsTile(t, app, "ZX Spectrum", func(s Snapshot) bool { return roomTextHas(s, "MiSTer+") })
		writeHomeScreenshot(t, snap, "origin-mixed")
		app.HandleCommand(CmdSelect, time.Now())
		snap = waitFor(t, app, "system view", func(s Snapshot) bool {
			texts := creditTexts(s)
			return s.Room.ID == coreRoomID && !s.FirmwareCard.Open && roomTextHas(s, "in your library") &&
				slices.Contains(texts, "MiSTer") && slices.Contains(texts, "FES")
		})
		writeHomeScreenshot(t, snap, "origin-system-view")
	}
}

// startCreditedHome opens Home with ports installed beside the fixture cores.
func startCreditedHome(t *testing.T, app *App, dir string, ports ...string) {
	t.Helper()
	cores := homeComputerCores()
	for i, id := range ports {
		cores = append(cores, localcores.Core{PackageID: strings.Repeat(string("def"[i]), 64), CoreID: id, Name: id, Cartridge: true, Needs: "unsupported"})
	}
	if err := saveTenfootPrefs(dir+"/tenfoot.json", tenfootPrefs{SafeAreaPct: DefaultSafeAreaPct, SetupDone: true, FirmwareInfoSeen: []string{"spectrum"}}); err != nil {
		t.Fatal(err)
	}
	app.SetPrefsPath(dir + "/tenfoot.json")
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRoom(defaultHomeID)
	app.SetKitLocal(&fakeLocalCores{cores: cores}, &fakePadFeed{})
	app.SetTheme(theme.Retro())
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	app.mu.Lock()
	app.openRoomLocked(defaultHomeID)
	app.mu.Unlock()
}

func creditTexts(s Snapshot) []string {
	var out []string
	for _, op := range s.Room.Frame.Ops {
		if op.Text != "" {
			out = append(out, op.Text)
		}
	}
	return out
}
