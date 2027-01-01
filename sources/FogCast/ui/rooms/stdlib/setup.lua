-- First-run setup chrome in Home's late-90s look: the header with
-- the steps as tabs, the bevelled panels, the button row, the footer legend
-- and wrapped copy. Each setup screen is its own room (destination_panel =
-- "none"); FES moves between them on the setup_* launcher actions and
-- reports the position in room.setup.
--
-- Everything here is in retro's logical pixels (see retro.lua): 640×360 at
-- 1280×720, never less than 512×300.

local retro = require "retro"

local M = {}

-- The header tabs, and the tab each step id sits under: the Start fork
-- sits under GAMES, the step it leads to.
local TABS = { "CONTROLS", "NETWORK", "UPDATE", "GAMES", "SYSTEMS", "READY" }
local TAB_OF = { controllers = 1, network = 2, update = 3, start = 4, folders = 4, systems = 5, ready = 6 }

local function th() return room.theme or {} end

-- The logical grid, with the content box between header and footer.
function M.grid()
  local g = retro.grid()
  g.left, g.right = 12, g.w - 12
  g.top, g.bottom = 28, g.h - 24
  return g
end

local function kit_name()
  return room.kit_name and room.kit_name() or ""
end
function M.kit_name()
  return kit_name()
end

-- Setup screens are mostly still, and a kit's first draw of one can miss
-- the frame budget. reuse(key) keeps the frame already presented while key
-- (with the size, theme, kit name and focus blink) is unchanged; a draw
-- that goes on ends with painted(), so even a slow first frame is
-- presented and the next unchanged draw reuses it.
local painted_key
function M.reuse(key)
  local parts = { key or "", room.width, room.height, th().background or "", kit_name(), tostring(retro.cursor_on()) }
  local now = table.concat(parts, "|")
  if room.presented and painted_key == now and gfx.reuse() then return true end
  painted_key = now
  return false
end

function M.painted()
  gfx.paint({ { "c", th().background } })
end

-- The background, the header (FES, SETUP and the six tabs, the open
-- step's on the selection bar) and the footer with legend and the kit name.
-- Outside setup the header names the screen instead of SETUP and the steps.
function M.frame(g, title, legend)
  gfx.clear(th().background)
  M.chrome(g, title, legend)
end

-- frame without the clear, for a room that draws it as a gfx.segment run
-- and paints the clear itself.
function M.chrome(g, title, legend)
  local t = th()
  retro.background(g)
  retro.rect(g, 0, 0, g.w, 20, t.header_bar)
  retro.rect(g, 0, 20, g.w, 1, t.secondary)
  retro.text(g, "FES", 8, 6, { title = true, color = t.highlight, on = "header_bar" })
  local open = TAB_OF[room.setup.id or ""]
  local x = 104
  if not open then
    -- Outside setup (Settings › Games folders) the header is just the screen.
    retro.text(g, string.upper(title or ""), 44, 6, { title = true, color = t.secondary, on = "header_bar" })
  else
    retro.text(g, "SETUP", 44, 6, { title = true, color = t.secondary, on = "header_bar" })
    -- Every tab is named when they all fit. Otherwise the open tab keeps
    -- its name and the others show only their number, so the step on screen
    -- is always named (6 READY, not a bare 6, on a narrow screen).
    local function width(label) return retro.measure(g, label, 8, t.title_face) + 12 end
    local total = 0
    for i, name in ipairs(TABS) do total = total + width(i .. " " .. name) + 6 end
    local named = x + total - 6 <= g.w - 4
    for i, name in ipairs(TABS) do
      local label = (named or i == open) and (i .. " " .. name) or tostring(i)
      local w = width(label)
      if i == open then
        retro.select_bar(g, x - 6, 3, w, 14)
        retro.text(g, label, x, 6, { title = true, color = t.on_accent, on = "highlight" })
      else
        retro.text(g, label, x, 6, { title = true, color = t.bevel_light, on = "header_bar", dim = true })
      end
      x = x + w + 6
    end
  end
  retro.footer(g, legend or "", kit_name())
end

-- A heading in the pixel face at double size; returns the y below it.
function M.title(g, str, x, y, max_w)
  local t = th()
  retro.text(g, str, x, y, { title = true, size = 16, color = t.highlight, on = "background", max_w = max_w })
  return y + 24
end

-- A bevelled panel, with an optional dark label bar and heading. Returns the
-- y inside it where content starts.
function M.panel(g, x, y, w, h, heading)
  local t = th()
  retro.bevel(g, x, y, w, h)
  if not heading or heading == "" then return y + 6 end
  retro.rect(g, x + 2, y + 2, w - 4, 12, t.label_bar)
  -- A heading wider than its bar ends in "..." rather than running past
  -- the panel's edge.
  heading = retro.fit(g, heading, w - 12, t.title_face or "bold")
  retro.text(g, heading, x + 6, y + 4, { title = true, color = t.secondary, on = "label_bar" })
  return y + 18
end

-- retro.wrap, remembered by scale, face, width, line limit and text: the
-- setup screens wrap the same few paragraphs on every redraw. Rooms call
-- it from load and on_resize so a draw finds every paragraph wrapped.
local wrapped, wrapped_n = {}, 0
function M.wrap(g, str, w, max_lines)
  local face = th().body_face or ""
  local key = g.scale .. "|" .. face .. "|" .. w .. "|" .. (max_lines or 0) .. "|" .. (str or "")
  local lines = wrapped[key]
  if not lines then
    if wrapped_n >= 128 then wrapped, wrapped_n = {}, 0 end
    lines = retro.wrap(g, str or "", w, th().body_face, max_lines)
    wrapped[key] = lines
    wrapped_n = wrapped_n + 1
  end
  return lines
end

-- Wrapped body text in the terminal face; returns the y below it. on is the
-- surface under it ("background" by default).
function M.text(g, str, x, y, w, opts)
  opts = opts or {}
  local t = th()
  local on = opts.on or "background"
  local color = opts.color or (on == "raised" and t.on_accent or t.text)
  local step = opts.step or 13
  local lines = M.wrap(g, str, w, opts.max_lines)
  for _, line in ipairs(lines) do
    retro.text(g, line, x, y, { color = color, on = on, dim = opts.dim })
    y = y + step
  end
  return y
end

-- prepare measures what frame and buttons will draw (the step tabs and
-- the button labels) so the next draw finds them measured. Rooms call it
-- from load and on_resize with their buttons.
function M.prepare(g, list)
  local t = th()
  if TAB_OF[room.setup.id or ""] then
    for i, name in ipairs(TABS) do
      retro.measure(g, i .. " " .. name, 8, t.title_face)
      retro.measure(g, tostring(i), 8, t.title_face)
    end
  end
  for _, b in ipairs(list or {}) do
    retro.measure(g, b.label, 8, t.title_face)
  end
end

-- room.setup_status() with every line present: "" where the launcher
-- gives none (outside setup, or off a kit).
local STATUS_KEYS = { "network", "address", "storage", "storage_text", "channel", "kit_software",
  "kit_software_text", "os_image", "os_image_text", "cores", "cores_text", "next", "next_label", "note" }
function M.status()
  local st = room.setup_status and room.setup_status() or {}
  for _, k in ipairs(STATUS_KEYS) do
    if st[k] == nil then st[k] = "" end
  end
  st.offline = st.offline == true
  return st
end

-- status_key is one string of every status line, for reuse keys.
function M.status_key(st)
  local parts = {}
  for i, k in ipairs(STATUS_KEYS) do parts[i] = tostring(st[k]) end
  parts[#parts + 1] = tostring(st.offline)
  parts[#parts + 1] = tostring(st.static_address)
  return table.concat(parts, "\1")
end

-- focus keeps the focused button of a row that list() returns ({label,
-- action} each) and publishes its action. Rooms call publish from load and
-- whenever the row changes, input from on_input (Left/Right/Up/Down move),
-- and hit from on_hover and on_activate.
function M.focus(list)
  local f = { at = 1 }
  function f.publish()
    local l = list()
    f.at = math.max(1, math.min(f.at, #l))
    local b = l[f.at]
    if b then destination.set{ kind = "action", action = b.action, label = b.label, status = b.label } end
  end
  function f.input(cmd)
    if cmd == "left" or cmd == "up" then
      f.at = math.max(1, f.at - 1)
    elseif cmd == "right" or cmd == "down" then
      f.at = math.min(#list(), f.at + 1)
    else
      return false
    end
    f.publish()
    return true
  end
  function f.hit(id)
    local n = tonumber(string.match(id or "", "^button:(%d+)$"))
    if n and list()[n] then
      f.at = n
      f.publish()
    end
  end
  return f
end

-- A status line: a state chip, then the line, on a bevelled plate. Returns
-- the y below it.
function M.status_row(g, x, y, w, chip, line, lit)
  local t = th()
  retro.bevel(g, x, y, w, 18)
  local cw = M.chip(g, chip, x + w - 4, y + 3, lit and t.highlight or t.bevel_dark, lit and t.on_accent or t.bevel_light)
  retro.text(g, retro.fit(g, line or "", w - cw - 16), x + 6, y + 3, { color = t.on_accent, on = "raised" })
  return y + 22
end

-- The height of a button row.
M.BUTTON_H = 18

-- A row of buttons from x along y. Each is {label, filled}; the focused one
-- sits on the selection bar with the focus frame, the others are bevelled
-- plates. The prompt letter lives in the footer legend, not on the button.
-- Registers "button:N" hits. Returns the row's right edge. With width the
-- buttons sit closer together and get narrower when the row would not fit.
function M.buttons(g, x, y, list, focus, width)
  local t = th()
  local pad, gap = 24, 18
  if width then
    local labels = 0
    for _, b in ipairs(list) do labels = labels + retro.measure(g, b.label, 8, t.title_face) end
    local room = width - 12 - labels
    local n = #list
    while (pad > 12 or gap > 8) and n * pad + (n - 1) * gap > room do
      if gap > 8 then gap = gap - 2 else pad = pad - 2 end
    end
  end
  x = x + 12 -- room for the focus ▶ before the first button
  for i, b in ipairs(list) do
    local label = b.label
    local w = retro.measure(g, label, 8, t.title_face) + pad
    local under = "raised"
    if focus == i then
      retro.select_bar(g, x, y, w, M.BUTTON_H)
      under = "highlight"
    else
      retro.bevel(g, x, y, w, M.BUTTON_H)
    end
    retro.text(g, label, x + math.floor(pad / 2), y + 5, { title = true, color = t.on_accent, on = under })
    retro.hit(g, "button:" .. i, x, y, w, M.BUTTON_H)
    if focus == i then retro.focus(g, x, y, w, M.BUTTON_H) end
    x = x + w + gap
  end
  return x
end

-- A small state chip in the pixel face on a filled plate; returns its width.
function M.chip(g, label, right_x, y, fill, ink)
  local t = th()
  local w = retro.measure(g, label, 8, t.title_face) + 8
  local x = right_x - w
  retro.rect(g, x, y, w, 12, fill)
  retro.text(g, label, x + 4, y + 2, { title = true, color = ink or t.on_accent, on = fill })
  return w
end

-- A family's mark (its hardware icon or fallback art) in logical pixels.
function M.mark(g, F, f, x, y, w, h)
  local s = g.scale
  F.plain_mark(f, g.ox + x * s, g.oy + y * s, w * s, h * s, 1)
end

return M
