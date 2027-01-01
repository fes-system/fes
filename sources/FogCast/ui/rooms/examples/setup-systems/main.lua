-- First-run setup, guided path (under the Start tab): pick your systems.
-- A new kit has no systems, so this lists the catalog's machines a family
-- at a time. Each row says what it needs: nothing, a free system file the
-- catalog brings with it (named, with its licence), or the owner's own ROM
-- files. Ticked rows install together with their starter games; the
-- catalog manager does the work, and its jobs carry on if the person moves
-- on before they finish. It comes after the games step: when the library
-- scan found games, the systems those games need come first and only they
-- are ticked.

local F = require "families"
local S = require "setup"
local retro = require "retro"

local phase = "loading" -- "loading" | "pick" | "installing" | "done" | "error"
local load_err = ""
local ROWS = {}
local section = "rows" -- "rows" | "buttons"
local row_focus, btn_focus = 1, 1
local fits = 1
local generation = 0
local poll_elapsed, polling = 0, false
-- The latest job snapshot by job id, while installing.
local jobs = {}
-- failed_note is why the first failed install failed, once every job has
-- ended; empty when everything installed.
local failed_note = ""
-- FOUND is the latest scan's game count by system; found_any once any
-- system has games. SEEN has the systems whose folders FES found in the games
-- places, before their games are counted. scan_running keeps reading both
-- while FES lists the places or scans.
-- touched is set once the person ticks or unticks a row, so a late scan
-- result no longer moves the ticks.
local FOUND, SEEN = {}, {}
local found_any, scan_running, touched = false, false, false
local scan_elapsed, scan_reading = 0, false

local function changed() generation = generation + 1 end
-- publish is defined below; scan results arrive before it in the file.
local publish

local function plural(n, one, many)
  if n == 1 then return "1 " .. one end
  return n .. " " .. (many or (one .. "s"))
end

local function family_art(family_id, label, sys)
  for _, fam in ipairs(F.list) do
    if fam.id == family_id then return fam end
  end
  return { id = family_id, label = label, variants = {}, art = { mark = string.upper(string.sub(sys, 1, 3)), ground = F.ground(nil, sys) } }
end

-- Field Notes is a starter disk. Only a ROM can start the C64, regardless
-- of the order of the catalog entries.
local function system_file(c)
  for _, fw in ipairs(c.firmware or {}) do
    if c.core_id ~= "fes.c64" or fw.kind == "firmware" then return fw end
  end
end

local function needs_rom(c)
  return (c.firmware_file or "") ~= "" and not c.firmware_on_kit and not system_file(c)
end

-- complete says whether an installed core also has the free files the catalog
-- serves for it. A list that arrives after the core can add one.
local function complete(c)
  if not c.installed then return false end
  for _, fw in ipairs(c.firmware or {}) do
    if fw.state == "missing" then return false end
  end
  return true
end

local function megabytes(bytes)
  local mb = math.floor(bytes / 1048576 + 0.5)
  if mb < 1 then return "under 1 MB" end
  return "about " .. mb .. " MB"
end

-- build_rows makes one row per family from the snapshot's ready cores, an
-- installed core's own source winning over another source's same core, then an
-- official source.
local function build_rows(snap)
  local official = {}
  for _, s in ipairs(snap.sources or {}) do official[s.id] = s.official end
  local by_core = {}
  for _, c in ipairs(snap.cores or {}) do
    if c.status == "ready" then
      local have = by_core[c.core_id]
      if not have or (c.installed and not have.installed)
        or (c.installed == have.installed and official[c.source_id] and not official[have.source_id]) then
        by_core[c.core_id] = c
      end
    end
  end
  local by_family, list = {}, {}
  for _, c in pairs(by_core) do
    local fam_id = (c.family_id ~= "" and c.family_id) or c.system
    local row = by_family[fam_id]
    if not row then
      row = { id = fam_id, cores = {}, systems = {}, games = {}, label = c.label }
      by_family[fam_id] = row
      list[#list + 1] = row
    end
    row.cores[#row.cores + 1] = c
    for _, sys in ipairs(c.systems) do row.systems[sys] = true end
  end
  for _, row in ipairs(list) do
    -- A model that needs no ROM of the owner's names the row when the
    -- family has no label of its own.
    table.sort(row.cores, function(a, b)
      if needs_rom(a) ~= needs_rom(b) then return not needs_rom(a) end
      return a.core_id < b.core_id
    end)
    local first = row.cores[1]
    row.fam = family_art(row.id, first.label, first.system)
    row.label = (row.fam.label and row.fam.label ~= "") and row.fam.label or first.label
    local free, rom, installed, held = {}, {}, 0, {}
    for _, c in ipairs(row.cores) do
      if complete(c) then
        installed = installed + 1
        for _, fw in ipairs(c.firmware or {}) do
          if fw.state == "held" then held[#held + 1] = fw.name end
        end
      elseif needs_rom(c) then
        rom[#rom + 1] = c
      else
        free[#free + 1] = c
      end
    end
    row.installed = installed == #row.cores
    row.needs_rom = #free == 0 and #rom > 0
    row.install = row.needs_rom and rom or free
    row.size = 0
    for _, c in ipairs(row.install) do row.size = row.size + (c.size or 0) end
    if snap.can_install_starter_games then
      for _, g in ipairs(snap.starter_games or {}) do
        if row.systems[g.system] then
          row.games[#row.games + 1] = g
          row.size = row.size + (g.size or 0)
        end
      end
    end
    local fw
    for _, c in ipairs(row.install) do
      fw = system_file(c)
      if fw then break end
    end
    if row.installed then
      row.detail = "Already on this FES"
      if #held > 0 then row.detail = row.detail .. "  ·  free " .. table.concat(held, ", ") .. " included" end
    elseif row.needs_rom then
      -- FES reads them from a folder named BIOS beside the games, at the
      -- top of the share or drive, or on the card, with nothing to pick. A
      -- BIOS folder outside the share FES mounted is out of its reach.
      row.detail = "Needs your ROM files, in a BIOS folder on your games share"
    elseif fw then
      -- A permission (LicenseRef-*) reads better by its name.
      local licence = fw.licence
      if string.find(licence, "^LicenseRef%-") and (fw.licence_name or "") ~= "" then licence = fw.licence_name end
      row.detail = "Free " .. fw.name .. " included  ·  " .. licence
    else
      row.detail = "No system file needed"
    end
    if not row.needs_rom and #rom > 0 then
      row.detail = row.detail .. "  ·  " .. plural(#rom, "model needs", "models need") .. " your ROM"
    end
    row.ticked = not row.installed and not row.needs_rom
    row.jobs, row.errors, row.pending = {}, {}, 0
  end
  table.sort(list, function(a, b) return string.lower(a.label) < string.lower(b.label) end)
  return list
end

-- apply_found sets each row's game count from FOUND and, until the person
-- changes a tick, ticks just the rows with games (when any were found),
-- with those rows first.
local function apply_found(fresh)
  for _, row in ipairs(ROWS) do
    local n = 0
    for sys in pairs(row.systems) do n = n + (FOUND[sys] or 0) end
    local seen = false
    for sys in pairs(row.systems) do seen = seen or SEEN[sys] == true end
    row.found, row.seen = n, n > 0 or seen
    if not row.base_detail then row.base_detail = row.detail end
    row.detail = n > 0 and (plural(n, "game") .. " found  ·  " .. row.base_detail)
      or seen and ("Its games are being read  ·  " .. row.base_detail) or row.base_detail
  end
  if touched or phase ~= "pick" then return end
  for _, row in ipairs(ROWS) do
    local free = not row.installed and not row.needs_rom
    -- A system whose games were found is ticked even when it needs the
    -- owner's ROM: the games are there, and so is often the BIOS (FES reads
    -- a BIOS folder beside the games). With no games found yet, only the
    -- free systems are, and while FES still looks and has found nothing,
    -- nothing is: the systems with games are not known yet.
    row.ticked = not row.installed and (row.seen or free and not found_any and not scan_running)
  end
  -- Keep the focus on the same system when the order changes.
  local focused = not fresh and ROWS[row_focus] or nil
  local function rank(row)
    if not row.seen then return 3 end
    return row.ticked and 1 or 2
  end
  table.sort(ROWS, function(a, b)
    if rank(a) ~= rank(b) then return rank(a) < rank(b) end
    return string.lower(a.label) < string.lower(b.label)
  end)
  row_focus = 1
  for i, row in ipairs(ROWS) do
    if row == focused then row_focus = i end
  end
end

-- read_places calls done with the systems in the games places, by name, and
-- whether FES is still listing a place. A host without places has none.
local function read_places(done)
  if library.places == nil then done({}, false) return end
  library.places(function(res, err)
    local seen, listing = {}, false
    if not err and res then
      for _, place in ipairs(res.places or {}) do
        if place.state == "waiting" or place.state == "listing" then listing = true end
        for _, m in ipairs(place.systems or {}) do
          if (m.root_id or "") ~= "" then seen[m.system] = true end
        end
      end
    end
    done(seen, listing)
  end)
end

-- read_found reads which systems FES found games for: the systems in the
-- games places, then the library scan's game counts. The places come first:
-- once one is listed, the scan of its folders runs.
local function read_found()
  if library == nil or library.scan_status == nil or scan_reading then return end
  scan_reading = true
  read_places(function(seen, listing)
    library.scan_status(function(sc, err)
      scan_reading = false
      if err or not sc then scan_running = false; return end
      local counts, any = {}, false
      for sys, row in pairs(sc.by_system or {}) do
        local n = tonumber(row.games) or 0
        if n > 0 then counts[sys], any = n, true
        elseif sc.running ~= true and not listing then seen[sys] = nil end
      end
      any = any or next(seen) ~= nil
      FOUND, SEEN, found_any, scan_running = counts, seen, any, listing or sc.running == true
      apply_found()
      changed()
      -- The ticks can change which buttons there are.
      publish()
    end)
  end)
end

-- found_names names up to three ticked systems with games, for the intro.
-- A system whose games need the owner's ROMs shows its count on its row.
local function found_names()
  local names = {}
  for _, row in ipairs(ROWS) do
    if row.seen and row.ticked then names[#names + 1] = row.label end
  end
  if #names == 0 then return "" end
  if #names > 3 then return names[1] .. ", " .. names[2] .. ", " .. names[3] .. " and others" end
  if #names == 1 then return names[1] end
  return table.concat(names, ", ", 1, #names - 1) .. " and " .. names[#names]
end

local function ticked_totals()
  local systems_n, games_n, bytes = 0, 0, 0
  for _, row in ipairs(ROWS) do
    if row.ticked then
      systems_n = systems_n + 1
      games_n = games_n + #row.games
      bytes = bytes + row.size
    end
  end
  return systems_n, games_n, bytes
end

local function buttons()
  if phase == "pick" then
    local n, m = ticked_totals()
    local list = {}
    if n > 0 then
      local label = "Install " .. n
      if m > 0 then label = label .. " + " .. m end
      list[#list + 1] = { label = label, op = "install" }
    end
    list[#list + 1] = { label = "Skip", action = "setup_continue" }
    list[#list + 1] = { label = "Back", action = "setup_back" }
    return list
  elseif phase == "installing" then
    return { { label = "Installing…", op = "noop" }, { label = "Carry on", action = "setup_continue" } }
  elseif phase == "done" and failed_note ~= "" then
    return { { label = "Try again", op = "retry_failed" }, { label = "Continue", action = "setup_continue" }, { label = "Back", action = "setup_back" } }
  elseif phase == "done" then
    return { { label = "Continue", action = "setup_continue" }, { label = "Back", action = "setup_back" } }
  elseif phase == "error" then
    return { { label = "Try again", op = "retry" }, { label = "Continue", action = "setup_continue" }, { label = "Back", action = "setup_back" } }
  end
  return { { label = "Skip", action = "setup_continue" }, { label = "Back", action = "setup_back" } }
end

publish = function()
  if section == "rows" and (phase ~= "pick" or #ROWS == 0) then section = "buttons" end
  if section == "rows" then
    row_focus = math.max(1, math.min(row_focus, #ROWS))
    destination.clear()
    return
  end
  local list = buttons()
  btn_focus = math.max(1, math.min(btn_focus, #list))
  local b = list[btn_focus]
  if b and b.action then
    destination.set{ kind = "action", action = b.action, label = b.label, status = b.label }
  else
    destination.clear()
  end
end

local function fetch(refresh)
  phase, load_err = "loading", ""
  changed()
  publish()
  catalog.snapshot(refresh, function(snap, err)
    if err or not snap then
      phase, load_err = "error", "Can't reach the catalog: " .. tostring(err or "no answer")
    else
      ROWS = build_rows(snap)
      phase = "pick"
      apply_found(true)
      if #ROWS == 0 then
        local why = "The catalog lists no systems for this FES."
        for _, s in ipairs(snap.sources or {}) do
          if s.error and s.error ~= "" then why = "Can't reach the catalog: " .. s.error end
        end
        phase, load_err = "error", why
      end
      section = #ROWS > 0 and "rows" or "buttons"
      row_focus, btn_focus = 1, 1
    end
    -- With nothing to pick, Continue is the likely way on.
    if phase == "error" then section, btn_focus = "buttons", 2 end
    changed()
    publish()
  end)
end

-- row_settled says whether every job a row asked for has ended (ready,
-- failed or canceled) and none is still being queued.
local function row_settled(row)
  if row.pending > 0 then return false end
  for _, id in ipairs(row.jobs) do
    local j = jobs[id]
    if not j or (j.phase ~= "ready" and j.phase ~= "failed" and j.phase ~= "canceled") then
      return false
    end
  end
  return true
end

-- row_state is a row's install progress from its jobs: "", "Queued",
-- "N%", "Installed" or "Failed". A row with a failed job still shows its
-- progress until every other job has ended too.
local function row_state(row)
  if #row.jobs == 0 and #row.errors == 0 then return row.pending > 0 and "Queued" or "" end
  local done, failed, got, total = 0, #row.errors > 0, 0, 0
  for _, id in ipairs(row.jobs) do
    local j = jobs[id]
    if j then
      if j.phase == "failed" or j.phase == "canceled" then failed = true end
      if j.phase == "ready" then done = done + 1 end
      got, total = got + (j.downloaded or 0), total + (j.total or 0)
    end
  end
  if row_settled(row) then return failed and "Failed" or "Installed" end
  if total > 0 and got > 0 then return math.floor(got * 100 / total) .. "%" end
  return "Queued"
end

-- row_failure is why a settled row failed: its first queue error or failed
-- job's message, or "" when it installed.
local function row_failure(row)
  if row.errors[1] then return row.errors[1] end
  for _, id in ipairs(row.jobs) do
    local j = jobs[id]
    if j and (j.phase == "failed" or j.phase == "canceled") then
      return (j.error and j.error ~= "") and j.error or j.phase
    end
  end
  return ""
end

local function check_done()
  for _, row in ipairs(ROWS) do
    if row.ticked and not row_settled(row) then return end
  end
  phase, failed_note = "done", ""
  for _, row in ipairs(ROWS) do
    local why = row.ticked and row_failure(row) or ""
    if why ~= "" then
      log("setup-systems: " .. row.label .. " failed: " .. why)
      if failed_note == "" then failed_note = row.label .. ": " .. why end
    end
  end
  section, btn_focus = "buttons", 1
  changed()
  publish()
end

local function queued(row)
  return function(job, err)
    row.pending = row.pending - 1
    if err or not job then
      row.errors[#row.errors + 1] = tostring(err or "not queued")
    else
      row.jobs[#row.jobs + 1] = job.id
      jobs[job.id] = job
    end
    changed()
  end
end

-- start_install queues every ticked row, or with only_failed the ticked rows
-- whose install failed (installed cores and games install again as no-ops).
local function start_install(only_failed)
  local again = {}
  for _, row in ipairs(ROWS) do
    again[row] = row.ticked and (not only_failed or row_failure(row) ~= "")
  end
  phase, failed_note = "installing", ""
  section, btn_focus = "buttons", 2
  for _, row in ipairs(ROWS) do
    if again[row] then
      row.jobs, row.errors, row.pending = {}, {}, 0
    end
  end
  for _, row in ipairs(ROWS) do
    if again[row] then
      for _, c in ipairs(row.install) do
        row.pending = row.pending + 1
        catalog.install_core(c.source_id, c.core_id, queued(row))
      end
      for _, g in ipairs(row.games) do
        row.pending = row.pending + 1
        catalog.install_starter_game(g.source_id, g.id, queued(row))
      end
    end
  end
  changed()
  publish()
end

local function run_op(b)
  if not b or not b.op then return false end
  if b.op == "install" then start_install(false)
  elseif b.op == "retry_failed" then start_install(true)
  elseif b.op == "retry" then fetch(true) end
  return true
end

local function toggle(i)
  local row = ROWS[i]
  if not row or row.installed then return end
  row.ticked = not row.ticked
  touched = true
  changed()
  publish()
end

function load()
  S.prepare(S.grid(), buttons())
  read_found()
  -- A refresh also brings installed systems the free files listed since.
  fetch(true)
end

function update(dt)
  -- While the library scan still runs, its counts can still grow. A scan
  -- can also start after a pause (a place listed, then its folders read),
  -- so the page keeps looking, less often, until the person picks.
  if phase == "pick" and not touched then
    scan_elapsed = scan_elapsed + (dt or 0)
    if scan_elapsed >= (scan_running and 2 or 5) then scan_elapsed = 0; read_found() end
  end
  if phase ~= "installing" or polling then return end
  poll_elapsed = poll_elapsed + (dt or 0)
  if poll_elapsed < 1 then return end
  poll_elapsed, polling = 0, true
  catalog.snapshot(false, function(snap, err)
    polling = false
    if phase ~= "installing" or err or not snap then return end
    for _, j in ipairs(snap.jobs or {}) do jobs[j.id] = j end
    changed()
    check_done()
  end)
end

function on_input(cmd)
  if section == "rows" then
    if cmd == "up" then
      row_focus = math.max(1, row_focus - 1)
    elseif cmd == "down" then
      if row_focus < #ROWS then row_focus = row_focus + 1 else section, btn_focus = "buttons", 1 end
    elseif cmd == "sort" then
      toggle(row_focus)
      return true
    elseif cmd == "select" then
      -- A installs what is ticked from anywhere in the list.
      local b = buttons()[1]
      if b and b.op == "install" then start_install(false) end
      return true
    else
      return false
    end
    changed()
    publish()
    return true
  end
  local list = buttons()
  if cmd == "up" and phase == "pick" and #ROWS > 0 then
    section, row_focus = "rows", #ROWS
  elseif cmd == "left" then
    btn_focus = math.max(1, btn_focus - 1)
  elseif cmd == "right" then
    btn_focus = math.min(#list, btn_focus + 1)
  elseif cmd == "select" then
    return run_op(list[btn_focus])
  else
    return false
  end
  changed()
  publish()
  return true
end

local function hit(id, activate)
  local rn = tonumber(string.match(id or "", "^row:(%d+)$"))
  if rn and ROWS[rn] and phase == "pick" then
    section, row_focus = "rows", rn
    if activate then toggle(rn) end
    changed()
    publish()
    return
  end
  local bn = tonumber(string.match(id or "", "^button:(%d+)$"))
  local list = buttons()
  if bn and list[bn] then
    section, btn_focus = "buttons", bn
    changed()
    publish()
    if activate then run_op(list[bn]) end
  end
end
function on_hover(id) hit(id, false) end
function on_activate(id) hit(id, true) end

local function legend()
  if phase == "pick" and section == "rows" then return "A Install ticked   X Tick / untick   B Back" end
  if phase == "installing" then return "Downloads carry on if you move on" end
  return "A Choose   B Back   D-pad Move"
end

local function intro()
  if phase == "loading" then return "Asking the catalog what this FES can run…" end
  if phase == "error" then return load_err end
  if phase == "installing" then return "Installing. You can carry on; the downloads finish in the background." end
  if phase == "done" and failed_note ~= "" then return "Some downloads failed. " .. failed_note end
  if phase == "done" then return "Done. Add or remove any of it later in Settings > Updates > Get More." end
  local _, _, bytes = ticked_totals()
  local names = found_names()
  if names ~= "" then
    return "You have " .. names .. " games, so those are ticked; they download now (" .. megabytes(bytes) .. "). Tick more if you like, or add them later in Settings > Updates > Get More."
  end
  if scan_running then
    return "Still looking through your games; their systems get ticked as FES finds them. You can tick more, or skip this and add them later in Settings > Updates > Get More."
  end
  return "Your FES starts empty. Tick what you want; it downloads now (" .. megabytes(bytes) .. "). Add or remove any of it later in Settings > Updates > Get More."
end

local function draw_screen()
  local g = S.grid()
  local t = room.theme
  local x, y, w = g.left, g.top, g.right - g.left
  S.frame(g, room.title, legend())
  y = S.title(g, "PICK YOUR SYSTEMS", x, y, w)
  local alarm = phase == "error" or (phase == "done" and failed_note ~= "")
  y = S.text(g, intro(), x, y, w, { color = alarm and t.highlight or t.secondary, dim = not alarm, max_lines = 2 }) + 4

  local buttons_y = g.bottom - S.BUTTON_H
  local gap, row_h = 4, 30
  fits = math.max(1, math.floor((buttons_y - 12 - y + gap) / (row_h + gap)))
  local first = 1
  if #ROWS > fits then
    local anchor = section == "rows" and row_focus or 1
    first = math.max(1, math.min(anchor - math.floor(fits / 2), #ROWS - fits + 1))
    if first > 1 then retro.text(g, "▲", g.right - 8, y - 10, { face = "pixel", color = t.highlight, on = "background" }) end
    if first + fits - 1 < #ROWS then
      retro.text(g, (#ROWS - (first + fits - 1)) .. " more ▼", g.right, buttons_y + 4, { face = "pixel", color = t.highlight, on = "background", align = "right" })
    end
  end
  for i = first, math.min(#ROWS, first + fits - 1) do
    local row = ROWS[i]
    local ry = y + (i - first) * (row_h + gap)
    local focused = section == "rows" and row_focus == i
    local under = "raised"
    if focused then
      retro.select_bar(g, x, ry, w, row_h)
      under = "highlight"
    else
      retro.bevel(g, x, ry, w, row_h)
    end
    retro.hit(g, "row:" .. i, x, ry, w, row_h)
    -- The tick box.
    local by = ry + math.floor((row_h - 10) / 2)
    retro.rect(g, x + 6, by, 10, 10, t.bevel_dark)
    if row.ticked or row.installed then
      local fill = focused and t.on_accent or t.highlight
      if row.installed then fill = t.secondary end
      retro.rect(g, x + 8, by + 2, 6, 6, fill)
    end
    local mh = row_h - 8
    local mw = math.floor(mh * 1.4)
    S.mark(g, F, row.fam, x + 22, ry + 4, mw, mh)
    local tx = x + 22 + mw + 8
    -- The right side: progress while installing, else the starter games.
    local right = ""
    if phase == "installing" or phase == "done" then
      right = row.ticked and row_state(row) or ""
    elseif #row.games > 0 and not row.installed then
      right = "+ " .. plural(#row.games, "free game")
    end
    local rw = 0
    if right ~= "" then
      rw = retro.measure(g, right, 8) + 8
      retro.text(g, right, x + w - 8, ry + 10, { color = t.on_accent, on = under, align = "right" })
    end
    local avail = math.max(40, w - (tx - x) - rw - 12)
    retro.text(g, retro.fit(g, row.label, avail), tx, ry + 3, { color = t.on_accent, on = under })
    local detail_color = row.needs_rom and t.highlight or t.on_accent
    retro.text(g, retro.fit(g, row.detail, avail), tx, ry + 16, { color = detail_color, on = under, dim = not row.needs_rom })
    if focused then retro.focus(g, x, ry, w, row_h) end
  end
  local list = buttons()
  S.buttons(g, x, buttons_y, list, section == "buttons" and btn_focus or 0)
end

-- An unchanged screen keeps the frame already presented.
function draw()
  local key = table.concat({ generation, phase, section, row_focus, btn_focus }, "|")
  if S.reuse(key) then return end
  draw_screen()
  S.painted()
end
