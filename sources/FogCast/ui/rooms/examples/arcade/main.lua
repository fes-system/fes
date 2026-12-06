-- Virtual unified Arcade shelf: presents all arcade cores/games together
-- without cluttering Home with dozens of individual board tiles. Supports
-- direct launch for installed cores and on-demand catalog installation.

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

local LIST_ROWS = 8
local FILTERS = {
  { id = "all", label = "All" },
  { id = "installed", label = "Installed" },
}

local filter_i = 1
local focus = "list" -- "filters" | "list"
local selected_i = 1
local scroll_row = 0
local status_msg = ""
local last_poll = 0

local kit_by_id = {}
local catalog_arcades = {}
local jobs_by_core = {}
local arcade_games = {}

local function active_job(core_id)
  local j = jobs_by_core[core_id]
  if not j then return nil end
  if j.phase == "queued" or j.phase == "downloading" or j.phase == "verifying" or j.phase == "wrapping" or j.phase == "installing" then
    return j
  end
  return nil
end

local function build_entries()
  local by_core = {}
  local function norm_title(s)
    return string.lower(string.gsub(s or "", "[^%w]+", ""))
  end
  local game_by_name = {}
  for _, g in ipairs(arcade_games) do
    game_by_name[norm_title(g.title)] = g
    if g.core_id and g.core_id ~= "" then
      game_by_name[g.core_id] = g
    end
  end

  for _, c in ipairs(catalog_arcades) do
    local k = kit_by_id[c.core_id]
    local installed = (c.installed == true) or (k ~= nil)
    local pkg = (k and k.package_id) or c.installed_package_id or ""
    local launchable = (k and k.launchable == true) or (c.installed == true and c.status == "ready")
    local title = (c.label and c.label ~= "") and c.label or ((k and k.name) or c.core_id)
    local matched_game = game_by_name[c.core_id] or game_by_name[norm_title(title)]
    by_core[c.core_id] = {
      core_id = c.core_id,
      source_id = c.source_id or "",
      title = title,
      description = c.description or "",
      status = c.status or "",
      status_reason = c.status_reason or "",
      installed = installed and pkg ~= "",
      package_id = pkg,
      launchable = launchable,
      game = matched_game,
    }
  end

  for core_id, k in pairs(kit_by_id) do
    if not by_core[core_id] then
      local title = (k.name and k.name ~= "") and k.name or core_id
      by_core[core_id] = {
        core_id = core_id,
        source_id = "",
        title = title,
        description = "",
        installed = (k.package_id or "") ~= "",
        package_id = k.package_id or "",
        launchable = k.launchable == true,
        game = game_by_name[core_id] or game_by_name[norm_title(title)],
      }
    end
  end

  local list = {}
  local want_installed = FILTERS[filter_i].id == "installed"
  for _, entry in pairs(by_core) do
    if not want_installed or entry.installed then
      list[#list + 1] = entry
    end
  end
  table.sort(list, function(a, b)
    local la, lb = string.lower(a.title), string.lower(b.title)
    if la ~= lb then return la < lb end
    return a.core_id < b.core_id
  end)
  return list
end

local function clamp_selection(list)
  if #list == 0 then
    selected_i = 1
    scroll_row = 0
    return
  end
  if selected_i < 1 then selected_i = 1 end
  if selected_i > #list then selected_i = #list end
  if selected_i - 1 < scroll_row then scroll_row = selected_i - 1 end
  if selected_i - 1 >= scroll_row + LIST_ROWS then scroll_row = selected_i - LIST_ROWS end
end

local function publish_destination()
  local list = build_entries()
  clamp_selection(list)
  local item = list[selected_i]
  if not item then
    destination.set{
      kind = "unresolved",
      label = "Arcade",
      status = status_msg ~= "" and status_msg or "No arcade cores found yet.",
    }
    return
  end
  if item.installed then
    if item.game then
      destination.set{
        kind = "game",
        label = item.game.title or item.title,
        system = item.game.system ~= "" and item.game.system or "arcade",
        game_id = item.game.id,
        matches = { item.game },
        kicker = "Arcade",
      }
    else
      destination.set{
        kind = "core",
        label = item.title,
        core_id = item.core_id,
        package_id = item.package_id,
        launchable = item.launchable,
        kicker = "Arcade",
      }
    end
    return
  end
  local j = active_job(item.core_id)
  destination.set{
    kind = "unresolved",
    label = item.title,
    status = j and ("Installing (" .. j.phase .. ")...") or "Select to install arcade core.",
  }
end

local function load_sources()
  if kit and kit.cores then
    kit.cores(function(rows, err)
      if err or not rows then return end
      local next_kit = {}
      for _, r in ipairs(rows) do
        if string.find(r.core_id or "", "arcade", 1, true) ~= nil then
          next_kit[r.core_id] = r
        end
      end
      kit_by_id = next_kit
      publish_destination()
    end)
  end
  if catalog and catalog.snapshot then
    catalog.snapshot(false, function(snap, err)
      if err or not snap then return end
      local next_cat = {}
      for _, c in ipairs(snap.cores or {}) do
        if c.core_class == "arcade" then
          next_cat[#next_cat + 1] = c
        end
      end
      catalog_arcades = next_cat
      local next_jobs = {}
      for _, j in ipairs(snap.jobs or {}) do
        if j.kind == "core" then
          next_jobs[j.target_id] = j
        end
      end
      jobs_by_core = next_jobs
      publish_destination()
    end)
  end
  if library and library.window then
    library.window({ platform = "arcade", limit = 40, offset = 0 }, function(page, err)
      if err or not page then return end
      arcade_games = page.games or {}
      publish_destination()
    end)
  end
end

function load()
  load_sources()
  publish_destination()
end

function update()
  for _, j in pairs(jobs_by_core) do
    if j.phase == "queued" or j.phase == "downloading" or j.phase == "verifying" or j.phase == "wrapping" or j.phase == "installing" then
      if (room.time or 0) - last_poll >= 0.4 then
        last_poll = room.time or 0
        load_sources()
      end
      return
    end
  end
end

local function install_selected()
  local list = build_entries()
  local item = list[selected_i]
  if not item or item.installed or item.source_id == "" then return false end
  if item.status ~= "ready" then
    status_msg = item.status_reason ~= "" and item.status_reason or "This core is not ready for this system."
    publish_destination()
    return false
  end
  if not (catalog and catalog.install_core) then return false end
  status_msg = "Starting " .. item.title .. " install..."
  catalog.install_core(item.source_id, item.core_id, function(job, err)
    if err then
      status_msg = tostring(err)
    elseif job then
      jobs_by_core[item.core_id] = job
      status_msg = "Installing " .. item.title .. " (" .. (job.phase or "queued") .. ")"
    end
    publish_destination()
  end)
  publish_destination()
  return true
end

function on_input(cmd)
  local list = build_entries()
  if focus == "filters" then
    if cmd == "left" then
      filter_i = math.max(1, filter_i - 1)
      selected_i, scroll_row = 1, 0
      publish_destination()
      return true
    elseif cmd == "right" then
      filter_i = math.min(#FILTERS, filter_i + 1)
      selected_i, scroll_row = 1, 0
      publish_destination()
      return true
    elseif cmd == "down" then
      focus = "list"
      publish_destination()
      return true
    end
    return false
  end

  if cmd == "up" then
    if selected_i <= 1 then
      focus = "filters"
    else
      selected_i = selected_i - 1
      clamp_selection(list)
    end
    publish_destination()
    return true
  elseif cmd == "down" then
    selected_i = math.min(math.max(1, #list), selected_i + 1)
    clamp_selection(list)
    publish_destination()
    return true
  elseif cmd == "page_left" then
    selected_i = math.max(1, selected_i - LIST_ROWS)
    clamp_selection(list)
    publish_destination()
    return true
  elseif cmd == "page_right" then
    selected_i = math.min(math.max(1, #list), selected_i + LIST_ROWS)
    clamp_selection(list)
    publish_destination()
    return true
  elseif cmd == "select" then
    return install_selected()
  end
  return false
end

function on_activate(id)
  local fidx = string.match(id or "", "^filter:(%d+)$")
  if fidx then
    filter_i = tonumber(fidx)
    focus = "list"
    selected_i, scroll_row = 1, 0
    publish_destination()
    return true
  end
  local iidx = string.match(id or "", "^item:(%d+)$")
  if iidx then
    selected_i = tonumber(iidx)
    focus = "list"
    clamp_selection(build_entries())
    publish_destination()
    return true
  end
  if id == "install:selected" then
    return install_selected()
  end
  return false
end

local function outline(x, y, w, h, t, color)
  gfx.rect(x, y, w, t, color)
  gfx.rect(x, y + h - t, w, t, color)
  gfx.rect(x, y, t, h, color)
  gfx.rect(x + w - t, y, t, h, color)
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

function draw()
  local w, h = room.width, room.height
  local m = 28
  local list = build_entries()

  gfx.rect(0, 0, w, 64, C.surface)
  gfx.rect(0, 62, w, 2, C.divider)
  draw_text("Arcade", m, 18, 24, { bold = true, color = C.text })
  draw_text(tostring(#list) .. " cabinets", w - m - 200, 22, 16, { color = C.secondary, max_w = 200, align = "right" })

  local fx, fy = m, 78
  for i, f in ipairs(FILTERS) do
    local active = (i == filter_i)
    local cw = 112
    gfx.rect(fx, fy, cw, 34, active and C.accent or C.surface)
    outline(fx, fy, cw, 34, (focus == "filters" and active) and 3 or 1, (focus == "filters" and active) and C.accent or C.divider)
    draw_text(f.label, fx + 12, fy + 8, 15, { bold = active, color = active and C.on_accent or C.text, max_w = cw - 24 })
    gfx.hit("filter:" .. i, fx, fy, cw, 34)
    fx = fx + cw + 10
  end

  local top = 128
  local body_h = math.max(180, h - top - 24)
  local hero_w = math.max(260, math.floor(w * 0.32))
  local shelf_w = w - m * 2 - hero_w - 20

  if #list == 0 then
    gfx.rect(m, top, shelf_w, body_h, C.surface)
    outline(m, top, shelf_w, body_h, 1, C.divider)
    draw_text("No arcade cabinets available yet.", m + 24, top + 30, 18, { bold = true, color = C.text })
  else
    local row_h = math.floor((body_h - (LIST_ROWS - 1) * 6) / LIST_ROWS)
    local start_idx = scroll_row + 1
    for slot = 0, LIST_ROWS - 1 do
      local idx = start_idx + slot
      local item = list[idx]
      if not item then break end
      local ry = top + slot * (row_h + 6)
      local focused = (focus == "list" and idx == selected_i)
      gfx.rect(m, ry, shelf_w, row_h, focused and C.accent or C.surface)
      outline(m, ry, shelf_w, row_h, 1, focused and C.accent or C.divider)
      draw_text(item.title, m + 14, ry + math.max(6, (row_h - 18) / 2), 16, { bold = focused, color = focused and C.on_accent or C.text, max_w = shelf_w - 150 })
      local badge = item.installed and "Ready" or (active_job(item.core_id) and "Installing" or "Install core")
      draw_text(badge, m + shelf_w - 130, ry + math.max(8, (row_h - 14) / 2), 13, { bold = true, color = focused and C.on_accent or (item.installed and C.accent or C.secondary), max_w = 116, align = "right" })
      gfx.hit("item:" .. idx, m, ry, shelf_w, row_h)
    end
  end

  -- Hero card
  local hx = m + shelf_w + 20
  gfx.rect(hx, top, hero_w, body_h, C.surface)
  outline(hx, top, hero_w, body_h, 1, C.divider)
  local item = list[selected_i]
  if item then
    gfx.rect(hx + 16, top + 16, hero_w - 32, math.floor(body_h * 0.36), C.raised)
    draw_text(item.core_id, hx + 28, top + 36, 15, { bold = true, color = C.accent, max_w = hero_w - 56 })
    local ty = top + math.floor(body_h * 0.36) + 28
    draw_text(item.title, hx + 16, ty, 20, { bold = true, color = C.text, max_w = hero_w - 32 })
    ty = ty + 34
    if item.description ~= "" then
      draw_text(item.description, hx + 16, ty, 15, { color = C.secondary, max_w = hero_w - 32 })
      ty = ty + 32
    end
    if not item.installed and item.source_id ~= "" then
      gfx.rect(hx + 16, ty, 140, 32, C.accent)
      draw_text("Install core", hx + 28, ty + 7, 15, { bold = true, color = C.on_accent })
      gfx.hit("install:selected", hx + 16, ty, 140, 32)
    end
  else
    draw_text("Arcade Shelf", hx + 16, top + 20, 20, { bold = true, color = C.text })
  end

  gfx.paint({ { "c", C.bg } })
end
