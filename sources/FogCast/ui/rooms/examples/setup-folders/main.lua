-- First-run setup, guided path (under the Start tab, #1346): choose or
-- confirm a games folder for each computer family, then scan what is there.
-- FES only reads chosen folders; it never moves, renames or creates files.
-- Selecting "Choose folders" or a family row opens Tenfoot Settings › Games
-- folders over this room and resumes here.

local F = require "families"
local S = require "setup"
local retro = require "retro"
local C = F.colors

local SUGGESTED_BG = "#EFD48D"

-- One row per library system that an installed machine plays (a
-- catalog presentation's system), in maker then name order, so the step
-- grows with the kit. A kit with no presentations lists the systems the
-- host already has folders or suggestions for. specs is rebuilt on load,
-- on resume and when the host's state arrives; KNOWN marks its systems.
local systems = require "systems"
local SPECS = {}
local configured_by_sys = {}
local suggestions_by_sys = {}
local KNOWN = {}

local function family_art(family_id, label, sys)
  for _, fam in ipairs(F.list) do
    if fam.id == family_id then return fam end
  end
  return { id = family_id, label = label, variants = {}, art = { mark = string.upper(sys), ground = F.ground(nil, sys) } }
end

local function build_specs(extra_systems)
  extra_systems = extra_systems or {}
  systems.refresh()
  local by_sys, list = {}, {}
  for _, row in ipairs(systems.rows) do
    local sys = row.system or ""
    -- Machines that take no media (Pong, the RAM test) need no folder.
    local media = row.media or ""
    if sys ~= "" and row.core_class ~= "utility" and media ~= "" and not string.find(media, "^No media") then
      local fam_id = row.family_id or row.id
      local label = row.family_label or row.label or sys
      local spec = by_sys[sys]
      if not spec then
        spec = { id = sys, family_id = fam_id, labels = {}, seen = {}, maker = row.maker or "" }
        by_sys[sys] = spec
        list[#list + 1] = spec
      end
      if not spec.seen[label] then
        spec.seen[label] = true
        spec.labels[#spec.labels + 1] = label
      end
    end
  end
  if #list == 0 then
    for _, sys in ipairs(extra_systems or {}) do
      if not by_sys[sys] then
        local spec = { id = sys, family_id = sys, labels = { string.upper(sys) }, maker = "" }
        by_sys[sys] = spec
        list[#list + 1] = spec
      end
    end
  end
  for _, spec in ipairs(list) do
    spec.label = table.concat(spec.labels, ", ")
    -- Systems with a folder set or suggested come first: they are what
    -- Scan works on. The rest follow by maker and name.
    local found = configured_by_sys[spec.id] or suggestions_by_sys[spec.id]
    spec.key = (found and "0" or "1") .. (spec.maker ~= "" and spec.maker or "\255") .. "\0" .. spec.label
    spec.fam = family_art(spec.family_id, spec.label, spec.id)
  end
  table.sort(list, function(a, b) return a.key < b.key end)
  SPECS, KNOWN = list, {}
  for _, spec in ipairs(SPECS) do KNOWN[spec.id] = true end
end
build_specs()

local phase = "configure" -- "configure" | "scanning" | "results"
local section = "buttons" -- "rows" | "buttons"
local row_focus = 1
-- While scanning and on the results, Up and Down scroll the list (there is
-- no row focus then). list_top is the first row shown; fits is how many rows
-- the last draw had room for.
local list_top, fits = 1, 1
local btn_focus = 1
local user_moved = false
local generation = 0
local poll_elapsed = 0
local polling = false
local busy = false
local err_note = ""

local libraries = {}
local skipped = {}
local scan = { running = false, roots = {}, by_system = {} }
local awaiting_resume_scan = false
local resume_scan_stamp = nil
local refresh_seq = 0

local function scan_stamp(sc)
  if not sc then return nil end
  local gen = sc.generation or 0
  if gen <= 0 then return nil end
  return tostring(gen) .. "|" .. (sc.started_at or "") .. "|" .. (sc.completed_at or "")
end

local function plural(n, singular, plural_word)
  if n == 1 then return "1 " .. singular end
  return n .. " " .. (plural_word or (singular .. "s"))
end

local function unrecognised_phrase(n)
  if n == 1 then return "1 file not recognised" end
  return n .. " files not recognised"
end

local function active_folders_count()
  local count = 0
  for _, spec in ipairs(SPECS) do
    if configured_by_sys[spec.id] or (not skipped[spec.id] and suggestions_by_sys[spec.id]) then
      count = count + 1
    end
  end
  return count
end

local function build_roots_to_save()
  local out = {}
  local has_sys = {}
  for _, lib in ipairs(libraries) do
    out[#out + 1] = { id = lib.id, system = lib.system, root = lib.root }
    if KNOWN[lib.system] then
      has_sys[lib.system] = true
    end
  end
  for _, spec in ipairs(SPECS) do
    if not skipped[spec.id] and not has_sys[spec.id] then
      local sug = suggestions_by_sys[spec.id]
      if sug and sug.path ~= "" then
        out[#out + 1] = { system = spec.id, root = sug.path }
      end
    end
  end
  return out
end

local start_scan_flow

local function buttons()
  if phase == "scanning" then
    return {
      { label = "Scanning…", op = "noop" },
      { label = "Skip for now", action = "setup_continue" },
    }
  end
  if phase == "results" then
    return {
      { label = "Continue", action = "setup_continue" },
      { label = "Change a folder", action = "games_folders" },
      { label = "Scan again", op = "rescan" },
    }
  end
  local n = active_folders_count()
  if n > 0 then
    return {
      { label = "Scan " .. plural(n, "folder"), op = "scan" },
      { label = "Choose folders", action = "games_folders" },
      { label = "Skip for now", action = "setup_continue" },
      { label = "Back", action = "setup_back" },
    }
  end
  return {
    { label = "Continue", action = "setup_continue" },
    { label = "Choose folders", action = "games_folders" },
    { label = "Back", action = "setup_back" },
  }
end

local function publish()
  if section == "rows" and #SPECS == 0 then section = "buttons" end
  if phase == "configure" and section == "rows" then
    row_focus = math.max(1, math.min(row_focus, #SPECS))
    local spec = SPECS[row_focus]
    destination.set{ kind = "action", action = "games_folders", system = spec.id, label = "Choose folder", status = spec.label }
    return
  end
  local list = buttons()
  btn_focus = math.max(1, math.min(btn_focus, #list))
  local b = list[btn_focus]
  if b.action then
    destination.set{ kind = "action", action = b.action, label = b.label, status = b.label }
  else
    destination.clear()
  end
end

local function apply_state(state)
  libraries = state.libraries or {}
  local host_systems, seen = {}, {}
  for _, lib in ipairs(libraries) do
    if lib.system and lib.system ~= "" and not seen[lib.system] then seen[lib.system] = true; host_systems[#host_systems + 1] = lib.system end
  end
  for _, sug in ipairs(state.suggestions or {}) do
    if sug.system and sug.system ~= "" and not seen[sug.system] then seen[sug.system] = true; host_systems[#host_systems + 1] = sug.system end
  end
  configured_by_sys = {}
  for _, lib in ipairs(libraries) do
    if lib.system and lib.system ~= "" then
      if not configured_by_sys[lib.system] then
        configured_by_sys[lib.system] = lib.root
      end
      skipped[lib.system] = nil
    end
  end
  suggestions_by_sys = {}
  for _, sug in ipairs(state.suggestions or {}) do
    if sug.system and sug.system ~= "" and not suggestions_by_sys[sug.system] then
      suggestions_by_sys[sug.system] = sug
    end
  end
  build_specs(host_systems)
  scan = state.scan or { running = false, roots = {}, by_system = {} }
  local was_resuming = awaiting_resume_scan
  local prev_stamp = resume_scan_stamp
  awaiting_resume_scan = false
  resume_scan_stamp = nil
  local cur_stamp = scan_stamp(scan)
  if scan.running then
    phase = "scanning"
    section = "buttons"
    btn_focus = 1
  elseif was_resuming and cur_stamp ~= nil and cur_stamp ~= prev_stamp then
    phase = "results"
    if scan.error and scan.error ~= "" then err_note = scan.error end
    section = "buttons"
    btn_focus = 1
  end
  if not user_moved then
    section = "buttons"
    btn_focus = 1
  end
  generation = generation + 1
  publish()
end

local function refresh_state()
  refresh_seq = refresh_seq + 1
  local seq = refresh_seq
  library.folders_state(function(state, err)
    if seq ~= refresh_seq then return end
    if err then
      -- Older or paired hosts may not serve folders_state; keep Continue
      -- focused and say so in words rather than the transport error.
      err_note = "Can't read the games folders on this FES right now. Continue, and add them later in Settings."
      generation = generation + 1
      publish()
      return
    end
    err_note = ""
    apply_state(state)
  end)
end

local function roots_differ(current, next_roots)
  if #current ~= #next_roots then return true end
  for i = 1, #current do
    if current[i].system ~= next_roots[i].system or current[i].root ~= next_roots[i].root then
      return true
    end
  end
  return false
end

start_scan_flow = function(save_first)
  if busy then return end
  busy = true
  refresh_seq = refresh_seq + 1
  err_note = ""
  local function finish_scan_status(sc)
    scan = sc or { running = true, roots = {}, by_system = {} }
    if scan.running then
      phase = "scanning"
      poll_elapsed = 0
    else
      phase = "results"
      if scan.error and scan.error ~= "" then err_note = scan.error end
    end
    section = "buttons"
    btn_focus = 1
    generation = generation + 1
    publish()
  end
  local function kick_scan()
    library.start_scan(function(sc, scan_err)
      busy = false
      if scan_err then
        err_note = scan_err
        if phase == "scanning" then
          phase = "results"
          section = "buttons"
          btn_focus = 1
        end
        generation = generation + 1
        publish()
        return
      end
      finish_scan_status(sc)
    end)
  end
  if not save_first then
    kick_scan()
    return
  end
  local to_save = build_roots_to_save()
  if #to_save == 0 then
    busy = false
    phase = "results"
    section = "buttons"
    btn_focus = 1
    generation = generation + 1
    publish()
    return
  end
  if not roots_differ(libraries, to_save) then
    kick_scan()
    return
  end
  local prev_stamp = scan_stamp(scan)
  scan = { running = true, roots = {}, by_system = {} }
  phase = "scanning"
  poll_elapsed = 0
  section = "buttons"
  btn_focus = 1
  generation = generation + 1
  publish()
  library.save_folders(to_save, function(saved, save_err)
    if save_err then
      busy = false
      phase = "configure"
      section = "buttons"
      btn_focus = 1
      err_note = save_err
      generation = generation + 1
      publish()
      refresh_seq = refresh_seq + 1
      local seq = refresh_seq
      library.folders_state(function(state, state_err)
        if seq ~= refresh_seq then return end
        if not state_err and state then
          apply_state(state)
          err_note = save_err
          generation = generation + 1
          publish()
        end
      end)
      return
    end
    if saved and saved.libraries then
      libraries = saved.libraries
      configured_by_sys = {}
      for _, lib in ipairs(libraries) do
        if lib.system and lib.system ~= "" then
          if not configured_by_sys[lib.system] then
            configured_by_sys[lib.system] = lib.root
          end
          skipped[lib.system] = nil
        end
      end
    end
    -- PatchLibrarySettings already scans synchronously when roots change;
    -- reuse its completed scan generation instead of traversing a second time.
    library.scan_status(function(sc, status_err)
      local sc_stamp = scan_stamp(sc)
      if not status_err and sc and (sc.running or (sc_stamp ~= nil and sc_stamp ~= prev_stamp)) then
        busy = false
        finish_scan_status(sc)
        return
      end
      kick_scan()
    end)
  end)
end

local function activate_local_button(b)
  if not b or not b.op then return false end
  if b.op == "scan" then
    start_scan_flow(true)
    return true
  end
  if b.op == "rescan" then
    start_scan_flow(false)
    return true
  end
  return false
end

function load()
  publish()
  refresh_state()
end

function on_resume()
  awaiting_resume_scan = true
  resume_scan_stamp = scan_stamp(scan)
  refresh_state()
end

function update(dt)
  if phase ~= "scanning" or polling then return end
  poll_elapsed = poll_elapsed + (dt or 0)
  if poll_elapsed < 0.25 then return end
  poll_elapsed = 0
  polling = true
  library.scan_status(function(sc, err)
    polling = false
    if phase ~= "scanning" then
      return
    end
    if err then
      if busy then
        return
      end
      err_note = err
      phase = "results"
      section = "buttons"
      btn_focus = 1
      generation = generation + 1
      publish()
      return
    end
    if busy then
      if sc and sc.running then
        scan = sc
        generation = generation + 1
        publish()
      end
      return
    end
    scan = sc or { running = false, roots = {}, by_system = {} }
    if not scan.running then
      phase = "results"
      if scan.error and scan.error ~= "" then err_note = scan.error end
      section = "buttons"
      btn_focus = 1
    end
    generation = generation + 1
    publish()
  end)
end

function on_input(cmd)
  if phase == "configure" then
    if section == "rows" then
      if cmd == "up" then
        user_moved = true
        row_focus = math.max(1, row_focus - 1)
        publish()
        return true
      elseif cmd == "down" then
        user_moved = true
        if row_focus < #SPECS then
          row_focus = row_focus + 1
        else
          section = "buttons"
          btn_focus = 1
        end
        publish()
        return true
      elseif cmd == "sort" then
        local sys = SPECS[row_focus].id
        if configured_by_sys[sys] then
          return false
        end
        skipped[sys] = not skipped[sys]
        generation = generation + 1
        publish()
        return true
      end
      return false
    end
    local list = buttons()
    if cmd == "up" and #SPECS > 0 then
      user_moved = true
      section = "rows"
      row_focus = #SPECS
      publish()
      return true
    elseif cmd == "left" then
      user_moved = true
      btn_focus = math.max(1, btn_focus - 1)
      publish()
      return true
    elseif cmd == "right" then
      user_moved = true
      btn_focus = math.min(#list, btn_focus + 1)
      publish()
      return true
    elseif cmd == "select" then
      return activate_local_button(list[btn_focus])
    end
    return false
  end

  local list = buttons()
  if cmd == "up" or cmd == "down" then
    local top = math.max(1, #SPECS - fits + 1)
    list_top = math.max(1, math.min(top, list_top + (cmd == "up" and -1 or 1)))
    return true
  elseif cmd == "left" then
    btn_focus = math.max(1, btn_focus - 1)
    publish()
    return true
  elseif cmd == "right" then
    btn_focus = math.min(#list, btn_focus + 1)
    publish()
    return true
  elseif cmd == "select" then
    return activate_local_button(list[btn_focus])
  end
  return false
end

local function focus_hit(id, run_local)
  local rn = tonumber(string.match(id or "", "^row:(%d+)$"))
  if rn and SPECS[rn] and phase == "configure" then
    user_moved = true
    section = "rows"
    row_focus = rn
    publish()
    return
  end
  local bn = tonumber(string.match(id or "", "^button:(%d+)$"))
  local list = buttons()
  if bn and list[bn] then
    user_moved = true
    section = "buttons"
    btn_focus = bn
    publish()
    if run_local then activate_local_button(list[bn]) end
  end
end

function on_hover(id) focus_hit(id, false) end
function on_activate(id) focus_hit(id, true) end

local function row_info(spec)
  local sys = spec.id
  local conf = configured_by_sys[sys]
  local sug = suggestions_by_sys[sys]
  local is_skipped = skipped[sys]
  local sc = scan.by_system and scan.by_system[sys]

  if phase == "scanning" then
    if is_skipped or (not conf and not sug) then
      return "Skipped", "Skipped", C.raised, C.secondary
    end
    local state = sc and sc.state or "waiting"
    if state == "done" then
      local detail = plural(sc.games or 0, "game")
      if (sc.unrecognised or 0) > 0 then
        detail = detail .. "  ·  " .. unrecognised_phrase(sc.unrecognised)
      end
      return detail, "Done", C.accent, C.on_accent
    elseif state == "scanning" then
      local checked = sc and sc.checked or 0
      return plural(checked, "file") .. " checked", "Scanning", SUGGESTED_BG, C.text
    elseif (sc and sc.offline) or state == "offline" then
      local msg = (sc and sc.reason ~= "" and sc.reason) or "Folder unavailable"
      return msg, "Offline", C.raised, C.text
    elseif state == "error" or (sc and sc.reason ~= "") then
      return (sc and sc.reason ~= "" and sc.reason) or "Scan error", "Error", C.raised, C.text
    end
    return "Waiting", "Waiting", C.raised, C.secondary
  end

  if phase == "results" then
    if is_skipped or (not conf and not sc) then
      return "No folder chosen", "Skipped", C.raised, C.secondary
    end
    if sc and (sc.offline or sc.state == "offline") then
      local msg = (sc.reason ~= "" and sc.reason) or "Folder unavailable"
      local detail = conf and (conf .. "  ·  " .. msg) or msg
      return detail, "Offline", C.raised, C.text
    end
    if sc and (sc.state == "error" or sc.reason ~= "") then
      local msg = (sc.reason ~= "" and sc.reason) or "Scan error"
      local detail = conf and (conf .. "  ·  " .. msg) or msg
      return detail, "Error", C.raised, C.text
    end
    if not sc then
      if scan.error and scan.error ~= "" then
        local detail = conf and (conf .. "  ·  " .. scan.error) or scan.error
        return detail, "Error", C.raised, C.text
      end
      if conf then
        return "No games found in " .. conf, "No games yet", C.raised, C.secondary
      end
      return "No folder chosen", "Skipped", C.raised, C.secondary
    end
    local chip = (sc.games or 0) > 0 and plural(sc.games, "game") or "No games yet"
    local detail = conf or ""
    if (sc.games or 0) == 0 and conf then
      detail = "No games found in " .. conf
    end
    if (sc.unrecognised or 0) > 0 then
      local u = unrecognised_phrase(sc.unrecognised)
      detail = detail ~= "" and (detail .. "  ·  " .. u) or u
    end
    if detail == "" then
      detail = (scan.error and scan.error ~= "") and scan.error or "No games found"
    end
    return detail, chip, C.raised, C.text
  end

  -- configure phase
  if is_skipped then
    return "Skipped: add a folder any time in Settings", "Skipped", C.raised, C.secondary
  end
  if conf then
    return conf, "Set", C.accent, C.on_accent
  end
  if sug then
    local name = (sug.label ~= "" and sug.label) or (sug.rel_path ~= "" and sug.rel_path) or sug.path
    local detail = name
    if (sug.game_count or 0) > 0 then
      detail = detail .. "  ·  " .. plural(sug.game_count, "game")
    end
    return detail, "Suggested", SUGGESTED_BG, C.text
  end
  return "No likely folder found", "Unset", C.raised, C.secondary
end

-- The retro chip colours for row_info's state colours.
local function chip_fill(t, bg)
  if bg == C.accent then return t.secondary end
  if bg == SUGGESTED_BG then return t.highlight end
  return t.bevel_light
end

-- The line under the heading that names the kit's games page, or nil.
local function games_page_line()
  if phase ~= "configure" then return nil end
  local st = room.setup_status()
  if (st.games_page or "") == "" then return nil end
  local line = "Or add games from a computer: open " .. st.games_page
  if (st.games_page_pin or "") ~= "" then line = line .. "  ·  PIN " .. st.games_page_pin end
  return line
end

local function draw_screen(list, page_line)
  local g = S.grid()
  local t = room.theme

  local legend = "A Choose   B Back   D-pad Move"
  if phase == "configure" and section == "rows" then
    local spec = SPECS[row_focus]
    if spec and configured_by_sys[spec.id] then
      legend = "A Change folder   B Back   D-pad Move"
    else
      legend = "A Choose folder   X Skip system   B Back"
    end
  elseif phase == "scanning" then
    legend = #SPECS > fits and "Up/Down Scroll   Scanning configured folders…" or "Scanning configured folders…"
  elseif phase == "results" then
    legend = #SPECS > fits and "A Choose   B Back   Up/Down Scroll" or "A Choose   B Back   D-pad Move"
  end
  S.frame(g, room.title, legend)

  local x, y = g.left, g.top
  local w = g.right - g.left
  local headline = "WHERE ARE YOUR GAMES?"
  if phase == "scanning" then
    headline = "SCANNING YOUR FOLDERS"
  elseif phase == "results" then
    headline = "SCAN RESULTS"
  end
  y = S.title(g, headline, x, y, w)
  local sub = "Choose a folder for each computer, on a USB drive, the SD card or a network share. FES only reads these folders; it never moves, renames or creates files."
  if err_note ~= "" then sub = err_note end
  y = S.text(g, sub, x, y, w, { color = err_note ~= "" and t.highlight or t.secondary, dim = err_note == "", max_lines = 2 })
  -- The kit's own web page takes games from a computer's browser, so
  -- nobody has to type a folder address on a pad.
  if page_line then
    y = S.text(g, page_line, x, y, w, { color = t.highlight, max_lines = 1 })
  end
  y = y + 4

  local buttons_y = g.bottom - S.BUTTON_H
  local gap, row_h = 4, 30
  fits = math.max(1, math.floor((buttons_y - 12 - y + gap) / (row_h + gap)))
  local single = false
  if #SPECS == 0 then
    S.text(g, "No machine on this FES reads games from a folder yet.", x, y, w)
  end
  -- The list scrolls to keep the focused row in view.
  local first = 1
  if #SPECS > fits then
    if phase == "configure" then
      local anchor = section == "rows" and row_focus or 1
      first = math.max(1, math.min(anchor - math.floor(fits / 2), #SPECS - fits + 1))
    else
      first = math.max(1, math.min(list_top, #SPECS - fits + 1))
    end
    if first > 1 then retro.text(g, "▲", g.right - 8, y - 10, { face = "pixel", color = t.highlight, on = "background" }) end
    if first + fits - 1 < #SPECS then
      local more = #SPECS - (first + fits - 1)
      retro.text(g, more .. " more ▼", g.right, buttons_y + 4, { face = "pixel", color = t.highlight, on = "background", align = "right" })
    end
  end
  for i = first, math.min(#SPECS, first + fits - 1) do
    local spec = SPECS[i]
    local ry = y + (i - first) * (row_h + gap)
    local focused = phase == "configure" and section == "rows" and row_focus == i
    local under = "raised"
    if focused then
      retro.select_bar(g, x, ry, w, row_h)
      under = "highlight"
    else
      retro.bevel(g, x, ry, w, row_h)
    end
    retro.hit(g, "row:" .. i, x, ry, w, row_h)
    local detail, chip_label, chip_bg = row_info(spec)
    local cw = S.chip(g, chip_label, x + w - 6, ry + math.floor((row_h - 12) / 2), chip_fill(t, chip_bg))
    local mh = row_h - 6
    local mw = single and 0 or math.floor(mh * 1.4)
    if not single then S.mark(g, F, spec.fam, x + 3, ry + 3, mw, mh) end
    local tx = x + 3 + mw + 8
    local name_w = math.floor(w * 0.26)
    local dx = tx + name_w + 8
    local davail = math.max(40, x + w - 12 - cw - dx)
    local ty = ry + math.floor((row_h - 14) / 2)
    retro.text(g, retro.fit(g, spec.label, name_w), tx, ty, { color = t.on_accent, on = under })
    retro.text(g, retro.fit(g, detail, davail), dx, ty, { color = t.on_accent, on = under, dim = true })
    if focused then retro.focus(g, x, ry, w, row_h) end
  end

  S.buttons(g, x, buttons_y, list, (section == "buttons") and btn_focus or 0)
end

-- An unchanged screen keeps the frame already presented. The key holds
-- everything the page shows: a full draw of this page can overrun the
-- frame budget on a busy DE25, and a page that repaints every frame then
-- overruns every frame.
function draw()
  local list = buttons()
  local page_line = games_page_line()
  local parts = { phase, section, row_focus, btn_focus, list_top, fits, err_note, page_line or "", #SPECS }
  for _, b in ipairs(list) do parts[#parts + 1] = b.label end
  for _, spec in ipairs(SPECS) do
    local detail, chip_label, chip_bg = row_info(spec)
    parts[#parts + 1] = table.concat({ spec.label, detail or "", chip_label or "", chip_bg or "", tostring(F.icon(spec.fam) ~= nil) }, "\2")
  end
  if S.reuse(table.concat(parts, "\1")) then return end
  draw_screen(list, page_line)
  S.painted()
end
