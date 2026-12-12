-- First-run setup, last step (#1345): one row per computer with the chip
-- Home will show and what it has: its games and whether it needs the
-- user's firmware. Finish writes the first-run marker and opens Home; Back
-- (or B) returns to the step before.
--
-- The games folders arrive with their own setup step (#1346).

local F = require "families"
local S = require "setup"
local C = F.colors

local BUTTONS = {
  { prompt = "A", label = "Finish", filled = true, action = "setup_finish" },
  { prompt = "B", label = "Back", action = "setup_back" },
}

local focus = 1
local generation = 0

-- Steps skipped earlier, other than this one, make the title "You can play
-- now".
local function skipped_any()
  for _, id in ipairs(room.setup.skipped or {}) do
    if id ~= "ready" then return true end
  end
  return false
end

local function publish()
  local b = BUTTONS[focus]
  destination.set{ kind = "action", action = b.action, label = b.label, status = b.label }
end

function load()
  F.load(function() generation = generation + 1 end)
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

-- What a family has, after its name.
local function detail(f)
  local state = F.state(f)
  if state == "checking" then return "Checking…" end
  if state == "firmware" then return (F.games(f) or "No games yet") .. "  ·  needs your firmware files" end
  if state == "missing" then return "Not on this kit" end
  if state == "blocked" then
    local _, line = F.tile(f)
    return line
  end
  return F.games(f) or "Ready"
end

local painted = nil

function draw()
  if room.presented and painted and painted.focus == focus and painted.generation == generation
    and painted.w == room.width and painted.h == room.height and gfx.reuse() then
    return
  end
  local lay = S.layout()
  local m = lay.margin
  S.header(lay, room.title)
  local big = room.height >= 648 and 40 or 34
  local y = lay.top
  gfx.text(skipped_any() and "You can play now" or "You're ready to play", m, y, { size = big, bold = true, color = F.ink(C.text, C.background) })
  y = y + math.floor(big * 1.6)

  local buttons_y = lay.bottom - 24 - 48
  local gap = 10
  local shown = math.min(6, #F.list)
  local row_h = math.min(90, math.floor((buttons_y - 16 - y - gap * (shown - 1)) / shown))
  if row_h < 38 then
    gap = 4
    row_h = math.floor((buttons_y - 16 - y - gap * (shown - 1)) / shown)
  end
  local w = room.width - m * 2
  local compact = row_h < 55
  local name = compact and 16 or (row_h >= 80 and 22 or 20)
  for i = 1, shown do
    local f = F.list[i]
    local ry = y + (i - 1) * (row_h + gap)
    gfx.rect(m, ry, w, row_h, C.surface)
    F.outline(m, ry, w, row_h, 1, C.divider)
    local single_line = row_h < 38
    local pad = compact and 4 or 7
    local mw = single_line and 0 or math.floor((row_h - pad * 2) * 1.4)
    if not single_line then F.mark(f, m + pad, ry + pad, mw, row_h - pad * 2) end
    local tx = single_line and m + 12 or m + pad + mw + 18
    local text_y = single_line and ry + (row_h - name) / 2 or ry + (compact and 1 or row_h * 0.18)
    local name_w = single_line and math.floor(w * 0.29) or w - (tx - m) - 160
    gfx.text(f.label, tx, text_y, { size = name, bold = true, color = F.ink(C.text, C.surface), max_w = name_w })
    local detail_x = single_line and tx + name_w + 12 or tx
    local detail_y = single_line and text_y + 1 or text_y + name + (compact and 0 or 8)
    gfx.text(detail(f), detail_x, detail_y, { size = compact and 13 or name - 2, color = F.ink(C.secondary, C.surface, true), max_w = w - (detail_x - m) - (single_line and 130 or 160) })
    local chip = F.tile(f)
    local chip_size = single_line and 14 or 18
    local cw = gfx.measure(chip, chip_size, true) + 24
    F.chip(chip, m + w - cw - 16, ry + (row_h - (single_line and 21 or 30)) / 2, chip_size, C.surface)
  end

  S.buttons(m, buttons_y, BUTTONS, focus)
  local later = "Change any of this later in Settings."
  local _, lh = gfx.measure(later, 20)
  gfx.text(later, m, buttons_y + (48 - lh) / 2, { size = 20, color = F.ink(C.secondary, C.background, true), max_w = room.width - m * 2, align = "right" })
  S.footer(lay, "D-pad move  ·  A finish  ·  B back")
  painted = { focus = focus, generation = generation, w = room.width, h = room.height }
  gfx.paint({ { "c", C.background } })
end
