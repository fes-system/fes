package tenfoot

import (
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestHomeRefusesInternalRoomsAndKeepsInstalledRooms(t *testing.T) {
	const external = "community.favorite"
	app := newTestApp(nil, 1280, 720, 10)
	app.roomsIndex = rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, defaultHomeID, testRoomScript),
		testRoomPack(t, systemRoomID, testRoomScript),
		testRoomPack(t, hardwareRoomID, testRoomScript),
		testRoomPack(t, colecoArcadeRoomID, testRoomScript),
		testRoomPack(t, external, testRoomScript),
	})
	if got := app.publicRoomCountLocked(); got != 2 {
		t.Fatalf("installed room count includes internal templates: %d", got)
	}
	for id, wantReason := range map[string]string{
		systemRoomID:       "internal setup",
		hardwareRoomID:     "internal setup",
		colecoArcadeRoomID: "internal browser",
	} {
		if _, reason, ok := app.resolveHomeRoomLocked(id); ok || reason != wantReason {
			t.Fatalf("internal room %q offered as Home: ok=%v reason=%q", id, ok, reason)
		}
		if pack, ok := app.roomsIndex.Find(id); !ok || !pack.Valid() {
			t.Fatalf("setup route lost its internal template %q", id)
		}
	}
	if _, _, ok := app.resolveHomeRoomLocked(external); !ok {
		t.Fatal("installed external room cannot be the default Home")
	}
}

// A home_room that is unset, missing or internal opens the built-in Home;
// there is no other screen to fall back to.
func TestHomeFallsBackToBuiltInHome(t *testing.T) {
	for _, homeRoom := range []string{"", "community.missing", systemRoomID} {
		t.Run(homeRoom, func(t *testing.T) {
			h := newRoomHost(t)
			index := rooms.NewIndex([]rooms.Pack{
				testRoomPack(t, defaultHomeID, testRoomScript),
				testRoomPack(t, systemRoomID, testRoomScript),
			})
			client := NewClient(h.server.URL, h.server.Client())
			app := newTestApp(client, 1280, 720, 50)
			app.SetPrefsPath(t.TempDir() + "/tenfoot.json")
			app.SetRooms(index, "")
			app.SetHomeRooms(true)
			app.SetHomeRoom(homeRoom)
			app.Start(t.Context())
			t.Cleanup(app.Stop)
			waitFor(t, app, "built-in Home", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == defaultHomeID })
			app.HandleCommand(CmdBack, time.Now())
			if s := app.Snapshot(); !s.Room.Open || s.Room.ID != defaultHomeID {
				t.Fatalf("Back left Home: %+v", s.Room)
			}
		})
	}
}
