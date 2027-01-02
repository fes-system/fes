-- FES Home: GAMES and SYSTEMS on the 2× pixel grid.
--
-- GAMES lists one row per game across systems (library.window by_game):
-- a Continue strip of the last titles played, a filter rail and a cover
-- shelf with an info line. A game that runs on exactly one Ready system and
-- core is published as that game, so Confirm plays it; any other game is
-- published unresolved, so Confirm reaches this room, which opens the
-- nested example.game-info room on it (Back returns here). Its Play-on list
-- (stdlib play_on) pairs each release with the cores that run it.
--
-- SYSTEMS is the machine wall: one tile per family (stdlib families) and
-- per console or arcade core outside a family, grouped by class (the rail)
-- and then by maker. A tile is published as a family, so Confirm opens its
-- core screen.
--
-- Search, at the top of the GAMES rail, finds games by title: Confirm on it
-- (or Tab on a keyboard) opens the on-screen keys, and a keyboard types
-- straight in (room.text_input). The shelf follows the text as it changes.
--
-- LB/RB step through the top bar: GAMES, SYSTEMS, Get More with a catalog,
-- and Settings. The tab used last opens next time. Up from the top row
-- reaches the bar's right end too.
-- A kit in developer mode adds Hold kit (room.dev_mode).
-- While setup is unfinished (room.setup.unfinished) a Finish setup banner
-- takes the Continue slot. Home is the root: Back here stays here. GUIDE
-- opens Settings as everywhere. The kit name is at the footer's right end.

local retro = require "retro"
local search_keys = require "search_keys"
local systems = require "systems"
local F = require "families"
local play_on = require "play_on"

local TABS = { "GAMES", "SYSTEMS" }
local PLACES = { "games", "systems" }
local CLASSES = {
  { id = "computer", label = "Computers", theme = "computers" },
  { id = "console", label = "Consoles", theme = "consoles" },
  { id = "handheld", label = "Handhelds", theme = "handhelds" },
  { id = "arcade", label = "Arcade", theme = "arcade" },
  { id = "utility", label = "Utilities", theme = "utilities" },
}
local FILTERS = {
  { id = "search", label = "Search" },
  { id = "all", label = "All" },
  { id = "favourites", label = "Favourites" },
  { id = "recent", label = "Recent" },
  { id = "computer", label = "Computers", class = "computer" },
  { id = "console", label = "Consoles", class = "console" },
  { id = "handheld", label = "Handhelds", class = "handheld" },
  { id = "arcade", label = "Arcade", class = "arcade" },
}
if room.has_local_shell then
  FILTERS[#FILTERS + 1] = {
    id = "workbench", label = "Workbench", action = "local_shell",
    status = "Local desktop & shell",
    explain = "Open the Workbench desktop, file manager, shell, and tools.",
  }
end
local CONTINUE_MAX = 6

local MENU = { { id = "settings", label = "Settings" } }
if room.has_catalog then
  table.insert(MENU, #MENU, { id = "catalog", label = "Get More" })
end

-- The Finish setup banner, while setup is unfinished.
local banner = room.setup and room.setup.unfinished

local saved = store.get("home", {}) or {}
local tab = saved.tab == "SYSTEMS" and 2 or 1

-- Header routes focus, on either tab.
local in_menu, menu_i = false, 1

-- In developer mode the header also has Hold kit, or Release kit while held,
-- and the footer says who has the kit. dev_word is that footer text, empty
-- off developer mode; refresh_dev follows changes made outside this room.
local dev_word = ""
local function refresh_dev()
  local dev = room.dev_mode and room.dev_mode()
  local had = MENU[1].id == "hold"
  if dev and not had then table.insert(MENU, 1, { id = "hold" }) menu_i = menu_i + 1 end
  if had and not dev then table.remove(MENU, 1) menu_i = math.max(1, menu_i - 1) end
  if not dev then
    dev_word = ""
    return had
  end
  local was, was_label = dev_word, MENU[1].label
  MENU[1].label = dev.hold and "Release kit" or "Hold kit"
  dev_word = dev.user ~= "" and ("In use by " .. dev.user) or (dev.hold and "Held for you" or "Open to tests")
  if dev.hold and dev.user ~= "" then dev_word = dev_word .. ", then yours" end
  return not had or was ~= dev_word or was_label ~= MENU[1].label
end

-- GAMES state. area is "continue" (the banner while setup is unfinished),
-- "rail" or "shelf". filter_i always names the active library filter;
-- rail_action_i is set only while the rail cursor rests on a bottom action.
local area = "shelf"
local filter_i, shelf_i, continue_i = 2, 1, 1
local rail_action_i = nil
-- parked is set while Home keeps the focus off an empty shelf, and touched
-- once the player has pressed or pointed at something: from then on games
-- that arrive no longer move the focus.
local parked, touched = false, false

-- Search state: the text, whether the keys are up, the focused key, and
-- when a changed text is next looked up (a pause in typing).
local query, typing, key_i, query_due = "", false, 1, nil
-- page is what the shelf shows. games[i] is false while its row is not read:
-- the shelf draws a blank tile there, so the tiles always turn with the
-- cursor and a title is never shown at another game's place.
local page = { games = {}, total = 0, offset = 0, loading = true, err = nil }
-- rows holds the games read around the page (rows[1] is the library's first
-- game). A host with a large library takes a second for any read, so Home
-- reads BLOCK rows at a time and keeps AHEAD pages ready the way the player
-- turns. dir is that way; reading is the block on its way; retry_due is when
-- to ask again after an error.
local BLOCK, BEHIND, AHEAD = 60, 2, 3
local rows, dir, reading, retry_due = {}, 1, nil, nil
local cancel_page = nil
-- When a read of the shelf or of the Continue row failed for now (a busy host
-- answers a large library late), Home asks again after these seconds, the last
-- one from then on.
local LATER = { 2, 5, 10, 30 }
local shelf_again, continue_again = { tries = 0 }, { tries = 0 }
local function ask_later(again)
  again.tries = math.min(again.tries + 1, #LATER)
  again.due = room.time + LATER[again.tries]
end
local continue = {}
local window_gen = 0
-- releases_due is when to ask where the shown games play: once the player
-- stops turning pages, not for each page passed.
local RELEASES_AFTER = 0.25
local releases_due = nil
local releases = {}    -- game_key -> play_on rows (nil while loading)

-- SYSTEMS state.
local class_i, wall_i = 1, 1
local in_rail = false
local wall_top = 0     -- first logical row of the wall in view
local tiles = {}       -- every machine tile, by class then maker then label
local shown = {}       -- the tiles of the selected class

local function g() return retro.grid() end
local function th() return room.theme end

-- Shelf geometry: 5×2 covers on the 640-wide grid, 4×2 on 512.
local function shelf_geom(grid)
  local x, y = 128, 64
  local w, h = grid.w - x - 8, grid.h - y - 52
  local cols = grid.w >= 640 and 5 or 4
  local gap = 10
  local cw = math.floor((w - gap * (cols - 1)) / cols)
  local ch = math.floor((h - gap) / 2)
  return { x = x, y = y, w = w, h = h, cols = cols, rows = 2, cw = cw, ch = ch, gap = gap }
end

local function per_page()
  local s = shelf_geom(g())
  return s.cols * s.rows
end

-- Class, maker and cover art of each core, from its catalog presentation
-- (the systems rows). Rebuilt on load, on_resume and when families change
-- (installs), never per frame.
local core_class, core_maker = {}, {}
local art = {}
local systems_generation = nil
local function refresh_classes()
  if systems.generation == systems_generation then return false end
  systems_generation = systems.generation
  core_class, core_maker = {}, {}
  art = retro.cover_art()
  for _, c in ipairs(systems.rows) do
    core_class[c.id] = c.core_class or "computer"
    core_maker[c.id] = c.maker or ""
  end
  return true
end

local function core_ids_for(class)
  local ids = {}
  for id, c in pairs(core_class) do
    if c == class then ids[#ids + 1] = id end
  end
  table.sort(ids)
  return ids
end

-- The systems the class's cores play: their scanned folder games have no
-- core entry, so the core filter keeps them by system. Arcade games are
-- kept by the core their MRA names instead, so Arcade adds none.
local function core_systems_for(class)
  local seen, out = {}, {}
  if class == "arcade" then return out end
  for _, c in ipairs(systems.rows) do
    if (c.core_class or "computer") == class then
      for _, id in ipairs(c.systems or {}) do
        if not seen[id] then seen[id] = true; out[#out + 1] = id end
      end
    end
  end
  table.sort(out)
  return out
end

local function remember()
  store.set("home", { tab = TABS[tab] })
end

-- Destinations ---------------------------------------------------------

local function ready_rows(rows)
  local out = {}
  for _, r in ipairs(rows or {}) do
    if r.ready then out[#out + 1] = r end
  end
  return out
end

local function unavailable_word(rows)
  for _, r in ipairs(rows) do
    if r.game.setup_label then return r.word end
  end
  return "Unavailable"
end

local function publish_game(game)
  if not game and (page.loading or #page.games > 0) then
    destination.set{ kind = "unresolved", label = "Checking the library…" }
    return
  end
  if not game then
    destination.set{ kind = "unresolved", label = "No games here yet", status = "No games here yet." }
    return
  end
  local rows = releases[game.game_key or ""]
  if rows == nil then
    destination.set{ kind = "unresolved", label = game.title, status = "Checking where it plays…" }
    return
  end
  local ready = ready_rows(rows)
  if #rows == 1 and #ready == 1 then
    local r = ready[1]
    destination.set{ kind = "game", label = game.title, game_id = r.game.id, system = r.system }
    return
  end
  local status = #ready == 0 and unavailable_word(rows) or (#ready .. " ways to play")
  destination.set{ kind = "unresolved", label = game.title, status = status, explain = "Confirm to choose where it plays." }
end

local function publish_search()
  if typing then
    destination.set{ kind = "unresolved", label = query ~= "" and query or "Search", status = "Typing" }
  else
    destination.set{ kind = "unresolved", label = "Search", explain = "Confirm to type a title." }
  end
end

local function publish_menu()
  local item = MENU[menu_i]
  if item.id == "catalog" then
    destination.set{ kind = "room", room_id = "example.catalog", label = "Get More" }
  elseif item.id == "hold" then
    destination.set{ kind = "action", action = "kit_hold", label = item.label, status = dev_word }
  else
    destination.set{ kind = "action", action = "settings", label = "Settings" }
  end
end

-- Input and library, release and inventory callbacks publish after
-- changing the menu. Artwork and the blinking cursor can change separately.
local painted
local function publish()
  painted = nil
  if in_menu then
    publish_menu()
    return
  end
  if tab == 2 then
    local t = shown[wall_i]
    if #shown == 0 then
      destination.set{
        kind = "unresolved", label = CLASSES[class_i].label,
        status = F.settled() and "Nothing here yet. Get More has systems to install." or "Checking what's on this FES…",
      }
    elseif in_rail then
      destination.set{ kind = "unresolved", label = CLASSES[class_i].label }
    elseif t.family then
      F.publish(t.family)
    elseif t.action then
      destination.set{ kind = "action", action = t.action, label = t.label, status = t.status, explain = t.explain }
    else
      local c = t.core
      destination.set{
        kind = "family", label = c.label, room_id = c.room_id, core_id = c.core_id,
        availability = c.launchable and "ready" or "unavailable",
        status = c.launchable and "Ready" or (c.block ~= "" and c.block or "Unavailable"),
        explain = "Open to browse and play games.",
      }
    end
    return
  end
  if area == "continue" and banner then
    destination.set{ kind = "action", action = "setup_resume", label = "Finish setup", status = "Setup isn't finished" }
    return
  end
  if area == "continue" then
    local c = continue[continue_i]
    if c then destination.set{ kind = "game", label = c.title, game_id = c.id, system = c.system, kicker = "Continue" } end
    return
  end
  if typing or (area == "rail" and not rail_action_i and FILTERS[filter_i].id == "search") then
    publish_search()
    return
  end
  if area == "rail" then
    if rail_action_i then
      local f = FILTERS[rail_action_i]
      destination.set{ kind = "action", action = f.action, label = f.label, status = f.status, explain = f.explain }
    else
      destination.set{
        kind = "unresolved", label = FILTERS[filter_i].label,
        status = #page.games == 0 and "No games here yet." or nil,
      }
    end
    return
  end
  if page.following then
    -- A reread moved the selected game; nothing is playable until the
    -- shelf shows it again.
    destination.set{ kind = "unresolved", label = "Finding your game" }
    return
  end
  publish_game(page.games[shelf_i])
end

-- Loading --------------------------------------------------------------

-- again reads a game's rows afresh and shows the old ones meanwhile.
local function load_releases(game, again)
  local key = game and game.game_key
  if not key or key == "" or (releases[key] ~= nil and not again) then return end
  play_on.load(key, function(rows, err)
    if err then rows = {} end
    releases[key] = rows or {}
    publish()
  end)
end

-- game_ident names a game row across rereads: a reread can add or drop
-- rows before it, so a position would land on another game.
local function game_ident(game)
  if not game then return nil end
  local key = game.game_key
  if key ~= nil and key ~= "" then return key end
  return game.id
end

-- index_of_ident is the row of the game named ident, or nil.
local function index_of_ident(games, ident)
  if ident == nil then return nil end
  for i, game in ipairs(games) do
    if game_ident(game) == ident then return i end
  end
  return nil
end

-- LETTERS are the shelf's letter buckets: "#", then A to Z.
local LETTERS = { "#" }
for c = string.byte("A"), string.byte("Z") do LETTERS[#LETTERS + 1] = string.char(c) end

local function letter_of(title)
  local c = string.upper(string.sub(title or "", 1, 1))
  if c >= "A" and c <= "Z" then return c end
  return "#"
end

-- window_query is the library.window ask for the shelf at offset, or nil
-- when the filter shown needs no ask (empty search, a class with no cores).
local function window_query(offset, limit)
  local f = FILTERS[filter_i]
  local q = { by_game = true, limit = limit or per_page(), offset = math.max(0, offset or 0) }
  if f.id == "favourites" then q.favorites_only = true end
  if f.id == "recent" then q.played_only = true end
  if f.id == "search" then
    if query == "" then return nil end
    q.q = query
  end
  if f.class then
    q.core_ids = core_ids_for(f.class)
    q.core_systems = core_systems_for(f.class)
    -- An empty core_ids list means no filter to the host: no cores of this
    -- class means no games, without asking.
    if #q.core_ids == 0 then return nil end
  end
  return q
end

-- How many rows one look for a moved game reads, and how many looks it
-- takes before it counts the game as gone.
local FOLLOW_ROWS, FOLLOW_LOOKS = 60, 8

local load_page

-- lose_game is for a selected game a reread no longer lists: the focus
-- goes to the rail, so A starts no game the player did not pick.
local function lose_game()
  page.following = nil
  if area == "shelf" then area = "rail" end
  publish()
end

-- settle_focus keeps the focus where it can be seen: an empty shelf has
-- nothing to highlight. A Home the player has not touched yet parks it on
-- the banner or Continue row, or else the filter rail, and gives it back to
-- the shelf when games arrive. Later it goes to the rail and stays there.
local function settle_focus()
  if page.loading then return end
  local waiting = parked and not touched
  if #page.games > 0 then
    if waiting then area = "shelf" end
    parked = false
  elseif area == "shelf" or waiting then
    parked = true
    area = not touched and (banner or #continue > 0) and "continue" or "rail"
  end
end

-- follow_game finds the game named ident after a reread put it on another
-- page. A game sits among the games of its title's letter, so the look
-- reads that letter's rows, then shows the page that holds it on the grid
-- the player pages through.
local function follow_game(ident, title, gen)
  local letters = page.letters or {}
  local from = letters[letter_of(title)]
  if not from then return lose_game() end
  local stop = page.total
  for _, at in pairs(letters) do
    if at > from and at < stop then stop = at end
  end
  page.following = ident
  publish()
  local looks = 0
  local function look(offset)
    local q = window_query(offset, FOLLOW_ROWS)
    looks = looks + 1
    if not q or looks > FOLLOW_LOOKS or offset >= stop then return lose_game() end
    library.window(q, function(p, err)
      if gen ~= window_gen or page.following ~= ident then return end
      if err or not p then return lose_game() end
      local i = index_of_ident(p.games or {}, ident)
      if not i then
        if #(p.games or {}) == 0 then return lose_game() end
        return look((p.offset or offset) + #p.games)
      end
      local at, n = (p.offset or offset) + i - 1, per_page()
      local base = page.offset
      load_page(math.max(0, base + n * math.floor((at - base) / n)), ident)
    end)
  end
  look(from)
end

local function load_page_releases(again)
  releases_due = nil
  for _, game in ipairs(page.games) do
    if game then load_releases(game, again) end
  end
end

-- refresh_releases reads the shown rows again once the cores they were made
-- from are out of date: a core was installed or removed, or its catalog entry
-- was saved only now, as it is soon after the menu starts. F.update refreshes
-- systems, so call it after that.
local systems_seen = nil
local function refresh_releases()
  local entries = systems.generation ~= systems_seen
  systems_seen = systems.generation
  if entries then play_on.expire() end
  if play_on.update() or entries then load_page_releases(true) end
end

-- show_page puts the page at offset on the shelf from the rows held.
local function show_page(offset)
  local n = per_page()
  if offset >= page.total then offset = n * math.floor(math.max(0, page.total - 1) / n) end
  page.offset, page.games = offset, {}
  -- Only the shown page's Play-on rows are kept, so paging through a large
  -- library does not hold every game's releases.
  local kept = {}
  for i = 1, math.min(n, page.total - offset) do
    local game = rows[offset + i] or false
    page.games[i] = game
    if game then
      local key = game.game_key or ""
      kept[key] = releases[key]
    end
  end
  releases = kept
  shelf_i = math.max(1, math.min(shelf_i, #page.games))
end

local function hold_rows(p)
  for i, game in ipairs(p.games or {}) do rows[(p.offset or 0) + i] = game end
end

local function cancel_block()
  if reading then reading.cancel() end
  reading = nil
end

-- wanted_block is the offset of the next block to read: the shown page
-- first, then the pages the player is turning to. nil when all are held.
local function wanted_block()
  local n = per_page()
  if dir > 0 then
    for i = page.offset + 1, math.min(page.total, page.offset + n * (1 + AHEAD)) do
      if not rows[i] then return i - 1, i end
    end
    return nil
  end
  for i = math.min(page.total, page.offset + n), math.max(1, page.offset - n * AHEAD + 1), -1 do
    if not rows[i] then return math.max(0, i - BLOCK), i end
  end
  return nil
end

-- fetch reads the next block wanted, one at a time. A block on its way that
-- does not hold the page now shown is given up for one that does.
local function fetch()
  if page.loading then return end
  local from, missing = wanted_block()
  if not from then return end
  if reading then
    local shown = missing > page.offset and missing <= page.offset + #page.games
    if not shown or (missing > reading.from and missing <= reading.from + BLOCK) then return end
    cancel_block()
  end
  local q = window_query(from, BLOCK)
  if not q then return end
  local block = { from = from }
  reading, retry_due = block, nil
  block.cancel = library.window(q, function(p, err)
    if reading ~= block then return end
    reading = nil
    -- Another count means the library changed: its rows have moved.
    if not err and p and p.total ~= page.total then return load_page(page.offset, true) end
    if err or not p or #(p.games or {}) == 0 then
      retry_due = room.time + 2
      return
    end
    hold_rows(p)
    local far = BLOCK * 2
    for i in pairs(rows) do
      if i < page.offset - far or i > page.offset + far then rows[i] = nil end
    end
    for _, game in ipairs(page.games) do
      if not game then
        show_page(page.offset)
        if not releases_due then load_page_releases() end
        publish()
        break
      end
    end
    fetch()
  end)
end

-- turn_page shows the page at offset at once, with game sel selected.
local function turn_page(offset, sel)
  dir = offset < page.offset and -1 or 1
  shelf_i = sel
  show_page(math.max(0, offset))
  releases_due = room.time + RELEASES_AFTER
  fetch()
end

-- load_page reads the shelf afresh, with the pages around offset. keep
-- rereads the page shown and keeps the selected game selected, following it
-- to another page when the reread moved it there. keep may name the game
-- (its ident) to select.
function load_page(offset, keep)
  window_gen = window_gen + 1
  local gen = window_gen
  if cancel_page then cancel_page() end
  cancel_page = nil
  cancel_block()
  retry_due, shelf_again.due = nil, nil
  -- A follow's own page keeps nothing playable until it has selected the
  -- game; any other read ends a follow.
  page.following = type(keep) == "string" and keep or nil
  local f = FILTERS[filter_i]
  local q = window_query(math.max(0, offset - BEHIND * per_page()), BLOCK)
  if not q then
    -- No text yet asks nothing: the shelf says what to do.
    page = { games = {}, total = 0, offset = 0, loading = false, err = nil }
    rows, shelf_i = {}, 1
    settle_focus()
    publish()
    return
  end
  page.loading = true
  cancel_page = library.window(q, function(p, err, transient)
    if gen ~= window_gen then return end
    cancel_page = nil
    page.loading = false
    if type(keep) == "string" and page.following ~= keep then
      -- The player chose on the page shown while the look ran: keep it.
      return fetch()
    end
    page.following = nil
    if err and transient then
      -- A reread leaves the shelf as it is; the next one brings it up to date.
      ask_later(shelf_again)
      if keep and #page.games > 0 then
        if type(keep) == "string" then return lose_game() end
        return fetch()
      end
    else
      shelf_again.tries = 0
    end
    local games, from = (p and p.games) or {}, (p and p.offset) or 0
    local total = (p and p.total) or 0
    -- The player may have turned pages while a reread was on its way.
    local at = keep == true and page.offset or offset
    if at ~= offset and at < total and (at < from or math.min(at + per_page(), total) > from + #games) then
      return load_page(at, true)
    end
    -- The game selected when the answer comes, for the same reason.
    local kept_game = page.games[shelf_i]
    local kept_ident = type(keep) == "string" and keep or (keep and game_ident(kept_game)) or nil
    page.err = err
    page.total = total
    page.letters = (p and p.letter_offsets) or {}
    -- The letter index belongs to this filter; a jump waits for the index
    -- of the filter now shown.
    page.letters_filter = f.id
    rows = {}
    if p then hold_rows(p) end
    show_page(at)
    local found = index_of_ident(page.games, kept_ident)
    if found then
      shelf_i = found
    elseif kept_ident then
      -- On another page of the rows just read: turn to it.
      local i = index_of_ident(games, kept_ident)
      if i then
        local place, n, base = from + i - 1, per_page(), page.offset
        show_page(math.max(0, base + n * math.floor((place - base) / n)))
        found = place - page.offset + 1
        shelf_i = found
      end
    end
    load_page_releases()
    if kept_ident and not found and not err then
      if type(keep) == "string" then return lose_game() end
      return follow_game(kept_ident, kept_game and kept_game.title, gen)
    end
    fetch()
    settle_focus()
    publish()
  end)
end

-- pick_filter shows another filter's games. The old filter's leave the shelf
-- at once.
local function pick_filter(n)
  filter_i, shelf_i, dir = n, 1, 1
  page = { games = {}, total = 0, offset = 0, loading = true, err = nil }
  rows = {}
  load_page(0)
end

local function load_continue()
  continue_again.due = nil
  library.query({ collection = "recents", limit = CONTINUE_MAX }, function(games, err, transient)
    if err and transient then return ask_later(continue_again) end
    continue_again.tries = 0
    local kept_ident = game_ident(continue[continue_i])
    continue = {}
    if not err then
      for _, game in ipairs(games or {}) do
        if not game.core_id or room.core_shown(game.core_id) then
          continue[#continue + 1] = game
        end
      end
    end
    continue_i = index_of_ident(continue, kept_ident) or continue_i
    continue_i = math.max(1, math.min(continue_i, #continue))
    if area == "continue" and #continue == 0 and not banner then area = "shelf" end
    settle_focus()
    publish()
  end)
end

-- maker_of is the first maker among a tile's cores, with that core's
-- class; a tile whose cores name no maker (a MiSTer port's catalog row
-- often names none) still takes its first core's class.
local function maker_of(core_ids)
  for _, id in ipairs(core_ids) do
    if (core_maker[id] or "") ~= "" then return core_maker[id], core_class[id] end
  end
  for _, id in ipairs(core_ids) do
    if core_class[id] then return "", core_class[id] end
  end
  return "", nil
end

-- Tiles sort by maker (no maker last), then label.
local function tile_key(maker, label)
  return (maker ~= "" and maker or "\255") .. "\0" .. label
end

local counts = {}      -- class id -> number of tiles

-- add_origin adds the project a core comes from to a tile's list, once each,
-- other projects before FES.
local function add_origin(list, name)
  if not name or name == "" then return end
  for _, n in ipairs(list) do if n == name then return end end
  if name ~= "FES" and list[#list] == "FES" then table.insert(list, #list, name) else list[#list + 1] = name end
end

-- A tile per family, core and action, sorted. split_tiles makes the wall's
-- tiles from them.
local grouped = {}

local function rebuild_tiles()
  local tiles = {}
  for _, f in ipairs(F.list) do
    local ids = {}
    for _, v in ipairs(f.variants) do ids[#ids + 1] = v.id end
    local maker, class = maker_of(ids)
    tiles[#tiles + 1] = { family = f, label = f.label, maker = maker, class = class or "computer", models = #f.variants, key = tile_key(maker, f.label) }
  end
  local consoles, arcades = F.extra_cores()
  for _, c in ipairs(consoles) do
    local maker, class = maker_of({ c.core_id })
    tiles[#tiles + 1] = { core = c, label = c.label, maker = maker, class = class or "console", models = 1, key = tile_key(maker, c.label) }
  end
  for _, c in ipairs(arcades) do
    tiles[#tiles + 1] = { core = c, label = c.label, maker = "", class = "arcade", models = 1, key = tile_key("", c.label) }
  end
  if room.has_local_shell then
    tiles[#tiles + 1] = {
      action = "local_shell", label = "FesOS Workbench", mark = ">_", maker = "FES",
      class = "utility", models = 1,
      status = "Local desktop & shell", explain = "Open the Workbench desktop, file manager, shell, and tools.",
      key = tile_key("FES", "FesOS Workbench"),
    }
  end
  -- table.sort without a Lua comparator runs no script instructions; the
  -- index suffix keeps keys unique and maps each back to its tile.
  local keys, by_key = {}, {}
  for i, t in ipairs(tiles) do
    local k = t.key .. "\0" .. i
    keys[i], by_key[k] = k, t
  end
  table.sort(keys)
  for i, k in ipairs(keys) do tiles[i] = by_key[k] end
  grouped = tiles
end

-- split_tiles gives each model of a family with two or more installed a tile
-- of its own, where the family's tile was, and leaves out a family whose
-- cores were all removed.
local function split_tiles()
  tiles, counts = {}, {}
  for _, t in ipairs(grouped) do
    local models = t.models > 1 and F.installed_models(t.family)
    if models then
      for _, m in ipairs(models) do
        tiles[#tiles + 1] = { family = m, group = t.label, label = m.label, maker = t.maker, class = t.class, models = 1 }
      end
    elseif not (t.family and F.removed(t.family)) then
      tiles[#tiles + 1] = t
    end
  end
  for _, t in ipairs(tiles) do counts[t.class] = (counts[t.class] or 0) + 1 end
end

local function refresh_shown()
  local focused = shown[wall_i]
  shown = {}
  for _, t in ipairs(tiles) do
    if t.class == CLASSES[class_i].id then shown[#shown + 1] = t end
  end
  wall_i, wall_top = 1, 0
  if not focused then return end
  -- Without a tile of its name, the first of its family: the family was
  -- split into models or folded into one tile.
  local own, near
  for i, t in ipairs(shown) do
    if t.label == focused.label then own = i end
    if not near and (t.group or t.label) == (focused.group or focused.label) then near = i end
  end
  wall_i = own or near or 1
end

-- Each kit, hardware and library answer lands here. The wall is rebuilt
-- only when the families, their installed models, the kit's extra cores or
-- the catalog changed; readiness and counts are read live when drawn.
local tiles_generation, models_generation, wall_generation = nil, nil, 0
local function families_changed()
  local classes = refresh_classes()
  local regroup = classes or F.generation ~= tiles_generation
  if regroup or F.models_generation ~= models_generation then
    tiles_generation, models_generation = F.generation, F.models_generation
    wall_generation = wall_generation + 1
    if regroup then rebuild_tiles() end
    split_tiles()
    refresh_shown()
  end
  publish()
end

-- Games added or removed while Home is open (from the games page on a
-- phone, or a rescan) move the host's library revision; Home rereads its
-- lists when it does, as it does on coming back from a game. A scan that is
-- still reading folders moves it again and again: then only the games list
-- and the counts of the systems it reads are read again, until it ends.
local LIBRARY_EVERY = 3
local library_due, library_seen, library_reading = nil, nil, false
-- A scan runs, and it changed the library while it ran.
local library_scanning, library_partial = false, false
local lists_started = false
local watch_library

local function start_lists()
  if lists_started then return end
  lists_started = true
  load_continue()
  load_page(0)
end

-- F.load and F.reload refresh the catalog rows and call families_changed
-- before they return.
function load()
  F.load(families_changed, true)
  if library.scan_status == nil then
    start_lists()
  else
    watch_library()
  end
  publish()
end

watch_library = function()
  if library_reading or library.scan_status == nil then return end
  if library_due and room.time < library_due then return end
  library_due = room.time + LIBRARY_EVERY
  library_reading = true
  library.scan_status(function(scan, err)
    library_reading = false
    if err or type(scan) ~= "table" or scan.library_revision == nil then
      start_lists()
      return
    end
    local first = library_seen == nil
    local moved = not first and library_seen ~= scan.library_revision
    -- FES may still be looking for the folders to scan.
    local busy = scan.running or scan.listing
    local ended = library_scanning and not busy
    library_seen = scan.library_revision
    if not lists_started then
      if busy then
        library_scanning = true
        F.library_scan(scan)
      end
      start_lists()
      return
    end
    if not busy then
      library_scanning = false
      if ended then F.library_scan(scan) end
      if moved or (ended and library_partial) then on_resume() end
      library_partial = false
      return
    end
    library_scanning = true
    F.library_scan(scan)
    if moved then
      library_partial = true
      load_page(page.offset, true)
    end
  end)
end

function update()
  F.update()
  refresh_releases()
  watch_library()
  if refresh_dev() then publish() end
  if releases_due and room.time >= releases_due then load_page_releases() end
  if retry_due and room.time >= retry_due then
    retry_due = nil
    fetch()
  end
  if shelf_again.due and room.time >= shelf_again.due then load_page(page.offset, true) end
  if continue_again.due and room.time >= continue_again.due then load_continue() end
  if query_due and room.time >= query_due then
    query_due = nil
    shelf_i = 1
    load_page(0)
  end
end

function on_resume()
  play_on.expire()
  releases = {}
  F.reload()
  load_continue()
  load_page(page.offset, true)
end

-- Input ----------------------------------------------------------------

local function open_info(game)
  if game and game.id then rooms.open("example.game-info", { game_id = game.id }) end
end

local function move_menu(dx, dy)
  if dy > 0 then in_menu = false return true end
  menu_i = math.max(1, math.min(#MENU, menu_i + dx))
  return true
end

local function move_games(dx, dy)
  if area == "continue" then
    if dy < 0 then in_menu = true return true end
    if dy > 0 then
      area = "shelf"
      settle_focus()
      return true
    end
    if not banner then continue_i = math.max(1, math.min(#continue, continue_i + dx)) end
    return true
  end
  if area == "rail" then
    if dx > 0 then
      -- An empty shelf has nothing to highlight (an empty Search, a class
      -- with no games): the highlight stays on the filter.
      -- One still being read may have games: the answer decides.
      if #page.games == 0 and not page.loading then return true end
      rail_action_i = nil
      area = "shelf"
      return true
    end
    local cur = rail_action_i or filter_i
    if dy < 0 and cur == 1 then
      rail_action_i = nil
      if banner or #continue > 0 then area = "continue" else in_menu = true end
      return true
    end
    local next_i = math.max(1, math.min(#FILTERS, cur + dy))
    if next_i ~= cur then
      if FILTERS[next_i].action then
        rail_action_i = next_i
      else
        rail_action_i = nil
        if next_i ~= filter_i then pick_filter(next_i) end
      end
    end
    return true
  end
  -- Still moving: more pages may be turned.
  if releases_due then releases_due = room.time + RELEASES_AFTER end
  local s = shelf_geom(g())
  local col, row = (shelf_i - 1) % s.cols, math.floor((shelf_i - 1) / s.cols)
  if dx < 0 and col == 0 then
    if page.offset > 0 then
      turn_page(page.offset - per_page(), shelf_i + s.cols - 1)
    else
      area = "rail"
    end
    return true
  end
  if dx > 0 and col == s.cols - 1 then
    if page.offset + per_page() < page.total then
      turn_page(page.offset + per_page(), shelf_i - s.cols + 1)
    end
    return true
  end
  -- Up and Down go through the pages in the same column.
  if dy > 0 and row == math.floor((per_page() - 1) / s.cols) and page.offset + per_page() < page.total then
    turn_page(page.offset + per_page(), col + 1)
    return true
  end
  if dy < 0 and row == 0 then
    if page.offset > 0 then
      turn_page(page.offset - per_page(), shelf_i + per_page() - s.cols)
      return true
    end
    if banner or #continue > 0 then area = "continue" else in_menu = true end
    return true
  end
  local next_i = shelf_i + dx + dy * s.cols
  if next_i >= 1 and next_i <= #page.games then shelf_i = next_i end
  return true
end

-- Wall layout: a maker heading, then that maker's tiles in rows of cols.
-- y is relative to the top of the wall. The wall turns a page when focus
-- leaves the view: the focused row lands at the top going down and at the
-- bottom going up, so a long wall redraws once a page, not once a row.
local WALL_X, WALL_Y, TILE_H, GAP, HEAD_H = 130, 28, 73, 8, 12

-- The layout is cached until the class or the grid width changes, so a
-- draw or a move does not lay out the whole wall again.
local layout_for, layout_w, layout = nil, nil, nil
local function wall_layout(grid)
  if layout_for == shown and layout_w == grid.w then return layout end
  local cols = grid.w >= 640 and 6 or 4
  local tw = math.floor((grid.w - WALL_X - 8 - GAP * (cols - 1)) / cols)
  local L = { cols = cols, tw = tw, items = {}, heads = {}, rows = {}, row_y = {} }
  local y, col, maker, row = 0, 0, nil, 0
  for i, tile in ipairs(shown) do
    if tile.maker ~= maker or col == cols then
      if col ~= 0 then y = y + TILE_H + GAP end
      col = 0
      if tile.maker ~= maker then
        maker = tile.maker
        L.heads[#L.heads + 1] = { label = maker ~= "" and string.upper(maker) or "OTHER", y = y }
        y = y + HEAD_H
      end
      row = row + 1
      L.rows[row] = {}
      L.row_y[row] = y
    end
    L.items[i] = { x = WALL_X + col * (tw + GAP), y = y, row = row, col = col }
    L.rows[row][#L.rows[row] + 1] = i
    col = col + 1
  end
  layout_for, layout_w, layout = shown, grid.w, L
  return L
end

local function scroll_to_focus(grid, L)
  local it = L.items[wall_i]
  if not it then wall_top = 0 return end
  local view = grid.h - 22 - WALL_Y
  local from = it.y
  for _, h in ipairs(L.heads) do
    if h.y == it.y - HEAD_H then from = h.y end
  end
  if from < wall_top then wall_top = math.max(0, it.y + TILE_H - view) end
  if it.y + TILE_H > wall_top + view then wall_top = from end
end

local function move_systems(dx, dy)
  -- With only consoles installed, Computers is empty and the category is
  -- the only highlighted item. Keep the D-pad on that list.
  if #shown == 0 then in_rail = true end
  if in_rail then
    if dx > 0 and #shown > 0 then in_rail = false return true end
    if dy < 0 and class_i == 1 then in_menu = true return true end
    local next_i = math.max(1, math.min(#CLASSES, class_i + dy))
    if next_i ~= class_i then
      class_i = next_i
      refresh_shown()
    end
    return true
  end
  local L = wall_layout(g())
  local it = L.items[wall_i]
  if not it then
    if dx < 0 then in_rail = true end
    return true
  end
  if dx < 0 and it.col == 0 then in_rail = true return true end
  if dx ~= 0 then
    local row = L.rows[it.row]
    local next_col = it.col + 1 + dx
    if row[next_col] then wall_i = row[next_col] end
  elseif dy ~= 0 then
    local row = L.rows[it.row + dy]
    if row then
      wall_i = row[math.min(#row, it.col + 1)]
    elseif dy < 0 then
      in_menu = true
      return true
    end
  end
  scroll_to_focus(g(), L)
  return true
end

local function show_tab(n)
  in_menu = false
  if n == tab then return end
  tab = n
  remember()
end

-- The launcher names the tab to show when LB/RB come back to Home.
function on_place(place)
  show_tab(place == "systems" and 2 or 1)
  publish()
end

local function step_bar(delta)
  local place = retro.step_place(PLACES[tab], delta)
  if place == "games" or place == "systems" then return on_place(place) end
  rooms.place(place)
end

-- X on GAMES jumps to the next letter that has games ("#", then A to Z,
-- wrapping), from the letter of the focused game. The host's window gives
-- each letter's first offset with every page.
local function jump_letter()
  if page.letters_filter ~= FILTERS[filter_i].id then return true end
  local letters = page.letters or {}
  local game = page.games[shelf_i]
  local from = game and letter_of(game.title)
  local at, best = 1, -1
  for i, l in ipairs(LETTERS) do
    -- A game not read yet is of the last letter that starts at or before it.
    local first = letters[l]
    if from and l == from then
      at = i
    elseif not from and first and first < page.offset + shelf_i and first > best then
      at, best = i, first
    end
  end
  for step = 1, #LETTERS do
    local l = LETTERS[(at - 1 + step) % #LETTERS + 1]
    if letters[l] then
      area = "shelf"
      turn_page(letters[l], 1)
      publish()
      return true
    end
  end
  return true
end

-- Typing ------------------------------------------------------------------

local function set_query(text)
  if text == query then return end
  query = text
  -- Look up after a short pause, so each key does not ask the host.
  query_due = room.time + 0.3
end

local function start_typing()
  tab, in_menu, area, rail_action_i = 1, false, "rail", nil
  if FILTERS[filter_i].id ~= "search" then
    pick_filter(1)
  end
  typing = true
  room.text_input(true)
  room.modal(true)
  publish()
  return true
end

local function stop_typing()
  typing = false
  room.text_input(false)
  room.modal(false)
  if query_due then
    query_due = nil
    load_page(0)
  end
  if query ~= "" then area, shelf_i = "shelf", 1 end
  publish()
  return true
end

local function delete_char() set_query(search_keys.delete(query)) end

local function press_key(k)
  if k.action == "done" then return stop_typing() end
  if k.action == "delete" then delete_char() return true end
  set_query(search_keys.add(query, k.text))
  return true
end

local function key_move(dx, dy) key_i = search_keys.move(key_i, dx, dy) end

local function typing_input(cmd)
  if cmd == "left" then key_move(-1, 0)
  elseif cmd == "right" then key_move(1, 0)
  elseif cmd == "up" then key_move(0, -1)
  elseif cmd == "down" then key_move(0, 1)
  elseif cmd == "select" then press_key(search_keys.keys()[key_i])
  elseif cmd == "text_done" then return stop_typing()
  elseif cmd == "backspace" then delete_char()
  elseif cmd == "back" then
    -- B deletes; with nothing left it puts the keys away.
    if query == "" then return stop_typing() end
    delete_char()
  end
  publish()
  return true
end

function on_text(text)
  if not typing then return end
  set_query(search_keys.add(query, text))
  publish()
end

function on_input(cmd)
  touched = true
  -- The player acting stops a look for a moved game: they chose instead.
  page.following = nil
  if typing then return typing_input(cmd) end
  if cmd == "tab" and not in_menu then return start_typing() end
  if cmd == "sort" and tab == 1 and not in_menu then
    return jump_letter()
  end
  if cmd == "filter_prev" or cmd == "filter_next" then
    step_bar(cmd == "filter_next" and 1 or -1)
    return true
  end
  local dx, dy = 0, 0
  if cmd == "left" then dx = -1 elseif cmd == "right" then dx = 1
  elseif cmd == "up" then dy = -1 elseif cmd == "down" then dy = 1 end
  if dx ~= 0 or dy ~= 0 then
    local handled
    if in_menu then
      handled = move_menu(dx, dy)
    elseif tab == 2 then
      handled = move_systems(dx, dy)
    else
      handled = move_games(dx, dy)
    end
    publish()
    return handled
  end
  if cmd == "details" and tab == 1 and area == "shelf" and not in_menu and page.games[shelf_i] and not page.following then
    open_info(page.games[shelf_i])
    return true
  end
  if tab == 2 and cmd == "select" and in_rail and not in_menu and #shown > 0 then
    in_rail = false
    publish()
    return true
  end
  if tab == 1 and cmd == "select" and not in_menu then
    if area == "shelf" then
      open_info(page.games[shelf_i])
      return true
    end
    if area == "rail" then
      if rail_action_i then return false end
      if FILTERS[filter_i].id == "search" then return start_typing() end
      if #page.games == 0 and not page.loading then return false end
      area = "shelf"
      publish()
      return true
    end
  end
  return false
end

-- Pointer focus. The launcher confirms the published destination right
-- after on_activate, so a click on a tab or rail leaves focus on that tab's
-- rail, which publishes nothing playable. Hovering a tab does nothing.
local function focus_hit(id, activate)
  touched = true
  -- Pointing stops a look for a moved game, as a press does.
  page.following = nil
  local kind, n = string.match(id or "", "^(%a+):(%d+)$")
  n = tonumber(n)
  if typing then
    if kind ~= "key" or not search_keys.keys()[n] then return false end
    key_i = n
    if activate then press_key(search_keys.keys()[n]) end
    publish()
    return true
  end
  if kind ~= "menu" and in_menu then in_menu, painted = false, nil end
  if kind ~= "filter" then rail_action_i = nil end
  if kind == "tab" and TABS[n] then
    if not activate then return false end
    show_tab(n)
    if tab == 1 then area = "rail" else in_rail = true end
  elseif kind == "menu" and MENU[n] then
    in_menu, menu_i = true, n
  elseif kind == "banner" and banner then
    area = "continue"
  elseif kind == "filter" and FILTERS[n] then
    area = "rail"
    if FILTERS[n].action then
      rail_action_i = n
    else
      rail_action_i = nil
      if n ~= filter_i then pick_filter(n) end
    end
  elseif kind == "cover" and page.games[n] ~= nil then
    area, shelf_i = "shelf", n
  elseif kind == "continue" and continue[n] then
    area, continue_i = "continue", n
  elseif kind == "class" and CLASSES[n] then
    in_rail = true
    if n ~= class_i then class_i = n refresh_shown() end
  elseif kind == "tile" and shown[n] then
    in_rail, wall_i = false, n
  else
    return false
  end
  publish()
  return true
end

function on_hover(id) focus_hit(id, false) end

function on_activate(id)
  if not focus_hit(id, true) then return end
  if typing then return end
  if tab == 1 and area == "rail" and not rail_action_i and FILTERS[filter_i].id == "search" and string.match(id, "^filter:") then
    start_typing()
    return
  end
  -- A cover that is not one Ready game opens Game info, as Confirm does.
  if tab == 1 and area == "shelf" and string.match(id, "^cover:") then
    local game = page.games[shelf_i]
    local rows = game and releases[game.game_key or ""]
    local ready = ready_rows(rows)
    if not (rows and #rows == 1 and #ready == 1) then open_info(game) end
  end
end

-- Drawing --------------------------------------------------------------

local hit = retro.hit
local footer = retro.footer

local function focus(...)
  painted.cursor = retro.cursor_on()
  retro.focus(...)
end

local function header(grid)
  local spans = retro.top_bar(grid, PLACES[tab], MENU, { tab = "tab", route = "menu", focus = in_menu and menu_i or nil })
  if in_menu then focus(grid, spans[menu_i].x, 3, spans[menu_i].w, 14) end
end

local function kit_name()
  local name = room.kit_name and room.kit_name() or ""
  if dev_word == "" then return name end
  return name == "" and dev_word or (name .. "  " .. dev_word)
end

-- The banner names the setup steps Skip setup left, in words.
local SKIPPED_WORDS = { controllers = "your controller", update = "updates", folders = "your games folders" }
local function banner_line()
  local left = {}
  for _, id in ipairs(room.setup.skipped or {}) do
    if SKIPPED_WORDS[id] then left[#left + 1] = SKIPPED_WORDS[id] end
  end
  if #left == 0 then return "Setup isn't finished." end
  local last = table.remove(left)
  if #left == 0 then return "Setup isn't finished: " .. last .. "." end
  return "Setup isn't finished: " .. table.concat(left, ", ") .. " and " .. last .. "."
end

-- The search field takes the Continue strip's place while Search is the
-- filter.
local function draw_search_field(grid)
  local t = th()
  local w = grid.w - 16
  retro.bevel(grid, 8, 26, w, 30, { fill = t.label_bar, inset = true })
  retro.text(grid, "SEARCH", 14, 30, { title = true, color = t.highlight, on = "label_bar" })
  local shown_text = query
  if typing then shown_text = shown_text .. (retro.cursor_on() and "_" or " ") end
  if shown_text == "" then
    retro.text(grid, "Confirm, then type a title.", 70, 30, { color = t.secondary, on = "label_bar", dim = true, max_w = w - 70 })
  else
    retro.text(grid, shown_text, 70, 30, { color = t.text, on = "label_bar", max_w = w - 70 })
  end
  if typing then painted.cursor = retro.cursor_on() end
end

-- The on-screen keys, over the lower shelf while typing.
local function keys_geom(grid)
  local s = shelf_geom(grid)
  local kh, gap = 14, 2
  local h = #search_keys.ROWS * (kh + gap) + kh + 8
  local kw = math.floor((s.w - 8 - gap * 9) / 10)
  return { x = s.x, y = grid.h - 24 - h, w = s.w, h = h, kw = kw, kh = kh, gap = gap }
end

local function draw_keys(grid)
  local t = th()
  local k = keys_geom(grid)
  retro.bevel(grid, k.x, k.y, k.w, k.h)
  for i, key in ipairs(search_keys.keys()) do
    local x = k.x + 4 + key.col * (k.kw + k.gap)
    local y = k.y + 4 + (key.row - 1) * (k.kh + k.gap)
    local w = key.span * k.kw + (key.span - 1) * k.gap
    if i == key_i then
      retro.select_bar(grid, x, y, w, k.kh)
    else
      retro.rect(grid, x, y, w, k.kh, t.label_bar)
    end
    retro.text(grid, key.label, x, y + 3, { face = "pixel", color = i == key_i and t.on_accent or t.text, on = i == key_i and "highlight" or "label_bar", max_w = w, align = "center" })
    hit(grid, "key:" .. i, x, y, w, k.kh)
    if i == key_i then focus(grid, x, y, w, k.kh) end
  end
end

local function draw_continue(grid)
  if FILTERS[filter_i].id == "search" then
    draw_search_field(grid)
    return
  end
  if banner then
    local w = grid.w - 16
    retro.bevel(grid, 8, 26, w, 30, { fill = th().label_bar, inset = true })
    retro.text(grid, banner_line(), 14, 30, { color = th().text, on = "label_bar", max_w = w - 120 })
    -- The terminal face has no ▶, so the arrow is drawn in the pixel face.
    retro.text(grid, "▶", 8 + w - 14, 32, { face = "pixel", color = th().highlight, on = "label_bar" })
    retro.text(grid, "Finish setup", 8 + w - 18, 30, { color = th().highlight, on = "label_bar", align = "right" })
    hit(grid, "banner:1", 8, 26, w, 30)
    if area == "continue" and not in_menu then focus(grid, 8, 26, w, 30) end
    return
  end
  if #continue == 0 then
    retro.text(grid, "Play something and it appears here.", 8, 30, { color = th().secondary, on = "background", dim = true })
    return
  end
  local x = 8
  local w = math.floor((grid.w - 16 - 6 * (CONTINUE_MAX - 1)) / CONTINUE_MAX)
  for i, c in ipairs(continue) do
    retro.bevel(grid, x, 26, w, 30, { fill = th().label_bar, inset = true })
    retro.text(grid, c.title or "", x + 4, 30, { color = th().text, on = "label_bar", max_w = w - 8 })
    hit(grid, "continue:" .. i, x, 26, w, 30)
    if area == "continue" and i == continue_i and not in_menu then focus(grid, x, 26, w, 30) end
    x = x + w + 6
  end
end

local function readiness(game)
  local rows = releases[game.game_key or ""]
  if rows == nil then return "Checking", {} end
  local ready = ready_rows(rows)
  local systems_line = {}
  for _, r in ipairs(rows) do
    local tag = r.label .. (r.origin_name ~= "" and " " .. r.origin_name or "")
    local seen = false
    for _, s in ipairs(systems_line) do if s == tag then seen = true end end
    if not seen then systems_line[#systems_line + 1] = tag end
  end
  if #ready > 0 then return "Ready", systems_line end
  return unavailable_word(rows), systems_line
end

local function draw_cover(grid, game, i, x, y, w, h)
  retro.cover(grid, game, x, y, w, h, art)
  hit(grid, "cover:" .. i, x, y, w, h)
end

-- A tile whose game is still being read.
local function draw_blank(grid, i, x, y, w, h)
  retro.bevel(grid, x, y, w, h, { fill = th().label_bar, inset = true })
  hit(grid, "cover:" .. i, x, y, w, h)
end

local function filter_y(grid, i)
  if FILTERS[i] and FILTERS[i].action then
    return grid.h - 42
  end
  return 70 + (i - 1) * 18
end

local function draw_filters(grid)
  local t = th()
  local sel_i = rail_action_i or filter_i
  retro.bevel(grid, 8, 64, 112, grid.h - 64 - 22)
  for i, f in ipairs(FILTERS) do
    local y = filter_y(grid, i)
    if f.action then
      retro.rect(grid, 14, y - 6, 100, 1, t.bevel_dark)
      retro.rect(grid, 14, y - 5, 100, 1, t.bevel_light)
    end
    if i == sel_i then retro.select_bar(grid, 12, y - 2, 104, 16) end
    retro.text(grid, f.label, 18, y, { color = t.on_accent, on = i == sel_i and "highlight" or "raised" })
    hit(grid, "filter:" .. i, 12, y - 2, 104, 16)
  end
end

-- The footer names only the buttons that do something where the focus is.
local function legend()
  local words = {}
  local function add(word) words[#words + 1] = word end
  if in_menu then
    add("A Open")
  elseif tab == 2 then
    if #shown > 0 then add(in_rail and "A Show systems" or "A Open") end
  elseif area == "continue" then
    add(banner and "A Finish setup" or "A Play")
    if not banner then add("Y Info") end
  elseif area == "rail" then
    if rail_action_i then add("A Open " .. FILTERS[rail_action_i].label)
    elseif FILTERS[filter_i].id == "search" then add("A Type a title")
    elseif #page.games > 0 then add("A Show games") end
  elseif page.games[shelf_i] then
    local rows = releases[page.games[shelf_i].game_key or ""]
    local ready = #ready_rows(rows)
    add(ready == 0 and "A Open" or (#rows == 1 and "A Play" or "A Choose"))
    add("Y Info")
  end
  if tab == 1 and not in_menu and #page.games > 0 and page.letters_filter == FILTERS[filter_i].id and next(page.letters or {}) then add("X A-Z") end
  add("LB/RB Menu")
  return table.concat(words, "  ")
end

local function draw_games(grid)
  local t = th()
  local sel_i = rail_action_i or filter_i
  draw_continue(grid)
  gfx.segment("filters|" .. sel_i .. "|" .. grid.h, draw_filters, grid)
  if area == "rail" and not in_menu and not typing then focus(grid, 12, filter_y(grid, sel_i) - 2, 104, 16) end
  local s = shelf_geom(grid)
  if page.loading and #page.games == 0 then
    retro.text(grid, "Checking the library…", s.x, s.y + 8, { color = t.secondary, on = "background", dim = true })
  elseif page.err and #page.games == 0 then
    retro.text(grid, shelf_again.due and "Can't read the library right now. Trying again soon." or "Can't read the library right now.", s.x, s.y + 8, { color = t.secondary, on = "background", dim = true })
  elseif #page.games == 0 and FILTERS[filter_i].id == "search" then
    local msg = query == "" and "Type a title to find it on every system." or ("No games match \"" .. query .. "\".")
    if query_due then msg = "Searching…" end
    retro.text(grid, msg, s.x, s.y + 8, { color = t.secondary, on = "background", dim = true, max_w = s.w })
  elseif #page.games == 0 then
    retro.text(grid, library_scanning and "Looking for games…" or "No games here yet.", s.x, s.y + 8, { color = t.secondary, on = "background", dim = true })
    -- Skipped setup is the usual reason on a new kit: say how to fix it.
    if banner and FILTERS[filter_i].id == "all" then
      local hy = s.y + 24
      for _, line in ipairs(retro.wrap(grid, "Finish setup to tell FES where your games are, or open SYSTEMS to start a machine.", s.w, t.body_face, 3)) do
        retro.text(grid, line, s.x, hy, { color = t.text, on = "background" })
        hy = hy + 13
      end
    end
  end
  for i, game in ipairs(page.games) do
    local col, row = (i - 1) % s.cols, math.floor((i - 1) / s.cols)
    local x, y = s.x + col * (s.cw + s.gap), s.y + row * (s.ch + s.gap)
    -- A cover is a gfx.segment run, keyed by its place, its game and
    -- whether the cover image has loaded (box art until then).
    local im = game and game.id and image.cover(game.id)
    if im and not im.ready and not im.err then painted.covers[#painted.covers + 1] = im end
    if game then
      local key = "cover|" .. i .. "|" .. tostring(game.id) .. "|" .. (im and im.ready and "i" or "")
      gfx.segment(key, draw_cover, grid, game, i, x, y, s.cw, s.ch)
    else
      gfx.segment("blank|" .. i, draw_blank, grid, i, x, y, s.cw, s.ch)
    end
    if area == "shelf" and i == shelf_i and not in_menu and not typing and not page.following then focus(grid, x, y, s.cw, s.ch) end
  end
  -- Info line: title, year, readiness word and one chip per system. The
  -- on-screen keys cover it while typing.
  local iy = grid.h - 46
  if not typing then retro.bevel(grid, s.x, iy, s.w, 26, { fill = t.label_bar, inset = true }) end
  local game = area == "continue" and continue[continue_i] or page.games[shelf_i]
  if game and not typing then
    local word, chips = readiness(game)
    local line = game.title or ""
    if game.year and game.year ~= "" and game.year ~= 0 then line = line .. "  " .. tostring(game.year) end
    retro.text(grid, line, s.x + 6, iy + 2, { color = t.text, on = "label_bar", max_w = s.w - 80 })
    local mark = word == "Ready" and "● " or (word == "Checking" and "◌ " or "○ ")
    retro.text(grid, mark .. word, s.x + s.w - 6, iy + 2, { color = t.secondary, on = "label_bar", dim = true, align = "right" })
    local cx = s.x + 6
    for _, chip in ipairs(chips) do
      local w = retro.measure(grid, chip, 8, "pixel") + 6
      if cx + w > s.x + s.w - 6 then break end
      retro.rect(grid, cx, iy + 15, w, 9, t.bevel_dark)
      retro.text(grid, chip, cx + 3, iy + 16, { face = "pixel", color = t.bevel_light, on = t.bevel_dark })
      cx = cx + w + 4
    end
  elseif game == false and not typing then
    retro.text(grid, "Checking the library…", s.x + 6, iy + 2, { color = t.secondary, on = "label_bar", dim = true })
  end
  local total = page.total > 0 and string.format("  %d-%d of %d", page.offset + 1, page.offset + #page.games, page.total) or ""
  if typing then
    draw_keys(grid)
    footer(grid, "A Type  B Delete  DONE or Enter Finish" .. total, painted.name)
    return
  end
  footer(grid, legend() .. total, painted.name)
end

-- A game count line in w: all of it, or else the number alone. Text cut short
-- would show another number ("1..." for 120 games).
local function count_in(grid, line, w)
  if retro.measure(grid, line, 8, "pixel") <= w then return line end
  line = string.gsub(line, " yet$", "")
  if retro.measure(grid, line, 8, "pixel") <= w then return line end
  if string.find(line, "^Looking") then return "Looking…" end
  return string.match(line, "^%d+%+?") or "0"
end

local function tile_body(grid, L, i, y, accent, games)
  local t, tile, x, tw, s = th(), shown[i], L.items[i].x, L.tw, grid.scale
  retro.bevel(grid, x, y, tw, TILE_H)
  -- The band names the project each core comes from. Where the names don't
  -- all fit, "+" says there are more; the system view names each model's.
  retro.rect(grid, x + 2, y + 2, tw - 4, 10, accent)
  if tile.lines_w ~= tw then
    tile.lines, tile.lines_w = retro.wrap(grid, tile.label, tw - 8, t.body_face, 2), tw
    local origins = {}
    for _, v in ipairs(tile.family and tile.family.variants or {}) do
      local row = systems.by_id[v.id]
      add_origin(origins, row and row.origin_name)
    end
    tile.from = table.concat(origins, "+")
    if origins[2] and retro.measure(grid, tile.from, 8, "pixel") > tw - 8 then tile.from = origins[1] .. "+" end
  end
  if tile.from ~= "" then
    retro.text(grid, tile.from, x + 4, y + 3, { face = "pixel", color = t.text, on = accent, max_w = tw - 8 })
  end
  if tile.family then
    F.plain_mark(tile.family, grid.ox + (x + 6) * s, grid.oy + (y + 13) * s, (tw - 12) * s, 26 * s, 10)
  elseif tile.mark then
    retro.rect(grid, x + 6, y + 13, tw - 12, 26, t.label_bar)
    retro.text(grid, tile.mark, x + 6, y + 21, { face = "pixel", color = t.highlight, on = "label_bar", max_w = tw - 12, align = "center" })
  else
    retro.rect(grid, x + 6, y + 13, tw - 12, 26, t.label_bar)
    retro.text(grid, tile.core.art.mark, x + 6, y + 21, { face = "pixel", color = t.highlight, on = "label_bar", max_w = tw - 12, align = "center" })
  end
  local lines = tile.lines
  for n, line in ipairs(lines) do
    retro.text(grid, line, x + 4, y + 39 + (n - 1) * 11, { color = t.on_accent, on = "raised" })
  end
  local w = tw - 8
  retro.text(grid, count_in(grid, games, w), x + 4, y + 63, { face = "pixel", color = t.bevel_dark, on = "raised", dim = true, max_w = w })
  hit(grid, "tile:" .. i, x, y, tw, TILE_H)
end

local function icon_key(family)
  local im = F.icon(family)
  return im and im.key or ""
end

-- A tile is a gfx.segment run, so a draw copies the tiles that did not
-- change (a full wall is about 18,000 instructions to draw). The key names
-- the tile (class and wall generation), its place, game count and exact
-- icon. Focus blinks, so it is drawn outside the run.
local function draw_tile(grid, L, i, y, accent)
  local tile = shown[i]
  local sub, icon = "", ""
  if tile.family then
    sub = F.games(tile.family) or ""
    icon = icon_key(tile.family)
    if tile.family.art.core_icon then painted.icons[tile.family] = icon end
  end
  local key = "tile|" .. wall_generation .. "|" .. class_i .. "|" .. i .. "|" .. y .. "|" .. sub .. "|" .. icon
  gfx.segment(key, tile_body, grid, L, i, y, accent, sub)
  if not in_rail and i == wall_i and not in_menu then focus(grid, L.items[i].x, y, L.tw, TILE_H) end
end

local function draw_systems(grid)
  local t = th()
  retro.bevel(grid, 8, 28, 112, grid.h - 28 - 22)
  for i, c in ipairs(CLASSES) do
    local y = 34 + (i - 1) * 18
    if i == class_i then retro.select_bar(grid, 12, y - 2, 104, 16) end
    retro.text(grid, c.label .. "  " .. (counts[c.id] or 0), 18, y, { color = t.on_accent, on = i == class_i and "highlight" or "raised" })
    hit(grid, "class:" .. i, 12, y - 2, 104, 16)
    if in_rail and i == class_i and not in_menu then focus(grid, 12, y - 2, 104, 16) end
  end
  local L = wall_layout(grid)
  if #shown == 0 then
    retro.text(grid, F.settled() and "No machines of this kind on this FES." or "Checking what's on this FES…", WALL_X, WALL_Y + 8, { color = t.secondary, on = "background", dim = true })
  end
  local top, bottom = WALL_Y, grid.h - 22
  local accent = t.classes[CLASSES[class_i].theme] or t.accent
  for _, h in ipairs(L.heads) do
    local y = top + h.y - wall_top
    if y >= top and y + HEAD_H <= bottom then
      retro.text(grid, h.label, WALL_X, y, { face = "pixel", color = t.secondary, on = "background", dim = true })
    end
  end
  -- Only the rows in view are visited.
  for r, row_items in ipairs(L.rows) do
    local y = top + L.row_y[r] - wall_top
    if y > bottom then break end
    if y >= top and y + TILE_H <= bottom then
      for _, i in ipairs(row_items) do draw_tile(grid, L, i, y, accent) end
    end
  end
  if wall_top > 0 then
    retro.text(grid, "▲", grid.w - 14, top, { face = "pixel", color = t.highlight, on = "background" })
  end
  local last = L.items[#shown]
  if last and top + last.y + TILE_H - wall_top > bottom then
    retro.text(grid, "▼", grid.w - 14, bottom - 10, { face = "pixel", color = t.highlight, on = "background" })
  end
  footer(grid, legend(), painted.name)
end

local function unchanged(name)
  if not painted or painted.w ~= room.width or painted.h ~= room.height or painted.name ~= name then return false end
  if painted.cursor ~= nil and painted.cursor ~= retro.cursor_on() then return false end
  for _, im in ipairs(painted.covers) do
    if im.ready then return false end
  end
  -- Keep asking for visible catalog icons so a late download can replace
  -- a bundled fallback, including when reduced motion disables blinking.
  for family, key in pairs(painted.icons) do
    if icon_key(family) ~= key then return false end
  end
  return true
end

function draw()
  local name = kit_name()
  if room.presented and unchanged(name) and gfx.reuse() then return end
  painted = { w = room.width, h = room.height, name = name, covers = {}, icons = {} }
  local grid = g()
  retro.background(grid)
  if in_menu then header(grid) else gfx.segment("header|" .. tab .. "|" .. (dev_word ~= "" and MENU[1].label or ""), header, grid) end
  if tab == 2 then draw_systems(grid) else draw_games(grid) end
  gfx.paint({ { "c", th().background } })
end
