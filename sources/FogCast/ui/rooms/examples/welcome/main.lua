-- First-run setup, step 1 (#1345): what FES is and what is on this kit:
-- its machines by class and maker, and how many need the user's firmware.
-- Continue goes to the next step and Skip setup goes straight to Home,
-- which then shows what is still to do. FES moves between the steps on the
-- setup_* launcher actions this room publishes.

local F = require "families"
local S = require "setup"
local retro = require "retro"
local systems = require "systems"

local BUTTONS = {
  { label = "Continue", action = "setup_continue" },
  { label = "Skip setup", action = "setup_skip" },
}
local NEXT = "Next: your controller, then where your games are. It takes a couple of minutes."
local SKIP = "Skip goes straight to Home. Home shows what is still to do, and Settings › About & help › Run setup again brings this back."

local focus = 1

local function publish()
  local b = BUTTONS[focus]
  destination.set{ kind = "action", action = b.action, label = b.label, status = b.label }
end

-- What is on the kit, rebuilt when the families report a change.
local CLASSES = {
  { id = "computer", label = "Computers", theme = "computers" },
  { id = "console", label = "Consoles", theme = "consoles" },
  { id = "handheld", label = "Handhelds", theme = "handhelds" },
  { id = "arcade", label = "Arcade", theme = "arcade" },
}
local kit = { checking = true, tiles = {}, counts = {}, firmware = 0 }

local function class_and_maker(f)
  for _, v in ipairs(f.variants or {}) do
    local row = systems.by_id[v.id]
    if row and (row.maker or "") ~= "" then return row.core_class or "computer", row.maker end
  end
  local row = f.variants and f.variants[1] and systems.by_id[f.variants[1].id]
  return (row and row.core_class) or "computer", ""
end

local function rebuild()
  local tiles, counts, firmware, checking = {}, {}, 0, false
  for _, f in ipairs(F.list) do
    local state = F.state(f)
    if state == "checking" then checking = true end
    if state ~= "missing" and state ~= "checking" then
      local class, maker = class_and_maker(f)
      counts[class] = (counts[class] or 0) + 1
      if state == "firmware" then firmware = firmware + 1 end
      tiles[#tiles + 1] = { fam = f, label = f.label, class = class, maker = maker, state = state }
    end
  end
  local consoles, arcades = F.extra_cores()
  for _, c in ipairs(consoles) do
    local row = systems.by_id[c.core_id]
    local class = (row and row.core_class) or "console"
    counts[class] = (counts[class] or 0) + 1
    tiles[#tiles + 1] = { fam = c, label = c.label, class = class, maker = (row and row.maker) or "", state = c.launchable and "ready" or "blocked" }
  end
  for _, c in ipairs(arcades) do
    counts.arcade = (counts.arcade or 0) + 1
    tiles[#tiles + 1] = { fam = c, label = c.label, class = "arcade", maker = "", state = c.launchable and "ready" or "blocked" }
  end
  for _, t in ipairs(tiles) do
    t.key = (t.maker ~= "" and t.maker or "\255") .. "\0" .. t.label
  end
  table.sort(tiles, function(a, b) return a.key < b.key end)
  kit = { checking = checking and #tiles == 0, tiles = tiles, counts = counts, firmware = firmware }
end

function load()
  F.load(rebuild)
  rebuild()
  publish()
end

function on_resume() F.reload() end

function update() F.update() end

function on_input(cmd)
  if cmd == "left" or cmd == "up" then
    focus = 1
  elseif cmd == "right" or cmd == "down" then
    focus = #BUTTONS
  else
    return false
  end
  publish()
  return true
end

local function focus_hit(id)
  local n = tonumber(string.match(id or "", "^button:(%d+)$"))
  if not n or not BUTTONS[n] then return end
  focus = n
  publish()
end
function on_hover(id) focus_hit(id) end
function on_activate(id) focus_hit(id) end

local STATE_LINE = { ready = "Ready", firmware = "Firmware", blocked = "Can't start" }
local TILE_W, TILE_H = 100, 62

-- The kit's machines as Home's SYSTEMS wall draws them: a maker heading,
-- then that maker's tiles, as many as fit, and how many more Home lists.
local function draw_wall(g, x, y, w, h)
  local t = room.theme
  if kit.checking then
    retro.text(g, "Checking what's on this kit…", x, y, { color = t.secondary, on = "background" })
    return
  end
  if #kit.tiles == 0 then
    retro.text(g, "No machines on this kit yet.", x, y, { color = t.secondary, on = "background" })
    return
  end
  local cols = math.max(1, math.floor((w + 6) / (TILE_W + 6)))
  local bottom = y + h
  local maker, col, drawn, started = nil, 0, 0, false
  for _, tile in ipairs(kit.tiles) do
    if not started or tile.maker ~= maker then
      local hy = started and (y + TILE_H + 6) or y
      if hy + 12 + TILE_H > bottom - 12 then break end
      y, maker, col, started = hy, tile.maker, 0, true
      retro.text(g, maker ~= "" and string.upper(maker) or "OTHER", x, y, { title = true, color = t.secondary, on = "background" })
      y = y + 12
    elseif col == cols then
      if y + 2 * (TILE_H + 6) > bottom - 12 then break end
      y, col = y + TILE_H + 6, 0
    end
    local tx = x + col * (TILE_W + 6)
    retro.bevel(g, tx, y, TILE_W, TILE_H)
    retro.rect(g, tx + 2, y + 2, TILE_W - 4, 2, t.classes[tile.class .. "s"] or t.classes.utilities or t.accent)
    S.mark(g, F, tile.fam, tx + 4, y + 6, TILE_W - 8, 26)
    retro.text(g, retro.fit(g, tile.label, TILE_W - 8), tx + 4, y + 33, { color = t.on_accent, on = "raised" })
    retro.text(g, STATE_LINE[tile.state] or "", tx + 4, y + 47, { color = t.on_accent, on = "raised", dim = true })
    col, drawn = col + 1, drawn + 1
  end
  if drawn < #kit.tiles then
    retro.text(g, "+" .. (#kit.tiles - drawn) .. " more on SYSTEMS", x + w, bottom - 10, { color = t.bevel_light, on = "background", dim = true, align = "right" })
  end
end

function draw()
  local g = S.grid()
  local t = room.theme
  S.frame(g, room.title, "A Choose   D-pad Move")
  local left_w = math.floor((g.right - g.left) * 0.46)
  local x, y = g.left, g.top
  y = S.title(g, "WELCOME TO FES", x, y, left_w)
  y = S.text(g, "Classic computers and consoles, rebuilt in this kit's chip. Pick a game, or pick a machine and start it.", x, y, left_w)
  y = y + 6

  -- On this kit: machines per class, then how many need firmware.
  local rows = 0
  for _, c in ipairs(CLASSES) do
    if (kit.counts[c.id] or 0) > 0 then rows = rows + 1 end
  end
  local ph = 18 + math.max(1, rows) * 13 + 8 + (kit.firmware > 0 and 26 or 0)
  local py = S.panel(g, x, y, left_w, ph, "ON THIS KIT")
  if kit.checking then
    retro.text(g, "Checking…", x + 8, py, { color = t.on_accent, on = "raised" })
  elseif rows == 0 then
    retro.text(g, "No machines yet", x + 8, py, { color = t.on_accent, on = "raised" })
  else
    for _, c in ipairs(CLASSES) do
      local n = kit.counts[c.id] or 0
      if n > 0 then
        retro.text(g, c.label, x + 8, py, { color = t.on_accent, on = "raised" })
        retro.text(g, tostring(n), x + left_w - 8, py, { color = t.on_accent, on = "raised", align = "right" })
        py = py + 13
      end
    end
    if kit.firmware > 0 then
      local what = kit.firmware == 1 and "1 needs your firmware files." or (kit.firmware .. " need your firmware files.")
      S.text(g, what .. " Each one's menu says which.", x + 8, py + 4, left_w - 16, { on = "raised" })
    end
  end
  y = y + ph + 8
  S.text(g, focus == 2 and SKIP or NEXT, x, y, left_w, { color = t.secondary, dim = true })

  local gx = g.left + left_w + 14
  draw_wall(g, gx, g.top, g.right - gx, g.bottom - g.top)
  S.buttons(g, x, g.bottom - S.BUTTON_H, BUTTONS, focus)
end
