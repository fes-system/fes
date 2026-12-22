// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

// launcherRoomID is a test-only Home that lists every program in catalog
// order and publishes the focused one as a game, so Left and Right move
// focus by one program and Confirm plays it. Native input tests drive it in
// place of the product Home, whose machines are two Confirms away.
const launcherRoomID = "test.launcher"

var launcherRoom = fstest.MapFS{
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
    destination.set{ kind = "unresolved", label = "Loading" }
  end
end

local function read()
  library.window({ limit = 50, editions = true }, function(page)
    games = (page and page.games) or {}
    i = math.max(1, math.min(i, #games))
    publish()
  end)
end

function load()
  read()
  publish()
end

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

// useLauncherRoom makes the test launcher the app's Home and lists backend's
// catalog in serial's state.
func useLauncherRoom(t *testing.T, app *tenfoot.App, serial *ProgramSerialPlatform, backend *ProgramBackend) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	pack := rooms.LoadPackFS(launcherRoom, "test")
	if pack.Err != nil {
		t.Fatal(pack.Err)
	}
	app.SetRooms(rooms.NewIndex(rooms.Examples(), []rooms.Pack{pack}), "")
	app.SetHomeRooms(true)
	app.SetHomeRoom(launcherRoomID)
	if serial != nil {
		serial.SetCatalog(backend.CatalogGames)
	}
}
