-- The Play-on list for one game: its releases across systems, each paired
-- with the installed core it runs on, plus the player's last pick.
--
-- play_on.load(game_key, fn(rows, err)) reads library.releases and pairs
-- each release with a core from room.core_presentations(): a core-package
-- release names its core_id; an arcade game whose MRA the host has read
-- (arcade_core) pairs with that core only; any other release pairs with
-- every installed core that plays the release's system (`systems`). Rows are
-- {game, core_id, system, label, model, origin, origin_name, port, ready, word}, FES
-- native cores before ports, then by label. origin_name is the project the
-- core comes from, "" when unknown. A release is Ready when the
-- library can launch it, or when it is a kit cartridge (kit_cartridge) paired
-- with an installed core that boots a cartridge. A release needing manual
-- setup can have a setup label instead of Unavailable. It stays unready
-- until the host checks the selection at Play.
--
-- play_on.default(rows) is the row to pre-select: the core last picked for
-- the system most recently picked from, else a Ready core remembered for
-- another listed system, else the first Ready row, else the first row. play_on.pick(row) remembers a pick in this room's store.
--
-- play_on.update() and play_on.expire() keep a shown list true while cores
-- are installed or removed; see them below.

local M = {}

-- cores_for indexes the installed cores by id, and by each system among
-- releases that they play.
local function cores_for(releases)
  local by_id, by_system = {}, {}
  for _, game in ipairs(releases) do by_system[game.system or ""] = {} end
  for _, c in ipairs(room.core_presentations()) do
    by_id[c.id] = c
    local played = c.systems
    for i = 1, #played do
      local list = by_system[played[i]]
      if list then list[#list + 1] = c end
    end
  end
  return by_id, by_system
end

-- carts: core ids of installed kit cores that boot one cartridge image
-- (kit.cores `cartridge`), read at most every CARTS_EVERY seconds, and only
-- when a loaded game has a kit cartridge. nil until read, or where the room
-- has no kit. carts_waiting holds the loads to run again once the list now
-- being read is in. carts_changed is true from a read that found other cores
-- until update() reports it.
local carts, carts_at, carts_waiting, carts_changed = nil, nil, nil, false
local CARTS_EVERY = 30

-- system_name is what a player calls a system no installed core names.
local function system_name(id)
  local label = id ~= "" and room.system_label(id) or ""
  return label ~= "" and label or id
end

local function row_for(game, core, system)
  -- A scanned cartridge on a kit plays on its system's installed core when
  -- that core boots a cartridge image.
  local ready = game.launchable == true or (core ~= nil and game.kit_cartridge == true and carts ~= nil and carts[core.id] == true)
  local origin = core and core.origin or ""
  return {
    game = game,
    core_id = core and core.id or (game.core_id or ""),
    system = system,
    label = core and (core.family_label or core.label) or system_name(game.system or ""),
    model = core and (core.model or core.label) or "",
    origin = origin,
    origin_name = core and core.origin_name or "",
    port = origin == "mister-port",
    ready = ready,
    word = ready and "Ready" or game.setup_label or "Unavailable",
  }
end

-- M.rows builds the pairs without reading the library; load uses it.
function M.rows(releases)
  releases = releases or {}
  local by_id, by_system = cores_for(releases)
  local rows, order = {}, {}
  for i, game in ipairs(releases) do
    order[game] = i
    if game.core_id and game.core_id ~= "" then
      local core = by_id[game.core_id]
      rows[#rows + 1] = row_for(game, core, core and core.system or game.system or "")
    else
      local matched = by_system[game.system or ""]
      local named = game.arcade_core
      if named ~= nil and named ~= "" then
        -- An arcade game's MRA names the one core that plays it; the other
        -- arcade cores play their own sets.
        matched = by_id[named] and { by_id[named] } or {}
      end
      if #matched == 0 then
        rows[#rows + 1] = row_for(game, nil, game.system or "")
      end
      for _, core in ipairs(matched) do
        rows[#rows + 1] = row_for(game, core, game.system or "")
      end
    end
  end
  table.sort(rows, function(a, b)
    if a.port ~= b.port then return not a.port end
    if a.label ~= b.label then return a.label < b.label end
    -- Keep selectable cards ahead of the archive and preserve region preference.
    local a_setup, b_setup = a.game.setup_label ~= nil, b.game.setup_label ~= nil
    if a_setup ~= b_setup then return a_setup end
    if a_setup and a.game ~= b.game then return order[a.game] < order[b.game] end
    if a.model ~= b.model then return a.model < b.model end
    return (a.game.id or "") < (b.game.id or "")
  end)
  return rows
end

local function same_set(a, b)
  if a == nil or b == nil then return a == b end
  for id in pairs(a) do if not b[id] then return false end end
  for id in pairs(b) do if not a[id] then return false end end
  return true
end

local function carts_due()
  return kit ~= nil and kit.cores ~= nil and not (carts_at and room.time - carts_at < CARTS_EVERY)
end

-- read_carts reads the list, then runs the loads that waited for it. A read
-- that fails leaves the last list in place until the next one.
local function read_carts()
  carts_at, carts_waiting = room.time, {}
  kit.cores(function(list, err)
    if not err then
      local set = {}
      for _, c in ipairs(list or {}) do
        if c.cartridge then set[c.core_id] = true end
      end
      if not same_set(carts, set) then carts, carts_changed = set, true end
    end
    local waiting = carts_waiting
    carts_waiting = nil
    for _, fn in ipairs(waiting) do fn() end
  end)
end

-- carts_ready reports whether rows can be made from carts now. Else it reads
-- the list, or joins the read in flight, and calls again() when that ends.
local function carts_ready(again)
  if not carts_waiting then
    if not carts_due() then return true end
    read_carts()
  end
  carts_waiting[#carts_waiting + 1] = again
  return false
end

-- M.expire makes the next load or update read the kit's cores again.
function M.expire()
  if carts_at then carts_at = room.time - CARTS_EVERY end
end

-- M.update is for a room that keeps rows on show: call it from update(). Once
-- a kit cartridge was loaded it rereads the kit's cores every CARTS_EVERY
-- seconds. It returns true when they changed: load the rows shown again.
function M.update()
  if carts_at and not carts_waiting and carts_due() then read_carts() end
  local changed = carts_changed and not carts_waiting
  if changed then carts_changed = false end
  return changed
end

local function has_kit_cartridge(releases)
  for _, game in ipairs(releases) do
    if game.kit_cartridge then return true end
  end
  return false
end

function M.load(game_key, fn)
  library.releases(game_key, function(releases, err)
    if err then
      fn({}, err)
      return
    end
    -- A load that waited reads its releases again, so a page of games makes
    -- each game's rows in a callback of its own.
    if has_kit_cartridge(releases) and not carts_ready(function() M.load(game_key, fn) end) then return end
    fn(M.rows(releases), nil)
  end)
end

local function picks()
  local saved = store.get("play_on", {})
  if type(saved) ~= "table" then saved = {} end
  if type(saved.by_system) ~= "table" then saved.by_system = {} end
  return saved
end

function M.default(rows)
  if not rows or #rows == 0 then return nil end
  local saved = picks()
  local function find(system)
    local core_id = saved.by_system[system]
    if not core_id then return nil end
    for _, row in ipairs(rows) do
      if row.system == system and row.core_id == core_id then return row end
    end
    return nil
  end
  local row = saved.last_system and find(saved.last_system)
  if row then return row end
  -- Another system's remembered core only wins while it is Ready.
  for _, r in ipairs(rows) do
    local remembered = find(r.system)
    if remembered and remembered.ready then return remembered end
  end
  for _, r in ipairs(rows) do
    if r.ready then return r end
  end
  return rows[1]
end

function M.pick(row)
  if not row or row.system == "" or row.core_id == "" then return end
  local saved = picks()
  saved.by_system[row.system] = row.core_id
  saved.last_system = row.system
  store.set("play_on", saved)
end

return M
