-- First-run setup, step 4: how to go on. Get me playing walks through the
-- guided steps (your games, then the systems they need); Set up myself goes straight to
-- Ready, and Settings, Systems and Get More do the rest later.

local S = require "setup"
local retro = require "retro"

local CHOICES = {
  {
    label = "Get me playing", action = "setup_guided", heading = "GET ME PLAYING",
    lines = {
      "Tell FES where your games are.",
      "FES finds them and ticks the systems they need.",
      "Ready lists what you can play and which machines still need your system files.",
    },
  },
  {
    label = "Set up myself", action = "setup_manual", heading = "SET UP MYSELF",
    lines = {
      "Go straight to Ready, then Home.",
      "Add systems from Get More, games from Settings > Games folders or the FES web page, and change picture and sound in Settings.",
    },
  },
}

local function buttons()
  return { CHOICES[1], CHOICES[2], { label = "Back", action = "setup_back" } }
end

local F = S.focus(buttons)

function load()
  S.prepare(S.grid(), buttons())
  F.publish()
end

function on_input(cmd) return F.input(cmd) end
-- A choice's panel focuses its button.
local function hit(id)
  local n = tonumber(string.match(id or "", "^choice:(%d+)$"))
  if n then id = "button:" .. n end
  F.hit(id)
end
function on_hover(id) hit(id) end
function on_activate(id) hit(id) end

local function draw_screen()
  local g = S.grid()
  local t = room.theme
  local x, y, w = g.left, g.top, g.right - g.left
  S.frame(g, room.title, "A Choose   B Back   D-pad Move")
  y = S.title(g, "HOW DO YOU WANT TO START?", x, y, w)
  y = S.text(g, "Either way, you can change everything later.", x, y, w, { color = t.secondary, dim = true }) + 6
  local buttons_y = g.bottom - S.BUTTON_H
  local cw = math.floor((w - 10) / 2)
  -- Both panels take the taller one's text, and no more than the room.
  local ch = 0
  for _, c in ipairs(CHOICES) do
    local h = 24
    for _, line in ipairs(c.lines) do h = h + #S.wrap(g, "- " .. line, cw - 12) * 13 + 3 end
    ch = math.max(ch, h)
  end
  ch = math.min(ch, buttons_y - 10 - y)
  for i, c in ipairs(CHOICES) do
    local cx = x + (i - 1) * (cw + 10)
    local ty = S.panel(g, cx, y, cw, ch, c.heading)
    for _, line in ipairs(c.lines) do
      ty = S.text(g, "- " .. line, cx + 6, ty, cw - 12, { on = "raised" }) + 3
    end
    retro.hit(g, "choice:" .. i, cx, y, cw, ch)
    if F.at == i then retro.focus(g, cx, y, cw, ch) end
  end
  S.buttons(g, x, buttons_y, buttons(), F.at)
end

-- An unchanged screen keeps the frame already presented.
function draw()
  if S.reuse(tostring(F.at)) then return end
  draw_screen()
  S.painted()
end
