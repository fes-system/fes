-- Game info: one game across systems, opened by Home with
-- rooms.open("example.game-info", {game_id = id}). Back returns to Home.
--
-- It reads the game (library.game), then its releases (stdlib play_on),
-- and lists each release paired with a core that runs it, FES native cores
-- before ports. The focused row is published as that game, so Confirm plays
-- it through FES; focusing a row remembers it as the pick for next time.
-- X marks or clears the game as a favourite (Home's Favourites filter).

local retro = require "retro"
local play_on = require "play_on"

local game = nil
local rows = nil       -- play_on rows; nil while loading
local err = nil
local sel = 1
local art = {}
local refused = false    -- the last favourite change did not go through
local copy_due = nil    -- seconds until the favourite's copy is looked at again

local function th() return room.theme end

local function publish()
  if not game then
    destination.set{ kind = "unresolved", label = err and "Can't read this game" or "Game info" }
    return
  end
  local r = rows and rows[sel]
  if r then
    local title = r.game.setup_label and r.game.title or game.title
    destination.set{ kind = "game", label = title, game_id = r.game.id, system = r.system, kicker = r.label,
      core_id = r.game.kit_cartridge and r.core_id or nil }
    return
  end
  local status = rows == nil and "Checking where it plays…" or "No installed core runs this game."
  destination.set{ kind = "unresolved", label = game.title, status = status }
end

local function load_rows()
  local key = game and game.game_key or ""
  if key == "" then
    rows = play_on.rows({ game })
    publish()
    return
  end
  play_on.load(key, function(list, e)
    rows = (not e and list) or {}
    sel = 1
    local pick = play_on.default(rows)
    for i, r in ipairs(rows) do
      if r == pick then sel = i end
    end
    publish()
  end)
end

function load()
  art = retro.cover_art()
  local id = room.initial_game_id or ""
  if id == "" then
    err = "no game"
    publish()
    return
  end
  library.game(id, function(g, e)
    if e or not g then
      err = e or "not found"
    else
      game = g
      if g.favorite then copy_due = 0 end
      load_rows()
    end
    publish()
  end)
  publish()
end

function on_resume()
  art = retro.cover_art()
  if game then load_rows() end
end

local function focus(i)
  if not rows or not rows[i] then return false end
  sel = i
  play_on.pick(rows[i])
  publish()
  return true
end

-- The mark shows at once; a refused change puts it back unless a later
-- press already changed it again.
local function toggle_favourite()
  if not game or not game.id then return true end
  local want = not game.favorite
  game.favorite = want
  game.favorite_copy = ""
  refused = false
  library.set_favorite(game.id, want, function(_, e)
    if e and game.favorite == want then game.favorite, refused = not want, true end
    if not e and want then copy_due = 0 end
  end)
  return true
end

-- A favourite on a network share is copied to the card: while that goes on
-- the page follows it.
function update(dt)
  if not game or not game.favorite or not copy_due then return end
  copy_due = copy_due - (dt or 0)
  if copy_due > 0 then return end
  copy_due = nil
  local id = game.id
  library.game(id, function(g, e)
    if not game or game.id ~= id or not game.favorite then return end
    if g and g.favorite then
      game.favorite_copy, game.favorite_copy_percent = g.favorite_copy, g.favorite_copy_percent
    end
    if e or (g and (g.favorite_copy == "copying" or g.favorite_copy == "waiting")) then copy_due = 1 end
  end, { fresh = true })
end

local function copy_words()
  local state = game.favorite_copy or ""
  if state == "ready" then return "Copied to the card." end
  if state == "copying" then return "Copying to the card, " .. math.floor(game.favorite_copy_percent or 0) .. "%" end
  if state == "waiting" then return "Will be copied to the card." end
  if state == "no_space" then return "No room on the card for a copy." end
  if state == "failed" then return "Not copied to the card yet." end
  return ""
end

function on_input(cmd)
  if cmd == "up" then return focus(sel - 1) or true end
  if cmd == "down" then return focus(sel + 1) or true end
  if cmd == "sort" then return toggle_favourite() end
  return false
end

local function hit_focus(id)
  local n = tonumber(string.match(id or "", "^playon:(%d+)$"))
  return n ~= nil and focus(n)
end

function on_hover(id) hit_focus(id) end
function on_activate(id) hit_focus(id) end

local function facts_line()
  local facts = {}
  if game.year and game.year ~= "" and game.year ~= 0 then facts[#facts + 1] = tostring(game.year) end
  if game.genre and game.genre ~= "" then facts[#facts + 1] = game.genre end
  if game.series and game.series ~= "" then facts[#facts + 1] = game.series end
  return table.concat(facts, "  ")
end

function draw()
  local grid = retro.grid()
  local t = th()
  gfx.clear(t.background)
  retro.background(grid)
  retro.rect(grid, 0, 0, grid.w, 20, t.header_bar)
  retro.rect(grid, 0, 20, grid.w, 1, t.secondary)
  retro.text(grid, "GAME INFO", 8, 6, { title = true, color = t.highlight, on = "header_bar" })

  local x, y, w, h = 24, 30, grid.w - 48, grid.h - 30 - 24
  retro.bevel(grid, x, y, w, h)
  if not game then
    local msg = err and "Can't read this game right now." or "Checking the library…"
    retro.text(grid, msg, x + 10, y + 10, { color = t.on_accent, on = "raised" })
    retro.footer(grid, "B Back")
    return
  end
  retro.cover(grid, game, x + 8, y + 8, 120, 160, art)
  local tx = x + 140
  local tw = w - 148
  retro.text(grid, game.title or "", tx, y + 10, { title = true, color = t.on_accent, on = "raised", max_w = tw })
  local facts_w = tw
  if game.favorite then
    local fw = retro.measure(grid, "FAVOURITE", 8, "pixel") + 6
    facts_w = tw - fw - 6
    retro.rect(grid, tx + tw - fw, y + 26, fw, 9, t.highlight)
    retro.text(grid, "FAVOURITE", tx + tw - fw + 3, y + 27, { face = "pixel", color = t.on_accent, on = "highlight" })
  end
  local line = refused and "FES could not change your favourites." or (game.favorite and copy_words()) or ""
  if line ~= "" then retro.text(grid, line, tx, y + 36, { color = t.on_accent, on = "raised", max_w = tw }) end
  retro.text(grid, facts_line(), tx, y + 26, { color = t.on_accent, on = "raised", max_w = facts_w })
  retro.text(grid, "PLAY ON", tx, y + 50, { title = true, color = t.on_accent, on = "raised" })
  if rows == nil then
    retro.text(grid, "Checking where it plays…", tx, y + 64, { color = t.on_accent, on = "raised" })
  elseif #rows == 0 then
    retro.text(grid, "No installed core runs this game.", tx, y + 64, { color = t.on_accent, on = "raised" })
  else
    local ry = y + 64
    local visible = math.max(1, math.floor((y + h - 8 - ry) / 20))
    local first = math.max(1, math.min(sel - math.floor(visible / 2), #rows - visible + 1))
    for i = first, math.min(#rows, first + visible - 1) do
      local r = rows[i]
      local rw = tw - 8
      if i == sel then retro.select_bar(grid, tx - 2, ry - 2, rw, 18) end
      local label = r.label
      if r.model ~= "" and r.model ~= r.label then label = label .. " · " .. r.model end
      if r.game.system == "nds" then
        if label == "nds" then label = "Nintendo DS" end
        if (r.game.variant_count or 0) > 1 then
          local region = r.game.region or ""
          if region ~= "" then
            local name = region == "usa" and "USA" or region:gsub("^%l", string.upper)
            label = label .. " · " .. name
          end
          for _, other in ipairs(rows) do
            if other.game.setup_label and other.game.id ~= r.game.id and other.game.region == region and r.game.setup_label then
              label = label .. " · " .. r.game.id:sub(-6)
              break
            end
          end
        end
        if r.game.source_kind == "zip" then label = label .. " · ZIP" end
      end
      -- One game in two folders gives two rows on the same core: the file
      -- name tells them apart.
      if r.game.file_name and r.game.system ~= "nds" then
        for _, other in ipairs(rows) do
          if other ~= r and other.core_id == r.core_id and other.game.id ~= r.game.id then
            label = label .. " · " .. r.game.file_name
            break
          end
        end
      end
      local under = i == sel and "highlight" or "raised"
      local word = (r.ready and "● " or "○ ") .. r.word
      local from_x = tx + rw - 12 - retro.measure(grid, word, 8)
      retro.text(grid, r.origin_name, from_x, ry + 4, { face = "pixel", color = r.origin_name == "FES" and t.classes.computers or t.classes.handhelds, on = under, dim = true, align = "right" })
      retro.text(grid, label, tx + 2, ry, { color = t.on_accent, on = under, max_w = from_x - retro.measure(grid, r.origin_name, 8, "pixel") - 6 - tx })
      retro.text(grid, word, tx + rw - 4, ry, { color = t.on_accent, on = under, align = "right" })
      retro.hit(grid, "playon:" .. i, tx - 2, ry - 2, rw, 18)
      if i == sel then retro.focus(grid, tx - 2, ry - 2, rw, 18) end
      ry = ry + 20
    end
  end
  -- A and Y work on a row: without one there is nothing to play.
  local r = rows and rows[sel]
  local setup = r and r.game.setup_label
  local legend = r and ((setup or not r.ready) and "A Details   " or "A Play   ") or ""
  legend = legend .. (game.favorite and "X Unfavourite" or "X Favourite")
  if r and r.ready and not setup then legend = legend .. "   Y Details" end
  retro.footer(grid, legend .. "   B Back")
end
