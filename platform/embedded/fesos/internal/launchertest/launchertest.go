// SPDX-License-Identifier: GPL-3.0-or-later

// Package launchertest is a test-only Home for FesOS tests that drive the
// real Tenfoot App. It lists every program in library order and publishes the
// focused one as a game, so Left and Right move focus by one program and
// Confirm plays it. The product Home puts machines two Confirms away.
package launchertest

import (
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

// RoomID is the test launcher's room id.
const RoomID = "test.launcher"

var room = fstest.MapFS{
	"room.toml": {Data: []byte(`id = "test.launcher"
title = "Test launcher"
author = "FES"
description = "Test-only: every program in catalog order, the focused one published as a game."
version = 1
main = "main.lua"
destination_panel = "none"
`)},
	"main.lua": {Data: []byte(`local games, i = {}, 1

local function publish()
  local g = games[i]
  if g then
    destination.set{ kind = "game", label = g.title, game_id = g.id, system = g.system }
  else
    destination.set{ kind = "unresolved", label = "No programs" }
  end
end

local function read()
  library.window({ limit = 50, editions = true }, function(page)
    games = (page and page.games) or {}
    i = math.max(1, math.min(i, #games))
    publish()
  end)
end

-- Publish nothing until the programs are read: the serial state reports Home
-- ready at its first destination, and a test then presses Confirm once.
function load() read() end

function on_resume() read() end

function on_input(cmd)
  if cmd == "right" and i < #games then
    i = i + 1
  elseif cmd == "left" and i > 1 then
    i = i - 1
  else
    return false
  end
  publish()
  return true
end
`)},
}

// Use makes the test launcher the app's Home, with a private config dir.
func Use(t testing.TB, app *tenfoot.App) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	pack := rooms.LoadPackFS(room, "test")
	if pack.Err != nil {
		t.Fatal(pack.Err)
	}
	app.SetRooms(rooms.NewIndex(rooms.Examples(), []rooms.Pack{pack}), "")
	app.SetHomeRoom(RoomID)
}

// Ready reports the test launcher open with a program focused, so Confirm
// plays it.
func Ready(s tenfoot.Snapshot) bool {
	return s.Room.Open && s.Room.ID == RoomID && s.Room.Err == "" &&
		s.Room.Destination.Kind == rooms.KindGame && s.Room.Destination.GameID != ""
}

// Focus is the focused program's game id, or "" while none is.
func Focus(s tenfoot.Snapshot) string {
	if !Ready(s) {
		return ""
	}
	return s.Room.Destination.GameID
}
