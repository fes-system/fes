package tenfoot

import (
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

const destRoomScript = `
focus = "ready"
states = {
  checking = { kind = "game", label = "Donkey Kong", query = "Donkey Kong", platform = "arcade", resolving = true },
  missing = { kind = "game", label = "Picross", query = "Picross", platform = "gb", missing = true },
  choice = { kind = "game", label = "Super Mario Bros.", query = "Super Mario Bros.", platform = "nes", matches = {
    { id = "nes-smb-usa", title = "Super Mario Bros.", system = "nes", launchable = true, state = "available" },
    { id = "nes-smb-jp", title = "Super Mario Bros.", system = "nes", launchable = true, state = "available" },
  }},
  unavailable = { kind = "game", label = "Zelda", game_id = "snes-zelda", matches = { { id = "snes-zelda", title = "Zelda", system = "snes", launchable = false, state = "available" } } },
  ready = { kind = "game", label = "Mario", game_id = "snes-mario", system = "snes", matches = { { id = "snes-mario", title = "Mario", system = "snes", launchable = true, state = "available" } }, note = "Keep Yoshi." },
  island = { kind = "room", label = "Sports Island", room_id = "nested" },
}
function publish()
  destination.set(states[focus])
end
function load() publish() end
function on_input(cmd)
  if cmd == "right" then focus = "island" publish() return true end
  if cmd == "left" then focus = "ready" publish() return true end
  if cmd == "up" then focus = "checking" publish() return true end
  if cmd == "down" then focus = "missing" publish() return true end
  if cmd == "sort" then focus = "choice" publish() return true end
  if cmd == "filter_next" then focus = "unavailable" publish() return true end
  return false
end
function draw()
  gfx.rect(0, 0, 10, 10, "#fff")
  gfx.hit("map", 0, 0, room.width, room.height)
end
`

func TestRoomDestinationPanelAndConfirmStates(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "overworld", destRoomScript),
		testRoomPack(t, "nested", "function draw() gfx.rect(0,0,10,10,'#fff') end"),
	})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	snap := waitFor(t, app, "room dest", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady
	})
	if snap.Room.Destination.Action != "Play" || snap.Room.Destination.Status != "Ready to play." {
		t.Fatalf("ready panel %+v", snap.Room.Destination)
	}
	if !strings.Contains(snap.HeaderHint(), "details") {
		t.Fatalf("hint %q", snap.HeaderHint())
	}

	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "ready launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	if h.launchCount() != 1 || !strings.Contains(h.launches[0], "snes-mario") {
		t.Fatalf("launches %v", h.launches)
	}
	app.HandleCommand(CmdStop, now)
	waitFor(t, app, "unpark", func(s Snapshot) bool { return !s.GPUParked })

	app.HandleCommand(CmdUp, now)
	snap = app.Snapshot()
	focusBefore := snap.Room.Destination.Label
	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if snap.Room.Destination.Label != focusBefore {
		t.Fatalf("checking confirm moved selection %q → %q", focusBefore, snap.Room.Destination.Label)
	}
	if snap.Launch.Phase == "ok" && h.launchCount() > 1 {
		t.Fatal("checking confirm launched")
	}
	if !strings.Contains(snap.Status, "Matching") && snap.Room.Destination.Confirm() != rooms.ConfirmWait {
		t.Fatalf("checking confirm silent: status=%q dest=%+v", snap.Status, snap.Room.Destination)
	}

	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	snap = waitFor(t, app, "missing opens library", func(s Snapshot) bool {
		return !s.Room.Open && strings.Contains(s.Query, "Picross")
	})
	if snap.Room.Open {
		t.Fatal("missing confirm must offer a library resolution")
	}

	app.HandleCommand(CmdHome, now)
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "room again", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == "overworld" })

	app.HandleCommand(CmdSortCycle, now)
	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if !snap.Room.Choice.Open || len(snap.Room.Choice.Rows) != 2 {
		t.Fatalf("needs choice overlay %+v", snap.Room.Choice)
	}
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "choice launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	app.HandleCommand(CmdStop, now)
	waitFor(t, app, "unpark2", func(s Snapshot) bool { return !s.GPUParked })

	app.HandleCommand(CmdFilterNext, now)
	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if !snap.Detail.Open {
		t.Fatalf("unavailable confirm must open details, got status=%q", snap.Status)
	}
	if snap.Launch.Phase == "ok" && strings.Contains(strings.Join(h.launches, " "), "zelda") {
		t.Fatal("unavailable launched")
	}
	app.HandleCommand(CmdBack, now)
	if app.Snapshot().Detail.Open || !app.Snapshot().Room.Open {
		t.Fatal("Esc/B must close details and keep the room")
	}

	app.HandleCommand(CmdRight, now)
	app.HandleCommand(CmdSelect, now)
	snap = waitFor(t, app, "nested from dest", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == "nested" })
	app.HandleCommand(CmdBack, now)
	snap = waitFor(t, app, "parent", func(s Snapshot) bool { return s.Room.Open && s.Room.ID == "overworld" })
	if snap.RoomPicker.Open {
		t.Fatal("back from nested must restore the parent room, not the picker")
	}
}

func TestPairedSharedHostDoesNotPromoteKitHostSMSCartridge(t *testing.T) {
	h := newRoomHost(t)
	pack := testRoomPack(t, "paired-sms", `
function load()
  destination.set({ kind = "game", label = "SMS Game", matches = {
    { id = "sms-game", title = "SMS Game", system = "sms", state = "available", launchable = false },
  }})
end
function draw() end
`)
	app := newRoomApp(t, h, rooms.NewIndex([]rooms.Pack{pack}), false, true)
	app.SetKitLocal(&fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms"}}}, &fakePadFeed{})
	if app.kitHost || !app.client.paired {
		t.Fatalf("test requires paired shared-host mode: kitHost=%v paired=%v", app.kitHost, app.client.paired)
	}
	app.mu.Lock()
	_, installed := app.localInstalled["fes.sms"]
	known, hasCores, hasFeed := app.localInstallKnown, app.localCores != nil, app.localFeed != nil
	app.openRoomLocked("paired-sms")
	app.mu.Unlock()
	if !known || !installed || !hasCores || !hasFeed {
		t.Fatalf("test setup missing local SMS inventory or feed: known=%v installed=%v cores=%v feed=%v", known, installed, hasCores, hasFeed)
	}

	snap := waitFor(t, app, "paired SMS room", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == "paired-sms" && s.Room.Destination.Kind == rooms.KindGame
	})
	dest := snap.Room.Destination
	game, ok := dest.Game()
	if !ok || !game.KitHostCartridgeEligible() {
		t.Fatalf("test row is not an eligible browse-only SMS cartridge: game=%+v ok=%v destination=%+v", game, ok, dest)
	}
	if dest.Availability == rooms.AvailReady || dest.KitHostCartridge {
		t.Fatalf("paired shared host promoted kit-local cartridge readiness: %+v", dest)
	}
	if dest.Confirm() == rooms.ConfirmLaunchKitCartridge {
		t.Fatalf("paired shared host offered kit-local cartridge Play: %+v", dest)
	}

	app.HandleCommand(CmdSelect, time.Now())
	snap = app.Snapshot()
	if snap.Launch.Phase == "launching" || snap.Launch.Phase == "ok" || h.launchCount() != 0 {
		t.Fatalf("paired shared-host confirm launched browse-only game: launch=%+v requests=%d", snap.Launch, h.launchCount())
	}
}

func TestRoomBackendChoiceIsNotAFailClosedPrompt(t *testing.T) {
	h := newRoomHost(t)
	script := `
function load()
  destination.set({ kind = "game", label = "Data Storm", query = "Data Storm", matches = {
    { id = "fpga-data-storm", title = "Data Storm", system = "sms", launchable = true, state = "available", execution = "fpga_native" },
    { id = "sms-data-storm", title = "Data Storm", system = "sms", launchable = true, state = "available", execution = "other_backend" },
  }})
end
function draw() gfx.rect(0,0,10,10,'#fff') end
`
	index := rooms.NewIndex([]rooms.Pack{testRoomPack(t, "storm", script)})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	snap := waitFor(t, app, "backend choice", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailNeedsChoice
	})
	if snap.Room.Destination.Choice != rooms.ChoiceBackend || snap.Room.Destination.Status != rooms.BackendChoiceStatus {
		t.Fatalf("backend dest %+v", snap.Room.Destination)
	}
	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if !snap.Room.Choice.Open || len(snap.Room.Choice.Rows) != 2 {
		t.Fatalf("choice overlay %+v", snap.Room.Choice)
	}
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "backend launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	if h.launchCount() != 1 {
		t.Fatalf("launches %v", h.launches)
	}
	app.HandleCommand(CmdStop, now)
	snap = waitFor(t, app, "return", func(s Snapshot) bool { return !s.GPUParked && s.Room.Open && s.Room.ID == "storm" })
	if snap.Room.Destination.Label != "Data Storm" {
		t.Fatalf("stop lost focus %+v", snap.Room.Destination)
	}

	blocked := hostclient.Game{ID: "fpga-data-storm", Title: "Data Storm", System: "sms", State: "available", RootOnline: true, Launchable: true, Execution: "fpga_native"}
	ready := false
	blocked.ReadyHere = &ready
	blocked.ReadyBlock = string(hostclient.LaunchVersionSkew)
	busy := hostclient.Game{ID: "sms-data-storm", Title: "Data Storm", System: "sms", State: "available", RootOnline: true, Launchable: true, Execution: "other_backend"}
	busy.ReadyHere = &ready
	busy.ReadyBlock = string(hostclient.LaunchLeaseHeld)
	app.mu.Lock()
	if app.room != nil {
		app.room.RefreshCachedGames([]hostclient.Game{blocked, busy})
	}
	app.mu.Unlock()
	got := app.Snapshot().Room.Destination
	if got.Availability != rooms.AvailUnavailable || got.Confirm() == rooms.ConfirmChoose {
		t.Fatalf("fail closed stayed a choice %+v", got)
	}
}

func TestBlockedSiblingRefreshShowsUpInTheRoom(t *testing.T) {
	h := newRoomHost(t)
	script := `
function load()
  destination.set({ kind = "game", label = "Data Storm", query = "Data Storm", matches = {
    { id = "fpga-data-storm", title = "Data Storm", system = "sms", launchable = true, state = "available", execution = "fpga_native", ready_here = false, ready_block = "version_skew" },
    { id = "sms-data-storm", title = "Data Storm", system = "sms", launchable = true, state = "available", execution = "other_backend" },
  }})
end
function draw() gfx.rect(0,0,10,10,'#fff') end
`
	index := rooms.NewIndex([]rooms.Pack{testRoomPack(t, "storm", script)})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	snap := waitFor(t, app, "emulator ready", func(s Snapshot) bool {
		d := s.Room.Destination
		return s.Room.Open && d.Availability == rooms.AvailReady && d.GameID == "sms-data-storm"
	})
	dest := snap.Room.Destination
	if dest.Confirm() != rooms.ConfirmLaunch || len(dest.Matches) != 1 || len(dest.Candidates) != 2 || snap.Room.Choice.Open {
		t.Fatalf("blocked sibling published as a choice %+v choice %+v", dest, snap.Room.Choice)
	}
	var blocked hostclient.Game
	for _, g := range dest.Candidates {
		if g.ID == "fpga-data-storm" {
			blocked = g
		}
	}
	if blocked.LaunchEligible() || rooms.LaunchBlockCopy(blocked) != "Can't play here yet." {
		t.Fatalf("unavailable reason %+v", blocked)
	}

	yes := true
	fpga := hostclient.Game{ID: "fpga-data-storm", Title: "Data Storm", System: "sms", State: "available", RootOnline: true, Launchable: true, Execution: "fpga_native", ReadyHere: &yes}
	app.mu.Lock()
	app.room.RefreshCachedGames([]hostclient.Game{fpga})
	app.mu.Unlock()
	snap = app.Snapshot()
	dest = snap.Room.Destination
	if dest.Availability != rooms.AvailNeedsChoice || dest.Confirm() != rooms.ConfirmChoose || dest.Choice != rooms.ChoiceBackend || len(rooms.PlayChoices(dest)) != 2 {
		t.Fatalf("refresh did not offer the sibling %+v", dest)
	}

	app.mu.Lock()
	app.healthHave = true
	app.health.Connection = hostclient.TargetConnection{State: "busy", Owner: "other-shell"}
	app.mu.Unlock()
	snap = app.Snapshot()
	dest = snap.Room.Destination
	if dest.Availability != rooms.AvailUnavailable || dest.Confirm() != rooms.ConfirmExplain || !dest.LeaseHeld {
		t.Fatalf("foreign lease did not block the choices %+v", dest)
	}
	held := false
	for _, g := range dest.Candidates {
		if g.ID == "fpga-data-storm" && !g.LaunchEligible() && rooms.LaunchBlockCopy(g) == rooms.InUseStatus {
			held = true
		}
	}
	if !held || snap.Room.Choice.Open {
		t.Fatalf("leased sibling missing %+v choice %+v", dest.Candidates, snap.Room.Choice)
	}

	app.mu.Lock()
	app.health.Connection = hostclient.TargetConnection{State: "ready"}
	app.mu.Unlock()
	snap = app.Snapshot()
	dest = snap.Room.Destination
	if dest.Availability != rooms.AvailNeedsChoice || dest.Confirm() != rooms.ConfirmChoose {
		t.Fatalf("lease release %+v", dest)
	}
	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if !snap.Room.Choice.Open || len(snap.Room.Choice.Rows) != 2 {
		t.Fatalf("choice overlay %+v", snap.Room.Choice)
	}
	for _, row := range snap.Room.Choice.Rows {
		if !row.LaunchEligible() {
			t.Fatalf("overlay offered an unavailable row %+v", row)
		}
	}
}

func TestRoomDetailsOpensSharedPanelAndKeepsContext(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "overworld", destRoomScript),
		testRoomPack(t, "nested", "function draw() gfx.rect(0,0,10,10,'#fff') end"),
	})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "ready dest", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady
	})

	app.HandleCommand(CmdDetails, now)
	snap := app.Snapshot()
	if !snap.Detail.Open || snap.FocusDetail.Title != "Mario" || !snap.Room.Open {
		t.Fatalf("details %+v room=%v title=%q", snap.Detail, snap.Room.Open, snap.FocusDetail.Title)
	}
	if snap.Room.Destination.Note != "Keep Yoshi." || snap.Room.Destination.CuratorAttribution() == "" {
		t.Fatalf("curator note %+v", snap.Room.Destination)
	}
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "play from details", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	app.HandleCommand(CmdStop, now)
	waitFor(t, app, "unpark", func(s Snapshot) bool { return !s.GPUParked })

	app.HandleCommand(CmdSearch, now)
	if !app.Snapshot().Detail.Open || !app.Snapshot().Room.Open {
		t.Fatal("Y / search in a room must open Details, not leave")
	}
	app.HandleCommand(CmdBack, now)
	if app.Snapshot().Detail.Open || !app.Snapshot().Room.Open {
		t.Fatal("B closes Details and keeps the room")
	}

	app.HandleCommand(CmdSettings, now)
	if !app.Snapshot().Settings.Open || !app.Snapshot().Room.Open {
		t.Fatal("system menu must still open over a room")
	}
	app.HandleCommand(CmdBack, now)
}

func TestRoomDetailsLoadsCoverArtworkOffGrid(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "overworld", destRoomScript),
		testRoomPack(t, "nested", "function draw() gfx.rect(0,0,10,10,'#fff') end"),
	})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "ready dest", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady
	})

	app.HandleCommand(CmdSortCycle, now)
	app.HandleCommand(CmdSelect, now)
	snap := app.Snapshot()
	if !snap.Room.Choice.Open || len(snap.Room.Choice.Rows) == 0 {
		t.Fatalf("choice overlay %+v", snap.Room.Choice)
	}
	offGridID := snap.Room.Choice.Rows[0].ID
	for _, game := range snap.Games {
		if game.ID == offGridID {
			t.Fatalf("%s is already on the browse grid", offGridID)
		}
	}

	app.HandleCommand(CmdDetails, now)
	snap = app.Snapshot()
	if !snap.Detail.Open || snap.FocusDetail.Title == "" || !snap.Room.Open {
		t.Fatalf("details %+v room=%v title=%q", snap.Detail, snap.Room.Open, snap.FocusDetail.Title)
	}
	waitFor(t, app, "off-grid cover", func(s Snapshot) bool {
		return s.Detail.Open && s.Covers[offGridID] != nil
	})
}

func TestRoomAttractStaysOffWhileFocused(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{testRoomPack(t, "overworld", destRoomScript)})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "room", func(s Snapshot) bool { return s.Room.Open })
	app.mu.Lock()
	blocked := app.attractBlockedLocked()
	app.mu.Unlock()
	if !blocked {
		t.Fatal("attract must stay off while a room is the focused surface")
	}
}

const playHistoryRoomScript = `
focus = "played"
states = {
  played = { kind = "game", label = "Mario", game_id = "snes-mario", system = "snes", matches = {
    { id = "snes-mario", title = "Mario", system = "snes", launchable = true, state = "available", play_count = 3, last_played_at = 99 },
  }},
  unplayed = { kind = "game", label = "Yoshi", game_id = "snes-yoshi", system = "snes", matches = {
    { id = "snes-yoshi", title = "Yoshi", system = "snes", launchable = true, state = "available" },
  }},
  resume = { kind = "game", label = "Mario", game_id = "snes-mario", system = "snes", matches = {
    { id = "snes-mario", title = "Mario", system = "snes", launchable = true, state = "available", play_count = 3, last_played_at = 99 },
  }},
}
function publish()
  destination.set(states[focus])
end
function load() publish() end
function on_input(cmd)
  if cmd == "right" then focus = "unplayed" publish() return true end
  if cmd == "left" then focus = "played" publish() return true end
  return false
end
function on_resume()
  -- Same facts as after a launch return: Played stays Played, never Completed.
  focus = "resume"
  publish()
end
function draw() gfx.rect(0, 0, 10, 10, "#fff") end
`

func TestRoomDestinationPlayedIsNotCompleted(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{testRoomPack(t, "history", playHistoryRoomScript)})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	snap := waitFor(t, app, "played dest", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.History.Played
	})
	if snap.Room.Destination.History.Completed || snap.Room.Destination.History.Line() != "Played" {
		t.Fatalf("played dest claimed Completed: %+v", snap.Room.Destination.History)
	}
	if snap.Room.Destination.Status == "Completed" || strings.Contains(snap.Room.Destination.Action, "Completed") {
		t.Fatalf("availability copy used Completed: %+v", snap.Room.Destination)
	}

	app.HandleCommand(CmdDetails, now)
	snap = app.Snapshot()
	if !snap.Detail.Open || !snap.Room.Open {
		t.Fatalf("details %+v room=%v", snap.Detail, snap.Room.Open)
	}
	if snap.Room.Destination.History.Completed || snap.Room.Destination.History.Line() != "Played" {
		t.Fatalf("details claimed Completed: %+v", snap.Room.Destination.History)
	}
	app.HandleCommand(CmdBack, now)
	waitFor(t, app, "details closed", func(s Snapshot) bool { return s.Room.Open && !s.Detail.Open })

	app.HandleCommand(CmdRight, now)
	snap = app.Snapshot()
	if snap.Room.Destination.History.Played || snap.Room.Destination.History.Completed || snap.Room.Destination.History.Line() != "" {
		t.Fatalf("unplayed dest %+v", snap.Room.Destination.History)
	}

	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	app.HandleCommand(CmdStop, now)
	waitFor(t, app, "unpark", func(s Snapshot) bool { return !s.GPUParked })
	app.mu.Lock()
	if app.room != nil {
		app.room.Resume()
	}
	app.mu.Unlock()
	snap = waitFor(t, app, "resume dest", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Label == "Mario"
	})
	if snap.Room.Destination.History.Completed || snap.Room.Destination.History.Line() == "Completed" {
		t.Fatalf("launch return claimed Completed: %+v", snap.Room.Destination.History)
	}
	if !snap.Room.Destination.History.Played || snap.Room.Destination.History.Line() != "Played" {
		t.Fatalf("launch return should stay Played: %+v", snap.Room.Destination.History)
	}
}

func TestRoomDestinationStripPointerOpensDetails(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "overworld", destRoomScript),
		testRoomPack(t, "nested", "function draw() gfx.rect(0,0,10,10,'#fff') end"),
	})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	snap := waitFor(t, app, "ready dest", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady
	})
	pane, ok := roomDestGeom(snap)
	if !ok {
		t.Fatal("compact destination strip missing")
	}
	cx, cy := pane.X+pane.W/2, pane.Y+pane.H/2
	if got := HitTest(snap, cx, cy); got.Kind != PointerRoomDestination {
		t.Fatalf("strip hit %+v", got)
	}

	before := h.launchCount()
	app.PointerClick(cx, cy, now)
	snap = app.Snapshot()
	if !snap.Detail.Open || !snap.Room.Open || snap.FocusDetail.Title != "Mario" {
		t.Fatalf("strip details %+v room=%v title=%q", snap.Detail, snap.Room.Open, snap.FocusDetail.Title)
	}
	if h.launchCount() != before || snap.Launch.Phase == "ok" {
		t.Fatalf("strip click must not Confirm: launches=%v phase=%s", h.launches, snap.Launch.Phase)
	}
	app.HandleCommand(CmdBack, now)
	if app.Snapshot().Detail.Open || !app.Snapshot().Room.Open {
		t.Fatal("Back must close Details and keep the room")
	}

	app.HandleCommand(CmdDetails, now)
	if !app.Snapshot().Detail.Open || !app.Snapshot().Room.Open {
		t.Fatal("keyboard Details must still open the shared panel")
	}
	app.HandleCommand(CmdBack, now)

	app.HandleCommand(CmdRight, now)
	snap = app.Snapshot()
	if snap.Room.Destination.Kind != rooms.KindRoom {
		t.Fatalf("island dest %+v", snap.Room.Destination)
	}
	pane, ok = roomDestGeom(snap)
	if !ok {
		t.Fatal("room dest strip missing")
	}
	app.PointerClick(pane.X+pane.W/2, pane.Y+pane.H/2, now)
	snap = app.Snapshot()
	if snap.Room.ID != "overworld" || snap.RoomPicker.Open {
		t.Fatalf("strip click must not enter a room dest: %+v", snap.Room)
	}

	app.HandleCommand(CmdLeft, now)
	waitFor(t, app, "ready again", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady
	})
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "confirm launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	if h.launchCount() != before+1 {
		t.Fatalf("Confirm must still launch, launches=%v", h.launches)
	}
}

func enterOverworldChoice(t *testing.T, app *App, now time.Time) {
	t.Helper()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "room dest", func(s Snapshot) bool {
		return s.Room.Open && s.Room.ID == "overworld"
	})
	app.HandleCommand(CmdSortCycle, now)
}

func TestRoomEditionPreferencePersistsAndSkipsReask(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "overworld", destRoomScript),
		testRoomPack(t, "nested", "function draw() gfx.rect(0,0,10,10,'#fff') end"),
	})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	enterOverworldChoice(t, app, now)

	snap := app.Snapshot()
	if snap.Room.Destination.Availability != rooms.AvailNeedsChoice || snap.Room.Destination.Confirm() != rooms.ConfirmChoose {
		t.Fatalf("unsaved dest %+v", snap.Room.Destination)
	}
	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	if !snap.Room.Choice.Open || len(snap.Room.Choice.Rows) != 2 {
		t.Fatalf("must force a choice %+v", snap.Room.Choice)
	}
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "choice launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	if !strings.Contains(strings.Join(h.launches, " "), "nes-smb-usa") {
		t.Fatalf("launches %v", h.launches)
	}
	waitForPrefs(t, h, 1)
	app.HandleCommand(CmdStop, now)
	waitFor(t, app, "unpark", func(s Snapshot) bool { return !s.GPUParked })
	app.Stop()

	revisit := newRoomApp(t, h, index, true)
	enterOverworldChoice(t, revisit, now)
	snap = waitFor(t, revisit, "preferred dest", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady && s.Room.Destination.GameID == "nes-smb-usa"
	})
	if snap.Room.Choice.Open || snap.Room.Destination.Confirm() != rooms.ConfirmLaunch || snap.Room.Destination.Action != "Play" {
		t.Fatalf("revisit must skip re-ask %+v choice=%+v", snap.Room.Destination, snap.Room.Choice)
	}

	revisit.HandleCommand(CmdDetails, now)
	snap = revisit.Snapshot()
	if !snap.Detail.Open || snap.Room.Choice.Open || snap.FocusDetail.Title == "" || !snap.Room.Open {
		t.Fatalf("details with preference %+v choice=%+v room=%v title=%q", snap.Detail, snap.Room.Choice, snap.Room.Open, snap.FocusDetail.Title)
	}
	revisit.HandleCommand(CmdBack, now)
	if revisit.Snapshot().Detail.Open || !revisit.Snapshot().Room.Open {
		t.Fatal("Back must close Details and keep the room")
	}
	revisit.HandleCommand(CmdSettings, now)
	if !revisit.Snapshot().Settings.Open || !revisit.Snapshot().Room.Open {
		t.Fatal("system menu must still open over a room")
	}
	revisit.HandleCommand(CmdBack, now)

	before := h.launchCount()
	revisit.HandleCommand(CmdSelect, now)
	waitFor(t, revisit, "preferred launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	if h.launchCount() != before+1 {
		t.Fatalf("confirm launches=%v", h.launches)
	}
	if !strings.Contains(h.launches[len(h.launches)-1], "nes-smb-usa") {
		t.Fatalf("revisit launch %v", h.launches)
	}
}

func TestPlacementSelectionLaunchesWithoutAMachineAsk(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "overworld", destRoomScript),
	})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "ready", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady
	})

	ready := true
	selected := availableGame("snes-mario", "Mario", "snes")
	selected.ReadyHere = &ready
	selected.Placement = hostclient.PlacementSelected
	app.mu.Lock()
	app.room.RefreshCachedGames([]hostclient.Game{selected})
	app.mu.Unlock()
	snap := app.Snapshot()
	if snap.Room.Choice.Open || snap.Room.Destination.Availability != rooms.AvailReady || snap.Room.Destination.Confirm() != rooms.ConfirmLaunch || snap.Room.Destination.Action != "Play" {
		t.Fatalf("selected %+v choice %+v", snap.Room.Destination, snap.Room.Choice)
	}
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "selected launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	if h.launchCount() != 1 || !strings.Contains(h.launches[0], "snes-mario") || app.Snapshot().Room.Choice.Open {
		t.Fatalf("launches %v choice %+v", h.launches, app.Snapshot().Room.Choice)
	}

	app.HandleCommand(CmdStop, now)
	waitFor(t, app, "unpark", func(s Snapshot) bool { return !s.GPUParked })
	blocked := false
	unresolved := selected
	unresolved.ReadyHere = &blocked
	unresolved.Placement = hostclient.PlacementUnresolved
	unresolved.ReadyBlock = string(hostclient.LaunchPlacementUnresolved)
	unresolved.NextAction = "unavailable"
	app.mu.Lock()
	app.launch = LaunchSnapshot{}
	app.room.RefreshCachedGames([]hostclient.Game{unresolved})
	app.mu.Unlock()
	snap = app.Snapshot()
	if snap.Room.Choice.Open || snap.Room.Destination.Confirm() == rooms.ConfirmLaunch || snap.Room.Destination.Confirm() == rooms.ConfirmChoose || snap.Room.Destination.Availability == rooms.AvailReady || snap.Room.Destination.Availability == rooms.AvailNeedsChoice {
		t.Fatalf("unresolved %+v choice %+v", snap.Room.Destination, snap.Room.Choice)
	}
	if snap.Room.Destination.Status == "Can't play here yet." || snap.Room.Destination.Status == rooms.InUseStatus || snap.Room.Destination.Status == "Several editions match. Choose one." {
		t.Fatalf("unresolved copy %q", snap.Room.Destination.Status)
	}
	before := h.launchCount()
	app.HandleCommand(CmdSelect, now)
	if h.launchCount() != before || app.Snapshot().Launch.Phase == "ok" || app.Snapshot().Launch.Phase == "launching" || app.Snapshot().Room.Choice.Open {
		t.Fatalf("unresolved confirm launched %+v count=%d choice %+v", app.Snapshot().Launch, h.launchCount(), app.Snapshot().Room.Choice)
	}

	closed := unresolved
	closed.Placement = hostclient.PlacementFailClosed
	closed.ReadyBlock = string(hostclient.LaunchPlacementFailClosed)
	app.mu.Lock()
	app.room.RefreshCachedGames([]hostclient.Game{closed})
	app.mu.Unlock()
	snap = app.Snapshot()
	if snap.Room.Destination.Confirm() == rooms.ConfirmLaunch || snap.Room.Destination.Confirm() == rooms.ConfirmChoose || snap.Room.Destination.Matches[0].LaunchBlock() != hostclient.LaunchPlacementFailClosed {
		t.Fatalf("fail closed %+v", snap.Room.Destination)
	}
	app.HandleCommand(CmdSelect, now)
	if h.launchCount() != before || app.Snapshot().Launch.Phase == "launching" || app.Snapshot().Room.Choice.Open {
		t.Fatalf("fail closed confirm launched %+v count=%d", app.Snapshot().Launch, h.launchCount())
	}
}

func TestForeignLeaseShowsInUseAndDoesNotLaunch(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{
		testRoomPack(t, "overworld", destRoomScript),
	})
	app := newRoomApp(t, h, index, true)
	now := time.Now()
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.HandleCommand(CmdDown, now)
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "ready", func(s Snapshot) bool {
		return s.Room.Open && s.Room.Destination.Availability == rooms.AvailReady
	})

	app.mu.Lock()
	app.healthHave = true
	app.health.Connection = hostclient.TargetConnection{State: "busy", Owner: "other-shell", Message: "The kit is held by another session."}
	app.mu.Unlock()
	snap := app.Snapshot()
	if snap.Room.Destination.Availability != rooms.AvailUnavailable || snap.Room.Destination.Confirm() != rooms.ConfirmExplain {
		t.Fatalf("foreign destination %+v confirm=%v", snap.Room.Destination, snap.Room.Destination.Confirm())
	}
	if snap.Room.Destination.Status != rooms.InUseStatus || snap.Room.Destination.Action != rooms.InUseDetail {
		t.Fatalf("in-use copy %+v", snap.Room.Destination)
	}
	app.HandleCommand(CmdSelect, now)
	if h.launchCount() != 0 || app.Snapshot().Launch.Phase == "ok" || app.Snapshot().Launch.Phase == "launching" {
		t.Fatalf("foreign confirm launched %+v count=%d", app.Snapshot().Launch, h.launchCount())
	}

	app.mu.Lock()
	app.games = []hostclient.Game{availableGame("snes-mario", "Mario", "snes")}
	app.startLaunchGameLocked(app.games[0])
	phase := app.launch.Phase
	app.mu.Unlock()
	if phase == "launching" || phase == "ok" || h.launchCount() != 0 {
		t.Fatalf("library play stole the kit phase=%s launches=%d", phase, h.launchCount())
	}

	app.mu.Lock()
	app.health.Connection = hostclient.TargetConnection{State: "ready", Address: "192.0.2.10:8182", TargetID: "01234567-89ab-cdef-0123-456789abcdef"}
	app.launch = LaunchSnapshot{}
	app.mu.Unlock()
	snap = app.Snapshot()
	if snap.Room.Destination.Availability != rooms.AvailReady || snap.Room.Destination.Confirm() != rooms.ConfirmLaunch || snap.Room.Destination.Status != "Ready to play." {
		t.Fatalf("same-shell retained lease %+v", snap.Room.Destination)
	}
	app.HandleCommand(CmdSelect, now)
	waitFor(t, app, "owned launch", func(s Snapshot) bool { return s.Launch.Phase == "ok" })
	if h.launchCount() != 1 {
		t.Fatalf("owned confirm launches=%v", h.launches)
	}
}

func TestPairedKitLeaseIgnoresSelectedTargetBusyAndBlocksOwnForeignLease(t *testing.T) {
	h := newRoomHost(t)
	// Pair the client before Start: the session poller reads client.paired
	// from its own goroutine, so setting it afterwards is a data race.
	app := newRoomApp(t, h, rooms.NewIndex([]rooms.Pack{testRoomPack(t, "overworld", destRoomScript)}), true, true)
	app.mu.Lock()
	app.healthHave = true
	app.health.Connection = hostclient.TargetConnection{State: "busy", Owner: "foreign-on-target-b"}
	app.kitLeaseHave = true
	app.kitLease = KitLeaseStatus{State: "free"}
	got := app.foreignKitLeaseLocked()
	app.mu.Unlock()
	if got {
		t.Fatal("selected target B busy blocked paired target A")
	}

	app.mu.Lock()
	app.kitLease = KitLeaseStatus{State: "busy", Owner: "other-shell"}
	got = app.foreignKitLeaseLocked()
	app.mu.Unlock()
	if !got {
		t.Fatal("paired target A foreign lease was not blocked")
	}
}

func TestPairedKitStatus404KeepsBrowsingAndRefusesLaunch(t *testing.T) {
	h := newRoomHost(t)
	index := rooms.NewIndex([]rooms.Pack{testRoomPack(t, "overworld", destRoomScript)})
	app := newRoomApp(t, h, index, true, true)
	waitFor(t, app, "room picker", func(s Snapshot) bool { return s.RoomPicker.Open })
	app.fetchHealth(t.Context()) // the scoped /launcher/kit-lease endpoint returns 404
	snap := app.Snapshot()
	if !snap.KitLease.Unreachable || snap.KitLease.Line != machineStatusUnknown {
		t.Fatalf("404 status snapshot = %+v", snap.KitLease)
	}
	app.HandleCommand(CmdDown, time.Now())
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "room remains browsable", func(s Snapshot) bool { return s.Room.Open && len(s.Room.Frame.Hits) > 0 })
	app.HandleCommand(CmdSelect, time.Now())
	snap = waitFor(t, app, "launch refusal", func(s Snapshot) bool { return s.Launch.Phase == "error" })
	if snap.Launch.Message != machineStatusUnknown || h.launchCount() != 0 {
		t.Fatalf("launch=%+v launches=%d", snap.Launch, h.launchCount())
	}
}
