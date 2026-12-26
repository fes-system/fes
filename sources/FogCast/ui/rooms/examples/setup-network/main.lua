-- First-run setup, step 2: the wired network. FES opens this step only when
-- the kit has no address (the image asks for one by DHCP), so it says what
-- it sees and keeps looking. Continue appears once an address arrives;
-- Continue offline skips the Update step, and Home works with what is on
-- the card.

local S = require "setup"
local retro = require "retro"

local st = S.status()

local function buttons()
  if st.network == "connected" then
    return { { label = "Continue", action = "setup_continue" }, { label = "Back", action = "setup_back" } }
  end
  if st.static_address then
    return {
      { label = "Continue offline", action = "setup_offline" },
      { label = "Set a static address", action = "setup_static" },
      { label = "Back", action = "setup_back" },
    }
  end
  return { { label = "Continue offline", action = "setup_offline" }, { label = "Back", action = "setup_back" } }
end

local F = S.focus(buttons)

function load()
  S.prepare(S.grid(), buttons())
  F.publish()
end

function update()
  local now = S.status()
  local changed = now.network ~= st.network or now.static_address ~= st.static_address
  st = now
  if changed then
    F.at = 1
    F.publish()
  end
end

function on_input(cmd) return F.input(cmd) end
function on_hover(id) F.hit(id) end
function on_activate(id) F.hit(id) end

local HEADINGS = {
  connected = "YOU'RE CONNECTED",
  waiting = "WAITING FOR AN ADDRESS",
  down = "PLUG IN A NETWORK CABLE",
  none = "NO NETWORK PORT FOUND",
}

local LINES = {
  connected = "Your FES has an address. Continue to check for updates.",
  waiting = "The cable is in, and your FES is asking your router for an address. This usually takes a few seconds.",
  down = "Connect the network port on your FES to your router. It finds the network by itself once the cable is in.",
  none = "This FES has no wired network port it can use.",
}

local function draw_screen()
  local g = S.grid()
  local t = room.theme
  local x, y, w = g.left, g.top, g.right - g.left
  S.frame(g, room.title, "A Choose   B Back   D-pad Move")
  local state = st.network or "down"
  y = S.title(g, HEADINGS[state] or HEADINGS.down, x, y, w)
  y = S.text(g, LINES[state] or LINES.down, x, y, w) + 8
  local chip = state == "connected" and "CONNECTED" or (state == "waiting" and "WAITING" or "NOT CONNECTED")
  local line = state == "connected" and ("Wired  ·  " .. (st.address or "")) or "Wired  ·  no address yet"
  y = S.status_row(g, x, y, w, chip, line, state == "connected") + 8
  if state ~= "connected" then
    local note = "Without a network, setup skips updates and new systems. Home still plays what is on the card, and Settings > Updates checks again later."
    local nh = #S.wrap(g, note, w - 12) * 13 + 24
    local ty = S.panel(g, x, y, w, nh, "NO NETWORK?")
    S.text(g, note, x + 6, ty, w - 12, { on = "raised" })
  end
  S.buttons(g, x, g.bottom - S.BUTTON_H, buttons(), F.at)
end

-- An unchanged screen keeps the frame already presented.
function draw()
  if S.reuse(F.at .. "|" .. S.status_key(st)) then return end
  draw_screen()
  S.painted()
end
