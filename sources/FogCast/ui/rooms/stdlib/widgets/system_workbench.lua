-- Shared workbench for installed playable systems. It uses the ordinary
-- library launch and setup paths; only navigation lives in room storage.
return function(options)
local systems = require "systems"
options = options or {}
local locked_core = options.core_id or ""
local selected_core = locked_core
if selected_core == "" then selected_core = room.initial_core_id or "" end
if selected_core == "" then selected_core = "fes.zx81" end
local function spec()
  return systems.by_id[selected_core] or {
    label = "Unsupported system", mark = selected_core, disk = "", cassette = "",
    media = "Media", hint = "This system is not supported by the workbench.",
  }
end
local function system_label() return spec().label end
-- A catalog presentation may name no media (MiSTer ports have none yet).
local function media_label() return spec().media or "Media" end
local function family()
  return systems.family_by_core[selected_core] or {
    id = selected_core, label = "Unsupported system", variants = {{id = selected_core}},
  }
end
local function family_label() return family().label end
-- The launcher shows a family's firmware card: once on its first opening,
-- and again from the Firmware button.
local function firmware_info(first_use)
  if not systems.by_id[selected_core] then return end
  local ids = {}
  for _, variant in ipairs(family().variants) do ids[#ids + 1] = variant.id end
  hardware.firmware_info({core_id=selected_core, family_id=family().id, family_label=family_label(), core_ids=ids, first_use=first_use})
end
-- The retro look of Home and the system view: stdlib retro's integer grid,
-- the theme's colours and faces. Focus is a frame, never colour alone.
-- Over a running machine (room.overlay) the room clears to a translucent
-- scrim and leaves out the machine card.
local T, K, TITLE, BODY, overlay = {}, {}, "bold", "regular", false
local function ink(c, surface, dim)
  if not room.ink or type(c) ~= "string" then return c end
  return room.ink(c, surface, dim)
end
local function appearance()
  overlay = room.overlay and true or false
  T = room.theme or {}
  TITLE = T.title_face or "bold"
  BODY = T.body_face or "regular"
  -- The inks this room uses, worked out once per appearance.
  K = {}
  -- Over a running machine the page is the dark scrim, not the theme's
  -- background, so text on it is read against the scrim.
  local page = overlay and "#080810" or "background"
  K.highlight_background = ink(T.highlight, page)
  K.highlight_header_bar = ink(T.highlight, "header_bar")
  K.highlight_surface = ink(T.highlight, "surface")
  K.on_accent_highlight = ink(T.on_accent, "highlight")
  K.on_accent_raised = ink(T.on_accent, "raised")
  K.secondary_background_dim = ink(T.secondary, page, true)
  K.secondary_header_bar_dim = ink(T.secondary, "header_bar", true)
  K.secondary_surface_dim = ink(T.secondary, "surface", true)
  K.text_background = ink(T.text, page)
  K.text_footer_bar = ink(T.text, "footer_bar")
  K.text_surface = ink(T.text, "surface")
end
local function same_appearance()
  return (room.overlay and true or false) == overlay
end

local entries, all_entries = {}, {}
local entry_i, edition_i = 1, 1
local focus = "start"
local controls = {}
local live
local hardware_unavailable = false
local rev = 0
local last_hw = 0
local hw_busy = false
local hw_refresh_pending = false
local observed_session = session.state()
local library_generation = 0
local library_error = ""
local cmds, pool, sink = {}, {}, nil
local heights, widths, bars = {}, {}, {}
local scale, ox, oy, W, H = 1, 0, 0, 640, 360
local TOP = 56
local boot = 0
local held_w, held_h, held_focus = -1, -1, ""
local held_entry, held_edition, held_rev, held_overlay = -1, -1, -1, false
local held_message = ""
local held_session = ""

local nav = store.get("navigation", {})
local initial_game_id = room.initial_game_id or ""
if locked_core == "" and initial_game_id == "" and (room.initial_core_id or "") == "" and systems.by_id[nav.core_id or ""] then selected_core = nav.core_id end
local family_variants = type(nav.family_variants) == "table" and nav.family_variants or {}
local core_choices = type(nav.core_choices) == "table" and nav.core_choices or {}
local previous_core = core_choices[selected_core] or {}
local same_core = nav.core_id == selected_core
local chosen = initial_game_id ~= "" and initial_game_id or (same_core and nav.game_id or previous_core.game_id) or ""
local chosen_edition = initial_game_id ~= "" and initial_game_id or (same_core and nav.edition_id or previous_core.edition_id) or ""
if nav.focus and nav.focus ~= "" then focus = nav.focus end
local message = systems.by_id[selected_core] and ("Choose a " .. system_label() .. " entry.")
  or ("The system " .. selected_core .. " is not supported by this workbench.")

local function take()
  local n = #pool
  if n == 0 then return {} end
  local row = pool[n]
  pool[n] = nil
  return row
end
local function recycle()
  for i = #cmds, 1, -1 do
    pool[#pool + 1] = cmds[i]
    cmds[i] = nil
  end
end
local function push(row)
  local dest = sink or cmds
  dest[#dest + 1] = row
end
local function clear_row(c)
  local row = take()
  row[1], row[2] = "c", c
  row[3], row[4], row[5], row[6], row[7], row[8], row[9] = nil, nil, nil, nil, nil, nil, nil
  push(row)
end
local function rect(x, y, w, h, c)
  local row = take()
  row[1], row[2], row[3], row[4], row[5], row[6] = "r", ox + x * scale, oy + y * scale, w * scale, h * scale, c
  row[7], row[8], row[9] = nil, nil, nil
  push(row)
end
-- Text sizes are logical, as in stdlib retro: 8 is the pixel face's design
-- size and the terminal face's half size.
local function px(size, face) return size * scale * (face == "terminal" and 2 or 1) end
local function text(s, x, y, size, c, w, face, align)
  if not s or s == "" then return end
  local row = take()
  row[1], row[2], row[3], row[4] = "t", s, ox + x * scale, oy + y * scale
  row[5], row[6], row[7], row[8], row[9] = px(size, face or BODY), c or T.text, (w or 0) * scale, face or BODY, align or "left"
  push(row)
end
local function hit(id, x, y, w, h)
  local row = take()
  row[1], row[2], row[3], row[4], row[5], row[6] = "h", id, ox + x * scale, oy + y * scale, w * scale, h * scale
  row[7], row[8], row[9] = nil, nil, nil
  push(row)
end
local function blit(img, x, y, w, h)
  local row = take()
  row[1], row[2], row[3], row[4], row[5], row[6] = "i", img, ox + x * scale, oy + y * scale, w * scale, h * scale
  row[7], row[8], row[9] = nil, nil, nil
  push(row)
end
-- Glyph height depends on the size and face, not the words. Measured once.
local function text_height(size, face)
  local p = px(size, face)
  local key = face .. p
  local h = heights[key]
  if not h then
    local _, measured = gfx.measure("Ag", p, face)
    h = measured
    heights[key] = h
  end
  return math.ceil(h / scale)
end
local function text_width(s, size, face)
  local p = px(size, face)
  local key = face .. p .. "\0" .. s
  local w = widths[key]
  if not w then
    w = gfx.measure(s, p, face)
    widths[key] = w
  end
  return math.ceil(w / scale)
end
local function outline(x, y, w, h, t, c)
  rect(x, y, w, t, c)
  rect(x, y + h - t, w, t, c)
  rect(x, y, t, h, c)
  rect(x + w - t, y, t, h, c)
end
local function bevel(x, y, w, h, fill, inset)
  local light, dark = T.bevel_light, T.bevel_dark
  if inset then light, dark = dark, light end
  -- Three rects: light frame, dark lower-right edge, fill.
  rect(x, y, w, h, light)
  rect(x + 1, y + 1, w - 1, h - 1, dark)
  rect(x + 1, y + 1, w - 2, h - 2, fill or T.raised)
end
local function select_bar(x, y, w, h)
  local top_c, bottom_c = T.highlight, T.highlight_end or T.highlight
  if top_c == bottom_c then
    rect(x, y, w, h, top_c)
    return
  end
  local key = w .. "x" .. h .. top_c .. bottom_c
  local img = bars[key]
  if not img then
    img = image.gradient(w, h, top_c, bottom_c, math.max(2, math.min(h, 8)))
    bars[key] = img
  end
  blit(img, x, y, w, h)
end
-- Focus: retro.focus's 2-logical-px highlight frame. The action grid has
-- no gutter for its ▶, which would sit on the neighbouring control.
local function focus_mark(x, y, w, h)
  outline(x - 2, y - 2, w + 4, h + 4, 2, T.highlight)
end
local function button(id, label, x, y, w, h, enabled, fn)
  local on = enabled and true or false
  local primary = id == "start" or (id == "setup" and #entries == 0)
  local filled = primary and on
  -- A control that does nothing now is sunk (inset) rather than faded, so
  -- its label keeps full contrast.
  if filled then select_bar(x, y, w, h) else bevel(x, y, w, h, on and T.raised or T.surface, not on) end
  text(label, x + 2, y + math.floor((h - 16) / 2) + 1, 8, filled and K.on_accent_highlight or (on and K.on_accent_raised or K.text_surface), w - 4, BODY, "center")
  if id == focus then focus_mark(x, y, w, h) end
  hit(id, x, y, w, h)
  controls[#controls + 1] = {id = id, x = x + w / 2, y = y + h / 2, enabled = on, fn = fn}
end

local function short_id(id)
  id = id or ""
  if #id > 8 then return id:sub(1, 8) end
  return id
end
local function is_system(g)
  return type(g) == "table" and systems.by_id[g.core_id or ""] and (locked_core == "" or g.core_id == locked_core) and g.id and g.id ~= ""
end
local function editions_of(entry)
  local out = {}
  local function add(g)
    if not is_system(g) or g.core_id ~= entry.core_id then return end
    for _, have in ipairs(out) do
      if have.id == g.id then return end
    end
    out[#out + 1] = g
  end
  add(entry)
  for _, v in ipairs(entry.variants or {}) do add(v) end
  return out
end
local function has_game_id(list, id)
  for _, entry in ipairs(list or {}) do
    if entry.id == id then return true end
    for _, edition in ipairs(editions_of(entry)) do
      if edition.id == id then return true end
    end
  end
  return false
end
local function focused()
  local entry = entries[entry_i]
  if not entry then return nil end
  local eds = editions_of(entry)
  if #eds == 0 then return entry end
  if edition_i < 1 or edition_i > #eds then edition_i = 1 end
  return eds[edition_i]
end
local function remember()
  if not systems.by_id[selected_core] then return end
  local entry = entries[entry_i]
  local game = focused()
  local previous = core_choices[selected_core] or {}
  local game_id = entry and entry.id or chosen
  local edition_id = game and game.id or chosen_edition
  if game_id == "" then game_id = previous.game_id or "" end
  if edition_id == "" then edition_id = previous.edition_id or "" end
  if game_id ~= "" then chosen = game_id end
  if edition_id ~= "" then chosen_edition = edition_id end
  family_variants[family().id] = selected_core
  core_choices[selected_core] = {game_id=game_id, edition_id=edition_id}
  store.set("navigation", {
    family_variants=family_variants, core_choices=core_choices,
    game_id = game_id,
    edition_id = edition_id,
    focus = focus, core_id = selected_core,
  })
end
local function place(list)
  all_entries = list or {}
  if initial_game_id ~= "" then
    for _, g in ipairs(all_entries) do
      if has_game_id({g}, initial_game_id) then selected_core = g.core_id break end
    end
  end
  if focus == "variant" and (locked_core ~= "" or #family().variants < 2) then focus = "start" end
  entries = {}
  for _, g in ipairs(all_entries) do if g.core_id == selected_core then entries[#entries + 1] = g end end
  if #entries == 0 and focus == "start" then focus = "setup" end
  entry_i, edition_i = 1, 1
  local selected = false
  for i, entry in ipairs(entries) do
    if entry.id == chosen then
      entry_i, edition_i = i, 1
      selected = true
    end
    local eds = editions_of(entry)
    for j, ed in ipairs(eds) do
      if chosen_edition ~= "" and ed.id == chosen_edition then
        entry_i, edition_i = i, j
        selected = true
      end
    end
  end
  if library_error == "" then
    if initial_game_id ~= "" and not selected then
      message = "The selected " .. system_label() .. " entry is no longer available."
    elseif initial_game_id ~= "" then
      message = "Choose a " .. system_label() .. " entry."
    end
  end
  if selected then initial_game_id = "" end
  rev = rev + 1
  -- selected_core is final here, including for an opening by game.
  firmware_info(true)
end
local function place_selected(list, generation)
  if generation ~= library_generation then return end
  local wanted = chosen_edition ~= "" and chosen_edition or chosen
  if wanted == "" or has_game_id(list, wanted) then
    place(list)
    return
  end
  library.game(wanted, function(detail, detail_err)
    if generation ~= library_generation then return end
    if detail and not detail_err and is_system(detail) and has_game_id({detail}, wanted) then
      list[#list + 1] = detail
    end
    place(list)
  end)
end
local function read_hardware()
  if hw_busy then
    hw_refresh_pending = true
    return
  end
  hw_busy = true
  hardware.read(function(value, err)
    hw_busy = false
    if hw_refresh_pending then
      hw_refresh_pending = false
      read_hardware()
      return
    end
    if value and not err then
      live = value.session
      hardware_unavailable = false
    else
      live = nil
      hardware_unavailable = true
    end
    rev = rev + 1
  end)
end
local function play_state()
  if live and live.state and live.state ~= "" then return live.state end
  local s = session.state()
  if s and s ~= "" then return s end
  return ""
end
local function this_machine()
  local game = focused()
  return live and game and live.state == "active" and live.game_id == game.id
end

local function slot_line(game, n, name)
  local slot
  for _, item in ipairs(game.slot_expansions or {}) do
    if item.slot == n then slot = item end
  end
  if not slot or not slot.expansion_id or slot.expansion_id == "" then
    return name .. "  ·  empty"
  end
  local mark = slot.ready and "ready" or "unavailable"
  return name .. "  ·  " .. short_id(slot.expansion_id) .. "  ·  " .. mark
end
local function extra_line(game)
  local id = game.expansion_id or ""
  if id == "" then return "" end
  for _, item in ipairs(game.slot_expansions or {}) do
    if item.expansion_id == id then return "" end
  end
  local mark = game.expansion_ready and "ready" or "unavailable"
  return "Expansion  ·  " .. short_id(id) .. "  ·  " .. mark
end
local function disk_line(game)
  local slots = game and game.media
  if not slots or #slots == 0 then
    return media_label() .. "  ·  none saved"
  end
  local parts = {}
  for _, slot in ipairs(slots) do
    if slot.media_id and slot.media_id ~= "" then
      local label = "Media"
      if slot.role == "disk" or slot.role == "hard-disk" then label = spec().disk or media_label()
      elseif slot.role == "floppy" then label = systems.floppy_name(spec(), slot.unit)
      elseif slot.role == "cd" then label = "CD-ROM"
      elseif slot.role == "cassette" then label = spec().cassette or media_label()
      elseif slot.role == "blob" then label = media_label() end
      parts[#parts + 1] = label .. "  ·  " .. short_id(slot.media_id)
    end
  end
  if #parts == 0 then return media_label() .. "  ·  none saved" end
  return table.concat(parts, "  ·  ")
end
local function model_line(game)
  local line = game.title or game.id
  if game.region and game.region ~= "" then
    line = line .. " (" .. game.region .. ")"
  end
  return line
end
local function running_line()
  if hardware_unavailable then return "Running: status unavailable" end
  local state = play_state()
  if state == "active" and this_machine() then return "Running: this " .. system_label() end
  if state == "active" then return "Running: another title" end
  if state == "idle" then return "Running: not running" end
  if live then return "Running: " .. (state ~= "" and state or "unknown") end
  return "Running: not checked"
end

local function choose_core(core_id)
  if core_id == selected_core or not systems.by_id[core_id] then return end
  remember()
  selected_core = core_id
  initial_game_id = ""
  local previous = core_choices[core_id] or {}
  chosen, chosen_edition = previous.game_id or "", previous.edition_id or ""
  message = library_error ~= "" and library_error or ("Choose a " .. system_label() .. " entry, or set up this system.")
  place(all_entries)
  remember()
end
local function next_variant()
  if not systems.by_id[selected_core] then return end
  local variants = family().variants
  for i, variant in ipairs(variants) do
    if variant.id == selected_core then
      choose_core(variants[i % #variants + 1].id)
      return
    end
  end
end
local function next_system()
  if not systems.family_by_core[selected_core] then
    local first = systems.families[1]
    if first and first.variants[1] then choose_core(first.variants[1].id) end
    return
  end
  for i, value in ipairs(systems.families) do
    if value.id == family().id then
      local next_family = systems.families[i % #systems.families + 1]
      local core_id = family_variants[next_family.id]
      if systems.family_by_core[core_id] ~= next_family then core_id = next_family.variants[1].id end
      choose_core(core_id)
      return
    end
  end
end

local function next_machine()
  if #entries < 2 then return end
  entry_i = entry_i % #entries + 1
  edition_i = 1
  local entry = entries[entry_i]
  chosen = entry and entry.id or ""
  local game = focused()
  chosen_edition = game and game.id or ""
  message = "Next " .. system_label() .. " entry."
  remember()
  rev = rev + 1
end
local function next_edition()
  local entry = entries[entry_i]
  if not entry then return end
  local eds = editions_of(entry)
  if #eds < 2 then return end
  edition_i = edition_i % #eds + 1
  local game = eds[edition_i]
  chosen_edition = game and game.id or ""
  message = "Next edition."
  remember()
  rev = rev + 1
end

local function measure_grid()
  local RW, RH = room.width or 1280, room.height or 720
  scale = math.max(1, math.floor(math.min(RW / 512, RH / 300)))
  W, H = math.floor(RW / scale), math.floor(RH / scale)
  ox, oy = math.floor((RW - W * scale) / 2), math.floor((RH - H * scale) / 2)
end
local function background()
  if overlay then
    -- A translucent scrim: the running machine stays visible behind it.
    clear_row({r = 8, g = 8, b = 16, a = 200})
    return
  end
  clear_row(T.background)
  local top_c, bottom_c = T.background, T.background_end or T.background
  if top_c ~= bottom_c then
    local key = "bg" .. W .. "x" .. H .. top_c .. bottom_c
    local img = bars[key]
    if not img then
      img = image.gradient(W, H, top_c, bottom_c)
      bars[key] = img
    end
    blit(img, 0, 0, W, H)
  end
end
local function header()
  rect(0, 0, W, 20, T.header_bar)
  rect(0, 20, W, 1, T.secondary)
  text("FES", 8, 6, 8, K.highlight_header_bar, 0, TITLE)
  text("SYSTEMS", 8 + text_width("FES", 8, TITLE) + 12, 6, 8, K.secondary_header_bar_dim, 0, TITLE)
end
-- The legend's B Back and Hold B Home are pointer targets, not focus stops.
local function footer()
  rect(0, H - 17, W, 1, T.secondary)
  rect(0, H - 16, W, 16, T.footer_bar)
  local x = 8
  for _, p in ipairs({{"A Choose"}, {"B Back", "back"}, {"Hold B Home", "home"}}) do
    local word = room.hint(p[1])
    local w = text_width(word, 8, BODY)
    text(word, x, H - 15, 8, K.text_footer_bar, 0, BODY)
    if p[2] then hit(p[2], x - 2, H - 16, w + 4, 16) end
    x = x + w + 16
  end
end
local function title_line()
  return string.upper(family_label() .. " setup")
end

local function paint_opening()
  controls = {}
  recycle()
  sink = nil
  appearance()
  measure_grid()
  background()
  header()
  text(title_line(), 8, 26, 16, K.highlight_background, W - 16, TITLE)
  text("Opening the " .. system_label() .. " setup…", 8, TOP, 8, K.text_background, W - 16, BODY)
  gfx.paint(cmds)
end

-- Rows of the action grid, bottom up from the footer: four rows of three.
local function rows_top() return H - 17 - 4 - 4 * 18 + 2 end

local function picture(part)
  if part ~= "lower" then
    controls = {}
    recycle()
    sink = nil
    appearance()
    measure_grid()
    background()
  else
    recycle()
    sink = {}
  end
  local game = focused()
  local lw = math.floor(W * 0.48)
  local rx = 8 + lw + 8
  local rw = W - 8 - rx
  local note_y = rows_top() - 13
  local bottom = note_y - 3
  if part ~= "lower" then
    header()
    local title = title_line()
    text(title, 8, 26, 16, K.highlight_background, W - 16, TITLE)
    local tw = text_width(title, 16, TITLE)
    text(running_line(), 24 + tw, 31, 8, K.text_background, W - 32 - tw, BODY, "right")
    text(message, 8, 44, 8, K.secondary_background_dim, W - 16, BODY)

    -- The machine: model, saved state, media and the family's hint.
    local ph = bottom - TOP
    if not overlay then bevel(8, TOP, lw, ph, T.surface, true) end
    text(game and "Saved for next start" or "Set up this system to begin", 14, TOP + 4, 8, overlay and K.text_background or K.text_surface, lw - 12, BODY)
    text(game and model_line(game) or system_label(), 14, TOP + 16, 8, overlay and K.highlight_background or K.highlight_surface, lw - 12, TITLE)
    local cy, ch = TOP + 30, ph - 30 - 28
    if not overlay and ch >= 24 then
      -- A machine silhouette with the system mark; cards are not feature claims.
      local cw = lw - 28
      rect(22, cy, cw, ch, T.bevel_dark)
      rect(28, cy + 6, cw - 12, ch - 16, T.raised)
      text(spec().mark, 34, cy + 10, 8, K.on_accent_raised, cw - 24, TITLE)
      rect(22, cy + ch - 6, cw, 4, T.highlight)
    end
    local media_ink = overlay and K.text_background or K.text_surface
    local hint_ink = media_ink
    text(disk_line(game), 14, bottom - 26, 8, media_ink, lw - 12, BODY)
    text(spec().hint, 14, bottom - 14, 8, hint_ink, lw - 12, BODY)

    -- Expansion cards in the selected package's sockets.
    text("SELECTED EXPANSION CARDS", rx, TOP, 8, K.secondary_background_dim, rw, TITLE)
    rect(rx, TOP + 11, rw, 1, T.secondary)
    local slots = game and game.slot_expansions or {}
    local sy = TOP + 15
    if #slots == 0 then
      text("Open Expansion sockets to inspect this package.", rx, sy, 8, K.text_background, rw, BODY)
      sy = sy + 11
    end
    for i, slot in ipairs(slots) do
      if i <= 5 then
        text(slot_line(game, slot.slot, "Socket " .. tostring(slot.slot)), rx, sy, 8, K.text_background, rw, BODY)
        sy = sy + 11
      end
    end
    local extra = game and extra_line(game) or ""
    if extra ~= "" then text(extra, rx, sy, 8, K.text_background, rw, BODY) end
    if family().id == "fes.c64" then
      text("Tape .tap and .t64: not on this core", rx, bottom - 26, 8, K.secondary_background_dim, rw, BODY)
      text("Cartridge file .crt: not on this core", rx, bottom - 14, 8, K.secondary_background_dim, rw, BODY)
    end
  end
  if part == "upper" then return end

  local state = play_state()
  local can_start = game and game.launchable and state == "idle" and not hardware_unavailable
  local label = "Start machine"
  local enabled = can_start and true or false
  local fn = function()
    if game then session.launch(game.id) end
  end
  if this_machine() then
    label = "Stop machine"
    enabled = true
    fn = function() session.stop(live) end
  elseif hardware_unavailable then
    label = "Status unavailable"
    enabled = false
  elseif state == "active" then
    label = "Machine in use"
    enabled = false
  end
  local idle = state == "idle" and not hardware_unavailable and systems.by_id[selected_core] ~= nil
  local setup_label = family().id == "zx81" and ("Set up " .. spec().mark) or "Set up system"
  text("Stop clears memory. Saved media stays on the library entry.", 8, note_y, 8, K.secondary_background_dim, W - 16, BODY)
  local bw = math.floor((W - 16 - 12) / 3)
  local function at(col, row) return 8 + (col - 1) * (bw + 6), rows_top() + (row - 1) * 18 end
  local x, y = at(1, 1)
  button("start", label, x, y, bw, 16, enabled, fn)
  x, y = at(2, 1)
  button("resume", "Return to play", x, y, bw, 16, state == "active" and not hardware_unavailable, function() session.resume() end)
  x, y = at(3, 1)
  button("disk", family().id == "fes.c64" and "Choose disk" or "Change media", x, y, bw, 16, this_machine() and live.removable_available, function()
    session.open_tape(live)
  end)
  x, y = at(1, 2)
  button("media", "Media for next start", x, y, bw, 16, idle and game and game.package_id and game.package_id ~= "", function()
    local slot = game.media and game.media[1]
    hardware.open_media({game_id=game.id, core_id=game.core_id, package_id=game.package_id, expected_media_id=slot and slot.media_id or ""})
  end)
  x, y = at(2, 2)
  button("expansions", "Expansion sockets", x, y, bw, 16, idle and game and game.package_id and game.package_id ~= "", function()
    hardware.open_expansions({game_id=game.id, core_id=game.core_id, package_id=game.package_id})
  end)
  x, y = at(3, 2)
  button("setup", setup_label, x, y, bw, 16, idle, function() hardware.setup({core_id=selected_core}) end)
  x, y = at(1, 3)
  button("machine", "Next machine", x, y, bw, 16, #entries > 1, next_machine)
  x, y = at(2, 3)
  button("edition", "Next edition", x, y, bw, 16, game and #editions_of(entries[entry_i]) > 1, next_edition)
  x, y = at(3, 3)
  button("system", "Next system", x, y, bw, 16, locked_core == "", next_system)
  x, y = at(1, 4)
  button("firmware", "Firmware", x, y, bw, 16, systems.by_id[selected_core] ~= nil, function() firmware_info(false) end)
  if locked_core == "" and #family().variants > 1 then
    x, y = at(2, 4)
    button("variant", "Variant: " .. system_label(), x, y, bw * 2 + 6, 16, true, next_variant)
  end
  footer()

  if part == "lower" then
    gfx.extend(sink)
    for i = 1, #sink do cmds[#cmds + 1] = sink[i] end
    sink = nil
  end
end

local function scene_same()
  if room.width ~= held_w or room.height ~= held_h then return false end
  if focus ~= held_focus or entry_i ~= held_entry or edition_i ~= held_edition then return false end
  if rev ~= held_rev or message ~= held_message then return false end
  if session.state() ~= held_session then return false end
  if (room.overlay and true or false) ~= held_overlay then return false end
  return true
end
local function remember_scene()
  held_w, held_h = room.width, room.height
  held_focus = focus
  held_entry, held_edition = entry_i, edition_i
  held_rev, held_message = rev, message
  held_overlay = overlay
  held_session = session.state()
end

local warm_px, warm_at
local pool_rows = 120
local function warm_done()
  return warm_px and warm_at > #warm_px
end
local function warm_more()
  if not warm_px then
    warm_px = {{8, "regular"}, {8, "bold"}, {16, "bold"}}
    warm_at = 1
  end
  local job = warm_px[warm_at]
  if job then
    text_height(job[1], job[2])
    text_height(job[1], BODY)
    text_height(job[1], TITLE)
    warm_at = warm_at + 1
  end
end

local function boot_step()
  if boot == 0 then
    paint_opening()
    boot = 1
    return
  end
  if boot == 1 then
    if #pool < pool_rows then
      recycle()
      local add = math.min(40, pool_rows - #pool)
      for _ = 1, add do pool[#pool + 1] = {} end
    elseif not warm_done() then
      warm_more()
    else
      boot = 2
    end
    if room.presented and same_appearance() and gfx.reuse() then return end
    paint_opening()
    return
  end
  if boot == 2 then
    picture("upper")
    gfx.paint(cmds)
    remember_scene()
    boot = 3
    return
  end
  if not scene_same() then
    boot = 2
    if not same_appearance() then
      paint_opening()
      return
    end
    if room.presented and gfx.reuse() then return end
    return
  end
  picture("lower")
  boot = 4
  remember_scene()
end

function load()
  last_hw = room.time
  read_hardware()
  library_generation = library_generation + 1
  local generation = library_generation
  library.query({
    platform = "fpga",
    core_ids = locked_core ~= "" and {locked_core} or systems.ids,
    sort = "title",
    limit = 2000,
  }, function(games, err)
    if generation ~= library_generation then return end
    if err then
      library_error = err
      all_entries = {}
      entries = {}
      entry_i, edition_i = 1, 1
      message = library_error
      rev = rev + 1
      firmware_info(true)
      return
    end
    library_error = ""
    if systems.by_id[selected_core] then
      message = "Choose a " .. system_label() .. " entry."
    else
      message = "The system " .. selected_core .. " is not supported by this workbench."
    end
    local prepared = {}
    for _, g in ipairs(games or {}) do
      if is_system(g) then prepared[#prepared + 1] = g end
    end
    local pending = 0
    local replacements = {}
    for _, g in ipairs(prepared) do
      local count = g.variant_count or 0
      local have = #(g.variants or {})
      if count > 1 and have <= 1 then
        pending = pending + 1
        local id = g.id
        local fallback = g
        library.game(id, function(detail, detail_err)
          if generation ~= library_generation then return end
          if detail and not detail_err and is_system(detail) then
            replacements[id] = detail
          else
            replacements[id] = fallback
          end
          pending = pending - 1
          if pending == 0 then
            local merged = {}
            for _, item in ipairs(prepared) do
              merged[#merged + 1] = replacements[item.id] or item
            end
            place_selected(merged, generation)
          end
        end)
      end
    end
    if pending == 0 then place_selected(prepared, generation) end
  end)
end

function update()
  local state = session.state()
  if state ~= observed_session then
    observed_session = state
    live = nil
    last_hw = room.time
    rev = rev + 1
    read_hardware()
  end
  if room.time - last_hw >= 15 then
    last_hw = room.time
    read_hardware()
  end
end

function on_resume()
  read_hardware()
  load()
end

function unload() remember() end

local function activate(id)
  for _, c in ipairs(controls) do
    if c.id == id then
      focus = id
      if c.enabled then c.fn() end
      remember()
      return true
    end
  end
  return false
end
function on_hover(id)
  for _, c in ipairs(controls) do
    if c.id == id then focus = id remember() return end
  end
end
function on_activate(id)
  if id == "back" then rooms.back() return end
  if id == "home" then rooms.home() return end
  activate(id)
end
function on_input(cmd)
  if cmd == "select" then return activate(focus) end
  if #controls == 0 then return false end
  local index = 1
  for i, c in ipairs(controls) do if c.id == focus then index = i end end
  if cmd == "tab" or cmd == "tab_prev" then
    index = (index - 1 + (cmd == "tab" and 1 or -1)) % #controls + 1
    focus = controls[index].id
    remember()
    return true
  end
  local dx, dy = 0, 0
  if cmd == "left" then dx = -1
  elseif cmd == "right" then dx = 1
  elseif cmd == "up" then dy = -1
  elseif cmd == "down" then dy = 1
  else return false end
  local here, best, score = controls[index], nil, math.huge
  for _, c in ipairs(controls) do
    local x, y = c.x - here.x, c.y - here.y
    local forward = x * dx + y * dy
    if forward > 1 then
      local cross = math.abs(dx ~= 0 and y or x)
      local distance = forward + cross * 3
      if distance < score then score, best = distance, c end
    end
  end
  if best then focus = best.id remember() end
  return true
end

function draw()
  measure_grid()
  if boot == 4 and scene_same() and room.presented and gfx.reuse() then return end
  if boot < 4 then
    boot_step()
    return
  end
  picture("all")
  gfx.paint(cmds)
  remember_scene()
end

end
