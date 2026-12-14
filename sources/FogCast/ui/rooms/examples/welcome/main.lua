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
local generation = 0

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
    -- A machine still being checked is on the kit: show it now and let its
    -- state line catch up.
    if state ~= "missing" then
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
  local sig = {}
  for i, t in ipairs(tiles) do
    sig[i] = t.key .. "\0" .. t.class .. "\0" .. t.state
  end
  sig = table.concat(sig, "\1") .. "|" .. tostring(checking and #tiles == 0)
  -- A family callback that changed nothing keeps the painted frame.
  if sig == kit.sig then return false end
  kit = { checking = checking and #tiles == 0, tiles = tiles, counts = counts, firmware = firmware, sig = sig }
  generation = generation + 1
  return true
end

-- Everything a draw would measure, worked out on load, on resize and when
-- the kit changes, so a draw only places text: the wrapped paragraphs, the
-- fitted tile labels, the step tabs and the buttons.
local lay
local TILE_W, TILE_H = 100, 62
local STATE_LINE = { ready = "Ready", firmware = "Firmware", blocked = "Can't start", checking = "Checking…" }
local INTRO = "Classic computers and consoles, rebuilt in this kit's chip. Pick a game, or pick a machine and start it."
local function layout()
  local g = S.grid()
  local left_w = math.floor((g.right - g.left) * 0.46)
  lay = { w = room.width, h = room.height, left_w = left_w }
  lay.intro = S.wrap(g, INTRO, left_w)
  lay.hints = { S.wrap(g, NEXT, left_w), S.wrap(g, SKIP, left_w) }
  if kit.firmware > 0 then
    local what = kit.firmware == 1 and "1 needs your firmware files." or (kit.firmware .. " need your firmware files.")
    lay.firmware = S.wrap(g, what .. " Each one's menu says which.", left_w - 16)
  end
  for _, tile in ipairs(kit.tiles) do
    tile.shown = retro.fit(g, tile.label, TILE_W - 8)
    tile.sub = STATE_LINE[tile.state] or ""
  end
  S.prepare(g, BUTTONS)
end

local function changed()
  if rebuild() then layout() end
end

function load()
  F.load(changed)
  changed()
  publish()
end

function on_resize() layout() end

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

local painted

-- wall_fits is how many columns the wall has and how many tiles it shows;
-- the last place goes to "+N more" when not all fit.
local function wall_fits(w, h)
  local cols = math.max(1, math.floor((w + 6) / (TILE_W + 6)))
  local rows = math.max(1, math.floor((h - 12 + 6) / (TILE_H + 6)))
  local fits = cols * rows
  if #kit.tiles > fits then fits = fits - 1 end
  return cols, math.min(#kit.tiles, fits)
end

-- The kit's machines as tiles in maker order, each with its readiness, as many as fit, then how many more Home's SYSTEMS lists.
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
  local cols, shown = wall_fits(w, h)
  for i = 1, shown do
    local tile = kit.tiles[i]
    local tx = x + ((i - 1) % cols) * (TILE_W + 6)
    local ty = y + math.floor((i - 1) / cols) * (TILE_H + 6)
    retro.bevel(g, tx, ty, TILE_W, TILE_H)
    retro.rect(g, tx + 2, ty + 2, TILE_W - 4, 2, t.classes[tile.class .. "s"] or t.classes.utilities or t.accent)
    S.mark(g, F, tile.fam, tx + 4, ty + 6, TILE_W - 8, 26)
    retro.text(g, tile.shown or tile.label, tx + 4, ty + 33, { color = t.on_accent, on = "raised" })
    retro.text(g, tile.sub or "", tx + 4, ty + 47, { color = t.on_accent, on = "raised", dim = true })
  end
  if shown < #kit.tiles then
    retro.text(g, "+" .. (#kit.tiles - shown) .. " more on SYSTEMS", x + w, y + h - 10, { color = t.bevel_light, on = "background", dim = true, align = "right" })
  end
end

-- lines draws wrapped lines and returns the y below them.
local function lines(g, list, x, y, opts)
  for _, line in ipairs(list) do
    retro.text(g, line, x, y, opts)
    y = y + 13
  end
  return y
end

-- A settled Welcome redraws only when focus, size, the kit, the blinking
-- cursor or a machine's icon changes.
local function unchanged()
  if not painted or painted.w ~= room.width or painted.h ~= room.height then return false end
  if painted.focus ~= focus or painted.generation ~= generation then return false end
  if painted.cursor ~= retro.cursor_on() then return false end
  for fam, key in pairs(painted.icons) do
    local im = F.icon(fam)
    if (im and im.key or "") ~= key then return false end
  end
  return true
end

-- The title, the introduction and the ON THIS KIT panel; returns the y
-- below the panel, where the focus hint goes.
local function draw_intro(g, x, y, left_w)
  local t = room.theme
  y = S.title(g, "WELCOME TO FES", x, y, left_w)
  y = lines(g, lay.intro, x, y, { color = t.text, on = "background" })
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
    if lay.firmware then
      lines(g, lay.firmware, x + 8, py + 4, { color = t.on_accent, on = "raised" })
    end
  end
  lay.hint_y = y + ph + 8
end

function draw()
  if room.presented and unchanged() and gfx.reuse() then return end
  if not lay or lay.w ~= room.width or lay.h ~= room.height then layout() end
  painted = { w = room.width, h = room.height, focus = focus, generation = generation, cursor = retro.cursor_on(), icons = {} }
  local g = S.grid()
  local t = room.theme
  -- The chrome, the introduction and the wall are gfx.segment runs, so a
  -- focus change copies them and draws only the hint and the buttons.
  local size = room.width .. "x" .. room.height .. "|" .. t.background .. t.highlight
  gfx.segment("frame|" .. size .. "|" .. S.kit_name(), S.chrome, g, room.title, "A Choose   D-pad Move")
  local left_w = lay.left_w
  local x = g.left
  gfx.segment("intro|" .. size .. "|" .. generation, draw_intro, g, x, g.top, left_w)
  lines(g, lay.hints[focus], x, lay.hint_y, { color = t.secondary, on = "background", dim = true })

  -- The wall is one gfx.segment run, so a focus change copies it. Its key
  -- names the kit generation, the size and each tile's exact icon, so a
  -- late catalog icon redraws it.
  local gx = g.left + left_w + 14
  local key = "wall|" .. generation .. "|" .. room.width .. "x" .. room.height
  local _, shown = wall_fits(g.right - gx, g.bottom - g.top)
  for i = 1, shown do
    local fam = kit.tiles[i].fam
    -- Only a catalog icon can arrive late; bundled art is there at once.
    if fam.art and fam.art.core_icon then
      local im = F.icon(fam)
      local ik = im and im.key or ""
      painted.icons[fam] = ik
      key = key .. "|" .. ik
    end
  end
  gfx.segment(key, draw_wall, g, gx, g.top, g.right - gx, g.bottom - g.top)
  S.buttons(g, x, g.bottom - S.BUTTON_H, BUTTONS, focus)
  -- Painting the frame lets the next unchanged draw reuse it.
  gfx.paint({ { "c", t.background } })
end
