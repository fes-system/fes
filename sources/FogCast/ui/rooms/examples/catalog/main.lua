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

local tab_i = 1
local filter_i = 1
local focus = "list" -- "tabs", "filters", "list"
local selected_i = 1
local scroll_i = 1

local snap = { sources = {}, cores = {}, rooms = {}, themes = {}, jobs = {} }
local loading = true
local load_err = nil
local status_msg = ""
local last_poll = 0
local prev_job_phase = {}
local initialized_jobs = false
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

local function current_items()
  local tab = TABS[tab_i].id
  if tab == "cores" then
    local f = CORE_FILTERS[filter_i].id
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

local function publish_destination()
  local items = current_items()
  local item = items[selected_i]
  local tab = TABS[tab_i].id
  if not item then
    destination.set{ kind = "unresolved", label = "Get More", status = status_msg ~= "" and status_msg or "Browse cores, rooms, and themes." }
    return
  end
  local label = item.label or item.title or item.target_id or "Get More"
  local detail = status_msg
  if detail == "" then
    if tab == "cores" then
      detail = item.installed and "Installed" or (item.status_reason ~= "" and item.status_reason or (item.origin or ""))
    elseif tab == "themes" then
      detail = item.active and "Active theme" or (item.installed and "Installed · Select to apply" or "Select to install")
    elseif tab == "rooms" then
      detail = item.installed and "Installed" or "Select to install"
    else
      detail = item.phase or ""
    end
  end
  destination.set{ kind = "unresolved", label = label, status = detail }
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
      local candidates = {}
      for _, f in ipairs(folders) do
        if not f.already_added and (f.game_count or 0) > 0 then
          candidates[#candidates + 1] = f
        end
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
    local next_phases = {}
    for _, j in ipairs(snap.jobs or {}) do
      next_phases[j.id] = j.phase
      if initialized_jobs and j.kind == "core" and j.phase == "ready" and is_active_phase(prev_job_phase[j.id]) then
        enqueue_ready_core(j)
      end
    end
    prev_job_phase = next_phases
    initialized_jobs = true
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

local function origin_badge(origin)
  if origin == "fes-native" then return "FES" end
  if origin == "mister-rbf" then return "MiSTer RBF" end
  if origin == "mister-port" then return "MiSTer port" end
  if origin == "community" then return "Community" end
  return origin or ""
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
        status_msg = "Queued " .. (job.label or item.core_id)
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
        status_msg = "Queued " .. (job.label or item.id)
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
        status_msg = "Queued " .. (job.label or item.id)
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
  if cmd == "page_left" or cmd == "l1" then
    tab_i = ((tab_i - 2) % #TABS) + 1
    selected_i = 1
    scroll_i = 1
    if focus == "filters" and TABS[tab_i].id ~= "cores" then focus = "list" end
    publish_destination()
    return true
  end
  if cmd == "page_right" or cmd == "r1" then
    tab_i = (tab_i % #TABS) + 1
    selected_i = 1
    scroll_i = 1
    if focus == "filters" and TABS[tab_i].id ~= "cores" then focus = "list" end
    publish_destination()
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

function draw()
  local w, h = room.width, room.height
  gfx.clear(C.bg)

  -- Top bar
  gfx.rect(0, 0, w, 64, C.surface)
  gfx.rect(0, 63, w, 1, C.divider)
  gfx.text("Get More", 32, 18, { size = 24, bold = true, color = C.text })

  local tx = 180
  for i, tab in ipairs(TABS) do
    local selected = (i == tab_i)
    local bw = 112
    local bg = selected and C.accent or C.raised
    local fg = selected and C.on_accent or C.text
    if focus == "tabs" and selected then
      gfx.rect(tx - 2, 14, bw + 4, 36, C.text)
    end
    gfx.rect(tx, 16, bw, 32, bg)
    gfx.text(tab.label, tx + 14, 23, { size = 15, bold = selected, color = fg })
    tx = tx + bw + 10
  end

  local content_y = 80
  if TABS[tab_i].id == "cores" then
    local fx = 32
    for i, f in ipairs(CORE_FILTERS) do
      local selected = (i == filter_i)
      local bw = (#f.label * 9) + 26
      if focus == "filters" and selected then
        gfx.rect(fx - 2, 76, bw + 4, 32, C.text)
      end
      gfx.rect(fx, 78, bw, 28, selected and C.accent or C.raised)
      gfx.text(f.label, fx + 13, 84, { size = 14, bold = selected, color = selected and C.on_accent or C.text })
      fx = fx + bw + 8
    end
    content_y = 120
  end

  local list_w = math.floor(w * 0.50)
  local list_h = h - content_y - 24
  local det_x = 32 + list_w + 20
  local det_w = w - det_x - 32

  gfx.rect(32, content_y, list_w, list_h, C.surface)
  gfx.rect(det_x, content_y, det_w, list_h, C.surface)

  local items = clamp_selection()
  if loading and #items == 0 then
    gfx.text("Loading catalog...", 52, content_y + 24, { size = 16, color = C.secondary })
    return
  end
  if load_err ~= nil and #items == 0 then
    gfx.text("Catalog unavailable", 52, content_y + 24, { size = 18, bold = true, color = C.text })
    gfx.text(tostring(load_err), 52, content_y + 54, { size = 14, color = C.secondary })
    return
  end
  if #items == 0 then
    gfx.text("Nothing listed here yet.", 52, content_y + 24, { size = 16, color = C.secondary })
    return
  end

  local row_h = 52
  local visible = math.max(1, math.floor((list_h - 16) / row_h))
  if selected_i >= scroll_i + visible then
    scroll_i = selected_i - visible + 1
  end

  local tab = TABS[tab_i].id
  for idx = scroll_i, math.min(#items, scroll_i + visible - 1) do
    local item = items[idx]
    local ry = content_y + 8 + ((idx - scroll_i) * row_h)
    local active = (focus == "list" and idx == selected_i)
    local row_bg = active and C.accent or C.raised
    local row_fg = active and C.on_accent or C.text
    local sub_fg = active and C.on_accent or C.secondary

    gfx.rect(40, ry, list_w - 16, row_h - 6, row_bg)
    local title = item.label or item.title or item.target_id or item.id
    local right_tag = ""
    local sub = ""
    if tab == "cores" then
      right_tag = status_badge(item)
      sub = origin_badge(item.origin) .. "  ·  v" .. (item.version or "")
    elseif tab == "rooms" or tab == "themes" then
      right_tag = item.active and "Active" or (item.installed and "Installed" or fmt_size(item.size))
      sub = "by " .. (item.author or "") .. "  ·  v" .. (item.version or "")
    else
      right_tag = item.phase or ""
      sub = (item.kind or "") .. "  ·  " .. fmt_size(item.downloaded) .. " / " .. fmt_size(item.total)
    end
    gfx.text(title, 54, ry + 8, { size = 16, bold = true, color = row_fg })
    gfx.text(sub, 54, ry + 28, { size = 13, color = sub_fg })
    gfx.text(right_tag, 40 + list_w - 130, ry + 15, { size = 13, bold = true, color = row_fg })
  end

  -- Detail panel
  local sel = items[selected_i]
  if sel then
    local dy = content_y + 20
    local dx = det_x + 20
    local title = sel.label or sel.title or sel.target_id or sel.id
    gfx.text(title, dx, dy, { size = 22, bold = true, color = C.text })
    dy = dy + 34
    if tab == "cores" then
      gfx.text(origin_badge(sel.origin) .. "  ·  " .. (sel.standing or "") .. "  ·  " .. fmt_size(sel.size), dx, dy, { size = 14, color = C.secondary })
      dy = dy + 28
      if sel.description and sel.description ~= "" then
        gfx.text(sel.description, dx, dy, { size = 14, color = C.text })
        dy = dy + 28
      end
      if sel.system_menu_label and sel.system_menu_label ~= "" then
        gfx.text("Includes system UI: " .. sel.system_menu_label, dx, dy, { size = 14, color = C.secondary })
        dy = dy + 24
      end
      if sel.status_reason and sel.status_reason ~= "" then
        gfx.text(sel.status_reason, dx, dy, { size = 14, bold = true, color = C.accent })
        dy = dy + 26
      end
      local primary_hint = sel.installed and "A Reinstall / Update" or "A Install"
      if sel.status ~= "ready" then primary_hint = "Unavailable on current runtime" end
      local sec_hint = (sel.installed and snap.can_remove_core) and "  ·  X Remove" or ""
      gfx.text(primary_hint .. sec_hint .. "  ·  B Back", dx, content_y + list_h - 36, { size = 14, bold = true, color = C.accent })
    elseif tab == "themes" then
      gfx.text("by " .. (sel.author or "") .. "  ·  " .. fmt_size(sel.size), dx, dy, { size = 14, color = C.secondary })
      dy = dy + 28
      gfx.text(sel.description or "", dx, dy, { size = 14, color = C.text })
      local act = sel.active and "Currently active" or (sel.installed and "A Apply theme" or "A Install theme")
      gfx.text(act .. "  ·  B Back", dx, content_y + list_h - 36, { size = 14, bold = true, color = C.accent })
    elseif tab == "rooms" then
      gfx.text("by " .. (sel.author or "") .. "  ·  " .. fmt_size(sel.size), dx, dy, { size = 14, color = C.secondary })
      dy = dy + 28
      gfx.text(sel.description or "", dx, dy, { size = 14, color = C.text })
      local act = sel.installed and "A Reinstall room" or "A Install room"
      gfx.text(act .. "  ·  B Back", dx, content_y + list_h - 36, { size = 14, bold = true, color = C.accent })
    else
      gfx.text("Status: " .. (sel.phase or ""), dx, dy, { size = 15, bold = true, color = C.text })
      dy = dy + 26
      if sel.error and sel.error ~= "" then
        gfx.text("Error: " .. sel.error, dx, dy, { size = 14, color = C.secondary })
      end
      gfx.text("A / X Cancel active job  ·  B Back", dx, content_y + list_h - 36, { size = 14, bold = true, color = C.accent })
    end
  end

  if onboarding ~= nil then
    local f = onboarding.folders[onboarding.index]
    if f then
      local mw = math.min(720, w - 80)
      local mh = 220
      local mx = math.floor((w - mw) / 2)
      local my = math.floor((h - mh) / 2)
      gfx.rect(mx - 2, my - 2, mw + 4, mh + 4, C.divider)
      gfx.rect(mx, my, mw, mh, C.surface)
      gfx.rect(mx, my, mw, 6, C.accent)

      local tx = mx + 24
      gfx.text("Games found for " .. (onboarding.label or onboarding.core_id), tx, my + 24, { size = 20, bold = true, color = C.text })
      local count_text = string.format("Found %d games in %s", f.game_count or 0, f.label or f.path)
      gfx.text(count_text, tx, my + 62, { size = 16, bold = true, color = C.accent })
      gfx.text(f.path or "", tx, my + 90, { size = 13, color = C.secondary })
      if #onboarding.folders > 1 then
        gfx.text(string.format("Folder %d of %d  ·  Left/Right switch", onboarding.index, #onboarding.folders), tx, my + 116, { size = 13, color = C.secondary })
      end
      if onboarding.err and onboarding.err ~= "" then
        gfx.text("Error: " .. onboarding.err, tx, my + 142, { size = 13, bold = true, color = C.text })
      end
      local action_hint = onboarding.busy and "Adding folder and scanning..." or "A Scan now  ·  B Dismiss"
      gfx.text(action_hint, tx, my + mh - 36, { size = 14, bold = true, color = C.accent })
    end
  end
end
