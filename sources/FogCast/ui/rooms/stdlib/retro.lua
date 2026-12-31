-- The 2× pixel-grid drawing kit for the late-90s look.
--
-- Rooms lay out on a logical grid of whole pixels and retro scales every
-- coordinate, edge and glyph by one integer, so each lands on a doubled (or
-- tripled) screen pixel: 640×360 logical at 1280×720, 512×300 at 1024×600.
-- Colours and faces come from room.theme, so the same layout draws flat in a
-- theme that sets no gradient or pixel faces.
--
-- local g = retro.grid()                 -- {scale, w, h, ox, oy}
-- retro.background(g)                    -- dithered theme gradient
-- retro.rect(g, x, y, w, h, color)
-- retro.bevel(g, x, y, w, h [, {fill, light, dark, inset}])
-- retro.text(g, str, x, y [, {size, face, color, on, dim, max_w, align}])
-- retro.ink(color, surface [, dim])      -- color, or one that reads there
-- retro.measure(g, str [, size, face]) -> logical width, height
-- retro.fit(g, str, width, face), retro.wrap(g, str, width, face, max_lines)
-- retro.select_bar(g, x, y, w, h)       -- highlight to highlight_end
-- retro.focus(g, x, y, w, h [, color]) -- 2-logical-px frame and a blinking ▶
-- retro.boxart(g, x, y, w, h, {title, mark, class}) -- generated cover
-- retro.cover_art() -> art               -- per-core class and mark (build on load)
-- retro.cover(g, game, x, y, w, h, art)  -- cover image, else boxart
-- retro.hit(g, id, x, y, w, h)           -- gfx.hit in logical pixels
-- retro.footer(g, legend [, right])      -- the bottom legend bar, room.hint applied
--
-- Text sizes are logical: 8 is the pixel face's design size and the
-- terminal face's half size, so both land on whole pixels at any scale.

local M = {}

-- The grid targets 640×360 and never goes below 512×300 logical.
local MIN_W, MIN_H = 512, 300

function M.grid()
  local W, H = room.width or 1280, room.height or 720
  local scale = math.max(1, math.floor(math.min(W / MIN_W, H / MIN_H)))
  local w, h = math.floor(W / scale), math.floor(H / scale)
  return {
    scale = scale,
    w = w,
    h = h,
    ox = math.floor((W - w * scale) / 2),
    oy = math.floor((H - h * scale) / 2),
  }
end

local function theme()
  return room.theme or {}
end

-- px maps a logical length to screen pixels.
function M.px(g, n)
  return n * g.scale
end

function M.rect(g, x, y, w, h, color)
  local s = g.scale
  gfx.rect(g.ox + x * s, g.oy + y * s, w * s, h * s, color)
end

function M.background(g)
  local th = theme()
  local top = th.background or "#101440"
  local bottom = th.background_end or top
  if bottom == top then
    gfx.rect(g.ox, g.oy, g.w * g.scale, g.h * g.scale, top)
    return
  end
  local img = image.gradient(g.w, g.h, top, bottom)
  gfx.image(img, g.ox, g.oy, g.w * g.scale, g.h * g.scale)
end

function M.bevel(g, x, y, w, h, opts)
  opts = opts or {}
  local th = theme()
  local fill = opts.fill or th.raised or "#9696a6"
  local light = opts.light or th.bevel_light or "#d6d6e2"
  local dark = opts.dark or th.bevel_dark or "#46465a"
  if opts.inset then
    light, dark = dark, light
  end
  local s = g.scale
  gfx.bevel(g.ox + x * s, g.oy + y * s, w * s, h * s, fill, light, dark, s)
end

local function face_for(opts)
  local th = theme()
  if opts.face then
    return opts.face
  end
  if opts.title then
    return th.title_face or "bold"
  end
  return th.body_face or "regular"
end

-- ink keeps color where it reads on surface (a theme surface name or a
-- #hex colour; nil means no check) and otherwise gives the theme's colour
-- that does, so one layout stays legible in every theme. dim allows the
-- lower contrast of secondary text.
function M.ink(color, surface, dim)
  if not surface or not room.ink then return color end
  return room.ink(color, surface, dim)
end

function M.text(g, str, x, y, opts)
  opts = opts or {}
  local s = g.scale
  local face = face_for(opts)
  gfx.text(str, g.ox + x * s, g.oy + y * s, {
    size = (opts.size or 8) * s * (face == "terminal" and 2 or 1),
    face = face,
    color = M.ink(opts.color or theme().text, opts.on, opts.dim),
    max_w = opts.max_w and opts.max_w * s or nil,
    align = opts.align,
  })
end

-- gfx.measure results, by face and pixel size, then by string. The same
-- labels are measured on every redraw; dropped when it grows, so changing
-- text cannot fill it.
local measured, measured_n = {}, 0
function M.measure(g, str, size, face)
  face = face or face_for({})
  local s = g.scale
  local px = (size or 8) * s * (face == "terminal" and 2 or 1)
  local key = face .. "|" .. px
  local by_key = measured[key]
  local m = by_key and by_key[str]
  if not m then
    if measured_n >= 512 then measured, measured_n, by_key = {}, 0, nil end
    if not by_key then
      by_key = {}
      measured[key] = by_key
    end
    local w, h = gfx.measure(str, px, face)
    m = { w, h }
    by_key[str] = m
    measured_n = measured_n + 1
  end
  return math.ceil(m[1] / s), math.ceil(m[2] / s)
end

function M.select_bar(g, x, y, w, h)
  local th = theme()
  local top = th.highlight or "#ffd640"
  local bottom = th.highlight_end or top
  local s = g.scale
  if top == bottom then
    gfx.rect(g.ox + x * s, g.oy + y * s, w * s, h * s, top)
    return
  end
  gfx.image(image.gradient(w, h, top, bottom, math.max(2, math.min(h, 8))), g.ox + x * s, g.oy + y * s, w * s, h * s)
end

-- cursor_on is the blink phase: on for half of each second, always on with
-- reduced motion.
function M.cursor_on()
  if room.reduced_motion then
    return true
  end
  return math.floor((room.time or 0) * 2) % 2 == 0
end

function M.focus(g, x, y, w, h, color)
  color = color or theme().highlight or "#ffd640"
  local t = 2
  M.rect(g, x - t, y - t, w + 2 * t, t, color)
  M.rect(g, x - t, y + h, w + 2 * t, t, color)
  M.rect(g, x - t, y, t, h, color)
  M.rect(g, x + w, y, t, h, color)
  if M.cursor_on() then
    M.text(g, "▶", x - t - 10, y + math.floor((h - 8) / 2), { face = "pixel", color = color })
  end
end

-- Wrapped box-art titles, by title, width and scale (bounded).
local boxart_lines, boxart_count = {}, 0

-- Box art for a title with no cover: a class-coloured dithered body, a dark
-- mark band with the system mark, and the title in the pixel face, wrapped
-- to the box. Never a blank block.
-- mix is the colour i/n of the way from hex colour a to b, rounded as
-- image.gradient rounds its bands.
function M.mix(a, b, i, n)
  local out = "#"
  for k = 2, 6, 2 do
    local ca, cb = tonumber(string.sub(a, k, k + 1), 16), tonumber(string.sub(b, k, k + 1), 16)
    out = out .. string.format("%02x", math.floor(ca + (cb - ca) * i / n + 0.5))
  end
  return out
end

-- BOXART_LEVELS is the number of flat bands in box art's body gradient.
local BOXART_LEVELS = 6

function M.boxart(g, x, y, w, h, info)
  info = info or {}
  local th = theme()
  local classes = th.classes or {}
  local base = classes[info.class or ""] or classes.utilities or th.accent or "#9696a6"
  local ink = th.label_bar or "#080810"
  M.rect(g, x, y, w, h, ink)
  local body = image.gradient(w - 2, h - 2, ink, base, BOXART_LEVELS)
  gfx.image(body, g.ox + (x + 1) * g.scale, g.oy + (y + 1) * g.scale, (w - 2) * g.scale, (h - 2) * g.scale)
  M.rect(g, x + 1, y + 1, w - 2, 11, ink)
  if info.mark and info.mark ~= "" then
    M.text(g, info.mark, x + 3, y + 3, { face = "pixel", color = th.highlight, on = ink, max_w = w - 6 })
  end
  local key = (info.title or "") .. "\0" .. w .. "\0" .. g.scale
  local lines = boxart_lines[key]
  if not lines then
    lines = M.wrap(g, string.upper(info.title or ""), w - 6, "pixel", 4)
    boxart_count = boxart_count + 1
    if boxart_count > 256 then boxart_lines, boxart_count = {}, 1 end
    boxart_lines[key] = lines
  end
  local ty = y + h - 4 - 10 * #lines
  -- The title spans the gradient from the band at its first line down to
  -- base, so its ink must read on both ends of that span.
  local band = math.floor(math.max(0, ty - y - 1) * (BOXART_LEVELS - 1) / math.max(1, h - 3))
  local span = { M.mix(ink, base, band, BOXART_LEVELS - 1), base }
  for _, line in ipairs(lines) do
    M.text(g, line, x + 3, ty, { face = "pixel", color = th.text, on = span })
    ty = ty + 10
  end
end

-- Cover art per core: core id -> {class = theme key, mark = system mark},
-- from each core's catalog core_class and systems mark. Build it on load
-- and on_resume, not per frame: room.core_presentations() builds a new
-- table on every call.
local CLASS_THEME = {
  computer = "computers", console = "consoles", handheld = "handhelds",
  arcade = "arcade", utility = "utilities",
}
function M.cover_art()
  local systems = require "systems"
  local art = {}
  for _, row in ipairs(systems.rows) do
    art[row.id] = { class = CLASS_THEME[row.core_class or "computer"] or "utilities", mark = row.mark }
  end
  return art
end

-- A game's cover: its scraped image framed in label_bar when loaded, else
-- generated box art in its core's class colour (art from cover_art; a game
-- without a core is a scanned cartridge, drawn as a console).
function M.cover(g, game, x, y, w, h, art)
  local im = game.id and image.cover(game.id)
  if im and im.ready then
    M.rect(g, x, y, w, h, theme().label_bar)
    gfx.image(im, g.ox + (x + 1) * g.scale, g.oy + (y + 1) * g.scale, (w - 2) * g.scale, (h - 2) * g.scale)
    return
  end
  -- A scanned game with no core's art is marked with its system's name.
  local known = (game.system or "") ~= "" and room.system_label(game.system) or ""
  local class, mark = "consoles", string.upper(known ~= "" and known or (game.system or ""))
  local a = game.core_id and game.core_id ~= "" and art and art[game.core_id]
  if game.core_id and game.core_id ~= "" then class = "computers" end
  if a then
    class = a.class
    mark = a.mark or mark
  end
  M.boxart(g, x, y, w, h, { title = game.title or "", mark = mark, class = class })
end

function M.hit(g, id, x, y, w, h)
  gfx.hit(id, g.ox + x * g.scale, g.oy + y * g.scale, w * g.scale, h * g.scale)
end

-- The launcher's places in top bar order: Home's two tabs, Get More with a
-- catalog, and Settings. LB/RB step through them.
function M.places()
  local out = { { id = "games", label = "GAMES" }, { id = "systems", label = "SYSTEMS" } }
  if room.has_catalog then out[#out + 1] = { id = "catalog", label = "Get More" } end
  out[#out + 1] = { id = "settings", label = "Settings" }
  return out
end

-- The place delta along the bar from the place named here.
function M.step_place(here, delta)
  local places = M.places()
  for i, p in ipairs(places) do
    if p.id == here then return places[(i - 1 + delta) % #places + 1].id end
  end
end

-- The top bar: FES, the tabs GAMES and SYSTEMS, and routes (id, label) from
-- the right end. The place named here is lit, and so is route opts.focus.
-- opts.tab and opts.route name the pointer regions ("<tab>:N", "<route>:N").
-- It returns where each route was drawn.
function M.top_bar(g, here, routes, opts)
  local th = theme()
  M.rect(g, 0, 0, g.w, 20, th.header_bar)
  M.rect(g, 0, 20, g.w, 1, th.secondary)
  M.text(g, "FES", 8, 6, { title = true, color = th.highlight, on = "header_bar" })
  local x = 52
  for i, tab in ipairs(M.places()) do
    if i > 2 then break end
    local w = M.measure(g, tab.label, 8, th.title_face) + 12
    if tab.id == here then
      M.select_bar(g, x - 6, 3, w, 14)
      M.text(g, tab.label, x, 6, { title = true, color = th.on_accent, on = "highlight" })
    else
      M.text(g, tab.label, x, 6, { title = true, color = th.bevel_light, on = "header_bar", dim = true })
    end
    M.hit(g, opts.tab .. ":" .. i, x - 6, 3, w, 14)
    x = x + w + 12
  end
  local spans = {}
  local rx = g.w - 8
  for i = #routes, 1, -1 do
    local w = M.measure(g, routes[i].label, 8, th.body_face)
    local x0 = rx - w
    local lit = routes[i].id == here or i == opts.focus
    if lit then M.select_bar(g, x0 - 4, 3, w + 8, 14) end
    M.text(g, routes[i].label, x0, 3, { color = lit and th.on_accent or th.bevel_light, on = lit and "highlight" or "header_bar", dim = not lit })
    M.hit(g, opts.route .. ":" .. i, x0 - 4, 3, w + 8, 14)
    spans[i] = { x = x0 - 4, w = w + 8 }
    rx = x0 - 16
  end
  return spans
end

-- The bottom bar: a secondary rule over footer_bar with the button legend,
-- and optional right-aligned text (Home puts the kit name there). The right
-- text gives way to the legend: it is cut to the room the legend leaves, and
-- left out when too little is left to read.
function M.footer(g, legend, right)
  local th = theme()
  M.rect(g, 0, g.h - 17, g.w, 1, th.secondary)
  M.rect(g, 0, g.h - 16, g.w, 16, th.footer_bar)
  local hint = room.hint(legend)
  M.text(g, hint, 8, g.h - 15, { color = th.text, on = "footer_bar" })
  if right and right ~= "" then
    local face = th.title_face or "bold"
    local room_w = g.w - 8 - (8 + M.measure(g, hint, 8, th.body_face) + 16)
    if room_w >= 40 then
      right = M.fit(g, right, room_w, face)
      if right ~= "" then
        M.text(g, right, g.w - 8, g.h - 12, { title = true, color = th.bevel_light, on = "footer_bar", dim = true, align = "right" })
      end
    end
  end
end

-- fit cuts str with "..." until it is at most width logical pixels wide in
-- face at size 8. It cuts whole UTF-8 characters. It halves its way to the
-- cut: trying one character less each time took a long error message far more
-- than a draw's budget.
function M.fit(g, str, width, face)
  if M.measure(g, str, 8, face) <= width then
    return str
  end
  local best, lo, hi = "", 1, #str - 1
  while lo <= hi do
    local mid = math.floor((lo + hi) / 2)
    local cut = mid
    -- Back to a character's end: the next byte must not continue one.
    while cut > 0 do
      local b = string.byte(str, cut + 1)
      if b < 128 or b > 191 then break end
      cut = cut - 1
    end
    local try = string.sub(str, 1, cut) .. "..."
    if cut < lo then
      -- No character ends between lo and mid.
      lo = mid + 1
    elseif M.measure(g, try, 8, face) <= width then
      best = try
      lo = mid + 1
    else
      hi = cut - 1
    end
  end
  return best
end

-- wrap splits str into lines at most width logical pixels wide in face at
-- size 8, keeping at most max_lines (the last one is cut with "..."). A
-- word wider than width is cut to fit its own line.
function M.wrap(g, str, width, face, max_lines)
  local lines, cur = {}, ""
  for word in string.gmatch(str, "%S+") do
    local next_line = cur == "" and word or (cur .. " " .. word)
    if M.measure(g, next_line, 8, face) <= width then
      cur = next_line
    else
      if cur ~= "" then
        lines[#lines + 1] = cur
      end
      cur = word
      if M.measure(g, cur, 8, face) > width then
        lines[#lines + 1] = M.fit(g, cur, width, face)
        cur = ""
      end
      -- One line too many already shows that the text is cut.
      if max_lines and #lines > max_lines then break end
    end
  end
  if cur ~= "" then
    lines[#lines + 1] = cur
  end
  if max_lines and #lines > max_lines then
    local kept = {}
    for i = 1, max_lines - 1 do
      kept[i] = lines[i]
    end
    local last = lines[max_lines]
    if not last:find("%.%.%.$") then
      last = last .. "..."
    end
    kept[max_lines] = M.fit(g, last, width, face)
    lines = kept
  end
  return lines
end

return M
