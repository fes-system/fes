-- Game-first shelf for console and handheld cores (MiSTer & FES).
-- Uses library.window for 1,000-10,000+ ROM scaling, A-Z letter jumps,
-- region/edition collapsing, and synthetic BIOS entries for disc consoles.

local rt = (room and room.theme) or {}
local function col(v, fallback)
  if type(v) == "string" and v ~= "" then return v end
  return fallback
end

local C = {
  bg = col(rt.background, "#F4F0E8"),
  surface = col(rt.surface, "#FFFCF5"),
  raised = col(rt.raised, "#E9E6DC"),
  text = col(rt.text, "#243631"),
  secondary = col(rt.secondary, "#53625A"),
  divider = col(rt.divider, "#CECFC0"),
  accent = col(rt.accent, "#235A46"),
  on_accent = col(rt.on_accent, "#FCFCF3"),
}

local CORE_DEFAULTS = {
  ["mister.megadrive"] = { system = "megadrive", label = "Sega Mega Drive", saves = true, folders = { "Genesis", "MegaDrive", "MD" } },
  ["fes.megadrive"] = { system = "megadrive", label = "Sega Mega Drive", saves = true, folders = { "Genesis", "MegaDrive", "MD" } },
  ["mister.sms"] = { system = "sms", label = "Sega Master System", saves = true, folders = { "SMS", "MasterSystem" } },
  ["fes.sms"] = { system = "sms", label = "Sega Master System", saves = true, folders = { "SMS", "MasterSystem" } },
  ["fes.sg1000"] = { system = "sg1000", label = "Sega SG-1000", saves = false, folders = { "SG1000" } },
  ["fes.coleco"] = { system = "coleco", label = "ColecoVision", saves = false, folders = { "ColecoVision", "Coleco" } },
  ["mister.gameboy"] = { system = "gb", label = "Game Boy", saves = true, folders = { "GB", "GameBoy" } },
  ["fes.gameboy"] = { system = "gb", label = "Game Boy", saves = true, folders = { "GB", "GameBoy" } },
  ["mister.gbc"] = { system = "gbc", label = "Game Boy Color", saves = true, folders = { "GBC", "Game Boy Color" } },
  ["mister.gba"] = { system = "gba", label = "Game Boy Advance", saves = true, folders = { "GBA" } },
  ["mister.nes"] = { system = "nes", label = "NES", saves = true, folders = { "NES", "FC" } },
  ["mister.snes"] = { system = "snes", label = "SNES", saves = true, folders = { "SNES", "SFC" } },
  ["mister.pce"] = { system = "pce", label = "PC Engine", saves = true, folders = { "TGFX16", "PCE", "PC Engine" } },
  ["mister.saturn"] = { system = "saturn", label = "Sega Saturn", saves = true, requires_media = false, menu = "Start Sega Saturn System Menu", folders = { "Saturn" } },
  ["mister.psx"] = { system = "psx", label = "PlayStation", saves = true, requires_media = false, menu = "Start PlayStation BIOS", folders = { "PSX", "PlayStation" } },
}

local core_id = (room and room.initial_core_id ~= "" and room.initial_core_id) or "mister.megadrive"
local def = CORE_DEFAULTS[core_id] or {
  system = string.gsub(core_id, "^[%a]+%.", ""),
  label = core_id,
  saves = true,
  folders = { string.upper(string.gsub(core_id, "^[%a]+%.", "")) },
}

local meta = {
  system = def.system or "",
  label = def.label or core_id,
  supports_saves = def.saves ~= false,
  requires_media = def.requires_media ~= false,
  system_menu_label = def.menu or "",
  package_id = "",
  launchable = false,
  folders = def.folders or {},
}

local WINDOW_SIZE = 24
local GRID_COLS = 3
local GRID_ROWS = 2
local LIST_ROWS = 8

local view_mode = "grid" -- "grid" | "list"
local focus = "list"     -- "filters" | "list" | "editions"
local filter_i = 1
local selected_i = 1
local scroll_row = 0

local total = 0
local win_offset = 0
local raw_games = {}
local letter_offsets = {}
local sorted_letters = {}
local loading = true
local load_err = nil
local cancel_win = nil
local covers = {}
local jump_hud = { letter = "", until_time = -1 }

local edition_modal = nil -- { game = ..., variants = { ... }, idx = 1, err = nil }
local chosen_editions = {}

local function active_filters()
  return {
    { id = "all", label = "All" },
    { id = "favorites", label = "Favorites" },
    { id = "played", label = "Played" },
  }
end

local function rebuild_sorted_letters()
  local out = {}
  if letter_offsets["#"] ~= nil then
    out[#out + 1] = "#"
  end
  for code = string.byte("A"), string.byte("Z") do
    local ch = string.char(code)
    if letter_offsets[ch] ~= nil then
      out[#out + 1] = ch
    end
  end
  sorted_letters = out
end

local function build_visible_items()
  local items = {}
  local filters = active_filters()
  local f = filters[filter_i] or filters[1]
  if not meta.requires_media and meta.system_menu_label ~= "" and f.id == "all" and win_offset == 0 then
    items[#items + 1] = {
      synthetic_bios = true,
      title = meta.system_menu_label,
      subtitle = "System menu · No disc required",
      core_id = core_id,
      package_id = meta.package_id,
      launchable = meta.launchable,
    }
  end
  for _, g in ipairs(raw_games) do
    items[#items + 1] = g
  end
  return items
end

local function current_letter_bucket(items)
  local item = items[selected_i]
  if not item or item.synthetic_bios then return sorted_letters[1] or "A" end
  local first = string.upper(string.sub((item.title or ""), 1, 1))
  if first >= "A" and first <= "Z" then return first end
  return "#"
end

local function publish_destination()
  if edition_modal then
    local v = edition_modal.variants[edition_modal.idx]
    if v then
      destination.set{
        kind = "game",
        label = v.title,
        system = v.system ~= "" and v.system or meta.system,
        game_id = v.id,
        matches = { v },
        kicker = "Select edition",
      }
      return
    end
  end
  local items = build_visible_items()
  if focus == "filters" then
    local filters = active_filters()
    local f = filters[filter_i] or filters[1]
    destination.set{
      kind = "unresolved",
      label = meta.label,
      status = "Filter: " .. f.label .. " · " .. tostring(total) .. " games",
    }
    return
  end
  local item = items[selected_i]
  if not item then
    if loading then
      destination.set{ kind = "unresolved", label = meta.label, resolving = true }
    else
      destination.set{ kind = "action", action = "settings", label = "Settings", status = "No games found for " .. meta.label }
    end
    return
  end
  if item.synthetic_bios then
    if meta.package_id ~= "" then
      destination.set{
        kind = "core",
        label = item.title,
        core_id = core_id,
        package_id = meta.package_id,
        launchable = meta.launchable,
        kicker = meta.label,
      }
    else
      destination.set{
        kind = "unresolved",
        label = item.title,
        status = "Install " .. meta.label .. " core in Get More to start.",
      }
    end
    return
  end
  local picked = chosen_editions[item.id] or item
  destination.set{
    kind = "game",
    label = picked.title or item.title,
    system = picked.system ~= "" and picked.system or meta.system,
    game_id = picked.id,
    matches = { picked },
    kicker = meta.label,
  }
end

local function ensure_scroll()
  local items = build_visible_items()
  if #items == 0 then
    selected_i = 1
    scroll_row = 0
    return
  end
  if selected_i < 1 then selected_i = 1 end
  if selected_i > #items then selected_i = #items end
  if view_mode == "grid" then
    local row = math.floor((selected_i - 1) / GRID_COLS)
    if row < scroll_row then scroll_row = row end
    if row >= scroll_row + GRID_ROWS then scroll_row = row - GRID_ROWS + 1 end
  else
    local row = selected_i - 1
    if row < scroll_row then scroll_row = row end
    if row >= scroll_row + LIST_ROWS then scroll_row = row - LIST_ROWS + 1 end
  end
end

local function fetch_window(opts)
  if cancel_win then cancel_win() end
  loading = true
  local filters = active_filters()
  local f = filters[filter_i] or filters[1]
  local req = {
    platform = meta.system,
    offset = (opts and opts.offset) or 0,
    limit = WINDOW_SIZE,
    letter = opts and opts.letter or nil,
    favorites_only = f.id == "favorites",
    played_only = f.id == "played",
  }
  cancel_win = library.window(req, function(page, err)
    cancel_win = nil
    loading = false
    if err ~= nil then
      load_err = err
      publish_destination()
      return
    end
    load_err = nil
    page = page or {}
    raw_games = page.games or {}
    total = page.total or #raw_games
    win_offset = page.offset or 0
    letter_offsets = page.letter_offsets or {}
    rebuild_sorted_letters()
    if opts and opts.focus_last then
      local items = build_visible_items()
      selected_i = math.max(1, #items)
    else
      selected_i = 1
    end
    scroll_row = 0
    ensure_scroll()
    publish_destination()
  end)
end

local function load_core_metadata()
  local kit_package_id = ""
  if kit and kit.cores then
    kit.cores(function(rows, err)
      if err or not rows then return end
      for _, c in ipairs(rows) do
        if c.core_id == core_id then
          kit_package_id = c.package_id or ""
          meta.package_id = kit_package_id
          meta.launchable = c.launchable == true
          if c.name and c.name ~= "" then meta.label = c.name end
          publish_destination()
          return
        end
      end
    end)
  end
  if catalog and catalog.snapshot then
    catalog.snapshot(false, function(snap, err)
      if err or not snap then return end
      for _, c in ipairs(snap.cores or {}) do
        if c.core_id == core_id then
          if c.system and c.system ~= "" and c.system ~= meta.system then
            meta.system = c.system
            fetch_window({ offset = 0 })
          end
          if c.label and c.label ~= "" then meta.label = c.label end
          meta.supports_saves = c.supports_saves == true
          meta.requires_media = c.requires_media ~= false
          if c.system_menu_label and c.system_menu_label ~= "" then
            meta.system_menu_label = c.system_menu_label
          end
          if c.installed and c.installed_package_id and c.installed_package_id ~= "" then
            meta.package_id = c.installed_package_id
            if kit_package_id ~= "" and kit_package_id ~= c.installed_package_id then
              meta.launchable = false
            end
          end
          publish_destination()
          return
        end
      end
    end)
  end
end

function load()
  load_core_metadata()
  fetch_window({ offset = 0 })
  publish_destination()
end

local function jump_letter(dir)
  if #sorted_letters == 0 then return end
  local cur = current_letter_bucket(build_visible_items())
  local pos = 1
  for i, l in ipairs(sorted_letters) do
    if l == cur then pos = i break end
  end
  local next_i = pos + dir
  if next_i < 1 then next_i = #sorted_letters end
  if next_i > #sorted_letters then next_i = 1 end
  local target = sorted_letters[next_i]
  jump_hud.letter = target
  jump_hud.until_time = (room.time or 0) + 1.5
  fetch_window({ letter = target })
end

local function open_editions()
  local items = build_visible_items()
  local item = items[selected_i]
  if not item or item.synthetic_bios or (item.variant_count or 1) <= 1 then return false end
  edition_modal = { game = item, variants = { item }, idx = 1 }
  library.game(item.id, function(full, err)
    if not edition_modal or edition_modal.game.id ~= item.id then return end
    if err or not full then
      edition_modal.err = err or "Unable to load editions"
      return
    end
    local vars = full.variants or full.editions
    if vars and #vars > 0 then
      edition_modal.variants = vars
      edition_modal.idx = 1
      publish_destination()
    end
  end)
  publish_destination()
  return true
end

function on_input(cmd)
  if edition_modal then
    if cmd == "back" or cmd == "east" then
      edition_modal = nil
      publish_destination()
      return true
    elseif cmd == "up" then
      edition_modal.idx = math.max(1, edition_modal.idx - 1)
      publish_destination()
      return true
    elseif cmd == "down" then
      edition_modal.idx = math.min(#edition_modal.variants, edition_modal.idx + 1)
      publish_destination()
      return true
    elseif cmd == "select" or cmd == "confirm" then
      local v = edition_modal.variants[edition_modal.idx]
      if v then
        chosen_editions[edition_modal.game.id] = v
      end
      edition_modal = nil
      publish_destination()
      return true
    end
    return false
  end

  if cmd == "menu" or cmd == "x" then
    view_mode = (view_mode == "grid") and "list" or "grid"
    scroll_row = 0
    ensure_scroll()
    return true
  elseif cmd == "page_left" then
    jump_letter(-1)
    return true
  elseif cmd == "page_right" then
    jump_letter(1)
    return true
  end

  local filters = active_filters()
  if focus == "filters" then
    if cmd == "left" then
      filter_i = math.max(1, filter_i - 1)
      fetch_window({ offset = 0 })
      return true
    elseif cmd == "right" then
      filter_i = math.min(#filters, filter_i + 1)
      fetch_window({ offset = 0 })
      return true
    elseif cmd == "down" then
      focus = "list"
      publish_destination()
      return true
    elseif cmd == "select" or cmd == "confirm" then
      fetch_window({ offset = 0 })
      return true
    end
    return false
  end

  local items = build_visible_items()
  if cmd == "up" then
    if view_mode == "grid" then
      if selected_i <= GRID_COLS then
        focus = "filters"
      else
        selected_i = selected_i - GRID_COLS
        ensure_scroll()
      end
    else
      if selected_i <= 1 then
        if win_offset > 0 then
          fetch_window({ offset = math.max(0, win_offset - WINDOW_SIZE), focus_last = true })
          return true
        end
        focus = "filters"
      else
        selected_i = selected_i - 1
        ensure_scroll()
      end
    end
    publish_destination()
    return true
  elseif cmd == "down" then
    if #items == 0 then return false end
    if view_mode == "grid" then
      if selected_i + GRID_COLS <= #items then
        selected_i = selected_i + GRID_COLS
        ensure_scroll()
      elseif win_offset + #raw_games < total then
        fetch_window({ offset = win_offset + #raw_games })
        return true
      end
    else
      if selected_i < #items then
        selected_i = selected_i + 1
        ensure_scroll()
      elseif win_offset + #raw_games < total then
        fetch_window({ offset = win_offset + #raw_games })
        return true
      end
    end
    publish_destination()
    return true
  elseif cmd == "left" then
    if selected_i > 1 then
      selected_i = selected_i - 1
      ensure_scroll()
      publish_destination()
      return true
    elseif win_offset > 0 then
      fetch_window({ offset = math.max(0, win_offset - WINDOW_SIZE), focus_last = true })
      return true
    end
    return false
  elseif cmd == "right" then
    if selected_i < #items then
      selected_i = selected_i + 1
      ensure_scroll()
      publish_destination()
      return true
    elseif win_offset + #raw_games < total then
      fetch_window({ offset = win_offset + #raw_games })
      return true
    end
    return false
  elseif cmd == "select" then
    return open_editions()
  end
  return false
end

function on_activate(id)
  if id == "view:toggle" then
    view_mode = (view_mode == "grid") and "list" or "grid"
    scroll_row = 0
    ensure_scroll()
    return true
  elseif id == "editions:open" then
    return open_editions()
  end
  local fidx = string.match(id or "", "^filter:(%d+)$")
  if fidx then
    filter_i = tonumber(fidx)
    focus = "list"
    fetch_window({ offset = 0 })
    return true
  end
  local iidx = string.match(id or "", "^item:(%d+)$")
  if iidx then
    selected_i = tonumber(iidx)
    focus = "list"
    ensure_scroll()
    publish_destination()
    return true
  end
  local edidx = string.match(id or "", "^edition:(%d+)$")
  if edidx and edition_modal then
    edition_modal.idx = tonumber(edidx)
    local v = edition_modal.variants[edition_modal.idx]
    if v then chosen_editions[edition_modal.game.id] = v end
    edition_modal = nil
    publish_destination()
    return true
  end
  return false
end

local function outline(x, y, w, h, t, color)
  gfx.rect(x, y, w, t, color)
  gfx.rect(x, y + h - t, w, t, color)
  gfx.rect(x, y, t, h, color)
  gfx.rect(x + w - t, y, t, h, color)
end

local function cover_handle(item)
  if not item or item.synthetic_bios then return nil end
  if not covers[item.id] then
    covers[item.id] = image.cover(item.id)
  end
  return covers[item.id]
end

local text_opts = {}
local function draw_text(str, x, y, size, opts)
  opts = opts or {}
  text_opts.size = size
  text_opts.bold = opts.bold
  text_opts.color = opts.color
  text_opts.max_w = opts.max_w
  text_opts.align = opts.align
  gfx.text(str, x, y, text_opts)
end

local function draw_card_art(item, x, y, w, h)
  if item.synthetic_bios then
    gfx.rect(x, y, w, h, C.accent)
    draw_text("SYSTEM", x + 12, y + h * 0.36, 16, { bold = true, color = C.on_accent, max_w = w - 24 })
    return
  end
  local im = cover_handle(item)
  if im and im.ready then
    gfx.image(im, x, y, w, h, { fit = "cover" })
    return
  end
  gfx.rect(x, y, w, h, C.raised)
  gfx.rect(x, y, 6, h, C.accent)
  local abbr = string.upper(string.sub(item.title or "?", 1, 2))
  draw_text(abbr, x + 14, y + math.max(8, h * 0.35), 22, { bold = true, color = C.secondary, max_w = w - 20 })
end

local function draw_hero(x, y, w, h, item)
  gfx.rect(x, y, w, h, C.surface)
  outline(x, y, w, h, 1, C.divider)
  if not item then
    draw_text(meta.label, x + 16, y + 18, 22, { bold = true, color = C.text, max_w = w - 32 })
    draw_text("Add ROMs to browse here.", x + 16, y + 52, 16, { color = C.secondary, max_w = w - 32 })
    return
  end
  local art_h = math.floor(h * 0.44)
  draw_card_art(item, x + 16, y + 16, w - 32, art_h)
  local ty = y + 28 + art_h
  draw_text(item.title or "", x + 16, ty, 20, { bold = true, color = C.text, max_w = w - 32 })
  ty = ty + 34
  if item.synthetic_bios then
    draw_text(item.subtitle or "System menu", x + 16, ty, 15, { color = C.secondary, max_w = w - 32 })
    return
  end
  local picked = chosen_editions[item.id] or item
  local info = {}
  if picked.year and picked.year ~= "" then info[#info + 1] = picked.year end
  if picked.genre and picked.genre ~= "" then info[#info + 1] = picked.genre end
  if picked.region and picked.region ~= "" then info[#info + 1] = picked.region end
  if #info > 0 then
    draw_text(table.concat(info, " · "), x + 16, ty, 15, { color = C.secondary, max_w = w - 32 })
    ty = ty + 24
  end
  if meta.supports_saves then
    draw_text("Core supports battery SRAM", x + 16, ty, 14, { color = C.accent, max_w = w - 32 })
    ty = ty + 22
  end
  if (item.variant_count or 1) > 1 then
    local badge = tostring(item.variant_count) .. " editions"
    gfx.rect(x + 16, ty, 140, 28, C.raised)
    outline(x + 16, ty, 140, 28, 1, C.divider)
    draw_text(badge, x + 26, ty + 5, 14, { bold = true, color = C.text, max_w = 120 })
    gfx.hit("editions:open", x + 16, ty, 140, 28)
  end
end

local function draw_empty(x, y, w, h)
  gfx.rect(x, y, w, h, C.surface)
  outline(x, y, w, h, 1, C.divider)
  draw_text("No games in this view", x + 24, y + 28, 22, { bold = true, color = C.text })
  if load_err then
    draw_text(tostring(load_err), x + 24, y + 64, 16, { color = C.secondary, max_w = w - 48 })
  else
    local line = "Suggested folders: " .. table.concat(meta.folders, ", ")
    draw_text(line, x + 24, y + 64, 16, { color = C.secondary, max_w = w - 48 })
    draw_text("Configure library paths in Settings to scan your ROMs.", x + 24, y + 96, 15, { color = C.secondary, max_w = w - 48 })
  end
end

local function draw_edition_modal(w, h)
  local mw, mh = math.min(520, w - 80), math.min(360, h - 80)
  local mx, my = (w - mw) / 2, (h - mh) / 2
  gfx.rect(mx, my, mw, mh, C.surface)
  outline(mx, my, mw, mh, 3, C.accent)
  draw_text("Choose Edition", mx + 20, my + 16, 20, { bold = true, color = C.text })
  local ry = my + 56
  for i, v in ipairs(edition_modal.variants) do
    if ry + 40 > my + mh - 16 then break end
    local focused = (i == edition_modal.idx)
    gfx.rect(mx + 16, ry, mw - 32, 36, focused and C.accent or C.raised)
    local label = v.title .. (v.region ~= "" and (" [" .. v.region .. "]") or "")
    draw_text(label, mx + 26, ry + 8, 16, { bold = focused, color = focused and C.on_accent or C.text, max_w = mw - 56 })
    gfx.hit("edition:" .. i, mx + 16, ry, mw - 32, 36)
    ry = ry + 42
  end
end

function draw()
  local w, h = room.width, room.height
  local m = 28

  -- Header
  gfx.rect(0, 0, w, 64, C.surface)
  gfx.rect(0, 62, w, 2, C.divider)
  draw_text(meta.label, m, 18, 24, { bold = true, color = C.text, max_w = w * 0.55 })
  local right_txt = tostring(total) .. " games  ·  " .. (view_mode == "grid" and "Grid" or "List")
  draw_text(right_txt, w - m - 260, 22, 16, { color = C.secondary, max_w = 260, align = "right" })
  gfx.hit("view:toggle", w - m - 140, 14, 140, 36)

  -- Filter chips
  local filters = active_filters()
  local fx = m
  local fy = 78
  for i, f in ipairs(filters) do
    local active = (i == filter_i)
    local cw = 112
    gfx.rect(fx, fy, cw, 34, active and C.accent or C.surface)
    if focus == "filters" and active then
      outline(fx - 2, fy - 2, cw + 4, 38, 3, C.accent)
    else
      outline(fx, fy, cw, 34, 1, C.divider)
    end
    draw_text(f.label, fx + 12, fy + 8, 15, { bold = active, color = active and C.on_accent or C.text, max_w = cw - 24 })
    gfx.hit("filter:" .. i, fx, fy, cw, 34)
    fx = fx + cw + 10
  end

  local top = 128
  local body_h = math.max(180, h - top - 24)
  local hero_w = math.max(260, math.floor(w * 0.31))
  local shelf_w = w - m * 2 - hero_w - 20
  local items = build_visible_items()

  if #items == 0 then
    draw_empty(m, top, shelf_w, body_h)
  elseif view_mode == "grid" then
    local gap = 14
    local cw = (shelf_w - gap * (GRID_COLS - 1)) / GRID_COLS
    local ch = (body_h - gap * (GRID_ROWS - 1)) / GRID_ROWS
    local start_idx = scroll_row * GRID_COLS + 1
    for slot = 0, GRID_COLS * GRID_ROWS - 1 do
      local idx = start_idx + slot
      local item = items[idx]
      if not item then break end
      local col_i = slot % GRID_COLS
      local row_i = math.floor(slot / GRID_COLS)
      local cx = m + col_i * (cw + gap)
      local cy = top + row_i * (ch + gap)
      local focused = (focus == "list" and idx == selected_i)
      gfx.rect(cx, cy, cw, ch, C.surface)
      outline(cx - (focused and 2 or 0), cy - (focused and 2 or 0), cw + (focused and 4 or 0), ch + (focused and 4 or 0), focused and 3 or 1, focused and C.accent or C.divider)
      local ah = math.floor(ch * 0.62)
      draw_card_art(item, cx + 6, cy + 6, cw - 12, ah)
      draw_text(item.title or "", cx + 10, cy + ah + 14, 15, { bold = focused, color = C.text, max_w = cw - 20 })
      gfx.hit("item:" .. idx, cx, cy, cw, ch)
    end
  else
    local row_h = math.floor((body_h - (LIST_ROWS - 1) * 6) / LIST_ROWS)
    local start_idx = scroll_row + 1
    for slot = 0, LIST_ROWS - 1 do
      local idx = start_idx + slot
      local item = items[idx]
      if not item then break end
      local ry = top + slot * (row_h + 6)
      local focused = (focus == "list" and idx == selected_i)
      gfx.rect(m, ry, shelf_w, row_h, focused and C.accent or C.surface)
      outline(m, ry, shelf_w, row_h, 1, focused and C.accent or C.divider)
      draw_text(item.title or "", m + 14, ry + math.max(6, (row_h - 18) / 2), 16, { bold = focused, color = focused and C.on_accent or C.text, max_w = shelf_w - 110 })
      if item.synthetic_bios then
        draw_text("SYSTEM", m + shelf_w - 86, ry + math.max(8, (row_h - 14) / 2), 13, { bold = true, color = focused and C.on_accent or C.accent })
      end
      gfx.hit("item:" .. idx, m, ry, shelf_w, row_h)
    end
  end

  draw_hero(m + shelf_w + 20, top, hero_w, body_h, items[selected_i])

  if jump_hud.letter ~= "" and (room.time or 0) <= jump_hud.until_time then
    local bw, bh = 88, 72
    local bx, by = m + (shelf_w - bw) / 2, top + (body_h - bh) / 2
    gfx.rect(bx, by, bw, bh, C.accent)
    draw_text(jump_hud.letter, bx, by + 16, 36, { bold = true, color = C.on_accent, max_w = bw, align = "center" })
  end

  if edition_modal then
    draw_edition_modal(w, h)
  end

  gfx.paint({ { "c", C.bg } })
end
