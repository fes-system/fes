-- First-run setup, step 3: storage and updates. FES grows the data
-- partition to fill the card as setup starts (a downloaded image is smaller
-- than the card), then this step picks the update lane and brings the kit
-- up to date one piece at a time: kit software, then the system image,
-- then what is installed. S.status() says what each piece is
-- doing and what the update button does next. An update that restarts the
-- kit brings setup back to this step.

local S = require "setup"

local st = S.status()

local LANES = {
  stable = "Stable",
  nightly = "Nightly",
  experimental = "Experimental",
}

local function lane_button()
  return { label = "Lane: " .. (LANES[st.channel] or "Stable"), action = "setup_channel" }
end

local function buttons()
  local list = {}
  if st.next ~= "" then
    list[#list + 1] = { label = st.next_label, action = "setup_update" }
  end
  list[#list + 1] = { label = "Continue", action = "setup_continue" }
  list[#list + 1] = lane_button()
  list[#list + 1] = { label = "Back", action = "setup_back" }
  return list
end

local F = S.focus(buttons)

-- A row of buttons, as a string, so update can tell when it changed.
local function shape()
  local parts = {}
  for _, b in ipairs(buttons()) do parts[#parts + 1] = b.label end
  return table.concat(parts, "|")
end
local last = shape()
local had_update = st.next ~= ""

function load()
  S.prepare(S.grid(), buttons())
  F.publish()
end

function update()
  st = S.status()
  local now = shape()
  if now == last then return end
  -- Focus goes to the first button when the update button comes or goes:
  -- the update while there is one, else Continue.
  local has = st.next ~= ""
  if has ~= had_update then F.at = 1 end
  had_update, last = has, now
  S.prepare(S.grid(), buttons())
  F.publish()
end

function on_input(cmd) return F.input(cmd) end
function on_hover(id) F.hit(id) end
function on_activate(id) F.hit(id) end

local CHIPS = {
  checking = "CHECKING", current = "UP TO DATE", available = "UPDATE", pending = "WAITING",
  staged = "RESTART", busy = "WORKING", failed = "FAILED", none = "NONE",
  growing = "GROWING", full = "DONE", later = "LATER", restart = "RESTART",
}

local function row(g, x, y, w, heading, state, line)
  if not line or line == "" then return y end
  local chip = CHIPS[state] or string.upper(state or "")
  return S.status_row(g, x, y, w, chip, heading .. "  ·  " .. line, state == "current" or state == "full")
end

local function draw_screen()
  local g = S.grid()
  local t = room.theme
  local x, y, w = g.left, g.top, g.right - g.left
  S.frame(g, room.title, "A Choose   B Back   D-pad Move")
  local title = "LET'S UPDATE YOUR KIT"
  if st.next == "" then
    local waiting = st.kit_software == "pending" or st.os_image == "pending"
    title = waiting and "AN UPDATE IS ON ITS WAY" or "YOUR KIT IS UP TO DATE"
  end
  y = S.title(g, title, x, y, w)
  y = S.text(g, "Stable gets tested releases. Nightly gets each day's tested build first, and changes more often.", x, y, w, { color = t.secondary, dim = true }) + 6
  y = row(g, x, y, w, "Storage", st.storage, st.storage_text)
  y = row(g, x, y, w, "Kit software", st.kit_software, st.kit_software_text)
  y = row(g, x, y, w, "System image", st.os_image, st.os_image_text)
  y = row(g, x, y, w, "Installed", st.cores, st.cores_text)
  if st.note and st.note ~= "" then
    y = S.text(g, st.note, x, y + 4, w, { color = t.secondary, max_lines = 2 })
  end
  S.buttons(g, x, g.bottom - S.BUTTON_H, buttons(), F.at)
end

-- An unchanged screen keeps the frame already presented.
function draw()
  if S.reuse(F.at .. "|" .. S.status_key(st)) then return end
  draw_screen()
  S.painted()
end
