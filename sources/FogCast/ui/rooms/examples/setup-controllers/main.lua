-- First-run setup, step 1: controls. Find the player's pad, let them try
-- its buttons, and swap A and B if they feel the wrong way round. A
-- keyboard works everywhere and a mouse works in the games that use one, so
-- neither needs a step. FES lists the kit's pads in room.pads(): it makes the first pad
-- Player 1 and the second Player 2 as they attach. A Bluetooth pad pairs on
-- its own when its pairing button is held, so this step only says how.
-- Mapping a pad button by button is Settings › Controllers, which the
-- controllers action opens over this room and closes back to it. Skip setup
-- goes straight to Home, which then shows what is still to do.

local S = require "setup"
local retro = require "retro"

local WAITING_BUTTONS = {
  { label = "Continue with keyboard", action = "setup_continue" },
  { label = "Skip setup", action = "setup_skip" },
}

local focus = 1
local pads, gen = {}, 0
-- shown is the pad the picture follows: the last one to press a button.
local shown = 1

local sources = { "south", "east", "west", "north", "l", "r", "select", "start" }
local natural_sends = {
  south = "A", east = "B", west = "X", north = "Y",
  l = "L", r = "R", select = "Select", start = "Start",
}
local swapped_sends = {
  south = "B", east = "A", west = "X", north = "Y",
  l = "L", r = "R", select = "Select", start = "Start",
}

-- Show the physical glyph for a logical control when the profile identifies
-- one. A step-by-step mapping has no reliable printed glyph, so use its
-- logical name instead.
local function control_glyph(p, control)
  if p.mapped then return control end
  local own = control == "A" and "south" or control == "B" and "east" or nil
  if own and p.sends[own] == control and p.glyphs[own] and p.glyphs[own] ~= "" then
    return p.glyphs[own]
  end
  for _, source in ipairs(sources) do
    if p.sends[source] == control and p.glyphs[source] and p.glyphs[source] ~= "" then
      return p.glyphs[source]
    end
  end
  return control
end

local function confirm_back()
  local p = pads[1]
  return control_glyph(p, "A"), control_glyph(p, "B")
end

-- legend draws the footer with the pad's own glyphs. Prompt glyphs take the
-- font size of their face, and the terminal face is drawn twice the size of
-- the pixel face, so each glyph goes in the pixel face beside its words.
local function legend(g, parts)
  local x = 8
  for _, part in ipairs(parts) do
    if part.glyph then
      retro.text(g, part.glyph, x, g.h - 14, { face = "pixel", on = "footer_bar" })
      x = x + retro.measure(g, part.glyph, 8, "pixel") + 4
    end
    retro.text(g, part.text, x, g.h - 15, { on = "footer_bar" })
    x = x + retro.measure(g, part.text, 8) + 14
  end
end

local function buttons()
  if #pads == 0 then return WAITING_BUTTONS end
  local p = pads[1]
  return {
    { label = "Continue", action = "setup_continue" },
    { label = p.swap_ab and "Swap A / B: on" or "Swap A / B", action = "setup_swap_ab" },
    { label = "Controller settings", action = "controllers" },
    { label = "Skip setup", action = "setup_skip" },
  }
end

local function publish()
  local list = buttons()
  focus = math.max(1, math.min(focus, #list))
  local b = list[focus]
  destination.set{ kind = "action", action = b.action, label = b.label, status = b.label }
end

local function any_pressed(p)
  return next(p.pressed) ~= nil
end

local function refresh()
  local list, g = room.pads()
  if g == gen then return false end
  local before = #pads
  pads, gen = list, g
  for i, p in ipairs(pads) do
    if any_pressed(p) then shown = i end
  end
  if shown > #pads then shown = 1 end
  -- The first pad to arrive puts focus on Continue.
  if before == 0 and #pads > 0 then focus = 1 end
  publish()
  return true
end

function load()
  refresh()
  publish()
end

function update() refresh() end

function on_input(cmd)
  local list = buttons()
  if cmd == "left" or cmd == "up" then
    focus = math.max(1, focus - 1)
  elseif cmd == "right" or cmd == "down" then
    focus = math.min(#list, focus + 1)
  else
    return false
  end
  publish()
  return true
end

local function focus_hit(id)
  local n = tonumber(string.match(id or "", "^button:(%d+)$"))
  if not n or not buttons()[n] then return end
  focus = n
  publish()
end
function on_hover(id) focus_hit(id) end
function on_activate(id) focus_hit(id) end

local LAYOUTS = { xbox = "Xbox layout", playstation = "PlayStation layout", nintendo = "Nintendo layout", generic = "Standard layout" }

local function has_sends(p, expected)
  for source, target in pairs(expected) do
    if p.sends[source] ~= target then return false end
  end
  return true
end

-- One line on how FES reads a pad.
local function reads(p)
  local parts = { p.bluetooth and "Bluetooth" or "Wired", LAYOUTS[p.family] or LAYOUTS.generic }
  if p.mapped then
    parts[#parts + 1] = "mapped step by step"
  elseif has_sends(p, swapped_sends) then
    parts[#parts + 1] = "A and B swapped"
  elseif has_sends(p, natural_sends) then
    parts[#parts + 1] = p.recognised and "buttons as printed" or "not in FES's pad list"
  else
    parts[#parts + 1] = "custom button mapping"
  end
  return table.concat(parts, "  ·  ")
end

-- A row of the player list: a badge, a name and a detail line, on a
-- bevelled plate.
local function player_row(g, x, y, w, h, badge, name, detail, muted, tested)
  local t = room.theme
  retro.bevel(g, x, y, w, h)
  local bw = math.max(26, retro.measure(g, badge, 8, t.title_face) + 8)
  local fill = muted and t.bevel_dark or t.highlight
  retro.rect(g, x + 4, y + 4, bw, 12, fill)
  retro.text(g, badge, x + 8, y + 6, { title = true, color = muted and t.bevel_light or t.on_accent, on = fill })
  local tx = x + bw + 10
  local avail = x + w - 6 - tx
  local name_w = avail
  if tested then
    local cw = S.chip(g, "TESTED", x + w - 6, y + 4, t.highlight)
    name_w = avail - cw - 6
  end
  retro.text(g, retro.fit(g, name, name_w), tx, y + 2, { color = t.on_accent, on = "raised", dim = muted })
  retro.text(g, retro.fit(g, detail, avail), tx, y + 16, { color = t.on_accent, on = "raised", dim = true })
end

-- The pad picture in x, y, w, h (logical pixels), with p's held buttons
-- lit. p is nil while no pad is attached. Returns the y below it.
local function pad_picture(g, x, y, w, h, p)
  local t = room.theme
  local held = p and p.pressed or {}
  local body, key = t.label_bar, t.bevel_light
  local function tone(name, base) return held[name] and t.highlight or base end
  local bw = math.floor(math.min(w, h * 2.3))
  local bh = math.floor(bw * 0.3)
  local bx = x + math.floor((w - bw) / 2)
  local by = y + math.floor(bh * 0.15)
  -- Shoulders, then the body and the stepped grips.
  local sw, sh = math.floor(bw * 0.17), math.max(2, math.floor(bh * 0.12))
  retro.rect(g, bx + math.floor(bw * 0.13), by - sh, sw, sh, tone("l", t.secondary))
  retro.rect(g, bx + bw - math.floor(bw * 0.13) - sw, by - sh, sw, sh, tone("r", t.secondary))
  retro.rect(g, bx + math.floor(bw * 0.08), by, bw - math.floor(bw * 0.16), bh, body)
  retro.rect(g, bx, by + math.floor(bh * 0.25), bw, math.floor(bh * 0.75), body)
  local gw, gh = math.floor(bw * 0.3), math.floor(bh * 0.5)
  for k = 0, 3 do
    local inset = k * math.max(1, math.floor(gw / 12))
    local step = math.floor(gh / 4)
    retro.rect(g, bx + inset, by + bh + k * step, gw - inset * 2, step + 1, body)
    retro.rect(g, bx + bw - gw + inset, by + bh + k * step, gw - inset * 2, step + 1, body)
  end
  -- The D-pad: a cross whose arms light one by one.
  local dc, dcy = bx + math.floor(bw * 0.22), by + math.floor(bh * 0.6)
  local arm = math.max(3, math.floor(bh * 0.2))
  local th_ = arm
  retro.rect(g, dc - math.floor(th_ / 2), dcy - math.floor(th_ / 2), th_, th_, key)
  retro.rect(g, dc - math.floor(th_ / 2), dcy - math.floor(th_ / 2) - arm, th_, arm, tone("up", key))
  retro.rect(g, dc - math.floor(th_ / 2), dcy + math.ceil(th_ / 2), th_, arm, tone("down", key))
  retro.rect(g, dc - math.floor(th_ / 2) - arm, dcy - math.floor(th_ / 2), arm, th_, tone("left", key))
  retro.rect(g, dc + math.ceil(th_ / 2), dcy - math.floor(th_ / 2), arm, th_, tone("right", key))
  -- Select and Start.
  local mw, mh = math.max(4, math.floor(bw * 0.06)), math.max(2, math.floor(bh * 0.07))
  retro.rect(g, bx + math.floor(bw * 0.44) - mw, dcy - math.floor(mh / 2), mw, mh, tone("select", t.secondary))
  retro.rect(g, bx + math.floor(bw * 0.56), dcy - math.floor(mh / 2), mw, mh, tone("start", t.secondary))
  -- The face buttons, each a plate with the pad's own glyph.
  local fc, step = bx + math.floor(bw * 0.76), math.max(7, math.floor(bh * 0.24))
  local r = math.max(4, math.floor(step * 0.6))
  local glyphs = p and p.glyphs or {}
  local own = { north = "Y", south = "A", west = "X", east = "B" }
  for _, f in ipairs({ { "north", 0, -1 }, { "south", 0, 1 }, { "west", -1, 0 }, { "east", 1, 0 } }) do
    local cx, cy = fc + f[2] * step, dcy + f[3] * step
    local fill = tone(f[1], key)
    retro.rect(g, cx - r, cy - r + 1, r * 2, r * 2 - 2, fill)
    retro.rect(g, cx - r + 1, cy - r, r * 2 - 2, r * 2, fill)
    local label = own[f[1]]
    if glyphs[f[1]] and glyphs[f[1]] ~= "" and not p.mapped then label = glyphs[f[1]] end
    local lw = retro.measure(g, label, 8, "pixel")
    retro.text(g, label, cx - math.floor(lw / 2), cy - 4, { face = "pixel", color = t.on_accent, on = fill })
  end
  return by + bh + gh
end

-- What the player just pressed, or nil.
local function pressed_line(p)
  local order = { "south", "east", "west", "north", "l", "r", "select", "start" }
  for _, name in ipairs(order) do
    if p.pressed[name] then
      local line = p.glyphs[name] .. " pressed"
      local own = ({ south = "A", east = "B", west = "X", north = "Y", l = "L", r = "R", select = "Select", start = "Start" })[name]
      if p.sends[name] and p.sends[name] ~= own then
        line = line .. "  ·  FES reads " .. p.sends[name]
      end
      return line
    end
  end
  for _, dir in ipairs({ "up", "down", "left", "right" }) do
    if p.pressed[dir] then return p.glyphs.dpad .. " " .. dir end
  end
  return nil
end

-- A line on a plate: the selection colours when lit, else a dark plate.
-- The pixel face keeps a pad's prompt glyphs at the size of the words.
local function plate(g, text, x, y, lit)
  local t = room.theme
  local w = retro.measure(g, text, 8, "pixel") + 10
  if lit then
    retro.select_bar(g, x, y, w, 14)
  else
    retro.rect(g, x, y, w, 14, t.label_bar)
  end
  retro.text(g, text, x + 5, y + 3, { face = "pixel", color = lit and t.on_accent or t.text, on = lit and "highlight" or "label_bar" })
  return 14
end

local function draw_screen()
  local g = S.grid()
  local t = room.theme
  local list = buttons()
  local left_w = math.floor((g.right - g.left) * 0.46)
  local x, y = g.left, g.top
  local px = g.left + left_w + 12
  local pw = g.right - px
  local buttons_y = g.bottom - S.BUTTON_H
  -- The heading runs the full width, so both columns start below it.
  local top = g.top + 24
  local ph = buttons_y - 8 - top

  if #pads == 0 then
    -- The bar names what Enter does now: the button the focus is on.
    S.frame(g, room.title, "Enter " .. ((list[focus] and list[focus].label) or "Continue with keyboard"))
    y = S.title(g, "PICK UP A CONTROLLER", x, y, g.right - g.left)
    y = S.text(g, "Plug in a USB pad, or switch on a Bluetooth pad. FES names it and makes it Player 1.", x, y, left_w)
    y = y + 4
    y = S.text(g, "No pad? The keyboard works everywhere: arrows move and Enter chooses. A mouse works in the games that use one.", x, y, left_w, { color = t.secondary, dim = true })
    y = y + 8
    local note = "Hold the pairing button of a Bluetooth pad, keyboard or mouse until its light flashes. FES pairs it by itself while setup is open. Ones paired before connect when switched on."
    local nh = #retro.wrap(g, note, left_w - 12, t.body_face) * 13 + 24
    local ty = S.panel(g, x, y, left_w, nh, "BLUETOOTH?")
    S.text(g, note, x + 6, ty, left_w - 12, { on = "raised" })

    local iy = S.panel(g, px, top, pw, ph, "TRY YOUR BUTTONS")
    local bottom = pad_picture(g, px + 10, iy + 10, pw - 20, math.floor((ph - 30) * 0.6), nil)
    local cy = bottom + 10
    plate(g, "Waiting", px + 10, cy, false)
    S.text(g, "Listening on USB and Bluetooth…", px + 10, cy + 20, pw - 20, { on = "raised" })
    S.buttons(g, x, buttons_y, list, focus)
    return
  end

  local ok, back = confirm_back()
  S.frame(g, room.title, "")
  legend(g, { { glyph = ok, text = "Choose" }, { glyph = back, text = "Back" }, { text = "D-pad Move" } })
  local players, taken = 0, {}
  for _, p in ipairs(pads) do
    if p.player > 0 then players, taken[p.player] = players + 1, true end
  end
  -- The one player a lone pad is not: a pad that stays Player 2 after
  -- Player 1's pad leaves still leaves room for Player 1.
  local missing = taken[1] and 2 or 1
  local title = "YOUR CONTROLLER IS READY"
  if players == 1 then title = "PLAYER " .. (3 - missing) .. " IS READY" end
  if players >= 2 then title = "PLAYERS 1 AND 2 ARE READY" end
  y = S.title(g, title, x, y, g.right - g.left)
  local row_h, gap = 32, 6
  local rows = {}
  for _, p in ipairs(pads) do
    rows[#rows + 1] = { badge = p.player > 0 and ("P" .. p.player) or "MENU", name = p.name ~= "" and p.name or "Gamepad", detail = reads(p), tested = p.tested }
  end
  if players == 1 then
    rows[#rows + 1] = { badge = "P" .. missing, name = "Add Player " .. missing, detail = "Plug in or switch on another pad", muted = true }
  end
  rows[#rows + 1] = { badge = "KEY", name = "Keyboard", detail = "Works everywhere, alongside your pads", muted = true }
  local room_for = math.floor((buttons_y - 8 - y + gap) / (row_h + gap))
  for i = 1, math.min(#rows, room_for) do
    local r = rows[i]
    player_row(g, x, y, left_w, row_h, r.badge, r.name, r.detail, r.muted, r.tested)
    y = y + row_h + gap
  end

  local p = pads[shown] or pads[1]
  local heading = "TRY YOUR BUTTONS"
  if #pads > 1 then heading = heading .. "  " .. (p.player > 0 and ("P" .. p.player) or "MENU") end
  local iy = S.panel(g, px, top, pw, ph, heading)
  local bottom = pad_picture(g, px + 10, iy + 10, pw - 20, math.floor(ph * 0.38), p)
  local cy = bottom + 8
  local line = pressed_line(p)
  local ch = plate(g, line or "Press any button", px + 10, cy, line ~= nil)
  local hint = "Buttons the wrong way round? Swap A / B here. To change any button, use Controller settings, now or later in Settings."
  if not p.recognised and not p.mapped then
    hint = "FES doesn't know this pad yet, so it guesses its layout. If the buttons are wrong, Controller settings maps them one by one."
  end
  local lines = math.max(1, math.floor((buttons_y - 12 - (cy + ch + 6)) / 13))
  S.text(g, hint, px + 10, cy + ch + 6, pw - 20, { on = "raised", max_lines = lines })
  S.buttons(g, x, buttons_y, list, focus)
end

-- An unchanged screen keeps the frame already presented.
function draw()
  if S.reuse(focus .. "|" .. gen .. "|" .. shown .. "|" .. #pads) then return end
  draw_screen()
  S.painted()
end
