-- Installed playable systems, from each core's saved catalog entry
-- (room.core_presentations, in catalog order). Package manifests remain the
-- authority for admission, media size and launch support; these labels guide
-- navigation. model is the short name Home lists under a family. drive names
-- the disk drive and facts are the fixed things the core screen lists; both
-- are display text only. shelf says the core screen offers "Your disks".
-- An installed computer without a catalog presentation gets a bare row
-- (add_bare, from Home's kit.cores read); other cores without one are not
-- listed here, and row/family below stand in for them.
--
-- Families organize the workbench: a family is the catalog family_id and
-- family_label, except that each arcade core is a family of its own
-- (name_board). Each variant retains its real core ID; this never changes
-- package, media or expansion compatibility.
--
-- Held-back cores are left out unless the launcher shows all
-- cores (room.core_shown).
local M = {rows={}, by_id={}, families={}, family_by_core={}}
-- bare: installed computers (kit.cores rows with the fes.computer ABI) that
-- have no catalog presentation, core id -> name. They get a row and a family
-- of their own after the presented ones, so they keep a computer tile and
-- computer screens rather than falling to the console browser.
local bare = {}

local function clear(t) for k in pairs(t) do t[k] = nil end end

local by_family = {}
-- A catalog presentation may name no mark (MiSTer ports have none yet); the
-- tiles then show the core id's short name, as extra cores do: mister.nes
-- reads NES and mister.fes-pce reads PCE.
function M.default_mark(id)
  local short = string.gsub(string.gsub(id or "", "^%a+%.", ""), "^fes%-", "")
  return short ~= "" and string.upper(string.sub(short, 1, 4)) or "CORE"
end

-- An arcade core is one board, picked by its name, so each gets a family of
-- its own although the catalog files them all under one "arcade" family. Its
-- name is the catalog label without the "(arcade)" that tells a board from a
-- computer in Get More.
local function name_board(row)
  row.model = row.model or string.gsub(row.label or row.id, "%s*%(arcade%)$", "")
  if type(row.mark) ~= "string" or row.mark == "" then
    row.mark = string.upper(string.sub(string.gsub(row.model, "%W", ""), 1, 4))
  end
end

local function add(row)
  local board = row.core_class == "arcade"
  if board then name_board(row) end
  if type(row.mark) ~= "string" or row.mark == "" then row.mark = M.default_mark(row.id) end
  M.rows[#M.rows+1] = row
  M.by_id[row.id] = row
  local group_id = not board and row.family_id or row.id
  local family = by_family[group_id]
  if not family then
    family = {id=group_id, label=board and row.model or row.family_label or row.label, arcade=board, variants={}}
    M.families[#M.families+1] = family
    by_family[group_id] = family
  end
  family.variants[#family.variants+1] = row
  M.family_by_core[row.id] = family
end

local function bare_row(id, name)
  if not name or name == "" then name = room.core_name(id) end
  return {id=id, label=name, mark=name, model=name}
end

-- refresh rebuilds every table in place from room.core_presentations(), so
-- a core installed while a room was open (Get More) appears once the room
-- refreshes. Holders of these tables see the new contents. It reports
-- whether anything changed; an unchanged catalog costs one call.
-- M.generation counts the rebuilds, so a holder can tell its copy is stale.
local seen_version, bare_changed = nil, true
M.generation = 0
function M.refresh()
  local version = room.core_presentations_version()
  if version == seen_version and not bare_changed then return false end
  seen_version, bare_changed = version, false
  M.generation = M.generation + 1
  clear(M.rows); clear(M.by_id); clear(M.families); clear(M.family_by_core); clear(by_family)
  for _, row in ipairs(room.core_presentations()) do
    if room.core_shown(row.id) then add(row) end
  end
  local extra = {}
  for id in pairs(bare) do
    if not M.by_id[id] and room.core_shown(id) then extra[#extra+1] = id end
  end
  table.sort(extra)
  for _, id in ipairs(extra) do add(bare_row(id, bare[id])) end
  return true
end

-- stale reports whether the installed cores' catalog entries changed since
-- the last refresh. It digests them all, so ask seldom, not every frame.
function M.stale()
  return room.core_presentations_version() ~= seen_version
end

-- add_bare records an installed computer with no presentation. It reports
-- whether the tables changed.
function M.add_bare(id, name)
  if M.by_id[id] or bare[id] ~= nil then return false end
  bare[id] = name or ""
  bare_changed = true
  M.refresh()
  return M.by_id[id] ~= nil
end

-- row and family never fail: a core with no row gets a bare one named by
-- room.core_name and a family of its own.
function M.row(id)
  return M.by_id[id] or bare_row(id)
end
function M.family(id)
  local found = M.family_by_core[id]
  if found then return found end
  local row = M.row(id)
  return {id=id, label=row.label, variants={row}}
end

-- floppy_name names the drive behind a floppy slot (unit 1 or 2) of a row's
-- machine: DF0: and DF1: where it takes Amiga disks, otherwise A: and B:.
function M.floppy_name(row, unit)
  if row.adf then return unit == 2 and "Floppy DF1:" or "Floppy DF0:" end
  return unit == 2 and "Floppy B:" or "Floppy A:"
end

-- title_line is a game's title with its region, unless the title names that
-- region in brackets itself, as file names such as "Game (Europe)" do.
function M.title_line(g)
  local title, region = g.title or g.id, g.region or ""
  if region == "" then return title end
  for tag in title:gmatch("%b()") do
    if tag:lower():find(region:lower(), 1, true) then return title end
  end
  return title .. " (" .. region .. ")"
end

M.refresh()

-- by_core says whether a family's games are told by core id: the arcade
-- ports share the system "arcade". A board with a system to itself (Sega
-- Model 3) plays every game of it, as a console does.
function M.by_core(f)
  return f.arcade and f.variants[1].system == "arcade"
end

return M
