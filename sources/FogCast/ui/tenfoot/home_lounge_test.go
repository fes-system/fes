package tenfoot

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/testwait"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// homeFixtureCores mirrors the factory kit set's names and local blocks.
// They are host fixtures, not an installed-kit observation.
func homeFixtureCores() []localcores.Core {
	id := func(n byte) string { return strings.Repeat(string("0123456789abcdef"[n]), 64) }
	return []localcores.Core{
		{PackageID: id(1), CoreID: "fes.pong", Name: "FES Pong", Needs: "none", Launchable: true, Inputs: []string{"gamepad"}},
		{PackageID: id(2), CoreID: "fes.zx81", Name: "Zx81", Needs: "none", Launchable: true, Inputs: []string{"keyboard", "gamepad"}},
		{PackageID: id(3), CoreID: "fes.spectrum", Name: "FES ZX Spectrum 48K", Needs: "none", Launchable: true, Inputs: []string{"keyboard", "gamepad"}},
		{PackageID: id(4), CoreID: "fes.coleco", Name: "FES ColecoVision", Needs: "parts", Block: "Needs a video part"},
		{PackageID: id(5), CoreID: "fes.sms", Name: "FES Master System", Needs: "media", Block: "Needs a cartridge"},
		{PackageID: id(6), CoreID: "fes.sg1000", Name: "FES SG-1000", Needs: "media", Block: "Needs a cartridge"},
		{PackageID: id(7), CoreID: "fes.ramtest", Name: "FES RAM Tester", Needs: "none", Launchable: true},
		{PackageID: id(8), CoreID: "fes.atari-st", Name: "FES Atari 520ST", Needs: "firmware", Block: "Needs firmware", Inputs: []string{"keyboard", "mouse"}},
	}
}

// startHomeLounge starts the lounge Home. A pairedLease body pairs the
// client before Start and makes the host serve that kit lease, so the
// session poller observes it instead of racing an injected one.
func startHomeLounge(t *testing.T, cores rooms.LocalCores, w, h int, pairedLease ...string) *App {
	t.Helper()
	return startHomeLoungeIn(t, t.TempDir(), cores, w, h, pairedLease...)
}

// startHomeLoungeIn is startHomeLounge with its prefs and room store in dir.
func startHomeLoungeIn(t *testing.T, dir string, cores rooms.LocalCores, w, h int, pairedLease ...string) *App {
	// Home hides held-back cores unless a fixture opts in below.
	return startHomeLoungeInWithAllCores(t, dir, cores, w, h, false, pairedLease...)
}

func startHomeLoungeAllCores(t *testing.T, cores rooms.LocalCores, w, h int, pairedLease ...string) *App {
	t.Helper()
	return startHomeLoungeInAllCores(t, t.TempDir(), cores, w, h, pairedLease...)
}

func startHomeLoungeInAllCores(t *testing.T, dir string, cores rooms.LocalCores, w, h int, pairedLease ...string) *App {
	t.Helper()
	return startHomeLoungeInWithAllCores(t, dir, cores, w, h, true, pairedLease...)
}

func startHomeLoungeInWithAllCores(t *testing.T, dir string, cores rooms.LocalCores, w, h int, allCores bool, pairedLease ...string) *App {
	t.Helper()
	return startHomeLoungeOn(t, newRoomHost(t), dir, cores, w, h, allCores, pairedLease...)
}

// startHomeLoungeOn starts Home against host, so a test can seed its library
// and recents first.
func startHomeLoungeOn(t *testing.T, host *roomHost, dir string, cores rooms.LocalCores, w, h int, allCores bool, pairedLease ...string) *App {
	t.Helper()
	client := NewClient(host.server.URL, host.server.Client())
	if len(pairedLease) > 0 {
		host.pairedLease = true
		host.pairedLeaseBody = pairedLease[0]
		client.paired = true
	}
	app := newTestApp(client, w, h, 50)
	app.SetAllCores(allCores)
	app.SetPrefsPath(filepath.Join(dir, "tenfoot.json"))
	app.SetRooms(rooms.NewIndex(rooms.Examples()), t.TempDir())
	app.SetHomeRooms(true)
	app.SetHomeRoom(defaultHomeID)
	if cores != nil {
		app.SetKitLocal(cores, &fakePadFeed{})
	}
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	return app
}

// homeFamilySettled is the kit Home open and drawn.
func homeFamilySettled(s Snapshot) bool {
	return s.Room.Open && s.Room.ID == defaultHomeID && len(s.Room.Frame.Ops) > 0
}

// openKitHomeSystems waits for the kit Home and switches it to SYSTEMS.
func openKitHomeSystems(t *testing.T, app *App) {
	t.Helper()
	waitFor(t, app, "kit Home", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == defaultHomeID && len(s.Room.Frame.Ops) > 0 })
	waitFor(t, app, "SYSTEMS tab", func(s Snapshot) bool {
		if roomTextHas(s, "Utilities") {
			return true
		}
		app.HandleCommand(CmdFilterNext, time.Now())
		return false
	})
}

// focusSystemsTile walks the current SYSTEMS class, right along each row
// then down, until the tile labelled label is focused and passes ok.
func focusSystemsTile(t *testing.T, app *App, label string, ok func(Snapshot) bool) Snapshot {
	t.Helper()
	settle := func() Snapshot {
		var s Snapshot
		for i := 0; i < 40; i++ {
			app.Tick(time.Now())
			s = app.Snapshot()
			if kitHomeSystemsSettled(s) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		return s
	}
	deadline := time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		s := settle()
		if s.Room.Destination.Label == label {
			if kitHomeSystemsSettled(s) && ok(s) {
				return s
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		before := s.Room.Destination.Label
		app.HandleCommand(CmdRight, time.Now())
		if settle().Room.Destination.Label == before {
			// End of the row: down, then back to the row's first tile (Left
			// past it reaches the class rail; Right returns).
			app.HandleCommand(CmdDown, time.Now())
			for i := 0; i < 8; i++ {
				app.HandleCommand(CmdLeft, time.Now())
				app.Tick(time.Now())
				if app.Snapshot().Room.Destination.Kind != rooms.KindFamily {
					app.HandleCommand(CmdRight, time.Now())
					break
				}
			}
			settle()
		}
	}
	s := app.Snapshot()
	t.Fatalf("SYSTEMS tile %q not reached: destination %+v", label, s.Room.Destination)
	return s
}

// focusSystemsClass moves SYSTEMS focus to the class rail, selects the
// class labelled label, and returns focus to its wall.
func focusSystemsClass(t *testing.T, app *App, label string) {
	t.Helper()
	for i := 0; i < 12 && app.Snapshot().Room.Destination.Kind != rooms.KindUnresolved; i++ {
		app.HandleCommand(CmdLeft, time.Now())
		app.Tick(time.Now())
	}
	// Up to the first class (Up past it would leave for the header), then
	// down to the wanted one.
	at := func() string { return app.Snapshot().Room.Destination.Label }
	for i := 0; i < 6 && at() != label && at() != "Computers"; i++ {
		app.HandleCommand(CmdUp, time.Now())
		app.Tick(time.Now())
	}
	for i := 0; i < 6 && at() != label; i++ {
		app.HandleCommand(CmdDown, time.Now())
		app.Tick(time.Now())
	}
	if d := app.Snapshot().Room.Destination; d.Kind != rooms.KindUnresolved || d.Label != label {
		t.Fatalf("SYSTEMS class %q not reached: %+v", label, d)
	}
	app.HandleCommand(CmdRight, time.Now())
}

// kitHomeSystemsSettled is homeFamilySettled for the GAMES / SYSTEMS Home on
// its SYSTEMS tab.
func kitHomeSystemsSettled(s Snapshot) bool {
	d := s.Room.Destination
	return s.Room.Open && s.Room.ID == defaultHomeID && d.Kind == rooms.KindFamily &&
		d.Availability != rooms.AvailChecking && d.Availability != ""
}

// homeMachineEntry is a model's library row without media; homeTitleEntry
// adds media, so it counts as one of the family's games.
func homeMachineEntry(id, coreID string) hostclient.Game {
	return hostclient.Game{ID: id, Title: id, System: "fpga", CoreID: coreID, State: "available", RootOnline: true, Launchable: true}
}

func homeTitleEntry(id, title, coreID string) hostclient.Game {
	g := homeMachineEntry(id, coreID)
	g.Title = title
	g.MediaID = strings.Repeat("a", 64)
	g.MediaRole = "cassette"
	return g
}

func writeHomeScreenshot(t *testing.T, snap Snapshot, name string) {
	t.Helper()
	dev, err := gfx.NewSoftware(snap.Grid.Width, snap.Grid.Height)
	if err != nil {
		t.Fatal(err)
	}
	presentFrame(dev, snap, map[string]gpuTexture{}, map[string]gpuTexture{}, false)
	output := strings.TrimSpace(os.Getenv("FES_ROOM_SCREENSHOT_DIR"))
	if output == "" {
		return
	}
	if err := os.MkdirAll(output, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(output, fmt.Sprintf("home-%s-%dx%d.png", name, snap.Grid.Width, snap.Grid.Height))
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(file, dev.Snapshot())
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Log(path)
}

func TestHomeWorkbenchReturnsToTheSameFamily(t *testing.T) {
	for _, tc := range []struct {
		label, coreID string
		room          string // the core screen, or the workbench for a family without one yet
	}{
		{"ZX Spectrum", "fes.spectrum", coreRoomID},
		{"PC/XT", "fes.pcxt-dos", coreRoomID},
		{"PC 386", "fes.pc386", systemRoomID},
	} {
		t.Run(tc.coreID, func(t *testing.T) {
			cores := append(homeFixtureCores(), localcores.Core{PackageID: strings.Repeat("9", 64), CoreID: tc.coreID, Name: tc.label, Needs: "none", Launchable: true})
			app := startHomeLounge(t, &fakeLocalCores{cores: cores}, 1280, 720)
			openKitHomeSystems(t, app)
			home := focusSystemsTile(t, app, tc.label, func(Snapshot) bool { return true })
			writeHomeScreenshot(t, home, "family-"+strings.TrimPrefix(tc.coreID, "fes."))
			app.HandleCommand(CmdSelect, time.Now())
			snap := waitFor(t, app, tc.room, func(s Snapshot) bool {
				return s.Room.Open && s.Room.ID == tc.room && (tc.room == coreRoomID || roomTextHas(s, tc.label))
			})
			if snap.Launch.Phase == "launching" {
				t.Fatalf("Open started a launch: %s", snap.Launch.Phase)
			}
			app.HandleCommand(CmdBack, time.Now())
			snap = waitFor(t, app, "home", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == defaultHomeID })
			if snap.Room.Destination.Label != tc.label {
				t.Fatalf("return lost the family: %+v", snap.Room.Destination)
			}
		})
	}
}

func TestHomeColecoTileOpensArcadeLibraryRoom(t *testing.T) {
	app := startHomeLoungeAllCores(t, &fakeLocalCores{cores: []localcores.Core{
		{PackageID: strings.Repeat("c", 64), CoreID: colecoCoreID, Name: "FES ColecoVision", Needs: "parts", Block: "Needs a video part"},
	}}, 1280, 720)
	openKitHomeSystems(t, app)
	snap := focusSystemsTile(t, app, "ColecoVision", func(s Snapshot) bool { return s.Room.Destination.Kind == rooms.KindFamily })
	if d := snap.Room.Destination; d.RoomID != colecoArcadeRoomID || d.Confirm() != rooms.ConfirmEnterRoom {
		t.Fatalf("Coleco family %+v", d)
	}
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "Coleco Arcade room", func(s Snapshot) bool {
		return s.Room.ID == colecoArcadeRoomID && s.Room.Open
	})
}

func roomHit(s Snapshot, id string) rooms.Hit {
	for _, h := range s.Room.Frame.Hits {
		if h.ID == id {
			return h
		}
	}
	return rooms.Hit{}
}

func roomHitCenter(s Snapshot, id string) [2]int {
	h := roomHit(s, id)
	return [2]int{s.Room.OffsetX + int(h.X+h.W/2), s.Room.OffsetY + int(h.Y+h.H/2)}
}
