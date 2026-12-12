-- First-run setup, step 1 (#1345): what FES is, the computers, and
-- what is built in. Continue goes to the next step and Skip setup goes
-- straight to Home, which then shows what is still to do. FES moves
-- between the steps on the setup_* launcher actions this room publishes.

local F = require "families"
local S = require "setup"
local C = F.colors

local BUTTONS = {
  { prompt = "A", label = "Continue", filled = true, action = "setup_continue" },
  { label = "Skip setup", action = "setup_skip" },
}
local NEXT = "Next: your controller, then where your games are. It takes a couple of minutes."
local SKIP = "Skip goes straight to Home. Home shows what is still to do, and Settings › About & help › Run setup again brings this back."

local focus = 1

local function publish()
  local b = BUTTONS[focus]
  destination.set{ kind = "action", action = b.action, label = b.label, status = b.label }
end

function load() publish() end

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

local painted = nil

function draw()
  if room.presented and painted and painted.focus == focus and painted.w == room.width and painted.h == room.height and gfx.reuse() then
    return
  end
  local lay = S.layout()
  local m = lay.margin
  S.header(lay, room.title)
  local left_w = math.floor((room.width - m * 3) * 0.48)
  local y = lay.top
  local compact = room.height < 600
  local big = compact and 28 or (room.height >= 648 and 40 or 34)
  local body = compact and 17 or (room.height >= 648 and 24 or 21)
  local text_bg = F.ink(C.text, C.background)
  local sec_bg = F.ink(C.secondary, C.background, true)
  local text_raised = F.ink(C.text, C.raised)
  gfx.text("Welcome to FES", m, y, { size = big, bold = true, color = text_bg })
  y = y + math.floor(big * 1.5)
  local intro = compact and "Classic home and personal computers, rebuilt in this kit." or "FES turns this kit into classic home and personal computers, rebuilt in its chip."
  y = S.text(intro, m, y, left_w, body, text_bg)
  y = y + (compact and 8 or 12)
  local note = compact and "Some computers include firmware. Others and your games need your own files. No network or computer is needed to start." or "Some computers have their built-in software (firmware) included. For the others, and for your games, you use your own files. You don't need a network or a computer to start."
  local note_size = compact and 14 or body - 4
  local pad = compact and 12 or 20
  local lines = S.wrap(note, note_size, left_w - pad * 2)
  local note_h = #lines * math.floor(note_size * 1.35) + (compact and 16 or 24)
  gfx.rect(m, y, left_w, note_h, C.raised)
  F.outline(m, y, left_w, note_h, 2, C.divider)
  S.text(note, m + pad, y + (compact and 8 or 12), left_w - pad * 2, note_size, text_raised)
  y = y + note_h + (compact and 8 or 14)
  local hint = focus == 2 and SKIP or NEXT
  if compact then
    hint = focus == 2 and "Skip goes straight to Home. Finish setup there or run it again from Settings." or "Continue to see which computers are ready."
  end
  S.text(hint, m, y, left_w, note_size, sec_bg)

  -- The six default families, two columns, each name outside its mark.
  -- Other experimental cores do not become part of the introduction when
  -- Show all cores is enabled.
  local gx = m * 2 + left_w
  local gw = room.width - m - gx
  local shown = math.min(6, #F.list)
  local rows = math.ceil(shown / 2)
  local gap = compact and 10 or 16
  local name = compact and 16 or (room.height >= 648 and 20 or 18)
  local cell_w = (gw - gap) / 2
  local cell_h = (lay.bottom - 24 - lay.top - gap * (rows - 1)) / rows
  local mark_h = cell_h - name - 28
  for i = 1, shown do
    local f = F.list[i]
    local cx = gx + ((i - 1) % 2) * (cell_w + gap)
    local cy = lay.top + math.floor((i - 1) / 2) * (cell_h + gap)
    F.plain_mark(f, cx, cy, cell_w, mark_h)
    gfx.text(f.label, cx, cy + mark_h + 6, { size = name, bold = true, color = text_bg, max_w = cell_w })
  end

  S.buttons(m, lay.bottom - 24 - 48, BUTTONS, focus)
  S.footer(lay, "D-pad move  ·  A continue  ·  Keyboard: arrows and Enter")
  painted = { focus = focus, w = room.width, h = room.height }
  gfx.paint({ { "c", C.background } })
end
