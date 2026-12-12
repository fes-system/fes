-- First-run setup, step 3 (#1346): choose or confirm a games folder for each
-- computer family, then scan what is there. FES only reads chosen folders; it
-- never moves, renames or creates files. Selecting "Choose folders" or a family
-- row opens Tenfoot Settings › Games folders over this room and resumes here.

local F = require "families"
local S = require "setup"
local C = F.colors

local SUGGESTED_BG = "#EFD48D"

local FAMILY_SPECS = {
  { id = "zx81", family_id = "zx81", label = "Sinclair ZX81" },
  { id = "spectrum", family_id = "spectrum", label = "ZX Spectrum" },
  { id = "atari-st", family_id = "fes.atari-st", label = "Atari ST" },
  { id = "c64", family_id = "fes.c64", label = "Commodore 64" },
  { id = "pcxt", family_id = "fes.pcxt-dos", label = "PC / XT" },
}

local ART_BY_FAMILY_ID = {}
for _, fam in ipairs(F.list) do
  ART_BY_FAMILY_ID[fam.id] = fam
end
local KNOWN_FAMILY = {}
for _, spec in ipairs(FAMILY_SPECS) do
  KNOWN_FAMILY[spec.id] = true
  spec.fam = ART_BY_FAMILY_ID[spec.family_id] or { id = spec.family_id, label = spec.label, art = { mark = spec.id, ground = C.accent } }
end

local phase = "configure" -- "configure" | "scanning" | "results"
local section = "buttons" -- "rows" | "buttons"
local row_focus = 1
local btn_focus = 1
local user_moved = false
local generation = 0
local poll_elapsed = 0
local polling = false
local busy = false
local err_note = ""

local libraries = {}
local configured_by_sys = {}
local suggestions_by_sys = {}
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
  for _, spec in ipairs(FAMILY_SPECS) do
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
    if KNOWN_FAMILY[lib.system] then
      has_sys[lib.system] = true
    end
  end
  for _, spec in ipairs(FAMILY_SPECS) do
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
      { label = "Scanning…", filled = true, op = "noop" },
      { label = "Skip for now", action = "setup_continue" },
    }
  end
  if phase == "results" then
    return {
      { prompt = "A", label = "Continue", filled = true, action = "setup_continue" },
      { label = "Change a folder", action = "games_folders" },
      { label = "Scan again", op = "rescan" },
    }
  end
  local n = active_folders_count()
  if n > 0 then
    return {
      { prompt = "A", label = "Scan " .. plural(n, "folder"), filled = true, op = "scan" },
      { label = "Choose folders", action = "games_folders" },
      { label = "Skip for now", action = "setup_continue" },
      { prompt = "B", label = "Back", action = "setup_back" },
    }
  end
  return {
    { prompt = "A", label = "Continue", filled = true, action = "setup_continue" },
    { label = "Choose folders", action = "games_folders" },
    { prompt = "B", label = "Back", action = "setup_back" },
  }
end

local function publish()
  if phase == "configure" and section == "rows" then
    row_focus = math.max(1, math.min(row_focus, #FAMILY_SPECS))
    local spec = FAMILY_SPECS[row_focus]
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
      -- Older or paired hosts may not serve folders_state; keep Continue focused.
      err_note = err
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
        if row_focus < #FAMILY_SPECS then
          row_focus = row_focus + 1
        else
          section = "buttons"
          btn_focus = 1
        end
        publish()
        return true
      elseif cmd == "sort" then
        local sys = FAMILY_SPECS[row_focus].id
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
    if cmd == "up" then
      user_moved = true
      section = "rows"
      row_focus = #FAMILY_SPECS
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
  if cmd == "left" or cmd == "up" then
    btn_focus = math.max(1, btn_focus - 1)
    publish()
    return true
  elseif cmd == "right" or cmd == "down" then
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
  if rn and FAMILY_SPECS[rn] and phase == "configure" then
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

local function draw_chip(text, x, cy, size, bg, fg)
  local tw, th = gfx.measure(text, size, true)
  local pad = math.floor(size * 0.5)
  local w = tw + pad * 2
  local h = th + math.floor(size * 0.45)
  local y = cy - math.floor(h / 2)
  gfx.rect(x - w, y, w, h, bg)
  gfx.text(text, x - w + pad, y + (h - th) / 2, { size = size, bold = true, color = F.ink(fg, bg, fg == C.secondary) })
  return w
end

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

local painted = nil

function draw()
  local list = buttons()
  local painted_focus = (section == "rows" and ("r:" .. row_focus) or ("b:" .. btn_focus))
  if room.presented and painted and painted.focus == painted_focus and painted.phase == phase
    and painted.gen == generation and painted.w == room.width and painted.h == room.height and gfx.reuse() then
    return
  end

  local lay = S.layout()
  local m = lay.margin
  S.header(lay, room.title)
  local compact = room.height < 600
  local big = compact and 26 or (room.height >= 648 and 36 or 30)
  local sub_size = compact and 14 or 17
  local w = room.width - m * 2
  local y = lay.top

  local headline = "Where are your games?"
  if phase == "scanning" then
    headline = "Scanning your folders"
  elseif phase == "results" then
    headline = "Scan results"
  end
  gfx.text(headline, m, y, { size = big, bold = true, color = F.ink(C.text, C.background) })
  y = y + math.floor(big * 1.32)

  local sub = "Choose a folder for each computer, on a USB drive, the SD card or a network share. FES only reads these folders; it never moves, renames or creates files."
  if err_note ~= "" then sub = err_note end
  y = S.text(sub, m, y, w, sub_size, F.ink(err_note ~= "" and C.accent or C.secondary, C.background, err_note == ""))
  y = y + (compact and 8 or 12)

  local buttons_y = lay.bottom - 20 - 48
  local gap = compact and 6 or 8
  local shown = #FAMILY_SPECS
  local row_h = math.min(78, math.floor((buttons_y - 14 - y - gap * (shown - 1)) / shown))
  if row_h < 38 then
    gap = 4
    row_h = math.floor((buttons_y - 14 - y - gap * (shown - 1)) / shown)
  end
  local name_size = row_h < 52 and 16 or 20
  local detail_size = row_h < 52 and 13 or 16
  local chip_size = row_h < 52 and 13 or 15

  for i, spec in ipairs(FAMILY_SPECS) do
    local ry = y + (i - 1) * (row_h + gap)
    gfx.rect(m, ry, w, row_h, C.surface)
    F.outline(m, ry, w, row_h, 1, C.divider)
    if phase == "configure" and section == "rows" and row_focus == i then
      F.outline(m - 2, ry - 2, w + 4, row_h + 4, 3, C.accent)
    end
    gfx.hit("row:" .. i, m, ry, w, row_h)

    local detail, chip_label, chip_bg, chip_fg = row_info(spec)
    local single_line = row_h < 42
    local pad = single_line and 4 or (row_h < 52 and 5 or 8)
    local chip_w = draw_chip(chip_label, m + w - pad - 4, ry + math.floor(row_h / 2), chip_size, chip_bg, chip_fg)
    local row_text = F.ink(C.text, C.surface)
    local row_sec = F.ink(C.secondary, C.surface, true)
    if single_line then
      local tx = m + 12
      local label_w = math.floor(w * 0.27)
      local text_y = ry + math.floor((row_h - name_size) / 2)
      gfx.text(spec.label, tx, text_y, { size = name_size, bold = true, color = row_text, max_w = label_w })
      local dx = tx + label_w + 12
      local davail = math.max(60, m + w - pad - chip_w - 16 - dx)
      gfx.text(detail, dx, text_y + math.floor((name_size - detail_size) / 2), { size = detail_size, color = row_sec, max_w = davail })
    else
      local mw = math.floor((row_h - pad * 2) * 1.35)
      F.mark(spec.fam, m + pad, ry + pad, mw, row_h - pad * 2)
      local tx = m + pad + mw + 16
      local avail = math.max(80, m + w - pad - chip_w - 20 - tx)
      local text_y = ry + (row_h < 52 and 4 or math.floor(row_h * 0.16))
      gfx.text(spec.label, tx, text_y, { size = name_size, bold = true, color = row_text, max_w = avail })
      gfx.text(detail, tx, text_y + name_size + (row_h < 52 and 2 or 6), { size = detail_size, color = row_sec, max_w = avail })
    end
  end

  local btn_focus_arg = (section == "buttons") and btn_focus or 0
  S.buttons(m, buttons_y, list, btn_focus_arg)

  local hint = "D-pad move  ·  A choose  ·  B back"
  if phase == "configure" and section == "rows" then
    local spec = FAMILY_SPECS[row_focus]
    if spec and configured_by_sys[spec.id] then
      hint = "D-pad move  ·  A change folder  ·  B back"
    else
      hint = "D-pad move  ·  A choose folder  ·  X skip family  ·  B back"
    end
  elseif phase == "scanning" then
    hint = "Scanning configured folders…"
  elseif phase == "results" then
    hint = "A continue  ·  D-pad move  ·  B back"
  end
  S.footer(lay, hint)

  painted = { focus = painted_focus, phase = phase, gen = generation, w = room.width, h = room.height }
  gfx.paint({ { "c", C.background } })
end
