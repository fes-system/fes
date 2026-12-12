-- First-run setup chrome (#1345) in Home's late-90s look: the header with
-- the steps as tabs, the bevelled panels, the button row, the footer legend
-- and wrapped copy. Each setup screen is its own room (destination_panel =
-- "none"); FES moves between them on the setup_* launcher actions and
-- reports the position in room.setup.
--
-- Everything here is in retro's logical pixels (see retro.lua): 640×360 at
-- 1280×720, never less than 512×300.

local retro = require "retro"

local M = {}

-- Step names, by position, for the header tabs.
local STEPS = { "WELCOME", "CONTROLLER", "GAMES", "READY" }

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

-- The background, the header (FES, SETUP and one tab per step, the open
-- step on the selection bar) and the footer with legend and the kit name.
-- Outside setup (step 0) the header names the screen instead of the steps.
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
  retro.text(g, "SETUP", 44, 6, { title = true, color = t.secondary, on = "header_bar" })
  local step, steps = room.setup.step or 0, room.setup.steps or 0
  local x = 104
  if step < 1 or steps < 1 then
    retro.text(g, string.upper(title or ""), x, 6, { title = true, color = t.bevel_light, on = "header_bar", dim = true })
  else
    for i = 1, steps do
      -- Named tabs for the four steps; any other count shows its position.
      local label = steps == #STEPS and (i .. " " .. STEPS[i]) or (i == step and ("STEP " .. i .. " OF " .. steps) or nil)
      if label then
      local w = retro.measure(g, label, 8, t.title_face) + 12
      if x + w > g.w - 4 then label = tostring(i); w = retro.measure(g, label, 8, t.title_face) + 12 end
      if i == step then
        retro.select_bar(g, x - 6, 3, w, 14)
        retro.text(g, label, x, 6, { title = true, color = t.on_accent, on = "highlight" })
      else
        retro.text(g, label, x, 6, { title = true, color = t.bevel_light, on = "header_bar", dim = true })
      end
      x = x + w + 6
      end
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
  local steps = room.setup.steps or 0
  for i = 1, steps do
    if steps == #STEPS then
      retro.measure(g, i .. " " .. STEPS[i], 8, t.title_face)
      retro.measure(g, tostring(i), 8, t.title_face)
    end
  end
  local step = room.setup.step or 0
  if step >= 1 and steps ~= #STEPS then
    retro.measure(g, "STEP " .. step .. " OF " .. steps, 8, t.title_face)
  end
  for _, b in ipairs(list or {}) do
    retro.measure(g, b.label, 8, t.title_face)
  end
end

-- The height of a button row.
M.BUTTON_H = 18

-- A row of buttons from x along y. Each is {label, filled}; the focused one
-- sits on the selection bar with the focus frame, the others are bevelled
-- plates. The prompt letter lives in the footer legend, not on the button.
-- Registers "button:N" hits. Returns the row's right edge.
function M.buttons(g, x, y, list, focus)
  local t = th()
  x = x + 12 -- room for the focus ▶ before the first button
  for i, b in ipairs(list) do
    local label = b.label
    local w = retro.measure(g, label, 8, t.title_face) + 24
    local under = "raised"
    if focus == i then
      retro.select_bar(g, x, y, w, M.BUTTON_H)
      under = "highlight"
    else
      retro.bevel(g, x, y, w, M.BUTTON_H)
    end
    retro.text(g, label, x + 12, y + 5, { title = true, color = t.on_accent, on = under })
    retro.hit(g, "button:" .. i, x, y, w, M.BUTTON_H)
    if focus == i then retro.focus(g, x, y, w, M.BUTTON_H) end
    x = x + w + 18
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
