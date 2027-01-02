-- The system view: one machine's model, drive and games, in the late-90s
-- look (stdlib retro's grid, theme colours and faces). Every core opens it,
-- with or without a catalog presentation. The main path is model, drive,
-- games and one Start; the rest (About, Firmware, Expansions, disk tools)
-- sits under the Y menu. It uses the ordinary library launch, setup and
-- media paths; only navigation lives in room storage.
return function()
local systems = require "systems"
local families = require "families"
local search_keys = require "search_keys"
local selected_core = room.initial_core_id or ""

local nav = store.get("navigation", {})
local initial_game_id = room.initial_game_id or ""
local family_variants = type(nav.family_variants) == "table" and nav.family_variants or {}
local core_choices = type(nav.core_choices) == "table" and nav.core_choices or {}
if selected_core == "" and systems.by_id[nav.core_id or ""] then selected_core = nav.core_id end
if selected_core == "" then
  local first = systems.families[1]
  selected_core = first and first.variants[1].id or ""
end
-- A core with no catalog presentation still gets this view: a bare row
-- named by its catalog label and a family of its own.
if selected_core ~= "" and not systems.by_id[selected_core] then systems.add_bare(selected_core) end

local function spec() return systems.row(selected_core) end
local function family() return systems.family(selected_core) end
-- The family the view opened on. Its model row and title stay put when a
-- model from another family (a port) is chosen.
local opened = family()
-- The mark is for tiles and tabs: it may be made up from the core's id.
local function model_name(row) return row.model or row.label or row.id end

-- The model row: the family's models, then other installed cores of the
-- same systems (a port of the machine from another family), native first.
local variants_for, variants_list = nil, {}
local function variants()
  local fam = opened
  if variants_for == fam then return variants_list end
  local out, seen, sys = {}, {}, {}
  for _, v in ipairs(fam.variants) do
    out[#out + 1] = v
    seen[v.id] = true
    for _, s in ipairs(v.systems or {}) do sys[s] = true end
  end
  local extra = {}
  for _, row in ipairs(systems.rows) do
    -- Another arcade core is another board, not a model of this one.
    if not fam.arcade and not seen[row.id] and row.system and sys[row.system] then extra[#extra + 1] = row end
  end
  table.sort(extra, function(a, b)
    local pa, pb = a.origin == "mister-port", b.origin == "mister-port"
    if pa ~= pb then return pb end
    return false
  end)
  for _, row in ipairs(extra) do out[#out + 1] = row end
  variants_for, variants_list = fam, out
  return out
end
local function variant_ids()
  local ids = {}
  for _, v in ipairs(variants()) do ids[#ids + 1] = v.id end
  return ids
end
-- The family a model belongs to, for navigation memory: a port picked from
-- the model row is remembered against the family the view was opened for.
local home_family = opened.id

-- The launcher shows a family's firmware card: once on its first opening,
-- and again from the menu.
local function firmware_info(first_use)
  if selected_core == "" then return end
  local ids = {}
  for _, v in ipairs(family().variants) do ids[#ids + 1] = v.id end
  hardware.firmware_info({core_id=selected_core, family_id=family().id, family_label=family().label, core_ids=ids, first_use=first_use})
end

-- Colours and faces from the theme (retro by default).
local T, overlay = {}, false
local TITLE, BODY = "bold", "regular"
local function appearance()
  overlay = room.overlay and true or false
  T = room.theme or {}
  TITLE = T.title_face or "bold"
  BODY = T.body_face or "regular"
end
local function same_appearance()
  return (room.overlay and true or false) == overlay
end
local function class_color(name) return (T.classes or {})[name] or T.accent end
-- ink keeps c where it reads on surface (a theme surface name or a #hex
-- colour) and otherwise gives the theme's colour that does (room.ink), so
-- the view stays legible in every theme. dim allows secondary contrast.
local function ink(c, surface, dim)
  if not room.ink or type(c) ~= "string" then return c end
  return room.ink(c, surface, dim)
end

-- The logical grid (see stdlib retro): whole-pixel layout at an integer scale.
local scale, ox, oy, W, H = 1, 0, 0, 640, 360
local function measure_grid()
  local RW, RH = room.width or 1280, room.height or 720
  scale = math.max(1, math.floor(math.min(RW / 512, RH / 300)))
  W, H = math.floor(RW / scale), math.floor(RH / scale)
  ox, oy = math.floor((RW - W * scale) / 2), math.floor((RH - H * scale) / 2)
end
local HEAD_H, TOP_Y = 20, 48
local ROW_H, ROW_GAP = 18, 3
local function left_w() return math.floor(W * 0.32) end
local function right_x() return 8 + left_w() + 8 end
local function bottom_y() return H - 22 end

-- The selected model's list: its machine rows (the computer on its own),
-- then its titles, read a window of PAGE (50) rows at a time from the host's
-- library window, so a model with any number of titles lists all of them.
-- games[i] is row i, or nil while its window is not read; game_count()
-- is how many rows there are. A few windows are kept around the focus.
local games = {}
-- lst holds the rest of the list's state in one local (a Lua function has
-- at most 200, and this one is near that):
--   PAGE, KEEP: rows a window, windows kept
--   machine_rows: core_id -> machine rows, from one read of every model
--   title_total: the model's title count, once a window answered
--   pages: window index -> "reading" or the room time it arrived
--   letters: letter -> offset of its first title
--   seek: the game the list opens on, until its window arrives ({id, asked})
--   row_at: id -> place of a loaded row
--   jumped: the letter X last jumped to
--   running: the running title when no window read holds it
--   carts: core ids of installed kit cores that boot one cartridge image
--     (kit.cores `cartridge`), read with the machine rows; nil off a kit
--   kit_cores: core id -> installed kit core row (kit.cores), read with
--     the machine rows; a core with no library entry starts from its package
--   built_in: core id -> true when the host fills its firmware; nil until
--     the host answers a hardware read
local lst = {PAGE = 50, KEEP = 6, machine_rows = {}, title_total = nil, pages = {}, letters = {}, seek = nil, row_at = {}, generation = 0}
-- games_folders opens Settings › Games folders on this model's systems.
lst.games_folders = function() library.games_folders(spec().systems or {}) end
-- cart_systems is the systems whose scanned cartridges the selected model
-- lists: set only for a kit core that boots one cartridge image. Beside the
-- entries set up for it, its games are the library's rows of those systems
-- (the folders the kit scans), which start through session.launch_cartridge.
-- firmware_in_bios is true when a BIOS folder of a system this model plays
-- holds a file of its package's firmware size: the host starts with it.
lst.firmware_in_bios = function(k)
  local size = k and k.firmware_size
  if not size or not lst.bios_sizes then return false end
  for _, system in ipairs(spec().systems or {}) do
    if (lst.bios_sizes[system] or {})[tostring(size)] then return true end
  end
  return false
end
lst.cart_systems = function()
  if not (lst.carts and lst.carts[selected_core]) then return nil end
  local played = spec().systems
  return (played and played[1]) and played or nil
end
-- The search of the list, also in lst:
--   query: the search text as typed; asked: the text the list was read
--     with, "" for every title. query_due is when a changed text is next
--     looked up (a pause in typing)
--   typing, key_i: whether the on-screen keys are up, and the focused key
--   searchable: true once the model has more titles than the screen shows
--   before: the game under the cursor when the search began
lst.query, lst.asked, lst.query_due, lst.before = "", "", nil, nil
lst.typing, lst.key_i, lst.searchable = false, 1, false
-- Games known not to work on a model, or that the player hid there, are left
-- out of its list. show_hidden lists them, each with its reason (hidden_why),
-- and is kept for every model. hidden counts them: nil until a window
-- answered, and from a host that can't hide games.
lst.show_hidden = store.get("show_hidden", false)
-- has_titles is true when the model has games, also hidden ones and while a
-- search of them
-- finds none.
lst.has_titles = function() return lst.asked ~= "" or (lst.title_total or 0) > 0 or (lst.hidden or 0) > 0 end
-- package_core is the selected model's installed kit core when it starts
-- on its own: no library entry names it, it boots no cartridge, and it is
-- not one to set up first: a core the host starts from an entry, or one whose
-- firmware file the user chooses in setup.
lst.package_core = function()
  local k = lst.kit_cores and lst.kit_cores[selected_core]
  if not k or k.cartridge or (lst.machine_rows[selected_core] or {})[1] or lst.has_titles() then return nil end
  if lst.built_in and (families.host_starts(k, lst.built_in) or k.needs == "firmware") then return nil end
  return k
end
-- firmware_core is the selected model's installed kit core when all it
-- lacks is firmware the host fills itself: Start then makes its library
-- entry and starts it, with nothing to set up first.
lst.firmware_core = function()
  local k = lst.kit_cores and lst.kit_cores[selected_core]
  if not k or k.launchable or k.needs ~= "firmware" or not (lst.built_in and lst.built_in[selected_core]) then return nil end
  if (lst.machine_rows[selected_core] or {})[1] or lst.has_titles() then return nil end
  return k
end
-- bare_core is the selected model's installed kit core when it is a computer
-- the host can turn on with nothing in its drive: it has its firmware, and
-- takes its tapes and disks later. The host makes its library entry.
lst.bare_core = function()
  local k = lst.kit_cores and lst.kit_cores[selected_core]
  if not k or k.abi ~= "fes.computer" or spec().core_class == "console" or family().arcade or not lst.built_in then return nil end
  if k.launchable or families.host_starts(k, lst.built_in) or (k.needs == "firmware" and lst.firmware_in_bios(k)) then return k end
  return nil
end
-- A family core holds several models (48K, 128K, +3) in one package: its row
-- lists them as machine_models, and each is a tab like a model with a core of
-- its own. model_choice: core id -> value of the tab last chosen.
lst.model_choice = type(nav.machine_models) == "table" and nav.machine_models or {}
-- model is the selected tab's {value, label}, or nil for a core of one model.
lst.model = function(core_id)
  local models = systems.row(core_id or selected_core).machine_models
  if not models then return nil end
  local value = lst.model_choice[core_id or selected_core] or 0
  for _, m in ipairs(models) do if m.value == value then return m end end
  return models[1]
end
-- short_name is a model's name on its tab, beside the family's title: "PAL"
-- of "Commodore 64 (PAL)" and "128K/+2" of "ZX Spectrum 128K/+2".
lst.short_name = function(name, row)
  for _, known in ipairs({opened.label or "", row.label or "", row.maker or ""}) do
    if known ~= "" and string.sub(name, 1, #known + 1) == known .. " " then
      name = string.sub(name, #known + 2)
      break
    end
  end
  return string.match(name, "^%((.+)%)$") or name
end
-- holds_disk is true for an entry with an image for its hard disk.
lst.holds_disk = function(g)
  for _, slot in ipairs(g.media or {}) do
    if slot.role == "hard-disk" and (slot.media_id or "") ~= "" then return true end
  end
  return false
end
-- empty_disk is true for a model with a hard disk while no entry read so far
-- holds an image for it (titles: lst.disk_title); the second value is the
-- entry to choose one for. Games from folders have floppies.
lst.has_disk = function()
  local k = lst.kit_cores and lst.kit_cores[selected_core]
  return k and k.hard_disk == true
end
lst.empty_disk = function()
  if not lst.has_disk() or lst.disk_title then return false end
  local row
  for _, g in ipairs(lst.machine_rows[selected_core] or {}) do
    if lst.holds_disk(g) then return false end
    row = row or g
  end
  return true, row
end
-- turn_on_label says that a machine with a hard disk starts without one, as
-- what is on its disk is set up in the list. Else it names the chosen model where its short name is a machine's
-- ("128K/+2", not the "PAL" of a Commodore 64) and fits the button.
lst.turn_on_label = function()
  if lst.has_disk() then return "Turn on with no disk" end
  local m = lst.model()
  local name = m and lst.short_name(m.label, spec()) or ""
  if name == "" or string.sub(m.label, -#name) ~= name then return "Turn on" end
  -- The button's letters are 8 wide.
  local fits = math.floor((left_w() - 28) / 8)
  for _, label in ipairs({"Turn on the " .. name, "Turn on " .. name}) do
    if #label <= fits then return label end
  end
  return "Turn on"
end
-- tabs is the model row: {id, core, name, model}.
lst.tabs = function()
  local list = variants()
  if lst.tabs_for == list then return lst.tabs_list end
  local out = {}
  for _, v in ipairs(list) do
    if v.machine_models then
      for _, m in ipairs(v.machine_models) do
        out[#out + 1] = {id = v.id .. "#" .. m.value, core = v, name = lst.short_name(m.label, v), model = m}
      end
    else
      out[#out + 1] = {id = v.id, core = v, name = v.model or v.mark}
    end
  end
  lst.tabs_for, lst.tabs_list = list, out
  return out
end
lst.on_tab = function(tab)
  return tab.core.id == selected_core and (not tab.model or tab.model.value == lst.model().value)
end
-- name is the selected model's name in a sentence. A computer with no other
-- model beside it goes by its own name: its catalog model may list several
-- ("48K, 128K, +3 and Pentagon").
lst.name = function()
  local model = lst.model()
  return model and model.label or lst.core_name()
end
-- core_name names the core and not the model chosen on its tabs. A game is
-- hidden on all of them.
lst.core_name = function()
  local row = spec()
  if row.core_class == "computer" and #variants() < 2 then return row.label or model_name(row) end
  return model_name(row)
end
local game_i, scroll, scroll_pending = 1, 0, true
local focus = "game"
local right_focus = "game"
local live
local computers = {}
local machine_media = {}
-- packages[package_id][role]: true when that media role keeps what the
-- computer writes, false when it only reads. Missing means not known.
local packages = {}
-- start_disks[package_id] is the disk a title with none starts from.
local start_disks = {}
local hardware_unavailable = false
local rev = 0
local last_hw = 0
local hw_busy = false
local hw_refresh_pending = false
local observed_session = session.state()
local library_generation = 0
local library_error = ""
local library_loaded = false
-- The Y menu: nil when closed; "items" or "about" when open.
local menu, menu_i = nil, 1
-- The About page's catalog entry for the selected core, once read.
local about_entry, about_core, about_reading = nil, "", false
-- The About page's first shown line and how many lines it has and shows.
local about_top, about_rows, about_shown = 0, 0, 0
-- The picture is kept in parts, each a list of paint rows with its
-- controls: the header and model row, the machine panel, the drive, the
-- games, and the footer with the menu. A part is rebuilt only when what it
-- shows changed, and one draw rebuilds at most one part, so no one callback
-- builds the whole screen (#1770: a kit starting a core leaves little time
-- for a callback).
local pool, sink, control_sink = {}, nil, nil
local head = {rows = {}, controls = {}, sig = nil}
local upper = {rows = {}, controls = {}, sig = nil}
local lower = {rows = {}, controls = {}, sig = nil}
local listing, listing_end = {rows = {}, controls = {}, sig = nil}, {rows = {}, controls = {}, sig = nil}
local top = {rows = {}, controls = {}, sig = nil}
-- Where the drive part ended; the games part starts there.
local games_y = TOP_Y
local opening = {rows = {}, controls = {}}
local cmds = {}
local heights = {}
local boot = 0
local held_w, held_h, held_rev, held_overlay, held_session, held_icon = -1, -1, -1, false, "", ""
local visible_games = 1

local chosen = initial_game_id ~= "" and initial_game_id or (core_choices[selected_core] or {}).game_id or ""
-- A family's one tile opens the family, not a model: return to the model last
-- browsed there unless a game was asked for. A model's own tile
-- (room.initial_model) opens that model.
if initial_game_id == "" and not room.initial_model then
  local last = family_variants[home_family]
  if last and last ~= selected_core and systems.by_id[last] then
    for _, v in ipairs(variants()) do
      if v.id == last then
        selected_core = last
        chosen = (core_choices[selected_core] or {}).game_id or ""
      end
    end
  end
end
local message = ""

local function take()
  local n = #pool
  if n == 0 then return {} end
  local row = pool[n]
  pool[n] = nil
  return row
end
-- begin starts rebuilding one part, returning its old rows to the pool.
local function begin(part)
  local rows = part.rows
  for i = #rows, 1, -1 do
    pool[#pool + 1] = rows[i]
    rows[i] = nil
  end
  part.controls = {}
  sink, control_sink = rows, part.controls
end
local function push(row)
  sink[#sink + 1] = row
end
local function clear_row(c)
  local row = take()
  row[1], row[2] = "c", c
  row[3], row[4], row[5], row[6], row[7], row[8], row[9] = nil, nil, nil, nil, nil, nil, nil
  push(row)
end
local function image_row(img, x, y, w, h)
  if not img or not img.ready or img.err then return end
  local row = take()
  row[1], row[2], row[3], row[4], row[5], row[6] = "i", img, ox + x * scale, oy + y * scale, w * scale, h * scale
  row[7], row[8], row[9] = nil, nil, nil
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
  row[5], row[6], row[7], row[8], row[9] = px(size, face), c or T.text, (w or 0) * scale, face or BODY, align or "left"
  push(row)
end
local function hit(id, x, y, w, h)
  local row = take()
  row[1], row[2], row[3], row[4], row[5], row[6] = "h", id, ox + x * scale, oy + y * scale, w * scale, h * scale
  row[7], row[8], row[9] = nil, nil, nil
  push(row)
end
-- Text height in logical pixels.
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
-- families.measure remembers results, so a repaint does not measure again.
local function text_width(s, size, face)
  local w = families.measure(s, px(size, face), face)
  return math.ceil(w / scale)
end
local function bevel(x, y, w, h, fill, inset)
  local light, dark = T.bevel_light, T.bevel_dark
  if inset then light, dark = dark, light end
  rect(x, y, w, h, fill or T.raised)
  rect(x, y, w, 1, light)
  rect(x, y, 1, h, light)
  rect(x, y + h - 1, w, 1, dark)
  rect(x + w - 1, y, 1, h, dark)
end
local bars = {}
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
  image_row(img, x, y, w, h)
end
local function outline(x, y, w, h, t, c)
  rect(x, y, w, t, c)
  rect(x, y + h - t, w, t, c)
  rect(x, y, t, h, c)
  rect(x + w - t, y, t, h, c)
end
-- Focus: a frame outside the control and a ▶ before it.
local function focus_mark(x, y, w, h)
  outline(x - 2, y - 2, w + 4, h + 4, 1, T.text)
  text("▶", x - 11, y + math.floor((h - 8) / 2), 8, T.highlight, 0, "pixel")
end
local function control(id, x, y, w, h, enabled, fn)
  hit(id, x, y, w, h)
  control_sink[#control_sink + 1] = {id = id, enabled = enabled and true or false, fn = fn}
end
local function find_control(id)
  for _, part in ipairs({head, upper, lower, listing, top}) do
    for _, c in ipairs(part.controls) do if c.id == id then return c end end
  end
  return nil
end
local function has_control(id) return find_control(id) ~= nil end
-- primary marks the screen's main action.
local function button(id, label, x, y, w, h, enabled, fn, primary)
  local on = enabled and true or false
  if primary and on then
    select_bar(x, y, w, h)
  else
    bevel(x, y, w, h, on and T.raised or T.surface)
  end
  local th = text_height(8, TITLE)
  text(label, x + 6, y + math.floor((h - th) / 2), 8, ink(on and T.on_accent or T.bevel_dark, (primary and on) and "highlight" or (on and "raised" or "surface"), not on), w - 12, TITLE, "center")
  if id == focus and not menu then focus_mark(x, y, w, h) end
  control(id, x, y, w, h, on, fn)
end
local function badge(label, x, y, fill)
  local w = text_width(label, 8, "pixel") + 6
  rect(x, y, w, 11, fill)
  text(label, x + 3, y + 2, 8, ink(T.text, fill), 0, "pixel")
  return w
end
-- Wrapped lines are kept per text, width and scale: the fixed facts wrap
-- the same way on every repaint.
local wrapped, wrapped_scale = {}, 0
local function wrap(s, w)
  if wrapped_scale ~= scale then wrapped, wrapped_scale = {}, scale end
  local key = w .. ":" .. s
  if wrapped[key] then return wrapped[key] end
  local lines, cur = {}, ""
  for word in string.gmatch(s, "%S+") do
    local try = cur == "" and word or (cur .. " " .. word)
    if cur ~= "" and text_width(try, 8, BODY) > w then
      lines[#lines + 1] = cur
      cur = word
    else
      cur = try
    end
  end
  if cur ~= "" then lines[#lines + 1] = cur end
  wrapped[key] = lines
  return lines
end

local variant_set_for, variant_set = nil, {}
local function in_view(core_id)
  if variant_set_for ~= variants() then
    variant_set = {}
    for _, v in ipairs(variants()) do variant_set[v.id] = true end
    variant_set_for = variants()
  end
  return variant_set[core_id or ""] == true
end
local function is_system(g)
  return type(g) == "table" and in_view(g.core_id) and g.id and g.id ~= ""
end
local function media_word(g)
  local m = g.media
  local slot = m and m[1]
  if not slot then return "" end
  local role = slot.role
  if role == "disk" then return "Disk" end
  if role == "cartridge" then return "Cartridge" end
  if role == "hard-disk" then return "Hard disk" end
  if role == "floppy" then return systems.floppy_name(spec(), slot.unit) end
  if role == "cd" then return "CD-ROM" end
  if role == "cassette" then return spec().disk and "Tape" or ((spec().media or ""):match("^%a+") or "Tape") end
  return ""
end
-- Slot-level helpers live on lst to stay well under Lua's 200-local ceiling.
lst.slot_word = function(slot)
  if not slot then return "" end
  local role = slot.role
  if role == "disk" then return "Disk" end
  if role == "cartridge" then return "Cartridge" end
  if role == "hard-disk" then return "Hard disk" end
  if role == "floppy" then return systems.floppy_name(spec(), slot.unit) end
  if role == "cd" then return "CD-ROM" end
  if role == "cassette" then return spec().disk and "Tape" or ((spec().media or ""):match("^%a+") or "Tape") end
  return ""
end
-- The plain word for the medium the catalog row names: "disc" for a "GD-ROM".
lst.row_noun = function()
  local media = string.lower(spec().media or "")
  return media:match("^[cg]d%-rom") and "disc" or media:match("^hard disk") or media:match("^%a+") or "media"
end
lst.slot_noun = function(slot)
  local w = lst.slot_word(slot)
  return w ~= "" and string.lower(w) or lst.row_noun()
end
-- media_kind is the kind of medium the system's catalog row names ("Cassette"
-- from "Cassette .p", "Hard disk" from "Hard disk .img", "Tape" from "Tape or
-- snapshot" or "Tape, snapshot or disk"), "Disc" for a disc system whose row
-- names none, or nil.
lst.media_kind = function()
  local media = spec().media or ""
  local kind = (media:match("^([%a ]-)%s*%.") or ""):gsub("%s+$", "")
  -- "Tape or snapshot" and "Tape, snapshot or disk" name several media with no
  -- file type: the first leads.
  if kind == "" then kind = media:match("^(%a+),") or media:match("^(%a+) or ") or "" end
  return kind ~= "" and kind or spec().disc and "Disc" or nil
end
lst.slot_lead = function(slot)
  local role = slot and slot.role or ""
  if role == "disk" then return spec().drive or "Drive" end
  if role == "cassette" then return "Cassette" end
  if role == "cartridge" then return "Cartridge" end
  if role == "hard-disk" then return "Hard disk" end
  if role == "floppy" then return systems.floppy_name(spec(), slot.unit) end
  if role == "cd" then return "CD-ROM" end
  return spec().disk and "Media" or spec().drive or lst.media_kind() or "Cassette"
end
lst.slot_by_unit = function(g, unit)
  for _, s in ipairs((g and g.media) or {}) do
    if (s.unit or 0) == unit then return s end
  end
  return nil
end
lst.unit_name = function(unit)
  if live and live.media_names and live.media_names[unit] and live.media_names[unit] ~= "" then
    return live.media_names[unit]
  end
  if unit == 0 and live and live.media_name and live.media_name ~= "" then
    return live.media_name
  end
  return ""
end
lst.slot_set_size = function(slot)
  if not slot or not slot.media_id or slot.media_id == "" then return 0 end
  return 1 + #(slot.more or {})
end
lst.slot_set_disk = function(slot, k)
  if not slot then return nil, nil end
  if k == 1 then return slot.media_id, slot.name or "" end
  local item = (slot.more or {})[k - 1]
  if item then return item.media_id, item.media_name end
  return nil, nil
end
-- A set counts disks, whichever floppy drive they go in.
lst.set_word = function(slot)
  return slot and slot.role == "floppy" and "Disk" or lst.slot_word(slot)
end
lst.set_noun = function(slot)
  return slot and slot.role == "floppy" and "disk" or lst.slot_noun(slot)
end
-- drive_noun also names a floppy's drive, which tells two apart.
lst.drive_noun = function(slot)
  return slot.role == "floppy" and "disk for " .. systems.floppy_name(spec(), slot.unit):match("%S+$") or lst.set_noun(slot)
end
lst.holds_set = function(slot)
  return slot.role == "disk" or slot.role == "cassette" or slot.role == "floppy"
end
lst.slot_in_drive = function(slot)
  -- A drive that keeps changes reports its disk by ID, which settles it.
  for _, u in ipairs((live and live.media_units) or {}) do
    if slot and u.unit == (slot.unit or 0) and u.media_id then
      for k = 1, lst.slot_set_size(slot) do
        if lst.slot_set_disk(slot, k) == u.media_id then return k end
      end
      return nil
    end
  end
  local name = lst.unit_name(slot and slot.unit or 0)
  if name == "" then return 1 end
  for k = 1, lst.slot_set_size(slot) do
    local _, n = lst.slot_set_disk(slot, k)
    if n ~= "" and n == name then return k end
  end
  return nil
end
lst.slot_role_for_interface = function(iface)
  if iface == "fes.media.zx81-tape" or iface == "fes.media.spectrum-tape" then return "cassette" end
  if iface == "fes.media.pc-floppy" then return "floppy" end
  if iface == "fes.media.atapi-cd" then return "cd" end
  if iface == "fes.media.ata-disk" then return "hard-disk" end
  return "disk"
end
-- A disk set: disk 1 is the primary slot's own medium, then slot.more in order.
local function set_size(g)
  local m = g and g.media
  return lst.slot_set_size(m and m[1])
end
-- Which disk of the set is in the running machine's drive: the one it
-- started with until a change names another. Nil when it is not one of them.
local function disk_in_drive(g)
  local m = g and g.media
  return lst.slot_in_drive(m and m[1])
end
local function game_sub(g)
  if g.core_entry_kind == "machine" then
    if spec().core_class == "console" then return "Start console" end
    return lst.drive_name(g) or lst.has_disk() and "No hard disk" or "The computer on its own"
  end
  local slots = g.media
  if slots and #slots > 1 then
    local parts = {}
    for _, slot in ipairs(slots) do
      local w = string.lower(lst.slot_word(slot))
      local n = lst.slot_set_size(slot)
      if n > 1 and lst.holds_set(slot) then
        parts[#parts + 1] = n .. " " .. string.lower(lst.set_word(slot)) .. "s"
      elseif w ~= "" then
        parts[#parts + 1] = w
      end
    end
    if #parts > 0 then return table.concat(parts, " + ") end
  end
  local n = set_size(g)
  if n > 1 then return n .. " " .. string.lower(lst.set_word(slots[1])) .. "s" end
  return string.lower(media_word(g))
end
local function focused()
  return games[game_i]
end
local function remember()
  if selected_core == "" then return end
  local game = focused()
  local game_id = game and game.id or chosen
  if game_id ~= "" then chosen = game_id end
  family_variants[home_family] = selected_core
  if lst.asked == "" then
    -- at is the game's place, so the list reopens on its window.
    core_choices[selected_core] = {game_id = game_id, at = game and game_i or (core_choices[selected_core] or {}).at}
  elseif game then
    -- Its place among the results says nothing about the whole list; the
    -- game's id is enough to reopen on it.
    core_choices[selected_core] = {game_id = game_id}
  end
  store.set("navigation", {
    family_variants = family_variants, core_choices = core_choices,
    core_id = selected_core, machine_models = lst.model_choice,
  })
end
-- A search lists titles alone, without the computer on its own.
local function machine_count()
  if lst.asked ~= "" then return 0 end
  return #(lst.machine_rows[selected_core] or {})
end
local function title_count()
  return lst.title_total or 0
end
local function game_count()
  return machine_count() + title_count()
end
local function keep_visible()
  if game_i <= scroll then scroll = game_i - 1 end
  if game_i > scroll + visible_games then scroll = game_i - visible_games end
  if scroll > game_count() - visible_games then scroll = game_count() - visible_games end
  if scroll < 0 then scroll = 0 end
end
-- A loaded row's place in the list, or nil.
local function place_of(id)
  if not id or id == "" then return nil end
  return lst.row_at[id]
end

local read_window, open_list
-- want_rows asks for the windows holding rows first to last, and drops
-- windows far from them once more than KEEP are held.
local function want_rows(first, last)
  local m = machine_count()
  if lst.title_total and lst.title_total == 0 then return end
  local from = math.max(0, math.floor((first - m - 1) / lst.PAGE))
  local to = math.max(from, math.floor((last - m - 1) / lst.PAGE))
  if lst.title_total then to = math.min(to, math.floor(math.max(0, lst.title_total - 1) / lst.PAGE)) end
  for p = from, to do
    if not lst.pages[p] then read_window(p) end
  end
  local held = {}
  for p in pairs(lst.pages) do held[#held + 1] = p end
  if #held <= lst.KEEP then return end
  local centre = (from + to) / 2
  table.sort(held, function(a, b) return math.abs(a - centre) > math.abs(b - centre) end)
  for k = 1, #held - lst.KEEP do
    local p = held[k]
    if p < from or p > to then
      lst.pages[p] = nil
      for i = m + p * lst.PAGE + 1, m + (p + 1) * lst.PAGE do
        local g = games[i]
        if g then lst.row_at[g.id], games[i] = nil, nil end
      end
    end
  end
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
    computers, machine_media, packages, start_disks = {}, {}, {}, {}
    lst.built_in = nil
    if value and not err then
      lst.built_in = value.built_in_firmware or {}
      lst.bios_sizes = value.bios_sizes or {}
      lst.missing_bios = value.missing_bios or {}
      live = value.session
      hardware_unavailable = false
      packages = value.packages or {}
      start_disks = value.start_disks or {}
      for _, c in ipairs(value.computers or {}) do computers[c.core_id] = c end
      for _, m in ipairs(value.machines or {}) do
        if m.game_id ~= "" and m.media_name ~= "" then machine_media[m.game_id] = m.media_name end
      end
    else
      live = nil
      hardware_unavailable = true
    end
    if lst.query ~= "" then lst.sync_modal() end
    if live and live.state == "active" and live.game_id and live.game_id ~= "" and
        not lst.row_at[live.game_id] and not (lst.running and lst.running.id == live.game_id) then
      local id = live.game_id
      lst.running = {id = id}
      library.game(id, function(detail, detail_err)
        if lst.running and lst.running.id == id and detail and not detail_err then
          detail.core_entry_kind = "title"
          lst.running = detail
          rev = rev + 1
        end
      end)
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
-- sync_modal takes B and Y from the launcher while the menu or the keys are
-- up. A search takes B too, to clear it, except over a running game, where
-- B and Y keep their usual work.
lst.sync_modal = function()
  room.modal(menu ~= nil or lst.typing or (lst.query ~= "" and play_state() ~= "active"))
end
-- One scan per paint: the panel, its buttons and the right column all ask.
local painting, painted_running = false, nil
local function find_running()
  if not live or live.state ~= "active" then return nil end
  local at = place_of(live.game_id)
  if at then return games[at] end
  -- A running title outside the windows read is read on its own.
  local r = lst.running
  if r and r.id == live.game_id and r.core_id == selected_core then return r end
  return nil
end
local function running_game()
  if painting then return painted_running end
  return find_running()
end
local function this_machine()
  local game = focused()
  return live and game and live.state == "active" and live.game_id == game.id
end
-- machine_word is what a sentence calls the selected machine.
lst.machine_word = function()
  local class = spec().core_class
  if class == "console" or class == "handheld" then return "console" end
  return class == "arcade" and "game" or "computer"
end
-- What the machine panel says about starting: a word and one line.
local function readiness()
  if hardware_unavailable then return "Unavailable", "Can't check this " .. lst.machine_word() .. " right now." end
  if running_game() then return "Running", "Running on this TV." end
  if (lst.missing_bios or {})[selected_core] and lst.kit_cores and lst.kit_cores[selected_core] then
    return "Needs BIOS", "Add it in " .. room.hint("Y Menu") .. " › Firmware / BIOS."
  end
  local k = lst.package_core()
  if k then
    if k.launchable then return "Ready", "" end
    return "Unavailable", (k.block or "") ~= "" and k.block or "This core can't start yet."
  end
  if lst.firmware_core() then return "Ready", "" end
  local c = computers[selected_core]
  if c and not c.ready then
    local why = c.unavailable_reason or ""
    if why == "Needs a video part" then why = "Display setup incomplete." end
    return "Unavailable", why ~= "" and why or "This " .. lst.machine_word() .. " can't start yet."
  end
  local game = focused()
  if game and game.firmware_required and not game.firmware_ready then
    return "Unavailable", "Needs its firmware files before it can start."
  end
  if game and (game.hidden_why or "") ~= "" then return "Hidden", game.hidden_why end
  if c or game or lst.asked ~= "" or lst.bare_core() then return "Ready", "" end
  local installed = lst.kit_cores and lst.kit_cores[selected_core]
  if installed and installed.needs == "firmware" and not (lst.built_in or {})[selected_core] and not lst.firmware_in_bios(installed) then
    return "Unavailable", "Needs its firmware files before it can start."
  end
  -- A cartridge console needs no set-up: only games in its folder.
  if lst.looking then
    local files = families.files_line(lst.files or 0)
    return "Looking…", files == "" and "Reading its games folder." or "Reading its games folder: " .. files .. "."
  end
  if (lst.hidden or 0) > 0 then return "No games shown", "Y Menu › Show hidden games lists the ones that don't work here." end
  if systems.by_core(family()) then return "No games yet", "Add a game file to play." end
  if lst.cart_systems() then return "No games yet", "Pick a folder with its games, or see where FES looks." end
  return "Unavailable", "Not set up on this FES yet."
end

local function choose_core(core_id)
  if core_id == selected_core or not in_view(core_id) then return end
  lst.start_pending = nil
  lst.looking, lst.unread, lst.scan_due, lst.hidden = nil, 0, 0, nil
  remember()
  selected_core = core_id
  chosen = (core_choices[core_id] or {}).game_id or ""
  message = library_error
  -- A search is of one model's games.
  lst.query, lst.asked, lst.query_due, lst.before, lst.searchable = "", "", nil, nil, false
  lst.sync_modal()
  -- The machine rows of every model are here; the titles are read for
  -- this model as its windows are wanted.
  open_list(core_choices[core_id])
  remember()
end
lst.choose_tab = function(tab)
  if not tab or lst.on_tab(tab) then return end
  if tab.model then lst.model_choice[tab.core.id] = tab.model.value end
  if tab.core.id ~= selected_core then return choose_core(tab.core.id) end
  -- The models of one core play the same games: the list stays as it is.
  lst.start_pending, message = nil, library_error
  rev = rev + 1
  remember()
end
local function step_model(d)
  local list = lst.tabs()
  for i, tab in ipairs(list) do
    if lst.on_tab(tab) then
      lst.choose_tab(list[i + d])
      return
    end
  end
end
local function launch(game)
  if not game then
    -- The list is being read again (back from Get More, a rescan): the row
    -- under the cursor arrives in a moment. Start it then, rather than
    -- dropping the press.
    -- The game it was meant for is kept with the press: the sought game's
    -- id while the list looks for it, so a row that takes its place (a
    -- rescan removed it) is never started instead.
    -- A changed search has no such row: prev_games is false.
    if (not library_loaded or lst.seek) and lst.prev_games ~= false then
      local was = (lst.prev_games or {})[game_i]
      lst.start_pending = {i = game_i, id = lst.seek and lst.seek.id or (was and was.id)}
    end
    return
  end
  lst.start_pending = nil
  if hardware_unavailable then
    message = "Can't check this " .. lst.machine_word() .. " right now."
  elseif live and live.state == "active" and live.game_id == game.id then
    session.resume()
  elseif play_state() ~= "idle" then
    message = "Stop the running game before starting another."
  elseif not game.launchable then
    message = "This game can't start yet."
  elseif game.cartridge_core then
    session.launch_cartridge(game.id, game.cartridge_core, lst.model(game.cartridge_core))
  else
    session.launch(game.id)
  end
  rev = rev + 1
end
-- The shelf is per family; any of its entries names the installed package.
local function shelf_package()
  local game = focused() or games[1]
  return game and game.package_id or ""
end
-- Whether role on pkg keeps what the computer writes: true, false or nil
-- when not known. With no role, a package with one media role answers for it.
local function media_saves(pkg, role)
  local roles = pkg and packages[pkg]
  if not roles then return nil end
  if role and role ~= "" then return roles[role] end
  local only, n = nil, 0
  for _, saves in pairs(roles) do only, n = saves, n + 1 end
  if n == 1 then return only end
  return nil
end
local function open_disks()
  local pkg = shelf_package()
  if pkg == "" then return end
  hardware.open_disks({core_id=selected_core, package_id=pkg})
end
-- Next disk puts the following disk of the set in the running machine's
-- drive, after the last one the first again.
lst.next_slot_disk = function(slot)
  local n = lst.slot_set_size(slot)
  if not live or n < 2 then return end
  local k = lst.slot_in_drive(slot) or 0
  local id, name = lst.slot_set_disk(slot, k % n + 1)
  if not id or name == "" then
    local word = lst.set_noun(slot)
    message = "This " .. word .. " can't be put in from here. Choose it with Change the " .. word .. "."
    return
  end
  session.change_disk(live, id, name, slot.unit or 0)
  -- The drive row follows the kit: read it again shortly.
  last_hw = room.time - 12
end
-- choose_media opens the media picker for the next start, for one slot of a
-- library entry. A game from a folder has none: its file is the medium.
lst.choose_media = function(game, slot)
  menu = nil
  hardware.open_media({game_id=game.id, core_id=game.core_id, package_id=game.package_id, unit=slot and slot.unit or 0, expected_media_id=slot and slot.media_id or ""})
end

-- A title with no disk of its own may still start from one: the PC/XT's
-- bundled FreeDOS disk. It saves changes like any disk in that drive.
local function start_disk(game)
  local slot = game and game.media and game.media[1]
  if not game or (slot and slot.media_id and slot.media_id ~= "") then return nil end
  return start_disks[game.package_id or ""]
end
lst.drive_name = function(game)
  if start_disk(game) then return start_disk(game) end
  -- A folder game's file goes in when it starts.
  if game and game.cartridge_core then return systems.title_line(game) end
  local slot = game and game.media and game.media[1]
  if not game or not slot or not slot.media_id or slot.media_id == "" then return nil end
  if game.core_entry_kind ~= "machine" then return systems.title_line(game) end
  return machine_media[game.id] or "Saved " .. string.lower(media_word(game) ~= "" and media_word(game) or "media")
end
local function drive_role(game)
  local slot = game and game.media and game.media[1]
  local role = slot and slot.role or ""
  if start_disk(game) then role = "disk" end
  return role
end
local function media_noun(game)
  local word = media_word(game or {})
  return word ~= "" and string.lower(word) or lst.has_disk() and "hard disk" or lst.row_noun()
end
-- Choosing a medium for the next start needs a library entry to keep it in,
-- which a game from a folder does not have: its file is the disk.
local function can_change_media(game)
  if not game then return false end
  return (game.package_id or "") ~= "" and play_state() == "idle" and not hardware_unavailable
end

-- starts_bare says a console starts without a disc (the Dreamcast). Its discs
-- start from the list, so its own entry has no drive to fill.
lst.starts_bare = function()
  local k = lst.kit_cores and lst.kit_cores[selected_core]
  return k and k.cartridge and k.needs == "none" and spec().core_class == "console"
end

-- The Y menu's entries for the selected model.
local function menu_items()
  local game = focused()
  local known = selected_core ~= ""
  local out = {}
  if lst.searchable or lst.query ~= "" then
    out[#out + 1] = {id = "find", label = "Search games", enabled = true, fn = function() lst.start_typing() end}
  end
  out[#out + 1] = {id = "about", label = "About the " .. lst.name(), enabled = known, fn = function()
    menu, about_top = "about", 0
    if about_core ~= selected_core then about_entry, about_core = nil, selected_core end
    if not about_entry and not about_reading then
      about_reading = true
      catalog.snapshot(false, function(snap, err)
        about_reading = false
        about_entry = false
        if snap and not err then
          for _, c in ipairs(snap.cores or {}) do
            if c.core_id == about_core and (c.installed or not about_entry) then about_entry = c end
          end
        end
        rev = rev + 1
      end)
    end
  end}
  out[#out + 1] = {id = "firmware", label = "Firmware / BIOS", enabled = known, fn = function() menu = nil firmware_info(false) end}
  local own = game and game.core_id == selected_core and game or {}
  -- A family core's settings belong to one library entry. Turn on and folder
  -- games have none: they start on the model of the tab.
  if known and hardware.has_settings(selected_core) and (not lst.model() or (own.package_id or "") ~= "") then
    out[#out + 1] = {id = "core_settings", label = "Core settings", enabled = play_state() == "idle", fn = function()
      menu = nil
      hardware.core_settings({core_id = selected_core, game_id = own.id, title = own.title})
    end}
  end
  local kit_core = lst.kit_cores and lst.kit_cores[selected_core]
  if kit_core and kit_core.needs == "firmware" then
    -- Another entry with a ROM of the player's own.
    out[#out + 1] = {id = "setup", label = "Set up system", enabled = play_state() == "idle" and not hardware_unavailable,
      fn = function() menu = nil hardware.setup({core_id = selected_core}) end}
  end
  if family().id == "zx81" then
    -- The workshop reads the machine itself, so it opens in any state.
    out[#out + 1] = {id = "expansions", label = "Expansions", enabled = known, fn = function()
      menu = nil
      rooms.open("example.hardware", {game_id = game and game.id or "", core_id = selected_core})
    end}
  end
  -- A drive that cannot write has no shelf of disks to keep.
  if spec().shelf and media_saves(shelf_package(), "disk") ~= false then
    out[#out + 1] = {id = "disks", label = "Your disks", enabled = shelf_package() ~= "" and not hardware_unavailable,
      fn = function() menu = nil open_disks() end}
  end
  -- What a library entry has in its drives at the next start.
  if game and not this_machine() and (game.package_id or "") ~= "" and not lst.starts_bare() then
    local slots = game.media or {}
    for i = 1, math.max(1, #slots) do
      local slot = slots[i]
      local noun = slot and lst.drive_noun(slot) or media_noun(game)
      out[#out + 1] = {id = "media:" .. (slot and slot.unit or 0), label = "Choose a " .. noun, enabled = can_change_media(game),
        fn = function() lst.choose_media(game, slot) end}
    end
  end
  -- A stopped game with a disk or tape can take another after its last. A
  -- built-in start disk is not the game's own, so there is nothing to follow.
  if not this_machine() and not start_disk(game) then
    local eligible = {}
    for _, slot in ipairs((game and game.media) or {}) do
      if lst.holds_set(slot) and slot.media_id and slot.media_id ~= "" and lst.slot_set_size(slot) < 16 then
        eligible[#eligible + 1] = slot
      end
    end
    if #eligible == 1 then
      local s = eligible[1]
      local noun = lst.set_noun(s)
      out[#out + 1] = {id = "add_disk", label = "Add a " .. noun .. " to this game", enabled = can_change_media(game),
        fn = function()
          menu = nil
          hardware.add_disk({game_id=game.id, core_id=game.core_id, package_id=game.package_id, unit=s.unit or 0, expected_media_id=s.media_id or ""})
        end}
    elseif #eligible > 1 then
      for _, s in ipairs(eligible) do
        local noun = lst.drive_noun(s)
        local unit = s.unit or 0
        out[#out + 1] = {id = "add_disk:" .. unit, label = "Add a " .. noun .. " to this game", enabled = can_change_media(game),
          fn = function()
            menu = nil
            hardware.add_disk({game_id=game.id, core_id=game.core_id, package_id=game.package_id, unit=unit, expected_media_id=s.media_id or ""})
          end}
      end
    end
  end
  if (spec().systems or {})[1] and not systems.by_core(family()) then
    out[#out + 1] = {id = "games_folders", label = "Games folders", enabled = play_state() ~= "active", fn = function() menu = nil lst.games_folders() end}
  end
  if lst.hidden and game and game.core_entry_kind == "title" and not this_machine() then
    local why = game.hidden_why or ""
    out[#out + 1] = {id = "hide", label = why ~= "" and "Stop hiding this game" or "Hide this game on the " .. lst.core_name(),
      enabled = library_loaded, fn = function() lst.set_hidden(game, why == "") end}
  end
  if (lst.hidden or 0) > 0 then
    out[#out + 1] = {id = "show_hidden", label = lst.show_hidden and "Leave out the hidden games" or "Show hidden games (" .. lst.hidden .. ")",
      enabled = library_loaded, fn = function() lst.toggle_hidden() end}
  end
  return out
end
local function close_menu()
  menu = nil
  lst.sync_modal()
  rev = rev + 1
end
local function open_menu()
  menu, menu_i = "items", 1
  lst.sync_modal()
  rev = rev + 1
end

local function background()
  if overlay then
    clear_row({r = 8, g = 8, b = 16, a = 200})
    return
  end
  clear_row(T.background)
  local top_c, bottom_c = T.background, T.background_end or T.background
  if top_c ~= bottom_c then image_row(image.gradient(W, H, top_c, bottom_c), 0, 0, W, H) end
end

local function header()
  rect(0, 0, W, HEAD_H, T.header_bar)
  rect(0, HEAD_H, W, 1, T.secondary)
  text("FES", 8, 6, 8, ink(T.highlight, "header_bar"), 0, TITLE)
  text("SYSTEMS", 8 + text_width("FES", 8, TITLE) + 12, 6, 8, ink(T.secondary, "header_bar", true), 0, TITLE)
  local kit = room.kit_name and room.kit_name() or ""
  if kit ~= "" then text(kit, W - 8, 6, 8, ink(T.bevel_light, "header_bar", true), 0, TITLE, "right") end
end

local function paint_opening()
  begin(opening)
  appearance()
  measure_grid()
  background()
  header()
  text(string.upper(opened.label), 8, 26, 16, ink(T.highlight, "background"), W - 16, TITLE)
  text("Opening the " .. opened.label .. "…", 8, TOP_Y + 4, 8, ink(T.text, "background"), W - 16, BODY)
  gfx.paint(opening.rows)
end

-- The project a model comes from, for its tab: named only when it is not FES's
-- own, to leave the row room for models.
local function tab_origin(v)
  local name = v.origin_name or ""
  return name ~= "FES" and name or ""
end

local function models()
  local label = string.upper(opened.label)
  local tw = text_width(label, 16, TITLE)
  text(label, 8, 26, 16, ink(T.highlight, "background"), W - 16, TITLE)
  local list = lst.tabs()
  if #list < 2 then return end
  local x, y, h = 8 + tw + 12, 27, 14
  -- Tabs that do not fit start from the selected one's neighbourhood.
  local widths, first = {}, 1
  for i, v in ipairs(list) do
    widths[i] = text_width(v.name, 8, TITLE) + 10 + (tab_origin(v.core) ~= "" and text_width(tab_origin(v.core), 8, "pixel") + 10 or 0)
    if lst.on_tab(v) then
      local room_w, j = W - 8 - x, i
      local used = widths[i]
      while j > 1 and used + widths[j - 1] + 4 <= room_w / 2 do
        j = j - 1
        used = used + widths[j] + 4
      end
      first = j
    end
  end
  for i = first, #list do
    local v = list[i]
    local w = widths[i] or (text_width(v.name, 8, TITLE) + 10)
    if x + w > W - 8 then break end
    local on = lst.on_tab(v)
    if on then select_bar(x, y, w, h) else bevel(x, y, w, h) end
    text(v.name, x + 5, y + 3, 8, ink(T.on_accent, on and "highlight" or "raised"), 0, TITLE)
    local from = tab_origin(v.core)
    if from ~= "" then
      badge(from, x + w - text_width(from, 8, "pixel") - 9, y + 1, class_color("arcade"))
    end
    if on and focus == "model" and not menu then focus_mark(x, y, w, h) end
    hit("model:" .. v.id, x, y, w, h)
    x = x + w + 4
  end
  control_sink[#control_sink + 1] = {id = "model", enabled = true, fn = function() end}
end

-- Buttons stack up from the bottom of the machine panel: the main action
-- last, so it is always in the same place.
local function left_buttons()
  local game = focused()
  local state = play_state()
  local idle = state == "idle" and not hardware_unavailable and selected_core ~= ""
  local out = {}
  local name = lst.name()
  local bare = state ~= "active" and not hardware_unavailable and lst.bare_core()
  local function turn_on(id, primary)
    return {id = id, label = lst.turn_on_label(), enabled = idle and library_loaded, primary = primary, fn = function()
      session.launch_core(bare.package_id, spec().label or name, lst.model())
      rev = rev + 1
    end}
  end
  local empty, row = lst.empty_disk()
  if bare and empty and library_loaded and lst.asked == "" and not running_game() then
    out[#out + 1] = {id = "hard_disk", label = "Choose a hard disk", enabled = idle, fn = function()
      if row then lst.choose_media(row) else hardware.setup({core_id = selected_core}) end
    end}
  end
  if running_game() then
    out[#out + 1] = {id = "stop", label = "Stop the " .. name, enabled = true, fn = function() if live then session.stop(live) end end}
    out[#out + 1] = {id = "start", label = "Return to play", enabled = true, primary = true, fn = function() session.resume() end}
  elseif game_count() == 0 and lst.asked ~= "" then
    -- A search that found nothing leaves nothing to start or set up.
    out[#out + 1] = {id = "start", label = "Start", enabled = false, primary = true}
  elseif bare and game_count() == 0 then
    if lst.cart_systems() then
      out[#out + 1] = {id = "folders", label = "Games folders", enabled = library_loaded, fn = lst.games_folders}
    end
    out[#out + 1] = turn_on("start", true)
  elseif game_count() == 0 and lst.cart_systems() then
    out[#out + 1] = {id = "start", label = lst.looking and "Looking…" or "Games folders", enabled = not lst.looking and library_loaded, primary = true, fn = lst.games_folders}
  elseif (lst.package_core() or lst.firmware_core()) and not hardware_unavailable and state ~= "active" then
    local k = lst.package_core() or lst.firmware_core()
    local can = k.launchable or (library_loaded and lst.firmware_core() ~= nil)
    out[#out + 1] = {id = "start", label = "Start", enabled = can and idle, primary = true, fn = function()
      session.launch_core(k.package_id, lst.name())
      rev = rev + 1
    end}
  elseif game_count() == 0 then
    out[#out + 1] = {id = "start", label = "Set up the " .. name, enabled = idle and library_loaded, primary = true, fn = function()
      hardware.setup({core_id = selected_core})
    end}
  elseif hardware_unavailable then
    out[#out + 1] = {id = "start", label = "Status unavailable", enabled = false}
  elseif state == "active" then
    out[#out + 1] = {id = "resume", label = "Return to play", enabled = true, fn = function() session.resume() end}
    out[#out + 1] = {id = "start", label = "Another game is running", enabled = false}
  else
    -- A game starts from its row in the list, so the panel has no button for
    -- it. The computer's own row is the same start as Turn on, unless there
    -- is a model to choose: that row keeps the model it was set up with.
    if bare then out[#out + 1] = turn_on("power", true) end
  end
  return out
end

local function machine_panel()
  local x, y, w, h = 8, TOP_Y, left_w(), bottom_y() - TOP_Y
  bevel(x, y, w, h)
  local pad = 6
  local ix, iw = x + pad, w - 2 * pad
  local yy = y + pad
  local bw, bh = 48, 40
  local ground = families.ground(selected_core)
  rect(ix, yy, bw, bh, ground)
  local icon = families.icon_for(selected_core)
  if icon and icon.ready and not icon.err and icon.w > 0 and icon.h > 0 then
    local s = math.min((bw - 6) / icon.w, (bh - 6) / icon.h)
    local dw, dh = icon.w * s, icon.h * s
    image_row(icon, ix + (bw - dw) / 2, yy + (bh - dh) / 2, dw, dh)
  else
    text(spec().mark or "", ix, yy + 16, 8, ink(T.label_bar, ground), bw, "pixel", "center")
  end
  local tx = ix + bw + 6
  text(lst.model() and lst.name() or spec().label, tx, yy - 2, 8, ink(T.on_accent, "raised"), x + w - pad - tx, BODY)
  local from = spec().origin_name or ""
  if from ~= "" then badge(from, tx, yy + 15, class_color(from == "FES" and "computers" or "handhelds")) end
  local state, line = readiness()
  local dot = state == "Ready" and class_color("handhelds") or (state == "Running" and T.highlight or class_color("consoles"))
  rect(tx, yy + 31, 6, 6, dot)
  text(state, tx + 9, yy + 26, 8, ink(T.on_accent, "raised"), 0, BODY)
  yy = yy + bh + 6
  if line ~= "" then
    for _, l in ipairs(wrap(line, iw)) do
      text(l, ix, yy, 8, ink(T.on_accent, "raised"), iw, BODY)
      yy = yy + 14
    end
  end
  rect(ix, yy + 2, iw, 1, T.bevel_dark)
  yy = yy + 6
  local buttons = left_buttons()
  local bh2, gap = 20, 4
  local top_y = y + h - pad - #buttons * bh2 - (#buttons - 1) * gap
  -- The label column is as wide as the widest label shown, within reason.
  local label_w = 0
  -- The tabs already say which models there are.
  local facts = {}
  for _, fact in ipairs(spec().facts or {}) do
    if not (lst.model() and fact[1] == "Models") then facts[#facts + 1] = fact end
  end
  for i, fact in ipairs(facts) do
    if i > 5 then break end
    label_w = math.max(label_w, text_width(fact[1], 8, BODY) + 8)
  end
  label_w = math.min(label_w, math.floor(iw * 0.45))
  local shown = 0
  for _, fact in ipairs(facts) do
    if shown == 5 then break end
    local lines = wrap(fact[2], iw - label_w)
    local fh = #lines * 14
    if yy + fh > top_y - 4 then break end
    text(fact[1], ix, yy, 8, ink(T.bevel_dark, "raised", true), label_w, BODY)
    for i, l in ipairs(lines) do
      text(l, ix + label_w, yy + (i - 1) * 14, 8, ink(T.on_accent, "raised"), iw - label_w, BODY)
    end
    yy = yy + fh
    shown = shown + 1
  end
  for i, b in ipairs(buttons) do
    button(b.id, b.label, ix, top_y + (i - 1) * (bh2 + gap), iw, bh2, b.enabled, b.fn or function() end, b.primary)
  end
end

local function note(line, x, y, w)
  local lines = wrap(line, w - 14)
  local h = #lines * 14 + 4
  rect(x, y, w, h, T.label_bar)
  rect(x, y, 3, h, T.highlight)
  for i, l in ipairs(lines) do text(l, x + 9, y + 1 + (i - 1) * 14, 8, ink(T.text, "label_bar"), w - 14, BODY) end
  return y + h
end

local function drive_part()
  local x, w = right_x(), W - right_x() - 8
  local y = TOP_Y
  -- The drive is the running game's, wherever the cursor is in the list.
  local game = running_game()
  if game then
    y = note((game.title or "A game") .. " is running. Stopping it clears its memory.", x, y, w) + 4
  elseif message ~= "" then
    y = note(message, x, y, w) + 4
  end
  -- Only a running machine with a drive to change shows one: what a stopped
  -- machine takes is picked from the list, and a console's game is its
  -- cartridge.
  if family().arcade or not game or not live.removable_available then
    games_y = y
    return
  end
  text("IN THE DRIVE NOW", x, y, 8, ink(T.secondary, "background", true), w, TITLE)
  text(spec().media or "Media", x + w, y - 3, 8, ink(T.secondary, "background", true), w, BODY, "right")
  y = y + 11
  local rh = 18
  local live_units = live.media_units
  if live_units and #live_units > 1 then
    for i, u in ipairs(live_units) do
      local unit = u.unit or 0
      local slot = lst.slot_by_unit(game, unit)
      local role = slot and slot.role or lst.slot_role_for_interface(u.interface)
      local lead = u.label or lst.slot_lead(slot)
      local loaded = lst.unit_name(unit)
      local name
      if u.state == "empty" then
        name = "Empty"
      elseif u.state == "loading" then
        name = "Loading…"
      elseif loaded ~= "" then
        name = loaded
      else
        name = "Name unavailable"
      end
      local saves = (u.state ~= "empty") and media_saves(game and game.package_id, role)
      local tag = saves == true and "Saves changes" or (saves == false and "Read only" or "")
      local sub = ""
      local n = lst.slot_set_size(slot)
      if u.state ~= "empty" and n > 1 then
        local k = lst.slot_in_drive(slot)
        if k then
          sub = lst.set_word(slot) .. " " .. k .. " of " .. n
          local _, set_name = lst.slot_set_disk(slot, k)
          if loaded == "" and u.state == "ready" and u.media_id and set_name ~= "" then name = set_name end
        end
      end
      bevel(x, y, w, rh, T.bevel_light, true)
      local lead_w = text_width(lead, 8, BODY) + 12
      text(lead, x + 6, y + 1, 8, ink(T.on_accent, T.bevel_light), lead_w, BODY)
      local right = x + w - 6
      if tag ~= "" then
        text(tag, right, y + 1, 8, ink(T.bevel_dark, T.bevel_light, true), 0, BODY, "right")
        right = right - text_width(tag, 8, BODY) - 10
      end
      local nx = x + 6 + lead_w
      local empty = u.state == "empty"
      text(name, nx, y + 1, 8, ink(not empty and T.on_accent or T.bevel_dark, T.bevel_light, empty), right - nx, BODY)
      if sub ~= "" then
        local nw = text_width(name, 8, BODY)
        if nx + nw + 12 < right then text("(" .. sub .. ")", nx + nw + 10, y + 1, 8, ink(T.bevel_dark, T.bevel_light, true), right - nx - nw - 10, BODY) end
      end
      local cid = i == 1 and "drive" or ("drive:" .. unit)
      if focus == cid and not menu then focus_mark(x, y, w, rh) end
      control(cid, x, y, w, rh, true, function() session.open_tape(live, unit) end)
      y = y + rh + 4
      if n > 1 then
        local next_label = "Next " .. lst.set_noun(slot)
        local nid = i == 1 and "next_disk" or ("next_disk:" .. unit)
        button(nid, next_label, x, y, text_width(next_label, 8, TITLE) + 20, 16, true, function() lst.next_slot_disk(slot) end, true)
        y = y + 20
      end
    end
  else
    local role = drive_role(game)
    local k = lst.package_core()
    -- With nothing in the drive yet, the slot is named for the medium the
    -- system takes: a ZX81 that starts folder tapes has a cassette, not a
    -- cartridge, and a PC 386 a hard disk.
    local unit = live_units and live_units[1]
    local lead = role == "disk" and (spec().drive or "Drive") or (role == "cassette" and "Cassette")
      or (role == "cartridge" and "Cartridge")
      or (lst.cart_systems() and (lst.media_kind() or "Cartridge"))
      or (k and k.needs == "unsupported" and "Media")
      or (spec().disk and "Media" or spec().drive or lst.media_kind() or "Cassette")
    local name = lst.drive_name(game)
    if unit and unit.state == "empty" then name = nil
    elseif unit and lst.unit_name(unit.unit or 0) ~= "" then name = lst.unit_name(unit.unit or 0)
    elseif unit and unit.state == "ready" then name = name or "Name unavailable" end
    -- Only a medium in the drive is tagged; an empty drive has nothing to save.
    local saves = name and media_saves(game and game.package_id, role)
    local tag = saves == true and "Saves changes" or (saves == false and "Read only" or "")
    local sub = ""
    local n = set_size(game)
    local k = name and n > 1 and disk_in_drive(game)
    if k then sub = lst.set_word(game.media[1]) .. " " .. k .. " of " .. n end
    bevel(x, y, w, rh, T.bevel_light, true)
    local lead_w = text_width(lead, 8, BODY) + 12
    text(lead, x + 6, y + 1, 8, ink(T.on_accent, T.bevel_light), lead_w, BODY)
    local right = x + w - 6
    if tag ~= "" then
      text(tag, right, y + 1, 8, ink(T.bevel_dark, T.bevel_light, true), 0, BODY, "right")
      right = right - text_width(tag, 8, BODY) - 10
    end
    local nx = x + 6 + lead_w
    text(name or "Empty", nx, y + 1, 8, ink(name and T.on_accent or T.bevel_dark, T.bevel_light, not name), right - nx, BODY)
    if sub ~= "" then
      local nw = text_width(name or "", 8, BODY)
      if nx + nw + 12 < right then text("(" .. sub .. ")", nx + nw + 10, y + 1, 8, ink(T.bevel_dark, T.bevel_light, true), right - nx - nw - 10, BODY) end
    end
    if focus == "drive" and not menu then focus_mark(x, y, w, rh) end
    control("drive", x, y, w, rh, true, function() session.open_tape(live) end)
    y = y + rh + 4
    -- While a set's game runs, its next disk is one press away.
    if n > 1 then
      local next_label = "Next " .. lst.set_noun(game.media[1])
      button("next_disk", next_label, x, y, text_width(next_label, 8, TITLE) + 20, 16, true, function() lst.next_slot_disk(game.media[1]) end, true)
      y = y + 20
    end
  end
  -- A drive that cannot write gets no blank disk.
  if media_saves(shelf_package(), "disk") == false then
    y = note("This " .. spec().label .. " can read disks but can't write to them yet.", x, y, w) + 4
  end
  games_y = y + 4
end

-- arcade_needs names the game files an arcade core with no game plays. sets
-- are the MAME zips FES knows for it; any other game also needs its .mra.
lst.arcade_needs = function()
  local name, sets = lst.name(), lst.sets or {}
  if #sets == 0 then
    return name .. " needs a game's MAME zip and its .mra file. Add both to Arcade on the games page."
  elseif #sets == 1 then
    return name .. " needs " .. sets[1].file .. ". Add it to Arcade on the games page."
  end
  local files = {}
  -- A board can play dozens: the first few show what they look like.
  for i = 1, math.min(#sets, 12) do files[i] = sets[i].file end
  local more = #sets > #files and " and " .. (#sets - #files) .. " more" or ""
  return name .. " plays these MAME zips. Add any of them to Arcade on the games page: " .. table.concat(files, ", ") .. more
end

-- hidden_line says why a model whose every game is hidden lists none.
lst.hidden_line = function()
  return (lst.hidden == 1 and "1 game is hidden here because it doesn't" or lst.hidden .. " games are hidden here because they don't") ..
    " work on the " .. lst.core_name() .. ", or because you hid " .. (lst.hidden == 1 and "it." or "them.")
end

-- search_field is the search text's row over the list. Confirm on it opens
-- the on-screen keys.
lst.search_field = function(x, y, w)
  bevel(x, y, w, 15, T.label_bar, true)
  local line = lst.query .. (lst.typing and "_" or "")
  if line == "" then
    text("Search these games", x + 6, y, 8, ink(T.secondary, "label_bar", true), w - 12, BODY)
  else
    text(line, x + 6, y, 8, ink(T.text, "label_bar"), w - 12, BODY)
  end
  if focus == "search" and not menu and not lst.typing then focus_mark(x, y, w, 15) end
  control("search", x, y, w, 15, true, function() lst.start_typing() end)
end

-- unread_line says why a model whose folders hold files lists no game.
lst.unread_line = function()
  return "FES read " .. families.files_count(lst.unread) .. " in the " .. lst.name() ..
    " games folders, but none holds a game it can start." ..
    (lst.bare_core() and " You can still turn the computer on and use it as it is." or "")
end

local function games_list()
  lst.rows_y = nil
  local x, w, y = right_x(), W - right_x() - 8, games_y
  local titles = title_count()
  local count = titles == 1 and "1 in your library" or (titles .. " in your library")
  if (lst.hidden or 0) > 0 then count = count .. ", " .. lst.hidden .. (lst.show_hidden and " don't work here" or " hidden") end
  if lst.looking and titles > 0 then count = count .. ", looking for more" end
  if lst.asked ~= "" then count = titles .. " found" end
  if not library_loaded then count = lst.asked ~= "" and "Searching…" or "Reading your library…" end
  -- A long model name is cut short of the count.
  text("GAMES FOR " .. (family().arcade and "" or "THE ") .. string.upper(lst.name()), x, y, 8, ink(T.secondary, "background", true), w - text_width(count, 8, BODY) - 10, TITLE)
  text(count, x + w, y - 3, 8, ink(T.secondary, "background", true), 0, BODY, "right")
  y = y + 11
  -- A list that fits on the screen needs no search.
  if library_loaded and lst.asked == "" then
    lst.searchable = game_count() > math.floor((bottom_y() - y + ROW_GAP) / (ROW_H + ROW_GAP))
  end
  if lst.searchable or lst.query ~= "" or lst.typing then
    lst.search_field(x, y, w)
    y = y + 20
  end
  visible_games = math.max(1, math.floor((bottom_y() - y + ROW_GAP) / (ROW_H + ROW_GAP)))
  if scroll_pending then scroll, scroll_pending = 0, false end
  keep_visible()
  if game_count() == 0 then
    -- An installed package that cannot start locally (such as the DS)
    -- already explains how to play. Core setup cannot add games for it.
    local k = lst.package_core()
    local line = library_error ~= "" and library_error or
      (lst.asked ~= "" and (library_loaded and "No titles match." or " ")) or
      (k and k.needs == "unsupported" and "No games to start here.") or
      (library_loaded and lst.looking and "Looking for " .. lst.name() .. " games. They show here as FES finds them.") or
      (library_loaded and (lst.hidden or 0) > 0 and lst.hidden_line()) or
      (library_loaded and systems.by_core(family()) and lst.arcade_needs()) or
      (library_loaded and (lst.unread or 0) > 0 and lst.unread_line()) or
      (library_loaded and lst.bare_core() and "No games yet. Choose a games folder, or turn the computer on and use it as it is.") or
      (library_loaded and ("No " .. lst.name() .. " games yet. Set it up to add one.") or "")
    for i, l in ipairs(wrap(line, w)) do text(l, x, y + 2 + (i - 1) * 14, 8, ink(T.text, "background"), w, BODY) end
    return
  end
  -- The rows in view and a little either side are read ahead.
  want_rows(scroll + 1 - 10, scroll + visible_games + 10)
  lst.rows_y = y
  lst.game_rows(1, math.ceil(visible_games / 2))
  control_sink[#control_sink + 1] = {id = "game", enabled = true, fn = function() launch(focused()) end}
end

-- game_rows draws the rows first to last of those in view. The list is built
-- in two halves, as a screenful is too much for one draw.
lst.game_rows = function(first, last)
  if not lst.rows_y then return end
  local x, w = right_x(), W - right_x() - 8
  local y = lst.rows_y + (first - 1) * (ROW_H + ROW_GAP)
  local sub_x = x + math.floor(w * 0.68)
  local show_hidden, count = lst.show_hidden, game_count()
  for n = first, last do
    local i = scroll + n
    if i > count then break end
    local g = games[i]
    if i == game_i then select_bar(x, y, w, ROW_H) else bevel(x, y, w, ROW_H) end
    if not g then
      -- Its window is still being read.
      text("…", x + 6, y + 1, 8, ink(T.bevel_dark, i == game_i and "highlight" or "raised", true), w - 12, BODY)
    else
      local is_live = live and live.state == "active" and live.game_id == g.id
      local tag = is_live and "Running" or show_hidden and g.hidden_why ~= "" and "Hidden" or ((not g.launchable) and "Can't start yet" or "")
      local right = x + w - 6
      if tag ~= "" then
        text(tag, right, y + 1, 8, ink(T.on_accent, i == game_i and "highlight" or "raised"), 0, BODY, "right")
        right = right - text_width(tag, 8, BODY) - 10
      end
      -- A game's second line is fixed for a listing: worked out when its row
      -- is first shown.
      if not g.sub_line or g.core_entry_kind == "machine" then g.sub_line = game_sub(g) end
      local name_w = (g.sub_line ~= "" and sub_x or right) - x - 12
      text(systems.title_line(g), x + 6, y + 1, 8, ink((g.launchable or is_live) and T.on_accent or T.bevel_dark, i == game_i and "highlight" or "raised", not (g.launchable or is_live)), name_w, BODY)
      if g.sub_line ~= "" and sub_x < right then text(g.sub_line, sub_x, y + 1, 8, ink(T.on_accent, i == game_i and "highlight" or "raised"), right - sub_x, BODY) end
    end
    if i == game_i and focus == "game" and not menu then focus_mark(x, y, w, ROW_H) end
    hit("game:" .. i, x, y, w, ROW_H)
    y = y + ROW_H + ROW_GAP
  end
end

-- The footer's legend for what A does here.
local function confirm_word()
  if focus == "search" and not menu then return "Search" end
  if menu then return "Choose" end
  if focus == "drive" or focus:sub(1, 6) == "drive:" then
    local drive = find_control(focus)
    if not (drive and drive.enabled) then return "" end
    local noun = media_noun(running_game())
    if focus:sub(1, 6) == "drive:" then
      local unit = tonumber(focus:sub(7))
      local slot = unit and lst.slot_by_unit(running_game(), unit)
      if slot then noun = lst.slot_noun(slot) end
    end
    return "Change the " .. noun
  end
  if focus == "model" then return "" end
  if focus == "power" then return "Turn on" end
  if focus == "hard_disk" then return "Choose a hard disk" end
  if focus == "folders" then return "Games folders" end
  if focus == "game" then
    local game = focused()
    if play_state() == "active" then return this_machine() and "Return to play" or "" end
    if not game or not game.launchable or hardware_unavailable or play_state() ~= "idle" then return "" end
    return game.core_entry_kind == "machine" and "Start" or "Start this game"
  end
  if focus == "start" then
    local c = find_control(focus)
    for _, b in ipairs(left_buttons()) do
      if b.id == "start" then return (c and c.enabled) and b.label or "" end
    end
  end
  return ""
end
local function footer()
  rect(0, H - 17, W, 1, T.secondary)
  rect(0, H - 16, W, 16, T.footer_bar)
  local parts = {}
  local a = lst.typing and "Type" or confirm_word()
  if a ~= "" then parts[#parts + 1] = {"A " .. a} end
  if lst.typing then
    parts[#parts + 1] = {lst.query == "" and "B Close" or "B Delete", "key_back"}
  elseif menu then
    parts[#parts + 1] = {"Y Close", "menu"}
    parts[#parts + 1] = {menu == "about" and "B Menu" or "B Close", "menu_back"}
  else
    parts[#parts + 1] = {"Y Menu", "menu"}
    if #lst.tabs() > 1 then parts[#parts + 1] = {"LB/RB Model"} end
    if focus == "game" and title_count() > visible_games then parts[#parts + 1] = {"X A-Z"} end
    if lst.query ~= "" and play_state() ~= "active" then
      parts[#parts + 1] = {"B Clear search", "clear_search"}
    else
      parts[#parts + 1] = {"B Back", "back"}
    end
  end
  local x = 8
  for _, p in ipairs(parts) do
    local word = room.hint(p[1])
    local w = text_width(word, 8, BODY)
    text(word, x, H - 15, 8, ink(T.text, "footer_bar"), 0, BODY)
    if p[2] then hit(p[2], x - 2, H - 16, w + 4, 16) end
    x = x + w + 16
  end
end

local function about_lines()
  local row = spec()
  local out = {}
  local function add(k, v) if v and v ~= "" then out[#out + 1] = {k, v} end end
  add("Machine", row.label)
  add("Maker", row.maker)
  add("Year", row.year)
  add("Core", selected_core)
  add("Origin", row.origin_name)
  for _, fact in ipairs(row.facts or {}) do add(fact[1], fact[2]) end
  local e = about_entry
  if e then
    add("Version", e.version)
    add("Licence", e.license)
    add("Source", e.source_repo)
    add("Upstream", e.upstream_repo)
    if e.credits and #e.credits > 0 then add("Credits", table.concat(e.credits, ", ")) end
  elseif about_reading then
    add("Catalog", "Reading…")
  end
  return out
end

local function menu_panel()
  local w = math.min(W - 64, 300)
  local x = math.floor((W - w) / 2)
  local items = menu == "items" and menu_items() or nil
  local lines = menu == "about" and about_lines() or nil
  local label_w = math.floor((w - 16) * 0.3)
  local body_h = 0
  if items then
    body_h = #items * (ROW_H + ROW_GAP)
  else
    for _, l in ipairs(lines) do body_h = body_h + #wrap(l[2], w - 16 - label_w) * 14 end
  end
  local h = math.min(H - TOP_Y - 24, 26 + body_h + 6)
  local y = math.max(TOP_Y - 4, math.floor((H - h) / 2))
  rect(x + 4, y + 4, w, h, T.label_bar)
  bevel(x, y, w, h)
  rect(x + 2, y + 2, w - 4, 16, T.header_bar)
  local title = menu == "about" and string.upper(lst.name()) or "MENU"
  text(title, x + 8, y + 6, 8, ink(T.highlight, "header_bar"), w - 16, TITLE)
  local yy = y + 24
  if items then
    if menu_i > #items then menu_i = #items end
    if menu_i < 1 then menu_i = 1 end
    -- A small screen shows the entries around the cursor.
    local fit = math.floor((h - 30) / (ROW_H + ROW_GAP))
    local first = math.max(1, menu_i - fit + 1)
    for i = first, math.min(#items, first + fit - 1) do
      local it = items[i]
      if i == menu_i then select_bar(x + 6, yy, w - 12, ROW_H) end
      text(it.label, x + 12, yy + 1, 8, ink(it.enabled and T.on_accent or T.bevel_dark, i == menu_i and "highlight" or "raised", not it.enabled), w - 24, BODY)
      if i == menu_i then focus_mark(x + 6, yy, w - 12, ROW_H) end
      control(it.id, x + 6, yy, w - 12, ROW_H, it.enabled, it.fn)
      hit("menu:" .. i, x + 6, yy, w - 12, ROW_H)
      yy = yy + ROW_H + ROW_GAP
    end
    return
  end
  -- One display row per wrapped line; Up and Down scroll them.
  local rows = {}
  for _, l in ipairs(lines) do
    for i, part in ipairs(wrap(l[2], w - 16 - label_w)) do rows[#rows + 1] = {i == 1 and l[1] or "", part} end
  end
  about_rows = #rows
  about_shown = math.max(1, math.floor((y + h - 4 - yy) / 14))
  if about_top > about_rows - about_shown then about_top = math.max(0, about_rows - about_shown) end
  for n = 1, about_shown do
    local r = rows[about_top + n]
    if not r then break end
    text(r[1], x + 8, yy, 8, ink(T.bevel_dark, "raised", true), label_w, BODY)
    text(r[2], x + 8 + label_w, yy, 8, ink(T.on_accent, "raised"), w - 16 - label_w, BODY)
    yy = yy + 14
  end
  if about_top > 0 then text("▲", x + w - 14, y + 6, 8, ink(T.highlight, "raised"), 0, "pixel") end
  if about_top + about_shown < about_rows then text("▼", x + w - 14, y + h - 12, 8, ink(T.highlight, "raised"), 0, "pixel") end
end

-- The on-screen keys lie over the lower part of the list, so the first
-- results stay in view. Their two halves are parts of their own, drawn once
-- when the keys come up; only the focused key changes after that.
lst.keys_parts = {{rows = {}, controls = {}, sig = ""}, {rows = {}, controls = {}, sig = ""}}
-- keys_box is where the keys lie, then a key's width, height and gap.
lst.keys_box = function()
  local x, w, kh, gap = right_x(), W - right_x() - 8, 14, 2
  local h = #search_keys.ROWS * (kh + gap) + kh + 8
  return x, H - 20 - h, w, h, math.floor((w - 8 - gap * (search_keys.COLUMNS - 1)) / search_keys.COLUMNS), kh, gap
end
lst.keys_rows = function(half)
  if not lst.typing then return end
  local bx, by, bw, box_h, kw, kh, gap = lst.keys_box()
  if half == 1 then bevel(bx, by, bw, box_h) end
  local fill, color = T.label_bar, ink(T.text, "label_bar")
  for i, key in ipairs(search_keys.keys()) do
    if (key.row <= 2) == (half == 1) then
      local x, y, w = bx + 4 + key.col * (kw + gap), by + 4 + (key.row - 1) * (kh + gap), key.span * (kw + gap) - gap
      rect(x, y, w, kh, fill)
      text(key.label, x, y + 3, 8, color, w, "pixel", "center")
      hit("key:" .. i, x, y, w, kh)
    end
  end
end
lst.key_focus = function()
  local key = search_keys.keys()[lst.key_i]
  local bx, by, _, _, kw, kh, gap = lst.keys_box()
  local x, y, w = bx + 4 + key.col * (kw + gap), by + 4 + (key.row - 1) * (kh + gap), key.span * (kw + gap) - gap
  select_bar(x, y, w, kh)
  text(key.label, x, y + 3, 8, ink(T.on_accent, "highlight"), w, "pixel", "center")
  outline(x - 2, y - 2, w + 4, kh + 4, 1, T.text)
end

local function top_rows()
  footer()
  if lst.typing then lst.key_focus() end
  if menu then menu_panel() end
end

-- What the header and model row show.
local function head_sig()
  local at = (focus == "model" and not menu) and focus or ""
  return table.concat({selected_core, lst.model_choice[selected_core] or 0, at, tostring(overlay), room.width, room.height, #lst.tabs()}, "|")
end
-- What the machine panel shows. A move in the games list leaves it alone
-- unless the chosen game changes one of these.
-- The machine's catalog icon can arrive after the panel was first drawn;
-- its key once ready repaints the panel.
local function icon_state()
  local icon = families.icon_for(selected_core)
  return (icon and icon.ready and not icon.err) and tostring(icon) or ""
end

local function upper_sig()
  local game = focused()
  local c = computers[selected_core]
  local run = find_running()
  local at = not menu and lst.panel_ids[focus] and focus or ""
  return table.concat({
    selected_core, lst.model_choice[selected_core] or 0, at, play_state(), run and run.id or "", tostring(this_machine()),
    tostring(game and game.launchable), tostring(game and game.firmware_required and not game.firmware_ready),
    tostring(game ~= nil), game and game.hidden_why or "", lst.hidden or 0, tostring(hardware_unavailable), tostring(library_loaded), tostring(game_count()),
    tostring(c and c.ready), c and c.unavailable_reason or "", tostring(overlay),
    tostring(lst.package_core()), tostring(lst.firmware_core()), tostring(lst.bare_core()), tostring(lst.looking), lst.files or 0, tostring(lst.asked ~= ""), room.width, room.height, icon_state(),
    room.hint("Y"),
  }, "|")
end
local function build(part, sig, fn)
  painted_running, painting = find_running(), true
  begin(part)
  fn()
  painting = false
  part.sig = sig
end
local function head_rows()
  background()
  header()
  models()
end
local function present()
  local n = 0
  for _, part in ipairs({head, upper, lower, listing, listing_end, lst.keys_parts[1], lst.keys_parts[2], top}) do
    for i = 1, #part.rows do n = n + 1 cmds[n] = part.rows[i] end
  end
  for i = #cmds, n + 1, -1 do cmds[i] = nil end
  gfx.paint(cmds)
end

local function scene_same()
  if room.width ~= held_w or room.height ~= held_h then return false end
  if rev ~= held_rev or lst.key_i ~= lst.held_key then return false end
  if session.state() ~= held_session then return false end
  if (room.overlay and true or false) ~= held_overlay then return false end
  if icon_state() ~= held_icon then return false end
  return true
end
local function remember_scene()
  held_w, held_h = room.width, room.height
  held_rev, lst.held_key = rev, lst.key_i
  held_overlay = overlay
  held_session = session.state()
  held_icon = icon_state()
end

-- One step towards the current picture: rebuild one stale part, and present
-- once none is left. While parts are still stale the presented frame stays.
local function refresh()
  appearance()
  measure_grid()
  local hs, us = head_sig(), upper_sig()
  local menu_at = menu and (menu .. menu_i) or ""
  local ls = rev .. (overlay and "|overlay" or "") .. "|" .. (menu and "" or focus)
  -- The footer's glyphs change with the pad in use.
  local ts = rev .. "|" .. focus .. "|" .. menu_at .. "|" .. lst.key_i .. "|" .. room.hint("A  B  X  Y  LB/RB")
  -- The list follows the drive part, which places it.
  local function gs() return ls .. "|" .. games_y end
  -- With nothing running and nothing to say the drive part is empty, so it
  -- doesn't take a draw of its own.
  if head.sig == hs and upper.sig == us and lower.sig ~= ls and not find_running() and message == "" then build(lower, ls, drive_part) end
  local function rest() lst.game_rows(math.ceil(visible_games / 2) + 1, visible_games) end
  local ks = lst.typing and (W .. "|" .. H .. "|" .. scale .. (overlay and "|overlay" or "")) or ""
  local keys1, keys2 = lst.keys_parts[1], lst.keys_parts[2]
  local stale = (head.sig ~= hs and 1 or 0) + (upper.sig ~= us and 1 or 0) + (lower.sig ~= ls and 1 or 0) +
    (listing.sig ~= gs() and 1 or 0) + (listing_end.sig ~= gs() and 1 or 0) + (keys1.sig ~= ks and 1 or 0) + (keys2.sig ~= ks and 1 or 0) + (top.sig ~= ts and 1 or 0)
  if head.sig ~= hs then build(head, hs, head_rows)
  elseif upper.sig ~= us then build(upper, us, machine_panel)
  elseif lower.sig ~= ls then build(lower, ls, drive_part)
  elseif listing.sig ~= gs() then build(listing, gs(), games_list)
  elseif listing_end.sig ~= gs() then build(listing_end, gs(), rest)
  elseif keys1.sig ~= ks then build(keys1, ks, function() lst.keys_rows(1) end)
  elseif keys2.sig ~= ks then build(keys2, ks, function() lst.keys_rows(2) end)
  elseif top.sig ~= ts then build(top, ts, top_rows) end
  if stale > 1 and room.presented and gfx.reuse() then return end
  -- Nothing presented to keep: finish the picture in this draw.
  if head.sig ~= hs then build(head, hs, head_rows) end
  if upper.sig ~= us then build(upper, us, machine_panel) end
  if lower.sig ~= ls then build(lower, ls, drive_part) end
  if listing.sig ~= gs() then build(listing, gs(), games_list) end
  if listing_end.sig ~= gs() then build(listing_end, gs(), rest) end
  if keys1.sig ~= ks then build(keys1, ks, function() lst.keys_rows(1) end) end
  if keys2.sig ~= ks then build(keys2, ks, function() lst.keys_rows(2) end) end
  if top.sig ~= ts then build(top, ts, top_rows) end
  present()
  remember_scene()
  lst.keep_cursor()
end

local warm_px, warm_at
local pool_rows = 160
local function warm_done()
  return warm_px and warm_at > #warm_px
end
local function warm_more()
  if not warm_px then
    appearance()
    warm_px = {}
    warm_at = 1
    for _, f in ipairs({{8, BODY}, {8, TITLE}, {16, TITLE}, {8, "pixel"}}) do warm_px[#warm_px + 1] = f end
  end
  local n = 0
  while warm_at <= #warm_px and n < 4 do
    local job = warm_px[warm_at]
    text_height(job[1], job[2])
    warm_at = warm_at + 1
    n = n + 1
  end
end
local function boot_step()
  if boot == 0 then
    paint_opening()
    boot = 1
    return
  end
  if #pool < pool_rows then
    local add = math.min(40, pool_rows - #pool)
    for _ = 1, add do pool[#pool + 1] = {} end
  elseif not warm_done() then
    warm_more()
  else
    boot = 2
    return
  end
  if room.presented and same_appearance() and gfx.reuse() then return end
  paint_opening()
end

-- leave_empty takes the cursor off a list that turned out to have no games.
lst.leave_empty = function()
  if game_count() == 0 and focus == "game" then focus = lst.asked ~= "" and "search" or "start" end
end

-- read_window reads window p (rows p*PAGE+1 on) of the model's titles.
-- Each edition is its own row. With seek, the host answers with the window
-- that holds that game instead, or with p when the list does not have it.
read_window = function(p, seek)
  lst.pages[p] = "reading"
  local generation, core, cart = lst.generation, selected_core, lst.cart_systems()
  local q = families.games_query(family(), core, cart)
  q.sort, q.limit, q.offset, q.show_hidden = "title", lst.PAGE, p * lst.PAGE, lst.show_hidden
  if lst.asked ~= "" then q.q = lst.asked end
  if seek then q.around = seek.id end
  library.window(q, function(page, err)
    if generation ~= lst.generation then return end
    library_loaded = true
    if err then
      lst.pages[p] = nil
      if seek and lst.seek == seek then lst.seek = nil end
      library_error, message = err, err
      lst.title_total = lst.title_total or 0
      lst.leave_empty()
      rev = rev + 1
      return
    end
    library_error = ""
    lst.title_total, lst.hidden = page.total or 0, page.hidden
    lst.sets = page.arcade_sets
    lst.letters = page.letter_offsets or {}
    if seek then
      lst.pages[p] = nil
      p = math.floor((page.offset or 0) / lst.PAGE)
    end
    lst.pages[p] = room.time
    local base, row_at = machine_count() + p * lst.PAGE, lst.row_at
    for k, g in ipairs(page.games or {}) do
      g.core_entry_kind = "title"
      -- A scanned cartridge starts on this model through the kit host.
      if cart and not g.launchable and g.kit_cartridge then g.launchable, g.cartridge_core = true, core end
      games[base + k], row_at[g.id] = g, base + k
    end
    local kit_core = lst.kit_cores and lst.kit_cores[core]
    if kit_core and kit_core.hard_disk then
      for _, g in ipairs(page.games or {}) do
        if g.media and lst.holds_disk(g) then lst.disk_title = true break end
      end
    end
    -- A move meanwhile took the cursor: seek is no longer the list's.
    if seek and lst.seek == seek then
      lst.seek = nil
      local at = lst.row_at[seek.id]
      if at then game_i = at
      elseif seek.asked then message = "That " .. spec().label .. " game is no longer in your library." end
    end
    if not lst.seek then lst.prev_games = nil end
    if game_i > game_count() then game_i = math.max(1, machine_count() + math.min(1, lst.title_total)) end
    if lst.start_pending and not lst.seek then
      -- Only the game that was under the cursor; a move cancels it (on_input).
      -- The game is found by id, wherever a rescan moved its row; the
      -- cursor goes with it. The start waits for the window that held its
      -- row: once that is in without the game, a rescan removed it.
      local pending = lst.start_pending
      local m = machine_count()
      local wp = math.floor((pending.i - m - 1) / lst.PAGE)
      local settled = pending.i <= m or type(lst.pages[wp]) == "number" or wp * lst.PAGE >= (lst.title_total or 0)
      local at = pending.id and lst.row_at[pending.id]
      if at and games[at] then
        lst.start_pending = nil
        game_i = at
        scroll_pending = true
        launch(games[at])
      elseif settled then
        lst.start_pending = nil
        if not pending.id and pending.i == game_i and focused() then launch(focused()) end
      end
    end
    lst.leave_empty()
    rev = rev + 1
  end)
end

-- open_list starts the selected model's list at choice (its saved game and
-- place) or at a game asked for by id (find).
open_list = function(choice, find)
  lst.generation = lst.generation + 1
  -- The rows before the reread name the game a start pressed meanwhile is for.
  lst.prev_games = games
  games, lst.row_at, lst.pages, lst.letters, lst.title_total = {}, {}, {}, {}, nil
  library_loaded, lst.disk_title = false, nil
  local m = machine_count()
  local at = choice and tonumber(choice.at)
  lst.seek = find
  if not lst.seek and chosen ~= "" then lst.seek = {id = chosen} end
  game_i = (at and at >= 1) and math.floor(at) or (m + 1)
  for i, g in ipairs(m > 0 and lst.machine_rows[selected_core] or {}) do
    lst.row_at[g.id] = i
    games[i] = g
  end
  if lst.seek and lst.row_at[lst.seek.id] then
    game_i, lst.seek = lst.row_at[lst.seek.id], nil
  end
  scroll_pending = true
  read_window(math.max(0, math.floor((math.max(game_i, m + 1) - m - 1) / lst.PAGE)), lst.seek)
  rev = rev + 1
  -- selected_core is final here, including for an opening by game.
  firmware_info(true)
end

-- reread lists the titles again with the cursor on game, or where it is.
lst.reread = function(game)
  chosen = game and game.id or ""
  open_list({at = game_i}, game and {id = game.id})
end
lst.toggle_hidden = function()
  menu = nil
  lst.show_hidden = not lst.show_hidden
  store.set("show_hidden", lst.show_hidden)
  lst.reread(focused())
end
-- set_hidden hides game on this model, or lists it again. A hidden game
-- leaves the list, and the cursor goes to the one after it.
lst.set_hidden = function(game, on)
  menu = nil
  local core = selected_core
  library.set_hidden(game.id, core, on, function(ok, err)
    if core ~= selected_core then return end
    if ok then
      local next_game = games[game_i + 1] or games[game_i - 1]
      lst.reread((on and not lst.show_hidden) and next_game or game)
    else
      message = err or "That didn't work. Try again."
    end
    rev = rev + 1
  end)
end

-- run_query reads the list again for the search text. Results open on their
-- first title. With the search gone the list opens on game: back, the one
-- under the cursor when the search began, unless another is named.
lst.run_query = function(game)
  lst.query_due = nil
  if lst.query == lst.asked then return end
  -- The running game may not be among the rows read next.
  lst.running = running_game() or lst.running
  if lst.asked == "" then lst.before = focused() end
  lst.asked = lst.query
  lst.start_pending = nil
  if lst.asked ~= "" then
    chosen = ""
    open_list()
  else
    game = game or lst.before
    lst.before = nil
    chosen = game and game.id or ""
    open_list(nil, game and {id = game.id})
  end
  lst.prev_games = false
end
lst.set_query = function(value)
  if value == lst.query then return end
  lst.query = value
  -- Look up after a short pause, so each key does not ask the host.
  lst.query_due = room.time + 0.3
end
lst.start_typing = function()
  menu, focus = nil, "search"
  lst.typing, lst.key_i = true, 1
  room.text_input(true)
  lst.sync_modal()
  rev = rev + 1
end
lst.stop_typing = function()
  lst.typing = false
  room.text_input(false)
  lst.run_query()
  lst.sync_modal()
  -- Results still being read take the focus; none hands it back.
  if game_count() > 0 or not library_loaded then focus, right_focus = "game", "game" end
  rev = rev + 1
end
-- clear_search lists every title again, on the result under the cursor.
lst.clear_search = function()
  local game = focused()
  lst.query = ""
  lst.run_query(game)
  lst.sync_modal()
  focus, right_focus = "game", "game"
  rev = rev + 1
end
lst.press_key = function(k)
  if k.action == "done" then return lst.stop_typing() end
  lst.set_query(k.action == "delete" and search_keys.delete(lst.query) or search_keys.add(lst.query, k.text or ""))
end
lst.typing_input = function(cmd)
  local dx = cmd == "left" and -1 or cmd == "right" and 1 or 0
  local dy = cmd == "up" and -1 or cmd == "down" and 1 or 0
  if dx ~= 0 or dy ~= 0 then
    -- rev stays, so a move over the keys does not draw the list again.
    lst.key_i = search_keys.move(lst.key_i, dx, dy)
    return true
  end
  if cmd == "select" then lst.press_key(search_keys.keys()[lst.key_i])
  elseif cmd == "text_done" then lst.stop_typing()
  elseif cmd == "backspace" then lst.set_query(search_keys.delete(lst.query))
  elseif cmd == "back" then
    -- B deletes; with nothing left it puts the keys away.
    if lst.query == "" then lst.stop_typing() else lst.set_query(search_keys.delete(lst.query)) end
  end
  rev = rev + 1
  return true
end

-- load_library reads every model's machine entry (the computer on its own),
-- then opens the list: on the game asked for, else where it was left.
local function load_library()
  library_generation = library_generation + 1
  local generation = library_generation
  -- Each load (opening, resume) reads the models' kit inventory first, so a
  -- core installed or discovered since is seen; a failed read keeps the last.
  if kit and kit.cores and lst.carts_read ~= generation then
    kit.cores({core_ids = variant_ids()}, function(list, err)
      if generation ~= library_generation then return end
      if not err then
        lst.carts, lst.kit_cores = {}, {}
        for _, c in ipairs(list or {}) do
          if c.cartridge then lst.carts[c.core_id] = true end
          lst.kit_cores[c.core_id] = c
        end
      end
      -- The load below is the next generation; it reads the library.
      lst.carts_read = generation + 1
      load_library()
    end)
    return
  end
  library.query({platform = "fpga", core_ids = variant_ids(), core_entry_kind = "machine", limit = 200}, function(found, err)
    if generation ~= library_generation then return end
    lst.machine_rows = {}
    if err then
      library_error, message = err, err
    else
      library_error, message = "", ""
      for _, g in ipairs(found or {}) do
        if is_system(g) then
          g.core_entry_kind = "machine"
          local rows = lst.machine_rows[g.core_id]
          if not rows then rows = {} lst.machine_rows[g.core_id] = rows end
          rows[#rows + 1] = g
        end
      end
    end
    local asked = initial_game_id
    initial_game_id = ""
    if asked == "" then
      open_list(core_choices[selected_core])
      return
    end
    for _, rows in pairs(lst.machine_rows) do
      for _, g in ipairs(rows) do
        if g.id == asked then
          -- A family tile names the family's machine entry, not a game:
          -- return to the model and game last browsed there, or only to the
          -- model's game when the tile was that model's own.
          local last = not room.initial_model and family_variants[home_family]
          if last and in_view(last) then selected_core = last end
          chosen = (core_choices[selected_core] or {}).game_id or ""
          open_list(core_choices[selected_core])
          return
        end
      end
    end
    library.game(asked, function(detail, detail_err)
      if generation ~= library_generation then return end
      if detail and not detail_err and is_system(detail) then
        selected_core, chosen = detail.core_id, asked
        open_list(nil, {id = asked, asked = true})
      else
        open_list(core_choices[selected_core])
        if library_error == "" then message = "That " .. spec().label .. " game is no longer in your library." end
      end
    end)
  end)
end

-- watch_scan follows the library scan every 3 s for a model that lists the
-- games of its folders. An empty list is read again as soon as the scan has
-- found games for it; one with games is read again once, when the scan is
-- done with those folders, so that it does not move under the player.
lst.scan_due = 0
lst.watch_scan = function()
  lst.scan_due = math.huge
  library.scan_status(lst.read_scan)
end
lst.read_scan = function(scan, err)
  lst.scan_due = room.time + 3
  if err or not scan then return end
  local core, played = selected_core, lst.cart_systems()
  local looking, files, found = families.scan_of(scan, played)
  local unread = (looking or found > 0) and 0 or files
  if looking ~= lst.looking or files ~= lst.files or unread ~= lst.unread then rev = rev + 1 end
  lst.looking, lst.files, lst.unread = looking, files, unread
  if not played then return end
  if lst.found_core ~= core then lst.found_core, lst.found = core, looking and 0 or found end
  if found ~= lst.found and library_loaded and (not looking or not lst.has_titles()) then
    lst.found = found
    load_library()
  end
end

function load()
  last_hw = room.time
  read_hardware()
  load_library()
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
  if lst.query_due and room.time >= lst.query_due then lst.run_query() end
  if room.time - last_hw >= 15 then
    last_hw = room.time
    read_hardware()
  end
  if room.time >= lst.scan_due then lst.watch_scan() end
end

function on_resume()
  read_hardware()
  load_library()
end

function unload() remember() end

local function set_focus(id)
  if id == focus then return end
  focus = id
  if id == "drive" or id:sub(1, 6) == "drive:" or id == "next_disk" or id:sub(1, 10) == "next_disk:" or id == "game" then right_focus = id end
  rev = rev + 1
  remember()
end
local function activate(id)
  local c = find_control(id)
  if not c then return false end
  if not menu then set_focus(id) end
  if c.enabled then c.fn() end
  lst.sync_modal()
  rev = rev + 1
  remember()
  return true
end
local function pointer(id)
  local tab = id:match("^model:(.+)$")
  if tab then
    return "model", function()
      for _, t in ipairs(lst.tabs()) do if t.id == tab then return lst.choose_tab(t) end end
    end
  end
  local i = tonumber(id:match("^game:(%d+)$") or "")
  if i then
    return "game", function()
      if i <= game_count() and i ~= game_i then
        game_i = i
        lst.start_pending, lst.seek = nil, nil
        rev = rev + 1
      end
    end
  end
  local m = tonumber(id:match("^menu:(%d+)$") or "")
  if m then
    return "menu_item", function()
      if m ~= menu_i then menu_i, rev = m, rev + 1 end
    end
  end
  return id, function() end
end
-- The entries are built here, not looked up among drawn controls, so a
-- press that lands before the menu's first draw still answers.
local function menu_activate()
  local it = menu_items()[menu_i]
  if not it then return end
  if it.enabled then it.fn() end
  lst.sync_modal()
  rev = rev + 1
  remember()
end
function on_hover(id)
  if lst.typing then
    local k = tonumber(id:match("^key:(%d+)$") or "")
    if k then lst.key_i = k end
    return
  end
  local target, apply = pointer(id)
  if target == "model" then return end
  if target == "menu_item" then
    if menu == "items" then apply() end
    return
  end
  if menu or not has_control(target) then return end
  apply()
  set_focus(target)
end
function on_activate(id)
  if lst.typing then
    -- With the keys up, only they answer.
    local k = tonumber(id:match("^key:(%d+)$") or "")
    if k and search_keys.keys()[k] then
      lst.key_i = k
      lst.typing_input("select")
    elseif id == "key_back" then lst.typing_input("back") end
    return
  end
  if id == "clear_search" then
    lst.clear_search()
    return
  end
  if id == "menu" then
    if menu then close_menu() else open_menu() end
    return
  end
  if id == "menu_back" then
    if menu == "about" then menu, rev = "items", rev + 1 else close_menu() end
    return
  end
  if id == "back" then
    rooms.back()
    return
  end
  local target, apply = pointer(id)
  if target == "menu_item" then
    if menu == "items" then
      apply()
      menu_activate()
    end
    return
  end
  if menu then
    -- With the menu open, only its own entries answer.
    for _, c in ipairs(top.controls) do
      if c.id == target then
        activate(target)
        return
      end
    end
    return
  end
  apply()
  activate(target)
end

-- The left column, top to bottom.
lst.panel_ids = {stop = true, resume = true, hard_disk = true, folders = true, power = true, start = true}
local function left_ids()
  local out = {}
  for _, id in ipairs({"stop", "resume", "hard_disk", "folders", "power", "start"}) do
    if has_control(id) then out[#out + 1] = id end
  end
  return out
end
-- to_left moves to the panel's main button, if it has one.
local function to_left()
  local left = left_ids()
  if #left > 0 then set_focus(left[#left]) end
end
-- keep_cursor moves the cursor off a panel button that has gone: to the
-- games once the hard disk is there, else to the panel's main button. A list
-- or a machine still being read may bring the button back.
lst.keep_cursor = function()
  if not library_loaded or hardware_unavailable or not lst.panel_ids[focus] or has_control(focus) then return end
  if focus == "hard_disk" and game_count() > 0 then set_focus("game") else to_left() end
end
local function index_of(list, id)
  for i, v in ipairs(list) do if v == id then return i end end
  return nil
end
local function top_stop()
  return has_control("model") and "model" or nil
end
local function menu_input(cmd)
  if menu == "about" and (cmd == "up" or cmd == "down") then
    local to = about_top + (cmd == "down" and 1 or -1)
    if to >= 0 and to <= about_rows - about_shown then about_top, rev = to, rev + 1 end
    return true
  end
  if cmd == "details" then
    close_menu()
  elseif cmd == "back" then
    if menu == "about" then menu, rev = "items", rev + 1 else close_menu() end
  elseif menu == "items" then
    if cmd == "up" and menu_i > 1 then menu_i, rev = menu_i - 1, rev + 1
    elseif cmd == "down" and menu_i < #menu_items() then menu_i, rev = menu_i + 1, rev + 1
    elseif cmd == "select" then menu_activate() end
  elseif cmd == "select" then
    menu, rev = "items", rev + 1
  end
  return true
end
-- X in the games list jumps to the next letter that has titles ("#", then
-- A to Z, wrapping), from the focused title's letter. The window gives
-- each letter's first offset.
function lst.jump_letter()
  if focus ~= "game" or title_count() == 0 then return false end
  -- While the jumped-to window is read, the next press counts from there.
  local game = focused()
  local from = lst.jumped or ""
  if game and game.core_entry_kind == "title" then
    local first = string.upper(string.sub(game.title or "", 1, 1))
    from = (first >= "A" and first <= "Z") and first or "#"
  end
  local at = 0
  local letters = "#ABCDEFGHIJKLMNOPQRSTUVWXYZ"
  if from ~= "" then at = string.find(letters, from, 1, true) or 0 end
  for step = 1, #letters do
    local k = (at - 1 + step) % #letters + 1
    local l = string.sub(letters, k, k)
    local offset = lst.letters[l]
    if offset then
      game_i = machine_count() + offset + 1
      lst.jumped = l
      want_rows(game_i, game_i)
      keep_visible()
      rev = rev + 1
      remember()
      return true
    end
  end
  return true
end

-- Typed text from a keyboard, while the on-screen keys are up.
function on_text(value)
  if not lst.typing then return end
  lst.set_query(search_keys.add(lst.query, value))
  rev = rev + 1
end

function on_input(cmd)
  if lst.typing then return lst.typing_input(cmd) end
  if menu then return menu_input(cmd) end
  if cmd == "details" then
    open_menu()
    return true
  end
  -- B reaches the room only while a search has it (sync_modal).
  if cmd == "back" and lst.query ~= "" then
    lst.clear_search()
    return true
  end
  if cmd == "filter_prev" or cmd == "filter_next" then
    step_model(cmd == "filter_next" and 1 or -1)
    return true
  end
  if cmd == "select" then return activate(focus) end
  -- Any other press moves away from a start that waits for the list, and
  -- Up or Down takes the cursor from the saved place being looked for.
  lst.start_pending = nil
  if cmd == "up" or cmd == "down" then lst.seek = nil end
  if cmd == "sort" then return lst.jump_letter() end
  if cmd ~= "left" and cmd ~= "right" and cmd ~= "up" and cmd ~= "down" and cmd ~= "tab" and cmd ~= "tab_prev" then
    return false
  end
  -- The results are on their way; a move has nothing to move over yet.
  if lst.asked ~= "" and focus == "game" and not library_loaded then return true end
  if not has_control(focus) then
    if has_control("game") and game_count() > 0 then set_focus("game") else to_left() end
    return true
  end
  local left = left_ids()
  local li = index_of(left, focus)
  if cmd == "tab" or cmd == "tab_prev" then
    local order = {}
    if has_control("model") then order[#order + 1] = "model" end
    for _, id in ipairs(left) do order[#order + 1] = id end
    for _, c in ipairs(lower.controls) do order[#order + 1] = c.id end
    if has_control("search") then order[#order + 1] = "search" end
    if game_count() > 0 then order[#order + 1] = "game" end
    local i = index_of(order, focus) or 1
    set_focus(order[(i - 1 + (cmd == "tab" and 1 or -1)) % #order + 1])
    return true
  end
  if focus == "model" then
    if cmd == "left" then step_model(-1)
    elseif cmd == "right" then step_model(1)
    elseif cmd == "down" then
      local first = lower.controls[1]
      if first then set_focus(first.id)
      elseif has_control("search") then set_focus("search")
      elseif game_count() > 0 then set_focus("game")
      else to_left() end
    end
  elseif li then
    if cmd == "up" then
      local to = left[li - 1] or top_stop()
      if to then set_focus(to) end
    elseif cmd == "down" then set_focus(left[li + 1] or focus)
    elseif cmd == "right" then
      local to = right_focus
      if to == "game" and game_count() == 0 then to = has_control("search") and "search" or "drive" end
      if not has_control(to) then to = has_control("drive") and "drive" or "game" end
      if has_control(to) then set_focus(to) end
    end
  elseif focus == "search" then
    local last = lower.controls[#lower.controls]
    if cmd == "left" then to_left()
    elseif cmd == "up" then
      local to = last and last.id or top_stop()
      if to then set_focus(to) end
    elseif cmd == "down" and game_count() > 0 then set_focus("game") end
  elseif focus == "game" then
    if cmd == "left" then to_left()
    elseif cmd == "up" then
      if game_i > 1 then
        game_i = game_i - 1
        keep_visible()
        rev = rev + 1
        remember()
      else
        local last = has_control("search") and "search" or (lower.controls[#lower.controls] or {}).id or top_stop()
        if last then set_focus(last) end
      end
    elseif cmd == "down" and game_i < game_count() then
      game_i = game_i + 1
      keep_visible()
      rev = rev + 1
      remember()
    end
  else
    local di
    for i, c in ipairs(lower.controls) do if c.id == focus then di = i break end end
    if di then
      if cmd == "up" then
        local to = di > 1 and lower.controls[di - 1].id or top_stop()
        if to then set_focus(to) end
      elseif cmd == "down" then
        if di < #lower.controls then set_focus(lower.controls[di + 1].id)
        elseif has_control("search") then set_focus("search")
        elseif game_count() > 0 then set_focus("game") end
      elseif cmd == "left" then to_left() end
    end
  end
  return true
end

function draw()
  if boot < 2 then
    boot_step()
    return
  end
  if scene_same() and room.presented and gfx.reuse() then return end
  refresh()
end

end
