-- Computer families, readiness and shared presentation for Home and setup.
--
-- The families are systems.families: the v1 and PC families in a fixed order
-- (ZX81, Spectrum, Atari ST, C64, PC/XT, PC 386), then, when the launcher shows all cores,
-- every other registered family. A family's state comes from the host's
-- admitted hardware.computers projection for its models, and its game
-- count from the library's titles with media and the scanned cartridges its
-- installed kit cores start. A selected cassette does not remove a machine
-- from Home. kit.cores supplies the independent local shelf.
--
-- families.load(on_change) starts the kit, hardware and library reads;
-- on_change runs after each answer. families.reload() refreshes all three.
-- A room that waits for more than this module sets families.waiting to
-- return true until its own data has answered; every family is Checking
-- until then.

local systems = require "systems"

local M = {}

M.colors = {
  background = "#F4F0E8",
  surface = "#FFFCF5",
  raised = "#E9E6DC",
  text = "#243631",
  secondary = "#53625A",
  divider = "#CECFC0",
  accent = "#235A46",
  on_accent = "#FCFCF3",
  dark = "#22342E",
}
local rt = room.theme
if rt.name ~= "" and rt.name ~= "default" then
  if rt.background ~= "" then M.colors.background = rt.background end
  if rt.surface ~= "" then M.colors.surface = rt.surface end
  if rt.raised ~= "" then M.colors.raised = rt.raised end
  if rt.text ~= "" then
    M.colors.text = rt.text
    M.colors.dark = rt.text
  end
  if rt.secondary ~= "" then M.colors.secondary = rt.secondary end
  if rt.divider ~= "" then M.colors.divider = rt.divider end
  if rt.accent ~= "" then M.colors.accent = rt.accent end
  if rt.on_accent ~= "" then M.colors.on_accent = rt.on_accent end
end
local C = M.colors

-- Picks a readable ink for text on a drawn #hex surface across themes.
function M.ink(color, surface, dim)
  if room.ink then
    return room.ink(color, surface, dim)
  end
  return color
end

-- Muted motif grounds. A family without its own art picks one by id.
local GROUNDS = { "#7097A8", "#9690B5", "#E08A63", "#8DB07A", "#D9B45A", "#6E8F80" }
M.grounds = GROUNDS

-- Art for the families that have their own: mark, short name and ground.
-- Art is UI, keyed by catalog family id; a family without art draws a mark
-- picked from its first model. Icons come from the catalog (image.core_icon).
local ART = {
  zx81 = { mark = "ZX81", short = "ZX81", ground = "#7097A8" },
  spectrum = { mark = "ZX", short = "Spectrum", ground = "#9690B5" },
  ["fes.atari-st"] = { mark = "ST", short = "Atari ST", ground = "#8DB07A" },
  ["fes.c64"] = { mark = "64", short = "C64", ground = "#E08A63" },
  ["fes.pcxt-dos"] = { mark = "XT", short = "PC/XT", ground = "#D9B45A" },
  ["fes.pc386"] = { mark = "386", short = "PC 386", ground = "#6E8F80" },
}

-- Every family tile opens the system view (example.core), with or without
-- a catalog presentation.
local SYSTEM_VIEW = "example.core"

function M.hash(s)
  local h = 7
  for i = 1, #(s or "") do
    h = (h * 31 + string.byte(s, i)) % 1000003
  end
  return h
end

-- A family without embedded art gets a ground picked by hashing its id,
-- worked out when first drawn: hashing every family on load costs more
-- than drawing the few in view.
local LAZY_GROUND = {
  __index = function(art, key)
    if key ~= "ground" then return nil end
    local ground = GROUNDS[(M.hash(art.ground_key) % #GROUNDS) + 1]
    rawset(art, "ground", ground)
    return ground
  end,
}

-- Families, in order. build_list refills list in place, so Home's
-- reference stays current when systems refreshes. M.generation counts the
-- changes to list and to extra_cores, so a room rebuilds what it derives
-- from them only when they change.
M.generation = 0
local list = {}

-- art with the catalog icon of the first of these models that has one.
local function art_for(variants, art)
  for _, variant in ipairs(variants) do
    if variant.icon then
      local copy = {}
      for k, v in pairs(art) do copy[k] = v end
      copy.core_icon = variant.id
      copy.core_icon_digest = variant.icon
      return setmetatable(copy, getmetatable(art))
    end
  end
  return art
end

local function build_list()
  M.generation = M.generation + 1
  for i = #list, 1, -1 do list[i] = nil end
  for _, family in ipairs(systems.families) do
    local art = ART[family.id]
    if not art then
      art = setmetatable({ mark = family.variants[1].mark, short = family.label, ground_key = family.id }, LAZY_GROUND)
    end
    list[#list + 1] = { id = family.id, label = family.label, variants = family.variants, arcade = family.arcade, art = art_for(family.variants, art) }
  end
end
build_list()
M.list = list

-- Data. A table per source; nil while it is still loading.
local kit_rows = nil   -- core_id -> kit.cores row
local kit_error = false
local machines = nil   -- core_id -> admitted host computer
local built_in = {}    -- core_id -> true when the host fills its firmware
local bios_sizes = {}  -- system -> size as text -> true: files in that system's BIOS folder
local missing_bios = {} -- core_id -> true when its games lack the system's BIOS
local hardware_loaded = false
local host_answered = false -- the last hardware read reached the host
local titles = nil     -- family id -> number of titles
local capped = {}      -- family id -> true when its query hit the row limit
local known = {}       -- family id -> true when its library read succeeded
local to_scan = {}     -- family id -> family whose scanned cartridges are to be counted
local scanned = {}     -- family id -> number of them; false until read
local model_games = {} -- core id -> games of an installed model with a tile of its own
local overfull = {}    -- family id -> machine entries exceeded the query budget
local library_err = nil
local on_change = function() end

M.waiting = function() return false end

-- host_starts is true for an installed core this kit cannot start from its
-- package alone but the host starts from a library entry, which the system
-- view sets up. firmware is the host's built_in_firmware table. The caller
-- checks that the host answered.
function M.host_starts(kit_row, firmware)
  if kit_row.launchable then return false end
  -- Firmware the host fills by default (bundled or from the catalog).
  if kit_row.needs == "firmware" then return firmware[kit_row.core_id] == true end
  -- A computer's media the kit cannot deliver on its own (a tape it writes,
  -- a blob).
  return kit_row.abi == "fes.computer" and kit_row.block == "Needs host media delivery"
end

-- in_bios is true when a BIOS folder of a system the model plays holds a
-- file of its package's firmware size: the host starts the model with it.
local function in_bios(kit_row, variant)
  local size = kit_row.firmware_size
  if not size then return false end
  for _, system in ipairs(variant.systems or {}) do
    if (bios_sizes[system] or {})[tostring(size)] then return true end
  end
  return false
end

-- State of one model: "ready", "firmware", "missing" (not on this kit) or
-- "blocked", with the reason for "blocked".
local function model_state(variant)
  local core_id = variant.id
  local lib = machines and machines[core_id]
  if lib then
    if lib.ready then return "ready" end
    return "blocked", lib.unavailable_reason ~= "" and lib.unavailable_reason or nil
  end
  local kit_row = kit_rows and kit_rows[core_id]
  if kit_row then
    if host_answered and missing_bios[core_id] and kit_row.needs ~= "unavailable" then return "firmware" end
    -- A core that boots a game file starts from the library, so all it can
    -- lack here is a game.
    if kit_row.launchable or (kit_row.cartridge and kit_row.needs == "unsupported") then return "ready" end
    if host_answered and M.host_starts(kit_row, built_in) then return "ready" end
    if kit_row.needs == "firmware" then
      if host_answered and in_bios(kit_row, variant) then return "ready" end
      return "firmware"
    end
    if kit_row.needs == "unavailable" then return "missing" end
    return "blocked", kit_row.block ~= "" and kit_row.block or nil
  end
  if kit_error then return "blocked", "Can't check this FES" end
  return "missing"
end

function M.count_known() return not kit_error and next(overfull) == nil end

-- library_failed is true when the last library read failed, so a caller
-- can tell an unreachable library from one with nothing to count.
function M.library_failed()
  return library_err ~= nil
end

-- Host machine readiness, title counts and the independent kit shelf all
-- settle before the opening focus is chosen.
function M.settled()
  return not M.waiting() and kit_rows ~= nil and hardware_loaded and (titles ~= nil or library_err ~= nil)
end

-- A family's state ("checking", "ready", "firmware", "missing", "blocked"),
-- with the reason for "blocked" and the model Open starts on.
function M.state(f)
  if not M.settled() then
    -- A ready host machine has already passed admission. It can be opened
    -- while the independent kit shelf is warming; absence or a blocked host
    -- entry must still wait for the shelf, which could provide another model.
    if not M.waiting() and hardware_loaded and (titles ~= nil or library_err ~= nil) and kit_rows == nil and not overfull[f.id] then
      for _, v in ipairs(f.variants) do
        local machine = machines and machines[v.id]
        if machine and machine.ready then return "ready", nil, v.id end
      end
    end
    return "checking", nil, f.variants[1].id
  end
  if overfull[f.id] then return "blocked", "Too many systems to check", f.variants[1].id end
  local firmware, blocked, reason, any = nil, nil, nil, nil
  for _, v in ipairs(f.variants) do
    local state, why = model_state(v)
    if state == "ready" then return "ready", nil, v.id end
    if state == "firmware" and not firmware then firmware = v.id end
    if state == "blocked" and not blocked then blocked, reason = v.id, why end
    if state ~= "missing" and not any then any = v.id end
  end
  if firmware then return "firmware", nil, firmware end
  if blocked then return "blocked", reason, blocked end
  return "missing", nil, any or f.variants[1].id
end

local LIBRARY_LIMIT = 2000
-- Family reads are sent at most SEND_BATCH per callback: a kit with a
-- hundred families would otherwise send them all from one load.
local SEND_BATCH = 8

local function count_line(n, more)
  if n == 0 and more then return "1+ games" end
  if more then return n .. "+ games" end
  if n == 1 then return "1 game" end
  return n .. " games"
end

-- The number of titles of a family, or of one model for an entry of
-- installed_models, and whether the count is capped, or nil
-- while it is unknown. None is not known before the kit's shelf is: its
-- cores may start scanned cartridges.
function M.title_count(f)
  if f.one_model then return model_games[f.variants[1].id] end
  local cartridges = scanned[f.id]
  if not titles or not known[f.id] or to_scan[f.id] or cartridges == false then return nil end
  local n, more = (titles[f.id] or 0) + (cartridges or 0), capped[f.id] == true
  if n == 0 and not more and (not kit_rows or kit_error) then return nil end
  return n, more
end

-- What a library scan is doing for some systems: whether it still reads
-- their games folders, the files it has read there and the games it found.
-- While FES lists a games place for the first time, any system's folder may
-- still turn up there. Model 3 sets turn up in arcade folders too, which
-- report as "arcade".
function M.scan_of(scan, played)
  local looking, checked, found = false, 0, 0
  local read = played or {}
  for _, id in ipairs(read) do
    if id == "model3" then read = { "arcade", unpack(played) } break end
  end
  for _, id in ipairs(read) do
    local row = scan and scan.by_system and scan.by_system[id]
    if row then
      if scan.running and (row.state == "scanning" or row.state == "waiting") then looking = true end
      checked, found = checked + (row.checked or 0), found + (row.games or 0)
    end
  end
  if scan and scan.listing and played and played[1] then
    looking, checked = true, math.max(checked, scan.listing_files or 0)
  end
  return looking, checked, found
end

-- "1,234 files".
function M.files_count(n)
  return tostring(n):reverse():gsub("(%d%d%d)", "%1,"):reverse():gsub("^,", "") .. (n == 1 and " file" or " files")
end

-- "1,234 files so far", or "" before the first one.
function M.files_line(checked)
  return checked == 0 and "" or M.files_count(checked) .. " so far"
end

local library_scan = nil -- the scan as Home last read it
local found_by = {}      -- request key -> games the scan had found then

function M.looking(f)
  local played = {}
  for _, v in ipairs(f.variants) do
    for _, id in ipairs(v.systems or {}) do played[#played + 1] = id end
  end
  return M.scan_of(library_scan, played)
end

-- The family's game count line, or nil while it is unknown.
function M.games(f)
  local n, more = M.title_count(f)
  if n == 0 and not more then
    local looking, checked = M.looking(f)
    if not looking then return "No games yet" end
    local files = M.files_line(checked)
    return "Looking for games…" .. (files ~= "" and " " .. files or "")
  end
  return n and count_line(n, more)
end

-- "4 models: ZX81, ZX80, TS1000, TS1500", or the one model's name.
function M.models_line(f)
  if f.models_line then return f.models_line end
  local names = {}
  for _, v in ipairs(f.variants) do names[#names + 1] = v.model or v.mark end
  f.models_line = #names == 1 and names[1] or (#names .. " models: " .. table.concat(names, ", "))
  return f.models_line
end

local STATE_WORDS = {
  ready = "Ready",
  firmware = "Needs firmware",
  missing = "Not on this FES",
  checking = "Checking…",
}

-- One line per state, naming its models ("Not on this FES: ZX80, TS1000"),
-- so Details fits the hero.
function M.details(f)
  local lines, order, models = {}, {}, {}
  local settled = M.settled()
  local family_state = not settled and M.state(f)
  for _, v in ipairs(f.variants) do
    local state, why = model_state(v)
    if not settled and not (family_state == "ready" and machines and machines[v.id] and machines[v.id].ready) then
      state, why = "checking", nil
    end
    if overfull[f.id] then state, why = "blocked", "Too many systems to check" end
    local word = why or STATE_WORDS[state] or "Can't start here"
    if not models[word] then
      models[word] = {}
      order[#order + 1] = word
    end
    table.insert(models[word], v.model or v.mark)
  end
  for _, word in ipairs(order) do
    lines[#lines + 1] = word .. ": " .. table.concat(models[word], ", ")
  end
  local n, more = M.title_count(f)
  if n then lines[#lines + 1] = "In your library: " .. count_line(n, more) end
  return lines
end

local function blocked_copy(reason)
  if reason == "Needs a video part" then
    return "Display setup incomplete", "Check the video setup in Details."
  end
  if reason == "Can't check this FES" then
    return "Can't check this FES", "Wait for it to answer, or check Settings."
  end
  if reason == "Too many systems to check" then
    return "Too many systems to check", "The library returned too many entries to check here."
  end
  if reason == "In use" then
    return "In use", "Someone else is playing on this machine."
  end
  return reason or "Can't start here", "Open it or view Details for more."
end

-- The tile's shared state chip and its detail line.
function M.tile(f)
  local state, reason, core_id = M.state(f)
  if state == "checking" then return "Checking", "Checking…" end
  if state == "ready" then return "Ready", M.games(f) or "" end
  if state == "firmware" then return "Unavailable", missing_bios[core_id] and "Add your BIOS" or "Add your ROM files" end
  if state == "missing" then return "Unavailable", "Not on this FES" end
  local line = blocked_copy(reason)
  return "Unavailable", line
end

-- Publishes the family as Home's hero destination.
function M.publish(f)
  local state, reason, core_id = M.state(f)
  local availability, headline, explain, needs = "unavailable", "", "", ""
  if state == "checking" then
    availability = "checking"
    headline = "Checking what's on this FES…"
  elseif state == "ready" then
    availability = "ready"
    headline = M.games(f) or "Ready to open"
    if systems.by_core(f) then
      explain = headline == "No games yet" and "Open it to see which game file it needs." or "Open it to choose a game."
    elseif headline and headline:find("^Looking for games") then
      explain = "They show here as FES finds them."
    elseif headline == "No games yet" then
      explain = #f.variants == 1 and "Open it to start, or add games in Settings." or "Open it to choose a model, or add games in Settings."
    elseif f.arcade then
      explain = "Open it to choose a game."
    else
      explain = "Open it to choose a model and a game."
    end
  elseif state == "firmware" then
    local files = missing_bios[core_id] and "BIOS" or "ROM files"
    headline = "Add your " .. f.label .. " " .. files .. " to play"
    explain = "Open it to see which " .. (files == "BIOS" and "files" or files) .. " to add and where they go."
    needs = "firmware"
  elseif state == "missing" then
    headline = "Not installed on this FES"
    explain = "The FES software here doesn't include it."
  else
    headline, explain = blocked_copy(reason)
  end
  local machine = machines and machines[core_id]
  destination.set{
    kind = "family",
    label = f.label,
    room_id = SYSTEM_VIEW,
    core_id = core_id,
    model = f.one_model,
    game_id = machine and machine.game_id or "",
    availability = availability,
    status = headline,
    explain = explain,
    models = M.models_line(f),
    needs = needs,
    details = M.details(f),
  }
end

-- How many families are on this kit, once settled.
function M.on_kit()
  local n = 0
  for _, f in ipairs(list) do
    local state = M.state(f)
    if state ~= "missing" and state ~= "checking" then n = n + 1 end
  end
  return n
end

-- Installed models of the families: core_id -> true, or nil until this FES's
-- shelf has answered once. extras_changed reads them from the kit's shelf and keeps them while a
-- reload is reading, so the wall does not fold a family's tiles together and
-- lose the selected one. M.models_generation counts the changes.
local installed = nil
M.models_generation = 0

-- removed is true for a family with no model installed here: its cores were
-- removed, and only their catalog entries are left.
function M.removed(f)
  if not installed then return false end
  for _, v in ipairs(f.variants) do
    if installed[v.id] then return false end
  end
  return true
end

-- split_variants are a family's installed models once there are two or more,
-- else nil.
local function split_variants(f)
  if not f.variants[2] or not installed then return nil end
  local out = {}
  for _, v in ipairs(f.variants) do
    if installed[v.id] then out[#out + 1] = v end
  end
  return out[2] and out or nil
end

-- installed_models lists a family's installed models once there are two or
-- more, each as an entry of its own, so the systems wall shows each by its
-- own name and with the games its own page lists; nil when the family's one
-- tile does.
function M.installed_models(f)
  local out = split_variants(f)
  if not out then return nil end
  for i, v in ipairs(out) do
    local art = { mark = v.mark, short = v.model or v.mark, ground = f.art.ground }
    out[i] = { id = f.id, label = v.label or v.model or v.mark, variants = { v }, one_model = true, arcade = f.arcade, art = art_for({ v }, art) }
  end
  return out
end

-- Dynamic console/arcade cores from kit.cores outside systems.family_by_core.
function M.extra_cores()
  local consoles, arcades = {}, {}
  if not kit_rows then return consoles, arcades end
  local fb = systems.family_by_core
  for core_id, r in pairs(kit_rows) do
    if not fb[core_id] then
      local is_arcade = string.find(core_id, "arcade", 1, true) ~= nil
      local label = (r.name and r.name ~= "") and r.name or core_id
      local short = string.sub(label, 1, 14)
      local mark = string.upper(string.sub(string.gsub(core_id, "^[%a]+%.", ""), 1, 4))
      local item = {
        core_id = core_id,
        label = label,
        package_id = r.package_id or "",
        launchable = r.launchable == true,
        needs = r.needs or "",
        block = r.block or "",
        room_id = SYSTEM_VIEW,
        art = {
          mark = mark ~= "" and mark or "CORE",
          short = short,
          ground = GROUNDS[(M.hash(core_id) % #GROUNDS) + 1],
        },
      }
      if is_arcade then
        arcades[#arcades + 1] = item
      else
        consoles[#consoles + 1] = item
      end
    end
  end
  if #consoles > 1 then table.sort(consoles, function(a, b) return a.core_id < b.core_id end) end
  if #arcades > 1 then table.sort(arcades, function(a, b) return a.core_id < b.core_id end) end
  return consoles, arcades
end

-- The family's motif ground for a core, for title art.
function M.ground(core_id, fallback)
  local family = systems.family_by_core[core_id or ""]
  for _, f in ipairs(list) do
    if family and f.id == family.id then return f.art.ground end
  end
  local key = (core_id and core_id ~= "") and core_id or fallback or ""
  return GROUNDS[(M.hash(key) % #GROUNDS) + 1]
end

-- One library read per family; start_reload replaces them.
local requests = {}
-- work_left is false once no read is queued or unprocessed, so an idle
-- update does not walk every family's request each frame.
local work_left = true

-- families_added rebuilds the family list after systems gained bare rows,
-- and queues a library read for each family that has none yet.
local function families_added()
  build_list()
  local have = {}
  for _, req in ipairs(requests) do have[req.family.id] = true end
  for _, f in ipairs(list) do
    if not have[f.id] then requests[#requests + 1] = { family = f, retries = 0, queued = true } work_left = true end
  end
end

-- extras_changed bumps M.generation when the cores extra_cores lists
-- changed, which is rare: most kit answers change readiness only. A change
-- of installed models bumps M.models_generation.
local extras_seen, models_seen = "", nil
local function extras_changed()
  local ids, models = {}, {}
  if kit_rows then
    local fb = systems.family_by_core
    for core_id, r in pairs(kit_rows) do
      local family = fb[core_id]
      if not family then
        ids[#ids + 1] = core_id .. "\1" .. (r.name or "") .. "\1" .. tostring(r.launchable) .. "\1" .. (r.needs or "") .. "\1" .. (r.block or "")
      elseif r.needs ~= "unavailable" then
        models[#models + 1] = core_id
      end
    end
    table.sort(ids)
  end
  local seen = table.concat(ids, "\0")
  if seen ~= extras_seen then
    extras_seen = seen
    M.generation = M.generation + 1
  end
  -- A failed read says nothing about what is installed, nor does an empty
  -- shelf: FES has no cores to report until it is ready.
  if not kit_rows or kit_error or next(kit_rows) == nil then return end
  table.sort(models)
  seen = table.concat(models, "\0")
  if seen ~= models_seen then
    models_seen = seen
    installed = {}
    for _, id in ipairs(models) do installed[id] = true end
    M.models_generation = M.models_generation + 1
  end
end

local models_due = false -- the shelf answered: count the models' own games

local kit_generation = 0
local function load_kit()
  kit_generation = kit_generation + 1
  local gen = kit_generation
  kit_rows = nil
  kit_error = false
  to_scan, scanned, model_games, models_due = {}, {}, {}, false
  extras_changed()
  if kit == nil or kit.cores == nil then
    kit_rows = {}
    return
  end
  kit.cores(function(rows, err)
    if gen ~= kit_generation then return end
    kit_error = err ~= nil
    kit_rows = {}
    local added = false
    if not err then
      for _, r in ipairs(rows or {}) do
        if r.core_id and r.core_id ~= "" then
          kit_rows[r.core_id] = r
          -- An installed computer with no catalog presentation still gets
          -- a family tile and computer screens.
          if r.abi == "fes.computer" and systems.add_bare(r.core_id, r.name) then added = true end
          local family = r.cartridge and systems.family_by_core[r.core_id]
          if family then to_scan[family.id], work_left = family, true end
        end
      end
    end
    if added then families_added() end
    extras_changed()
    models_due = not kit_error
    on_change()
  end)
end

-- The host already verifies each computer's package, ABI, firmware, media
-- and composition. Library titles never stand in for this admission result.
local hardware_generation = 0
local hardware_reading = false
local hardware_refresh_pending = false
local function read_hardware(gen)
  hardware_reading = true
  hardware.read(function(value, err)
    hardware_reading = false
    -- A resume can supersede an outstanding read. Wait for its callback
    -- before requesting the newest snapshot: the bridge admits one read.
    if hardware_refresh_pending then
      hardware_refresh_pending = false
      read_hardware(hardware_generation)
      return
    end
    if gen ~= hardware_generation then return end
    machines, hardware_loaded = {}, true
    host_answered = err == nil
    built_in = (not err and value.built_in_firmware) or {}
    bios_sizes = (not err and value.bios_sizes) or {}
    missing_bios = (not err and value.missing_bios) or {}
    if not err then
      for _, computer in ipairs(value.computers or {}) do
        if computer.core_id and computer.core_id ~= "" then
          machines[computer.core_id] = computer
        end
      end
    end
    on_change()
  end)
end

local function load_hardware()
  hardware_loaded = false
  hardware_generation = hardware_generation + 1
  if hardware_reading then
    hardware_refresh_pending = true
    return
  end
  read_hardware(hardware_generation)
end

-- One query per family keeps a large family's titles from consuming another
-- family's row limit. Each edition of a title counts, as the system view lists
-- it as a row of its own.
local library_generation = 0
local retry_enabled = false
local RETRY_DELAYS = { 1, 2, 4 }
local next_retry = nil

local function schedule_next_retry()
  next_retry = nil
  for _, req in ipairs(requests) do
    if req.due and (not next_retry or req.due < next_retry) then next_retry = req.due end
  end
end

-- Retain successful family reads while an unrelated family is unavailable.
-- A failed title count stays unknown; hardware admission is independent.
local function publish_library(gen)
  if gen ~= library_generation then return end
  for _, req in ipairs(requests) do
    if not req.read and not req.answered then return end
  end
  local counts, more, answered, oversized, failed = {}, {}, {}, {}, nil
  for _, req in ipairs(requests) do
    if req.read then -- a count of its own, beside the titles
    elseif req.err then
      failed = failed or req.err
      if req.overfull then oversized[req.family.id] = true end
    else
      answered[req.family.id] = true
      counts[req.family.id] = req.count
      more[req.family.id] = req.more
    end
  end
  overfull = oversized
  if failed and not retry_enabled then
    titles, capped, known, library_err = nil, {}, {}, failed
  else
    titles, capped, known, library_err = counts, more, answered, failed
  end
  on_change()
end

-- A failed read is tried again later when its failure may pass.
local function plan_retry(req, err, transient)
  if err and transient and retry_enabled and req.retries < #RETRY_DELAYS then
    req.retries = req.retries + 1
    req.due = room.time + RETRY_DELAYS[req.retries]
  end
  schedule_next_retry()
end

local function query_family(req, gen)
  req.due = nil
  if not req.ids then
    local ids = {}
    for _, v in ipairs(req.family.variants) do ids[#ids + 1] = v.id end
    req.ids = ids
  end
  req.cancel = library.query({ platform = "fpga", core_ids = req.ids, limit = LIBRARY_LIMIT, home_family = true, count_only = true }, function(count, err, transient, more)
    if gen ~= library_generation then return end
    req.cancel = nil
    req.err = err
    req.overfull = err and more or nil
    req.answered, req.count, req.more = true, count, more or nil
    plan_retry(req, err, transient)
    publish_library(gen)
  end)
end

-- A kit core that boots a cartridge image (kit.cores `cartridge`) starts the
-- scanned cartridges of the systems it plays. They are library rows of those
-- systems, not core entries, so its family gets a second read, which holds up
-- no other. The core screen lists the same games. Arcade ports share one
-- system, so a port's read names the core (systems.lua, by_core).
local function query_cartridges(req, gen)
  req.due = nil
  -- Only the total is wanted, with each edition counted, as above.
  req.cancel = library.window({ platforms = req.systems, core_ids = req.ids, editions = true, limit = 1 }, function(page, err, transient)
    if gen ~= library_generation then return end
    req.cancel = nil
    scanned[req.family.id] = not err and (page.total or 0)
    plan_retry(req, err, transient)
    on_change()
  end)
end

local function scan_family(family, gen)
  local played, seen = {}, {}
  for _, v in ipairs(family.variants) do
    local r = kit_rows[v.id]
    for _, id in ipairs(r and r.cartridge and v.systems or {}) do
      if not seen[id] then seen[id], played[#played + 1] = true, id end
    end
  end
  if not played[1] then return end
  scanned[family.id] = false
  local req = { read = query_cartridges, key = family.id, family = family, systems = played, ids = systems.by_core(family) and { family.id } or nil, retries = 0 }
  requests[#requests + 1] = req
  query_cartridges(req, gen)
end

-- games_query is the library window of the games one model lists: those set up
-- for it and, with cart (the systems whose scanned games it starts), the
-- folder games of those systems. Its page and its own tile both ask with it.
function M.games_query(family, core_id, cart)
  local q = { platform = "fpga", core_ids = { core_id }, core_entry_kind = "title", editions = true, hidden_on = core_id }
  if cart and systems.by_core(family) then q.platform, q.platforms, q.core_entry_kind = nil, cart, nil
  elseif cart then
    q.platform, q.platforms, q.core_systems = nil, { "fpga", unpack(cart) }, cart
  end
  return q
end

local function query_model(req, gen)
  req.due = nil
  local q = M.games_query(req.family, req.core_id, req.systems)
  q.limit = 1 -- only the total is wanted
  req.cancel = library.window(q, function(page, err, transient)
    if gen ~= library_generation then return end
    req.cancel = nil
    model_games[req.core_id] = not err and (page.total or 0) or nil
    plan_retry(req, err, transient)
    on_change()
  end)
end

-- count_models queues the counts of the models with a tile of their own.
local function count_models()
  models_due = false
  for _, f in ipairs(list) do
    for _, v in ipairs(split_variants(f) or {}) do
      local r = kit_rows[v.id]
      local played = r and r.cartridge and v.systems or nil
      requests[#requests + 1] = { read = query_model, key = "model:" .. v.id, family = f, core_id = v.id,
        systems = played and played[1] and played or nil, retries = 0, queued = true }
      work_left = true
    end
  end
end

local function start_reload(stagger)
  for _, req in ipairs(requests) do
    if req.cancel then req.cancel() end
  end
  -- Cores installed while Home was away (Get More) bring their catalog
  -- presentation with them.
  if systems.refresh() then build_list() end
  machines, titles, capped, known, overfull, library_err = nil, nil, {}, {}, {}, nil
  load_kit()
  load_hardware()
  on_change()
  library_generation = library_generation + 1
  local gen = library_generation
  requests = {}
  next_retry = nil
  work_left = true
  for i, f in ipairs(list) do
    local req = { family = f, retries = 0, queued = (stagger or i > SEND_BATCH) or nil }
    requests[#requests + 1] = req
    if not req.queued then
      query_family(req, gen)
    end
  end
  if #list == 0 then publish_library(gen) end
end

function M.reload()
  start_reload(true)
end

-- Home hands over the library scan as it reads it. While a scan runs, only
-- the families it found games for are counted again, and their last count
-- stays until the new one is in; Home reloads everything once it ends.
function M.library_scan(scan)
  library_scan = scan
  for _, req in ipairs(requests) do
    if req.systems and not req.queued and not req.cancel and not req.due then
      local looking, _, found = M.scan_of(scan, req.systems)
      if looking and found ~= (found_by[req.key] or 0) then req.read(req, library_generation) end
      found_by[req.key] = found
    end
  end
  on_change()
end

-- An install started in Get More can end after the player is back on Home,
-- which then gets no on_resume, so Home looks for new cores itself.
local INSTALLED_EVERY = 3
local installed_due = nil
local function installed_changed()
  if installed_due and room.time < installed_due then return false end
  local first = installed_due == nil
  installed_due = room.time + INSTALLED_EVERY
  return not first and systems.stale()
end

-- Called only by Home while it is active; no timer or retry worker survives
-- a closed or suspended room. A reload discards the previous schedule.
function M.update()
  if installed_changed() then
    M.reload()
    return
  end
  if models_due then
    count_models()
    return
  end
  if work_left then
    local sent = 0
    for _, req in ipairs(requests) do
      if req.queued then
        req.queued = nil
        local read = req.read or query_family
        read(req, library_generation)
        sent = sent + 1
        if sent == SEND_BATCH then return end
      end
    end
    for id, family in pairs(to_scan) do
      if sent == SEND_BATCH then return end
      to_scan[id] = nil
      scan_family(family, library_generation)
      sent = sent + 1
    end
    if sent > 0 then return end
    work_left = false
  end
  if not next_retry or room.time < next_retry then return end
  for _, req in ipairs(requests) do
    if req.due and room.time >= req.due then
      local read = req.read or query_family
      read(req, library_generation)
      break
    end
  end
  schedule_next_retry()
end

function M.load(callback, retry)
  on_change = callback or function() end
  retry_enabled = retry == true
  start_reload(false)
end

-- Drawing ------------------------------------------------------------

function M.outline(x, y, w, h, t, color)
  gfx.rect(x, y, w, t, color)
  gfx.rect(x, y + h - t, w, t, color)
  gfx.rect(x, y, t, h, color)
  gfx.rect(x + w - t, y, t, h, color)
end

-- gfx.measure, remembered: the same few labels are measured on every
-- redraw. Results are kept by face, then by the size as given, so sizes
-- gfx.measure would round or clamp to one size are only separate entries.
-- face is a face name, or true for bold and false or nil for regular.
-- Dropped when it grows, so changing titles cannot fill it.
local measured, measured_n = {}, 0
function M.measure(text, size, face)
  if face == true then face = "bold" elseif not face then face = "regular" end
  size = size or 18
  local by_face = measured[face]
  if not by_face then
    by_face = {}
    measured[face] = by_face
  end
  local by_size = by_face[size]
  local m = by_size and by_size[text]
  if m then return m[1], m[2] end
  if measured_n >= 256 then
    measured, measured_n, by_size = { [face] = by_face }, 0, nil
    for k in pairs(by_face) do by_face[k] = nil end
  end
  local w, h = gfx.measure(text, size, face)
  if not by_size then
    by_size = {}
    by_face[size] = by_size
  end
  by_size[text] = { w, h }
  measured_n = measured_n + 1
  return w, h
end

-- gfx.text with one reused options table: gfx.text reads it during the call.
local text_opts = {}
function M.text(str, x, y, size, bold, color, max_w, align)
  local o = text_opts
  o.size, o.bold, o.color, o.max_w, o.align = size, bold, color, max_w, align
  gfx.text(str, x, y, o)
end

-- A keyboard's keys as one gfx.rects list and its space bar, kept for each
-- exact x, y, w and h a keyboard was drawn at: marks are redrawn in the same
-- few places, so their keys are computed once per place. Each width keeps
-- an array of places, so a new place allocates no hash table.
local keyboards, keyboards_n = {}, 0   -- w -> { {x, y, h, keys, bar}, ... }
local function keyboard_keys(x, y, w, h)
  local placed = keyboards[w]
  if placed then
    for i = 1, #placed do
      local e = placed[i]
      if e[1] == x and e[2] == y and e[3] == h then return e[4], e[5] end
    end
  end
  -- New places come with a new room size: past 128, start again.
  if keyboards_n >= 128 then keyboards, keyboards_n, placed = {}, 0, nil end
  if not placed then
    placed = {}
    keyboards[w] = placed
  end
  keyboards_n = keyboards_n + 1
  local keys, n = {}, 0
  local rows, cols = 4, 10
  local gap = math.max(2, math.floor(w / 80))
  local kw = (w - gap * (cols + 1)) / cols
  local kh = (h - gap * (rows + 1)) / rows
  for r = 0, rows - 1 do
    local inset = (r % 2) * kw / 3
    for c = 0, cols - 1 do
      local kx = x + gap + c * (kw + gap) + inset
      if kx + kw <= x + w - gap then
        keys[n + 1], keys[n + 2], keys[n + 3], keys[n + 4] = kx, y + gap + r * (kh + gap), kw, kh
        n = n + 4
      end
    end
  end
  local bar = { x + w * 0.25, y + h - gap - kh, w * 0.5, kh }
  placed[#placed + 1] = { x, y, h, keys, bar }
  return keys, bar
end

function M.keyboard(x, y, w, h, key, ground)
  local keys, bar = keyboard_keys(x, y, w, h)
  gfx.rect(x, y, w, h, C.dark)
  gfx.rects(keys, key)
  gfx.rect(bar[1], bar[2], bar[3], bar[4], ground)
end

-- Core icons are asked for on every draw: the launcher keeps the handle,
-- and asking again lets an icon that was still downloading appear.
local function core_icon_handle(core_id, digest)
  if not core_id or not image or not image.core_icon then return nil end
  local handle = image.core_icon(core_id, digest or "")
  if not handle or not handle.ready or handle.err then return nil end
  return handle
end

function M.icon(f)
  local art = f and f.art
  return core_icon_handle(art and art.core_icon, art and art.core_icon_digest)
end

function M.icon_for(core_id)
  local family = systems.family_by_core[core_id or ""]
  if not family then return nil end
  for _, f in ipairs(list) do
    if f.id == family.id then return M.icon(f) end
  end
  return nil
end

local function draw_icon(f, im, x, y, w, h, pad_frac)
  gfx.rect(x, y, w, h, f.art.ground)
  local pad_x = w * pad_frac
  local pad_y = h * pad_frac
  local bw = math.max(1, w - pad_x * 2)
  local bh = math.max(1, h - pad_y * 2)
  local iw, ih = im.w, im.h
  if iw <= 0 or ih <= 0 then return end
  local s = math.min(bw / iw, bh / ih)
  local dw, dh = iw * s, ih * s
  gfx.image(im, x + (w - dw) / 2, y + (h - dh) / 2, dw, dh)
end

-- High-contrast dark ink for fallback monograms across light motif grounds.
local FALLBACK_INK = "#141918"

-- A family's mark: its original hardware icon when present, or its ground,
-- high-contrast short mark, and keyboard motif for fallback families.
function M.mark(f, x, y, w, h)
  local im = M.icon(f)
  if im then
    draw_icon(f, im, x, y, w, h, 0.08)
    return
  end
  local art = f.art
  gfx.rect(x, y, w, h, art.ground)
  local size = math.max(14, math.min(math.floor(h * 0.30), math.floor(w / (#art.mark * 0.62 + 0.5))))
  local tw, th = M.measure(art.mark, size, true)
  local ty = y + h * 0.06
  M.text(art.mark, x + (w - tw) / 2, ty, size, true, FALLBACK_INK)
  local ky = ty + th + h * 0.06
  local kh = math.min(h * 0.32, y + h - ky - h * 0.08)
  if kh < 8 then return end
  local kw = math.min(w * 0.74, kh * 3.2)
  M.keyboard(x + (w - kw) / 2, ky, kw, kh, C.surface, art.ground)
end

-- A family's mark for smaller cards and compact rows: its original hardware
-- icon when present, or high-contrast short mark on the family ground.
function M.plain_mark(f, x, y, w, h, min_size)
  local im = M.icon(f)
  if im then
    draw_icon(f, im, x, y, w, h, 0.06)
    return
  end
  local art = f.art
  gfx.rect(x, y, w, h, art.ground)
  local size = math.max(min_size or 20, math.min(math.floor(h * 0.55), math.floor(w / (#art.mark * 0.62 + 0.5))))
  local tw, th = M.measure(art.mark, size, true)
  -- A theme's own grounds can be dark, so the mark takes an ink that reads.
  M.text(art.mark, x + (w - tw) / 2, y + (h - th) / 2, size, true, M.ink(FALLBACK_INK, art.ground))
end

-- The shared state chip: Ready filled, Unavailable a raised plate with a
-- leading bar, Checking outlined. bg is the surface under an outlined chip.
function M.chip(label, x, y, size, bg)
  local tw, th = M.measure(label, size, true)
  local pad = math.floor(size * 0.55)
  local h = th + math.floor(size * 0.5)
  if label == "Ready" then
    gfx.rect(x, y, tw + pad * 2, h, C.accent)
    M.text(label, x + pad, y + (h - th) / 2, size, true, M.ink(C.on_accent, C.accent))
  elseif label == "Unavailable" then
    gfx.rect(x, y, tw + pad * 2 + 5, h, C.raised)
    gfx.rect(x, y, 5, h, C.dark)
    M.text(label, x + 5 + pad, y + (h - th) / 2, size, true, M.ink(C.text, C.raised))
  else
    M.outline(x, y, tw + pad * 2, h, 2, C.secondary)
    M.text(label, x + pad, y + (h - th) / 2, size, true, M.ink(C.text, bg or C.surface))
  end
end

-- The FES wordmark and a screen name, as Home's header draws them, from the
-- left edge m in a header hd.h high, then the kit's name (room.kit_name()),
-- small and quiet, so several kits on one desk can be told apart.
function M.header(m, hh, title)
  gfx.rect(0, hh - 2, room.width, 2, C.divider)
  local bar = math.floor(hh * 0.11)
  local my = math.floor((hh - bar * 4) / 2)
  gfx.rect(m, my, bar * 3, bar, C.accent)
  gfx.rect(m, my + bar * 1.5, bar * 3, bar, C.accent)
  gfx.rect(m, my + bar * 3, bar * 1.6, bar, C.accent)
  local fw, th = M.measure("FES", 28, true)
  M.text("FES", m + bar * 3 + 12, (hh - th) / 2, 28, true, M.ink(C.text, C.background))
  local fx = m + bar * 3 + 12 + fw + 18
  gfx.rect(fx, hh * 0.3, 2, hh * 0.4, C.divider)
  local tw, rh = M.measure(title, 22)
  M.text(title, fx + 18, (hh - rh) / 2, 22, nil, M.ink(C.text, C.background))
  local kit = room.kit_name()
  if kit ~= "" then
    local _, kh = M.measure(kit, 16)
    M.text(kit, fx + 18 + tw + 16, (hh - kh) / 2 + 2, 16, nil, M.ink(C.secondary, C.background, true))
  end
end

return M
