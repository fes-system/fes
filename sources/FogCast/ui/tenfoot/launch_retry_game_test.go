package tenfoot

import (
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// shiftingRoomScript lists the library's games and keeps its selection at a
// position, as a list that rereads after an upload would: a game added
// before the selected one moves the selection onto it.
const shiftingRoomScript = `
games, at, next_read = {}, 1, 0
function publish()
  local g = games[at]
  if not g then return end
  destination.set({ kind = "game", label = g.title, game_id = g.id, system = g.system,
    matches = { { id = g.id, title = g.title, system = g.system, launchable = true, state = "available" } } })
end
function read()
  library.query({ limit = 10 }, function(list, err)
    if err or not list then return end
    games = list
    publish()
  end)
end
function load() read() end
function update()
  if room.time >= next_read then
    next_read = room.time + 0.1
    read()
  end
end
function draw() gfx.rect(0, 0, 10, 10, "#fff") end
`

// A failed launch's box stays with the game Play started. The room's list
// rereads behind it and its selection lands on another game: the box keeps
// its title and Enter retries the game it was opened for.
func TestLaunchRetryStartsTheGameTheBoxIsFor(t *testing.T) {
	h := newRoomHost(t)
	h.mu.Lock()
	h.games = []hostclient.Game{availableGame("psx-ff7", "Final Fantasy VII", "snes")}
	h.launchStatus = 500
	h.launchBody = `{"error":{"code":"TRANSFER_FAILED","message":"content transfer failed"}}`
	h.mu.Unlock()
	app := newRoomApp(t, h, rooms.NewIndex([]rooms.Pack{testRoomPack(t, "shifting", shiftingRoomScript)}))
	openTestRoom(t, app, "shifting")
	waitFor(t, app, "selection", func(s Snapshot) bool { return s.Room.Destination.GameID == "psx-ff7" })

	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "launch failed", func(s Snapshot) bool { return launchOverlayCopy(s).Failed })

	// A game uploaded before it: the list rereads and the selection's
	// position now holds the new game.
	h.mu.Lock()
	h.games = []hostclient.Game{availableGame("neogeo-mslug", "Metal Slug", "snes"), availableGame("psx-ff7", "Final Fantasy VII", "snes")}
	h.mu.Unlock()
	snap := waitFor(t, app, "selection moved", func(s Snapshot) bool { return s.Room.Destination.GameID == "neogeo-mslug" })
	if title := launchOverlayCopy(snap).Title; title != "Final Fantasy VII" {
		t.Fatalf("box title %q over Final Fantasy VII's failure", title)
	}

	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "retry posted", func(Snapshot) bool { return h.launchCount() >= 2 })
	h.mu.Lock()
	launches := append([]string(nil), h.launches...)
	h.mu.Unlock()
	if len(launches) != 2 || !strings.Contains(launches[1], "psx-ff7") {
		t.Fatalf("retry launched %v, want psx-ff7 again", launches)
	}
}

// A finished attempt leaves the launch idle with its room game still
// recorded. The next Play belongs to the game selected then, so a reread
// that lands the selection on the earlier game does not make retry start
// that one.
func TestLaunchRetryIgnoresAFinishedAttemptsGame(t *testing.T) {
	h := newRoomHost(t)
	h.mu.Lock()
	h.games = []hostclient.Game{availableGame("psx-ff7", "Final Fantasy VII", "snes")}
	h.launchStatus = 500
	h.launchBody = `{"error":{"code":"TRANSFER_FAILED","message":"content transfer failed"}}`
	h.mu.Unlock()
	app := newRoomApp(t, h, rooms.NewIndex([]rooms.Pack{testRoomPack(t, "shifting", shiftingRoomScript)}))
	openTestRoom(t, app, "shifting")
	waitFor(t, app, "selection", func(s Snapshot) bool { return s.Room.Destination.GameID == "psx-ff7" })
	// Metal Slug was played and stopped: the session poll set the launch
	// back to idle.
	app.mu.Lock()
	app.launch = LaunchSnapshot{GameID: "neogeo-mslug", Phase: "idle", roomGame: "neogeo-mslug"}
	app.mu.Unlock()

	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "launch failed", func(s Snapshot) bool { return launchOverlayCopy(s).Failed })
	h.mu.Lock()
	h.games = []hostclient.Game{availableGame("neogeo-mslug", "Metal Slug", "snes"), availableGame("psx-ff7", "Final Fantasy VII", "snes")}
	h.mu.Unlock()
	waitFor(t, app, "selection moved", func(s Snapshot) bool { return s.Room.Destination.GameID == "neogeo-mslug" })

	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "retry posted", func(Snapshot) bool { return h.launchCount() >= 2 })
	h.mu.Lock()
	launches := append([]string(nil), h.launches...)
	h.mu.Unlock()
	if len(launches) != 2 || !strings.Contains(launches[1], "psx-ff7") {
		t.Fatalf("retry launched %v, want psx-ff7 again", launches)
	}
}
