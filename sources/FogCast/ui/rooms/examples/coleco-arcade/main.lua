-- ColecoVision Arcade: a short cabinet of classic Coleco ports. Installed
-- core-package entries live on the FPGA catalog platform, so resolve by the
-- package's core id as well as title (game ids are path-derived). Missing
-- titles are skipped so the room still opens when only some are installed.
-- Loading results never move the player's selection.
local retro = require "retro"

local PLATFORM = "coleco"
local CORE_ID = "fes.coleco"
local CORE_PLATFORM = "fpga"
local TMS = { "#21c842", "#54fcfc", "#e54c4c", "#e6c547" }

local CABINETS = {
  { id = "dk",    label = "Donkey Kong",  search = "Donkey Kong",  note = "Coleco's pack-in arcade hit." },
  { id = "carn",  label = "Carnival",     search = "Carnival",     note = "A shooting gallery on the TMS9918." },
  { id = "zax",   label = "Zaxxon",       search = "Zaxxon",       note = "Sega's isometric fortress, Coleco port." },
  { id = "congo", label = "Congo Bongo",  search = "Congo Bongo",  note = "Isometric jungle — another Sega arcade port." },
  { id = "frog",  label = "Frogger",      search = "Frogger",      note = "Get across the road and the river." },
}

local items = {}
local focus = 1
local art = {}
local resolving = 0
local status = "searching the library..."

local function coleco_games(games)
  local out = {}
  for _, g in ipairs(games or {}) do
    if g.core_id == CORE_ID then out[#out + 1] = g end
  end
  return out
end

local function visible()
  local items = {}
  for _, cab in ipairs(CABINETS) do
    if cab.matches and #cab.matches > 0 then
      items[#items + 1] = cab
    end
  end
  return items
end

local function publish()
  if resolving > 0 and not items[focus] then
    destination.set{ kind = "unresolved", label = "ColecoVision Arcade", resolving = true }
    return
  end
  local item = items[focus]
  if not item then
    destination.set{ kind = "unresolved", label = "ColecoVision Arcade" }
    return
  end
  destination.set{
    kind = "game",
    label = item.label,
    system = PLATFORM,
    platform = PLATFORM,
    query = item.search,
    game_id = item.game and item.game.id or "",
    matches = item.matches,
    note = item.note,
  }
end

local function show_found()
  items = visible()
  local want = store.get("focus", CABINETS[1].id)
  for i, item in ipairs(items) do
    if item.id == want then
      focus = i
      break
    end
  end
  focus = math.max(1, math.min(focus, #items))
  if #items == 0 then
    status = "no Coleco arcade titles in this library yet"
  else
    status = #items == 1 and "1 cabinet" or (#items .. " cabinets")
  end
  publish()
end

local function resolve(cab)
  resolving = resolving + 1
  library.query({ q = cab.search, platform = CORE_PLATFORM, core_ids = { CORE_ID }, limit = 20 }, function(games, err)
    resolving = resolving - 1
    if not err and games then
      local result = destination.classify(coleco_games(games), { q = cab.search })
      local kept = result.candidates or result.matches
      if result.state ~= "missing" and kept and #kept > 0 then
        cab.matches = kept
        cab.game = result.game
        cab.shown = result.game or kept[1]
      end
    end
    if resolving == 0 then show_found() else publish() end
  end)
end

function load()
  art = retro.cover_art()
  publish()
  for _, cab in ipairs(CABINETS) do
    resolve(cab)
  end
end

local function move(i)
  if not items[i] then return false end
  focus = i
  store.set("focus", items[i].id)
  publish()
  return true
end

function on_input(cmd)
  if cmd == "up" then return move(focus - 1) or #items > 0 end
  if cmd == "down" then return move(focus + 1) or #items > 0 end
  return false
end

local function cabinet_hit(id)
  local n = tonumber(string.match(id or "", "^cab:(%d+)$"))
  return n ~= nil and move(n)
end

function on_hover(id) cabinet_hit(id) end
function on_activate(id) cabinet_hit(id) end

function on_resume()
  art = retro.cover_art()
  local item = items[focus]
  if item and item.game then
    destination.play_history(item.game)
  end
  publish()
end

function draw()
  local g = retro.grid()
  local t = room.theme
  gfx.clear(t.background)
  retro.background(g)
  retro.rect(g, 0, 0, g.w, 20, t.header_bar)
  retro.rect(g, 0, 20, g.w, 1, t.secondary)
  retro.text(g, "FES", 8, 6, { face = "pixel", color = t.highlight, on = "header_bar" })
  retro.text(g, "COLECOVISION ARCADE", 8 + retro.measure(g, "FES", 8, "pixel") + 12, 6, { face = "pixel", color = t.secondary, on = "header_bar", dim = true })
  -- The TMS9918 palette chips mark the machine.
  for i, c in ipairs(TMS) do
    retro.rect(g, g.w - 8 - (5 - i) * 12, 6, 8, 8, c)
  end

  local x, y, w, h = 24, 30, g.w - 48, g.h - 30 - 24
  retro.bevel(g, x, y, w, h)
  retro.text(g, retro.fit(g, status, w - 16), x + 8, y + 6, { color = t.on_accent, on = "raised", dim = true })
  local item = items[focus]
  local cw, ch = 120, 160
  local lx, lw = x + 8, w - cw - 32
  local ry = y + 24
  for i, cab in ipairs(items) do
    if ry + 18 > y + h - 8 then break end
    local on = i == focus
    if on then retro.select_bar(g, lx, ry, lw, 18) end
    retro.text(g, cab.label, lx + 4, ry + 1, { color = t.on_accent, on = on and "highlight" or "raised", max_w = lw - 8 })
    retro.hit(g, "cab:" .. i, lx, ry, lw, 18)
    if on then retro.focus(g, lx, ry, lw, 18) end
    ry = ry + 22
  end
  if item then
    local cx = x + w - cw - 8
    retro.cover(g, item.shown or { title = item.label, system = "coleco", core_id = CORE_ID }, cx, y + 8, cw, ch, art)
    local ny = y + 8 + ch + 6
    for _, line in ipairs(retro.wrap(g, item.note or "", cw, nil, math.max(1, math.floor((y + h - 4 - ny) / 12)))) do
      retro.text(g, line, cx, ny, { color = t.on_accent, on = "raised" })
      ny = ny + 12
    end
  end
  -- "Choose", not "Play": while a cartridge runs FES refuses the launch and
  -- says why in this footer.
  retro.footer(g, #items > 0 and "A Choose   B Back" or "B Back")
end
