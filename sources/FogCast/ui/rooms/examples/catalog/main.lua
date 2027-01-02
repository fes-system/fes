-- Get More: browse and install cores, rooms, and themes via catalog.*

local TABS = {
  { id = "cores", label = "Cores" },
  { id = "rooms", label = "Rooms" },
  { id = "themes", label = "Themes" },
  { id = "jobs", label = "Activity" },
}

local CORE_FILTERS = {
  { id = "all", label = "All" },
  { id = "computer", label = "Computers" },
  { id = "game", label = "Consoles & Handhelds" },
  { id = "arcade", label = "Arcade" },
}

local retro = require "retro"

local ROW_H = 24
-- Get More and Settings, at the right of the top bar.
local ROUTES = { { id = "catalog", label = "Get More" }, { id = "settings", label = "Settings" } }

local function th() return room.theme or {} end

local tab_i = 1
local filter_i = 1
local focus = "list" -- "tabs", "filters", "list"
local selected_i = 1
local scroll_i = 1

-- What an item shows, by item: kept for one snapshot (see prepared below).
local shown_rows, shown_details = {}, {}
local snap = { sources = {}, cores = {}, rooms = {}, themes = {}, jobs = {} }
-- What a row says first when its feed holds untested builds, by source id.
local untested = {}
local loading = true
local load_err = nil
local status_msg = ""
local last_poll = 0
local prev_job_phase = {}
local initialized_jobs = false
-- Installs started here whose end the status line still owes, by job id, and
-- the one whose progress it shows.
local followed = {}
local shown_job = nil
-- An install that failed stays on the status line until the next one starts.
local failure = nil
local ready_queue = {}
local queued_ready_ids = {}
local detecting_folders = false
local onboarding = nil

local function is_active_phase(phase)
  return phase == "queued" or phase == "downloading" or phase == "verifying" or phase == "wrapping" or phase == "installing"
end

local function active_job_for(kind, target_id)
  for _, j in ipairs(snap.jobs or {}) do
    if j.kind == kind and j.target_id == target_id and is_active_phase(j.phase) then
      return j
    end
  end
  return nil
end

local function has_active_jobs()
  for _, j in ipairs(snap.jobs or {}) do
    if is_active_phase(j.phase) then
      return true
    end
  end
  return false
end

local function job_label(j)
  return (j.label and j.label ~= "") and j.label or j.target_id
end

local function job_progress(j)
  if j.phase == "queued" then return "waiting to start" end
  if j.phase == "verifying" then return "checking the download" end
  if j.phase ~= "downloading" then return "installing" end
  if (j.total or 0) > 0 then
    return string.format("downloading %d%%", math.floor((j.downloaded * 100) / j.total))
  end
  return "downloading"
end

-- follow_job puts an install started here on the status line until it ends.
local function follow_job(job)
  followed[job.id] = true
  shown_job = job.id
  failure = nil
  status_msg = job_label(job) .. ": " .. job_progress(job)
end

-- report_jobs moves the status line on: progress of the shown install, then
-- how each followed one ended. A failure stays over another's success.
local function report_jobs()
  for _, j in ipairs(snap.jobs or {}) do
    if followed[j.id] then
      if is_active_phase(j.phase) then
        if shown_job == j.id then status_msg = job_label(j) .. ": " .. job_progress(j) end
      else
        followed[j.id] = nil
        if shown_job == j.id then shown_job = nil end
        if j.phase == "failed" then
          local why = (j.error and j.error ~= "") and j.error or "no reason given"
          failure = job_label(j) .. " didn't install: " .. why
          status_msg = failure
          shown_job = nil
        elseif failure then
          -- keep it
        elseif j.phase == "canceled" then
          status_msg = job_label(j) .. " canceled"
        else
          status_msg = job_label(j) .. " installed"
        end
      end
    end
  end
end

-- The cores a filter keeps, by filter, for one snapshot: every draw asks.
local filtered = {}

local function current_items()
  local tab = TABS[tab_i].id
  if tab == "cores" then
    local f = CORE_FILTERS[filter_i].id
    if filtered[f] then return filtered[f] end
    local out = {}
    for _, c in ipairs(snap.cores or {}) do
      local keep = false
      if f == "all" then
        keep = true
      elseif f == "computer" then
        keep = c.core_class == "computer"
      elseif f == "game" then
        keep = c.core_class == "console" or c.core_class == "handheld"
      elseif f == "arcade" then
        keep = c.core_class == "arcade"
      end
      if keep then out[#out + 1] = c end
    end
    filtered[f] = out
    return out
  elseif tab == "rooms" then
    return snap.rooms or {}
  elseif tab == "themes" then
    return snap.themes or {}
  end
  return snap.jobs or {}
end

local function clamp_selection()
  local items = current_items()
  if #items == 0 then
    selected_i = 1
    scroll_i = 1
    return items
  end
  if selected_i < 1 then selected_i = 1 end
  if selected_i > #items then selected_i = #items end
  if scroll_i > selected_i then scroll_i = selected_i end
  return items
end

-- Get More draws its own status and button legend (destination_panel =
-- "none") and publishes no destination, so Confirm and Y reach the room.
-- Every change of the games-found window ends here too: while it is open, it
-- is a menu of the room's own, so Back closes it and not the page.
local function publish_destination()
  destination.clear()
  room.modal(onboarding ~= nil)
end

local process_ready_queue

local function enqueue_ready_core(job)
  if not job or not job.target_id or job.target_id == "" then return end
  local src = job.source_id or ""
  local key = src .. ":" .. job.target_id
  if queued_ready_ids[key] or (onboarding and onboarding.core_id == job.target_id and (onboarding.source_id or "") == src) then
    return
  end
  queued_ready_ids[key] = true
  ready_queue[#ready_queue + 1] = {
    source_id = src,
    target_id = job.target_id,
    label = (job.label and job.label ~= "") and job.label or job.target_id,
  }
end

process_ready_queue = function()
  if onboarding ~= nil or detecting_folders or not snap.can_onboard_folders or not catalog.detect_folders then
    return
  end
  local job = table.remove(ready_queue, 1)
  if not job then return end
  local key = (job.source_id or "") .. ":" .. job.target_id
  queued_ready_ids[key] = nil
  detecting_folders = true
  catalog.detect_folders(job.source_id or "", job.target_id, function(folders, det_err)
    detecting_folders = false
    if det_err == nil and type(folders) == "table" then
      -- Games FES found before this core was installed are in the library
      -- already: say so. Only a folder that is not needs asking about.
      local candidates, there, from = {}, 0, nil
      for _, f in ipairs(folders) do
        if f.already_added then
          there = there + (f.game_count or 0)
          from = from or f.label or f.path
        elseif (f.game_count or 0) > 0 then
          candidates[#candidates + 1] = f
        end
      end
      if there > 0 then
        status_msg = string.format("%s installed. Your games for it are in the library: %s (%d %s)", job.label, from, there, there == 1 and "file" or "files")
      end
      if #candidates > 0 and onboarding == nil then
        onboarding = {
          source_id = job.source_id or "",
          core_id = job.target_id,
          label = job.label,
          folders = candidates,
          index = 1,
          busy = false,
          err = nil,
        }
        status_msg = string.format("Found %d games in %s", candidates[1].game_count or 0, candidates[1].label or candidates[1].path)
        publish_destination()
        return
      end
    end
    process_ready_queue()
  end)
end

local function refresh(force)
  loading = true
  catalog.snapshot(force, function(res, err)
    loading = false
    if err ~= nil then
      load_err = err
      publish_destination()
      return
    end
    load_err = nil
    snap = res or { sources = {}, cores = {}, rooms = {}, themes = {}, jobs = {} }
    shown_rows, shown_details, filtered = {}, {}, {}
    untested = {}
    for _, s in ipairs(snap.sources or {}) do
      if s.channel == "experimental" then untested[s.id] = "Experimental  ·  " end
    end
    local next_phases = {}
    for _, j in ipairs(snap.jobs or {}) do
      next_phases[j.id] = j.phase
      if initialized_jobs and j.kind == "core" and j.phase == "ready" and is_active_phase(prev_job_phase[j.id]) then
        enqueue_ready_core(j)
      end
    end
    prev_job_phase = next_phases
    initialized_jobs = true
    report_jobs()
    process_ready_queue()
    clamp_selection()
    publish_destination()
  end)
end

function load()
  refresh(true)
  publish_destination()
end

function update(dt)
  if has_active_jobs() then
    last_poll = last_poll + (dt or 0)
    if last_poll >= 0.3 then
      last_poll = 0
      refresh(false)
    end
  else
    last_poll = 0
  end
end

local function fmt_size(bytes)
  if not bytes or bytes <= 0 then return "—" end
  if bytes >= 1048576 then return string.format("%.1f MB", bytes / 1048576) end
  if bytes >= 1024 then return string.format("%.0f KB", bytes / 1024) end
  return string.format("%d B", bytes)
end

-- origin_prefix names the project a core comes from, before its other facts.
local function origin_prefix(item)
  local name = item.origin_name or ""
  return name ~= "" and name .. "  ·  " or ""
end

local function status_badge(c)
  local j = active_job_for("core", c.core_id)
  if j then
    if j.total > 0 then
      return string.format("%s %d%%", j.phase, math.floor((j.downloaded * 100) / j.total))
    end
    return j.phase
  end
  if c.update_available then return "Update" end
  if c.installed then return "Installed" end
  if c.status == "needs-software-update" then return "Needs OS/SW" end
  if c.status == "incompatible-runtime" then return "Incompatible" end
  return "Available"
end

local function trigger_primary()
  local items = current_items()
  local item = items[selected_i]
  if not item then return end
  local tab = TABS[tab_i].id
  if tab == "cores" then
    if active_job_for("core", item.core_id) then return end
    if item.status ~= "ready" then
      status_msg = item.status_reason ~= "" and item.status_reason or "Incompatible with current runtime."
      publish_destination()
      return
    end
    status_msg = "Starting install for " .. (item.label or item.core_id) .. "..."
    catalog.install_core(item.source_id, item.core_id, function(job, err)
      if err ~= nil then
        status_msg = err
      else
        if job and job.id and prev_job_phase[job.id] == nil then
          prev_job_phase[job.id] = is_active_phase(job.phase) and job.phase or "queued"
        end
        follow_job(job)
        refresh(false)
      end
      publish_destination()
    end)
  elseif tab == "rooms" then
    if active_job_for("room", item.id) then return end
    status_msg = "Installing room " .. (item.title or item.id) .. "..."
    catalog.install_room(item.source_id, item.id, function(job, err)
      if err ~= nil then
        status_msg = err
      else
        follow_job(job)
        refresh(false)
      end
      publish_destination()
    end)
  elseif tab == "themes" then
    if item.installed and not item.active and not item.update_available then
      catalog.apply_theme(item.id, function(_, err)
        status_msg = err ~= nil and err or ("Applied theme " .. (item.title or item.id))
        refresh(false)
      end)
      return
    end
    if active_job_for("theme", item.id) then return end
    if item.update_available then
      status_msg = "Updating theme " .. (item.title or item.id) .. "..."
    end
    catalog.install_theme(item.source_id, item.id, function(job, err)
      if err ~= nil then
        status_msg = err
      else
        follow_job(job)
        refresh(false)
      end
      publish_destination()
    end)
  elseif tab == "jobs" then
    if catalog.cancel(item.id) then
      status_msg = "Canceled " .. (item.label or item.id)
      refresh(false)
    end
  end
end

local function trigger_secondary()
  local items = current_items()
  local item = items[selected_i]
  if not item then return end
  local tab = TABS[tab_i].id
  if tab == "cores" then
    local j = active_job_for("core", item.core_id)
    if j then
      catalog.cancel(j.id)
      refresh(false)
      return
    end
    if item.installed and snap.can_remove_core then
      catalog.remove_core(item.core_id, function(_, err)
        status_msg = err ~= nil and err or ("Removed " .. (item.label or item.core_id))
        refresh(false)
      end)
    end
  elseif tab == "jobs" then
    if catalog.cancel(item.id) then
      status_msg = "Canceled " .. (item.label or item.id)
      refresh(false)
    end
  end
end

function on_input(cmd)
  if onboarding ~= nil then
    if onboarding.busy then
      return true
    end
    if cmd == "back" then
      onboarding = nil
      publish_destination()
      process_ready_queue()
      return true
    end
    if cmd == "left" and #onboarding.folders > 1 then
      onboarding.index = ((onboarding.index - 2) % #onboarding.folders) + 1
      onboarding.err = nil
      return true
    end
    if cmd == "right" and #onboarding.folders > 1 then
      onboarding.index = (onboarding.index % #onboarding.folders) + 1
      onboarding.err = nil
      return true
    end
    if cmd == "select" and catalog.add_folder then
      local f = onboarding.folders[onboarding.index]
      if f then
        onboarding.busy = true
        onboarding.err = nil
        status_msg = "Adding " .. (f.label or f.path) .. "..."
        publish_destination()
        catalog.add_folder(f.system, f.path, function(_, add_err)
          if add_err ~= nil then
            if onboarding then
              onboarding.busy = false
              onboarding.err = tostring(add_err)
            end
            status_msg = tostring(add_err)
          else
            onboarding = nil
            status_msg = "Scanning " .. (f.label or f.path)
            process_ready_queue()
            refresh(false)
          end
          publish_destination()
        end)
      end
      return true
    end
    return true
  end

  if cmd == "back" then
    rooms.back()
    return true
  end
  if cmd == "filter_prev" or cmd == "filter_next" then
    rooms.place(retro.step_place("catalog", cmd == "filter_next" and 1 or -1))
    return true
  end
  if cmd == "sort" or cmd == "filter" then
    refresh(true)
    return true
  end
  if cmd == "details" then
    trigger_secondary()
    return true
  end

  local tab = TABS[tab_i].id
  local items = current_items()

  if focus == "tabs" then
    if cmd == "left" then
      tab_i = ((tab_i - 2) % #TABS) + 1
      selected_i = 1
      scroll_i = 1
      publish_destination()
      return true
    elseif cmd == "right" then
      tab_i = (tab_i % #TABS) + 1
      selected_i = 1
      scroll_i = 1
      publish_destination()
      return true
    elseif cmd == "down" or cmd == "select" then
      focus = (tab == "cores") and "filters" or "list"
      publish_destination()
      return true
    end
  elseif focus == "filters" then
    if cmd == "left" then
      filter_i = ((filter_i - 2) % #CORE_FILTERS) + 1
      selected_i = 1
      scroll_i = 1
      publish_destination()
      return true
    elseif cmd == "right" then
      filter_i = (filter_i % #CORE_FILTERS) + 1
      selected_i = 1
      scroll_i = 1
      publish_destination()
      return true
    elseif cmd == "up" then
      focus = "tabs"
      return true
    elseif cmd == "down" or cmd == "select" then
      focus = "list"
      return true
    end
  elseif focus == "list" then
    if cmd == "up" then
      if selected_i > 1 then
        selected_i = selected_i - 1
        if selected_i < scroll_i then scroll_i = selected_i end
      else
        focus = (tab == "cores") and "filters" or "tabs"
      end
      publish_destination()
      return true
    elseif cmd == "down" then
      if selected_i < #items then
        selected_i = selected_i + 1
      end
      publish_destination()
      return true
    elseif cmd == "select" then
      trigger_primary()
      return true
    end
  end
  return false
end

-- Pointer: tabs, core filters and list rows are hit regions. Hover moves
-- focus; a click on the focused row does what A does.
local function set_tab(i)
  if i == tab_i then return end
  tab_i = i
  selected_i = 1
  scroll_i = 1
  if focus == "filters" and TABS[tab_i].id ~= "cores" then focus = "list" end
end

local function pointer(id, activate)
  if onboarding ~= nil then return end
  local kind, n = string.match(id or "", "^(%a+):(%d+)$")
  n = tonumber(n)
  if not n then return end
  if kind == "place" or kind == "route" and n == 2 then
    if activate then rooms.place(kind == "route" and "settings" or n == 2 and "systems" or "games") end
  elseif kind == "tab" and TABS[n] then
    focus = "tabs"
    set_tab(n)
  elseif kind == "filter" and CORE_FILTERS[n] then
    focus = "filters"
    if filter_i ~= n then
      filter_i = n
      selected_i = 1
      scroll_i = 1
    end
  elseif kind == "row" and current_items()[n] then
    local again = focus == "list" and selected_i == n
    focus = "list"
    selected_i = n
    if activate and again then trigger_primary() end
  end
end

function on_hover(id) pointer(id, false) end
function on_activate(id) pointer(id, true) end

local function item_title(item)
  return item.label or item.title or item.target_id or item.id or ""
end

-- The row's right-hand word and its second line.
local function row_text(tab, item)
  if tab == "cores" then
    return status_badge(item), (untested[item.source_id] or "") .. origin_prefix(item) .. "v" .. (item.version or "")
  elseif tab == "rooms" or tab == "themes" then
    return item.active and "Active" or (item.installed and "Installed" or fmt_size(item.size)),
      "by " .. (item.author or "") .. "  ·  v" .. (item.version or "")
  end
  return item.phase or "", (item.kind or "") .. "  ·  " .. fmt_size(item.downloaded) .. " / " .. fmt_size(item.total)
end

-- The footer legend: what A and Y do for the selected item.
local function legend(tab, sel)
  local a = ""
  local y = ""
  if sel then
    if tab == "cores" then
      if active_job_for("core", sel.core_id) then
        y = "Y Cancel"
      elseif sel.status == "ready" then
        -- The row says "Update" when a newer build is listed: A installs it.
        a = sel.update_available and "A Update" or (sel.installed and "A Reinstall" or "A Install")
        if sel.installed and snap.can_remove_core then y = "Y Remove" end
      end
    elseif tab == "themes" then
      if not sel.active then a = (sel.installed and not sel.update_available) and "A Apply" or "A Install" end
    elseif tab == "rooms" then
      a = sel.installed and "A Reinstall" or "A Install"
    else
      a, y = "A Cancel", "Y Cancel"
    end
  end
  local parts = {}
  if a ~= "" then parts[#parts + 1] = a end
  if y ~= "" then parts[#parts + 1] = y end
  parts[#parts + 1] = "X Refresh"
  parts[#parts + 1] = "LB/RB Menu"
  parts[#parts + 1] = "B Back"
  return table.concat(parts, "   ")
end

-- A DE10 has 12 ms for a draw, and rebuilding this page took it 15. So text
-- is cut, wrapped and coloured once, when it is first shown, and drawn from
-- that; and each part of the page is a gfx.segment run, so a draw copies the
-- parts that did not change. Focus blinks, so it is drawn outside the runs.

-- gfx.text options for a face-8 text in color on a surface, built once.
local styles, styles_scale = {}, nil
local function style(g, color, on, dim, face, align)
  if styles_scale ~= g.scale then styles, styles_scale = {}, g.scale end
  local key = tostring(color) .. "|" .. on .. "|" .. (dim and "dim" or "") .. "|" .. (face or "") .. "|" .. (align or "")
  local s = styles[key]
  if not s then
    local f = face or th().body_face or "regular"
    s = { size = 8 * g.scale * (f == "terminal" and 2 or 1), face = f, color = retro.ink(color, on, dim), align = align }
    styles[key] = s
  end
  return s
end

-- Text prepared from the same words is shared between snapshots, so a
-- running download prepares only its own row again. Each has a serial number
-- for the drawing keys. Dropped when it grows.
local cache, cache_n, serial = {}, 0, 0
local function prepared(key, build, ...)
  local p = cache[key]
  if not p then
    if cache_n >= 256 then cache, cache_n = {}, 0 end
    serial = serial + 1
    p = build(...)
    p.serial = serial
    cache[key] = p
    cache_n = cache_n + 1
  end
  return p
end

local function build_row(g, title, tag, sub, rw)
  return {
    title = retro.fit(g, title, rw - retro.measure(g, tag) - 16),
    tag = tag,
    sub = retro.fit(g, sub, rw - 8),
  }
end

local function row_of(g, tab, item, rw)
  local p = shown_rows[item]
  if not p or p.width ~= rw then
    local title = item_title(item)
    local tag, sub = row_text(tab, item)
    p = prepared("row|" .. rw .. "|" .. title .. "|" .. tag .. "|" .. sub, build_row, g, title, tag, sub, rw)
    p.width = rw
    shown_rows[item] = p
  end
  return p
end

local function draw_row(g, p, idx, ry, rw, chosen)
  local t = th()
  local s = g.scale
  local under = chosen and "highlight" or "surface"
  if chosen then retro.select_bar(g, 14, ry, rw, ROW_H - 2) end
  local ink = chosen and t.on_accent or t.text
  local x, y = g.ox + 18 * s, g.oy + ry * s
  gfx.text(p.title, x, y, style(g, ink, under))
  gfx.text(p.tag, g.ox + (14 + rw - 4) * s, y, style(g, ink, under, false, nil, "right"))
  gfx.text(p.sub, x, y + 10 * s, style(g, chosen and t.on_accent or t.secondary, under, true))
  retro.hit(g, "row:" .. idx, 14, ry, rw, ROW_H - 2)
end

-- The detail panel's lines for one item: {text, y, style}, y from its top.
local function build_detail(g, tab, sel, meta, w, h)
  local t = th()
  local lines = {}
  local tw = w - 16
  local y = 8
  local function put(text, st, step)
    lines[#lines + 1] = { text, y, st }
    y = y + step
  end
  for _, line in ipairs(retro.wrap(g, item_title(sel), tw, "pixel", 2)) do
    put(line, style(g, t.highlight, "surface", false, "pixel"), 11)
  end
  y = y + 4
  local dim = style(g, t.secondary, "surface", true)
  put(retro.fit(g, meta, tw), dim, 14)
  local desc = sel.description or ""
  if tab == "jobs" then desc = (sel.error and sel.error ~= "") and ("Error: " .. sel.error) or "" end
  local room_lines = math.max(1, math.floor((h - 40 - y) / 10))
  for _, line in ipairs(retro.wrap(g, desc, tw, nil, math.min(6, room_lines))) do
    put(line, style(g, t.text, "surface"), 10)
  end
  if tab == "cores" then
    if sel.system_menu_label and sel.system_menu_label ~= "" then
      y = y + 4
      put(retro.fit(g, "Includes system UI: " .. sel.system_menu_label, tw), dim, 10)
    end
    if sel.status_reason and sel.status_reason ~= "" then
      y = y + 4
      for _, line in ipairs(retro.wrap(g, sel.status_reason, tw, nil, 2)) do
        put(line, style(g, t.highlight, "surface"), 10)
      end
    end
  elseif tab == "themes" and sel.active then
    y = h - 18
    put("Currently active", style(g, t.highlight, "surface", false, "pixel"), 0)
  end
  return lines
end

local function detail_of(g, tab, sel, w, h)
  local p = shown_details[sel]
  if not p or p.width ~= w or p.height ~= h or p.scale ~= g.scale then
    local meta
    if tab == "cores" then
      meta = origin_prefix(sel) .. (sel.standing or "") .. "  ·  " .. fmt_size(sel.size)
    elseif tab == "jobs" then
      meta = "Status: " .. (sel.phase or "")
    else
      meta = "by " .. (sel.author or "") .. "  ·  " .. fmt_size(sel.size)
    end
    local key = table.concat({ "detail", tab, w, h, g.scale, item_title(sel), meta, sel.description or "", sel.error or "",
      sel.system_menu_label or "", sel.status_reason or "", tostring(sel.active) }, "|")
    p = prepared(key, build_detail, g, tab, sel, meta, w, h)
    p.width, p.height, p.scale = w, h, g.scale
    shown_details[sel] = p
  end
  return p
end

local function draw_detail(g, p, x, y)
  local s = g.scale
  for _, line in ipairs(p) do
    gfx.text(line[1], g.ox + (x + 8) * s, g.oy + (y + line[2]) * s, line[3])
  end
end

local function onboarding_box(g, t)
  local f = onboarding.folders[onboarding.index]
  if not f then return end
  retro.rect(g, 0, 21, g.w, g.h - 38, "#08081099")
  local mw = math.min(360, g.w - 48)
  local mh = 112
  local mx = math.floor((g.w - mw) / 2)
  local my = math.floor((g.h - mh) / 2)
  retro.bevel(g, mx, my, mw, mh)
  retro.rect(g, mx + 2, my + 2, mw - 4, 14, t.header_bar)
  local tw = mw - 16
  retro.text(g, retro.fit(g, "Games found for " .. (onboarding.label or onboarding.core_id or ""), tw, "pixel"), mx + 8, my + 5, { face = "pixel", color = t.highlight, on = "header_bar" })
  local ty = my + 22
  retro.text(g, retro.fit(g, string.format("Found %d games in %s", f.game_count or 0, f.label or f.path), tw), mx + 8, ty, { color = t.on_accent, on = "raised" })
  ty = ty + 12
  retro.text(g, retro.fit(g, f.path or "", tw), mx + 8, ty, { color = t.on_accent, on = "raised", dim = true })
  ty = ty + 12
  if #onboarding.folders > 1 then
    retro.text(g, string.format("Folder %d of %d  ·  Left/Right switch", onboarding.index, #onboarding.folders), mx + 8, ty, { color = t.on_accent, on = "raised", dim = true })
    ty = ty + 12
  end
  if onboarding.err and onboarding.err ~= "" then
    for _, line in ipairs(retro.wrap(g, "Error: " .. onboarding.err, tw, nil, 2)) do
      retro.text(g, line, mx + 8, ty, { color = t.on_accent, on = "raised" })
      ty = ty + 10
    end
  end
  retro.text(g, onboarding.busy and "Adding folder and scanning…" or room.hint("A Scan now   B Dismiss"), mx + 8, my + mh - 16, { face = "pixel", color = t.on_accent, on = "raised" })
end

local function top_bar(g)
  retro.top_bar(g, "catalog", ROUTES, { tab = "place", route = "route" })
end

local function chrome(g, top, bottom, lw, dx, dw)
  local t = th()
  retro.background(g)
  local ph = bottom - top
  retro.bevel(g, 8, top, lw, ph, { fill = t.surface, inset = true })
  retro.bevel(g, dx, top, dw, ph, { fill = t.surface, inset = true })
end

-- Tabs: Up from the list or the filters reaches them, then Left/Right.
local function tab_width(g, tab)
  return retro.measure(g, string.upper(tab.label), 8, "pixel") + 16
end

local function draw_tabs(g)
  local t = th()
  local tx = 8
  for i, tab in ipairs(TABS) do
    local bw = tab_width(g, tab)
    local on = i == tab_i
    if on then
      retro.select_bar(g, tx, 26, bw, 14)
    else
      retro.bevel(g, tx, 26, bw, 14)
    end
    retro.text(g, string.upper(tab.label), tx + 8, 29, { face = "pixel", color = t.on_accent, on = on and "highlight" or "raised" })
    retro.hit(g, "tab:" .. i, tx, 26, bw, 14)
    tx = tx + bw + 6
  end
end

local function filter_width(g, f)
  return retro.measure(g, f.label) + 12
end

local function draw_filters(g)
  local t = th()
  local fx = 8
  for i, f in ipairs(CORE_FILTERS) do
    local fw = filter_width(g, f)
    local on = i == filter_i
    retro.bevel(g, fx, 48, fw, 16, { fill = on and t.surface or t.raised, inset = on })
    retro.text(g, f.label, fx + 6, 49, { color = on and t.highlight or t.on_accent, on = on and "surface" or "raised" })
    retro.hit(g, "filter:" .. i, fx, 48, fw, 16)
    fx = fx + fw + 6
  end
end

-- Focus on the i-th of a row of buttons.
local function button_focus(g, buttons, width, i, y, h)
  local x = 8
  for k = 1, i - 1 do x = x + width(g, buttons[k]) + 6 end
  retro.focus(g, x, y, width(g, buttons[i]), h)
end

-- ready prepares the text of the visible rows and the detail, at most four
-- rows or one detail at a time. False means that it had to: a later draw goes
-- on, so no draw both prepares and paints.
local function ready(g, tab, items, last, rw, dw, ph)
  local first = serial
  for idx = scroll_i, last do
    if serial - first >= 4 then return false end
    row_of(g, tab, items[idx], rw)
  end
  if serial == first and items[selected_i] then detail_of(g, tab, items[selected_i], dw, ph) end
  return serial == first
end

local function draw_status(g, status, y)
  retro.text(g, retro.fit(g, status, g.w - 16), 8, y, { color = th().text, on = "background" })
end

-- Whether a picture of the list has been drawn.
local opened = false

function draw()
  local g = retro.grid()
  local t = th()
  local tab = TABS[tab_i].id
  local top = tab == "cores" and 70 or 48
  local bottom = g.h - 17 - 14
  local lw = math.floor(g.w * 0.55) - 12
  local dx = 8 + lw + 8
  local dw = g.w - 8 - dx
  local ph = bottom - top
  local rw = lw - 12
  local items = clamp_selection()
  -- The first picture has nothing to stand in for it while text is prepared,
  -- so it says that the list is loading, even when the list is already here.
  local opening = not opened and not room.presented
  if opening then items = {} end
  local visible = math.max(1, math.floor((ph - 8) / ROW_H))
  if selected_i >= scroll_i + visible then scroll_i = selected_i - visible + 1 end
  local last = math.min(#items, scroll_i + visible - 1)
  -- The picture on screen stays until the new one's text is ready.
  if room.presented and not ready(g, tab, items, last, rw, dw, ph) and gfx.reuse() then return end
  opened = not opening

  -- As a paint, this keeps the picture even when the draw was too slow, so
  -- the next draw copies it. Dropped, it would be drawn in full again, just as
  -- slowly, until the room is closed.
  gfx.paint({ { "c", t.background } })
  gfx.segment("chrome|" .. top, chrome, g, top, bottom, lw, dx, dw)
  gfx.segment("top bar", top_bar, g)
  gfx.segment("tabs|" .. tab_i, draw_tabs, g)
  if focus == "tabs" then button_focus(g, TABS, tab_width, tab_i, 26, 14) end
  if tab == "cores" then
    gfx.segment("filters|" .. filter_i, draw_filters, g)
    if focus == "filters" then button_focus(g, CORE_FILTERS, filter_width, filter_i, 48, 16) end
  end

  local empty
  if opening or loading and #items == 0 then
    empty = "Loading catalog…"
  elseif load_err ~= nil and #items == 0 then
    empty = "Catalog unavailable: " .. tostring(load_err)
  elseif #items == 0 then
    empty = "Nothing listed here yet."
  end
  if empty then
    for i, line in ipairs(retro.wrap(g, empty, lw - 16, nil, 3)) do
      retro.text(g, line, 16, top + 8 + (i - 1) * 10, { color = t.secondary, on = "surface", dim = true })
    end
  else
    for idx = scroll_i, last do
      local ry = top + 4 + (idx - scroll_i) * ROW_H
      local chosen = idx == selected_i
      local p = row_of(g, tab, items[idx], rw)
      gfx.segment("row|" .. idx .. "|" .. ry .. (chosen and "|on|" or "|") .. p.serial, draw_row, g, p, idx, ry, rw, chosen)
      if chosen and focus == "list" then retro.focus(g, 14, ry, rw, ROW_H - 2) end
    end
    if #items > visible then
      retro.text(g, string.format("%d-%d of %d", scroll_i, last, #items), 8 + lw - 6, bottom - 12, { color = t.secondary, on = "surface", dim = true, align = "right" })
    end
    local sel = items[selected_i]
    if sel then
      local p = detail_of(g, tab, sel, dw, ph)
      gfx.segment("detail|" .. top .. "|" .. p.serial, draw_detail, g, p, dx, top)
    end
  end

  -- Status line above the footer: the last action's result.
  local status = status_msg
  if status == "" and (opening or loading) then status = "Checking the catalog…" end
  if status ~= "" then
    gfx.segment("status|" .. status, draw_status, g, status, bottom + 1)
  end
  local keys = legend(tab, items[selected_i])
  gfx.segment("footer|" .. keys, retro.footer, g, keys)
  if onboarding ~= nil then onboarding_box(g, t) end
end
