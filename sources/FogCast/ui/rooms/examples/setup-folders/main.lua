-- First-run setup, guided path: where are your games? Three ways in, side
-- by side, all usable together (#1346 library redesign):
--
--   * From a computer or phone: the FES's games page, as a QR code, its
--     address and PIN, with the games that have arrived so far.
--   * On a network share: the file servers FES found by itself and the
--     shares already added. Pick one, then a folder on it.
--   * On a USB drive: a plugged-in drive shows up by itself.
--
-- A folder is picked once, even when it holds a folder per system: it
-- becomes one of FES's games places (library.add_place), and FES finds the
-- systems in it, scans them and keeps them in step by itself. The scanning
-- screen follows that; the Found screen then lists what it found, system by
-- system, with what each system still needs. Pick your systems comes next
-- with those systems ticked. FES only reads these folders; it never moves,
-- renames or creates files.
--
-- Typing is for phones: a share that wants a name and password says so and
-- points at the games page's Network share tab. Y opens on-screen keys for
-- those with no phone or computer to hand.

local F = require "families"
local S = require "setup"
local retro = require "retro"
local systems = require "systems"

local POLL_EVERY = 2.5   -- seconds between host reads on the cards and Found
local FIND_EVERY = 20    -- seconds between looks for file servers
local ROW_H, ROW_GAP = 26, 4

-- What the screen shows: "ways" (the three cards), "shares" (a server's
-- shares), "browse" (folders on a share or drive), "keys" (on-screen
-- keys), "scanning", "found" and "bios" (the BIOS folders).
local screen = "ways"
local generation = 0
local note = ""          -- an error or notice in place of the subtitle
local busy = false       -- a save or mount is under way
local picked = nil       -- the folder picked last, while FES looks through it
local after_pick = ""    -- what to know about that folder, for the Found screen

local function changed() generation = generation + 1 end

-- Host facts, refreshed while the screen is open.
local libraries = {}
local scan = { running = false, by_system = {} }
local shares = { known = false, supported = true, unavailable = false, list = {} }
local servers, finding, found_once, find_wait = {}, false, false, 0
local drives = { known = false, unavailable = false, list = {} }
local places, offers = {}, {} -- the folders FES looks through, and ones it could
local reading = {}       -- which polls are in flight
local poll_wait = 0

-- Catalog facts for the Found screen: the name of each core's own system, and
-- the systems whose games a core there plays.
local catalog_labels, catalog_plays, catalog_read = {}, {}, false

-- Focus on the cards: col 1 is the computer-or-phone card, 2 the network
-- share card, 3 the USB card, 4 the button row; at is the item or button.
-- Focus opens on the button row, so A carries on as on every setup step;
-- Up reaches the cards.
local col, at = 4, 1

-- The open server (shares screen), folder (browse) and keys.
local srv = nil
local br = nil
local keys = nil
local found_at = 1        -- Found's focus: a row, or past the rows a button
local found_moved = false -- until the player moves it: the first button, which goes on
local scan_wait = 0
local polling_scan = false

-- The BIOS folder picker: the "bios" screen lists the shared BIOS folders
-- FES reads and the shares named BIOS it could open. With bios_mode set, the
-- ways, shares and browse screens pick a BIOS folder instead of games.
local bios = { folders = {}, offers = {}, loaded = false }
local bios_mode = false
local bios_at = 1

-- 1422 -> "1,422".
local function thousands(n)
  local s = tostring(math.floor(n or 0))
  local out = s:reverse():gsub("(%d%d%d)", "%1,"):reverse()
  return (out:gsub("^,", ""))
end

local function plural(n, one, many)
  if n == 1 then return "1 " .. one end
  return thousands(n) .. " " .. (many or (one .. "s"))
end

-- A host error in words: "host API 502 SOURCE_UNAVAILABLE: no answer"
-- reads "no answer".
local function said(err)
  local s = tostring(err or "")
  s = s:gsub("^host API %d+ [%u_]+: ", ""):gsub("^host API status %d+$", "The FES didn't answer.")
  -- A request that ran out of time says so in Go's words.
  if s:find("deadline exceeded", 1, true) or s:find("Client.Timeout", 1, true) then
    return "That took too long to answer. Check that the network share or drive is still on, then try again."
  end
  return s
end

local function server_name(address)
  for _, s in ipairs(servers) do
    if s.address == address and (s.name or "") ~= "" then return s.name end
  end
  return address or ""
end

-- Where a path is, in words: a share's server and name, a drive's label,
-- or this FES's card, then the folders below it.
local FAT_GAMES = "/media/fat/games"
local function place_name(path)
  path = path or ""
  local function below(base, name)
    if path == base then return name end
    if path:sub(1, #base + 1) == base .. "/" then
      return name .. " › " .. path:sub(#base + 2):gsub("/", " › ")
    end
  end
  for _, sh in ipairs(shares.list) do
    if (sh.path or "") ~= "" then
      local name = below(sh.path, server_name(sh.server) .. " › " .. (sh.share or ""))
      if name then return name end
    end
  end
  for _, d in ipairs(drives.list) do
    if (d.path or "") ~= "" then
      local name = below(d.path, (d.label ~= "" and d.label) or "USB drive")
      if name then return name end
    end
  end
  local name = below(FAT_GAMES, "this FES's card")
  if name then return name end
  return path
end

local function system_label(sys)
  for _, row in ipairs(systems.rows) do
    if row.system == sys then return row.family_label or row.label or sys end
  end
  if (catalog_labels[sys] or "") ~= "" then return catalog_labels[sys] end
  local known = room.system_label(sys)
  if known ~= "" then return known end
  return string.upper(sys)
end

local function system_installed(sys)
  for _, row in ipairs(systems.rows) do
    for _, played in ipairs(row.systems or {}) do
      if played == sys then return true end
    end
  end
  return false
end

local function inside(base, path)
  return path == base or path:sub(1, #base + 1) == base .. "/"
end

-- The games place that path is in: the innermost one.
local function place_of(path)
  local best
  for _, p in ipairs(places) do
    if inside(p.path, path) and (not best or #p.path > #best.path) then best = p end
  end
  return best
end

local function being_listed(place)
  return place ~= nil and (place.state == "waiting" or place.state == "listing")
end

-- What FES found in path, a folder in place: {systems, left, no_core}.
local function found_in(place, path)
  local function whole(rel) return (rel == "" or rel == ".") and place.path or place.path .. "/" .. rel end
  local out = { systems = 0, left = {}, no_core = {} }
  for _, m in ipairs(place.systems or {}) do
    local at_path = whole(m.path)
    if inside(path, at_path) or inside(at_path, path) then out.systems = out.systems + 1 end
  end
  for _, l in ipairs(place.left or {}) do
    if inside(path, whole(l.path)) then out.left[#out.left + 1] = { path = whole(l.path), system = l.system or "", files = l.files or 0, types = l.types or {} } end
  end
  for _, n in ipairs(place.no_core or {}) do
    if inside(path, whole(n.path)) then out.no_core[#out.no_core + 1] = n.name end
  end
  table.sort(out.left, function(a, b) return a.files > b.files end)
  return out
end

-- A system's mark: its family's art, or its name on the system's colour.
local function system_art(sys)
  for _, row in ipairs(systems.rows) do
    if row.system == sys then
      local fam = systems.family_by_core[row.id]
      for _, f in ipairs(F.list) do
        if fam and f.id == fam.id then return f end
      end
    end
  end
  return { id = sys, label = sys, variants = {}, art = { mark = string.upper(sys:sub(1, 3)), ground = F.ground(nil, sys) } }
end

-- The systems with games, most games first.
local function games_by_system()
  local list, total = {}, 0
  for sys, st in pairs(scan.by_system or {}) do
    local n = st.games or 0
    if n > 0 then
      list[#list + 1] = { system = sys, games = n, unrecognised = st.unrecognised or 0 }
      total = total + n
    end
  end
  table.sort(list, function(a, b)
    if a.games ~= b.games then return a.games > b.games end
    return a.system < b.system
  end)
  return list, total
end

-- The scan's folders per system: what it reads now, then what it has read,
-- then what waits.
local SCAN_ORDER = { scanning = 1, done = 2, waiting = 4 }
local function scan_progress_rows()
  local list = {}
  for sys, st in pairs(scan.by_system or {}) do
    local detail = "Waiting"
    if st.state == "scanning" then
      detail = (st.checked or 0) > 0 and (thousands(st.checked) .. (st.checked == 1 and " file" or " files") .. " so far") or "Listing its files…"
    elseif st.state ~= "waiting" then
      detail = thousands(st.games) .. (st.games == 1 and " game" or " games")
    end
    list[#list + 1] = { system = sys, order = SCAN_ORDER[st.state] or 3, detail = detail }
  end
  table.sort(list, function(a, b)
    if a.order ~= b.order then return a.order < b.order end
    return a.system < b.system
  end)
  return list
end

local function unsorted_count()
  local n = 0
  for _, st in pairs(scan.by_system or {}) do n = n + (st.unrecognised or 0) end
  return n
end

------------------------------------------------------------------------
-- The cards' items and buttons.

local function share_items()
  local items, known = {}, {}
  for _, sh in ipairs(shares.list) do
    items[#items + 1] = { kind = "share", share = sh }
    known[sh.server or ""] = true
  end
  for _, s in ipairs(servers) do
    items[#items + 1] = { kind = "server", server = s }
  end
  return items
end

-- Settings › Games folders › Change folder: the games folder this screen
-- picks a new place for, or nil. Without an id it picks one more folder for
-- that system.
local function replacing()
  local st = room.setup_status() or {}
  if (st.replace_system or "") == "" then return nil end
  return { id = st.replace_id or "", system = st.replace_system or "", root = st.replace_root or "" }
end

local function drive_items()
  local items = {}
  -- Changing a folder may move it back onto the card, and a BIOS folder can
  -- be on the card too.
  if replacing() or bios_mode then items[1] = { kind = "card" } end
  for _, d in ipairs(drives.list) do
    if d.present ~= false then items[#items + 1] = { kind = "drive", drive = d } end
  end
  return items
end

-- Outside setup this is Settings › Games folders: Done hands back to
-- Settings instead of going on to the next step.
local function in_setup()
  return ((room.setup or {}).id or "") ~= ""
end

local DONE = { label = "Done", action = "games_places_done" }

-- Settings › Firmware opens this screen as the BIOS folder picker alone.
local function bios_only()
  return ((room.setup_status() or {}).pick or "") == "bios"
end

local BIOS_BUTTON = { label = "BIOS files", op = "bios" }

local function have_games()
  local _, total = games_by_system()
  return total > 0 or #libraries > 0
end

-- FES is still looking through the picked folder, or scanning.
local function looking()
  return scan.running or (picked ~= nil and being_listed(place_of(picked)))
end

local function way_buttons()
  if bios_mode then return { { label = "Back", op = "bios" } } end
  -- Changing one folder: leaving keeps the folder it had.
  if replacing() then return { { label = "Cancel", action = "games_places_done" } } end
  local list = {}
  if have_games() then list[#list + 1] = { label = in_setup() and "Continue" or "See what FES found", op = "found" } end
  list[#list + 1] = in_setup() and { label = "Skip for now", action = "setup_continue" } or DONE
  -- Folders picked one by one that sit in the same folder: FES can keep the
  -- whole of it in step.
  if offers[1] then
    local name = place_name(offers[1])
    if #name > 40 then name = name:match("([^›]+)$"):gsub("^%s+", "") end
    list[#list + 1] = { label = "Use all of " .. name, op = "offer" }
  end
  return list
end

local function column(c)
  if c == 2 then return share_items() end
  if c == 3 then return drive_items() end
  if c == 4 then return way_buttons() end
  return { { kind = "page" } }
end

local function found_buttons()
  if not in_setup() then
    return { DONE, { label = "Add more games", op = "ways" }, BIOS_BUTTON }
  end
  local need = false
  for _, row in ipairs((games_by_system())) do
    if not system_installed(row.system) then need = true end
  end
  if need then
    return {
      { label = "Get the missing systems", action = "setup_continue" },
      { label = "Not now", action = "setup_skip_systems" },
      { label = "Add more games", op = "ways" },
      BIOS_BUTTON,
    }
  end
  return {
    { label = "Continue", action = "setup_continue" },
    { label = "Add more games", op = "ways" },
    BIOS_BUTTON,
  }
end

local function bios_rows()
  local rows = {}
  for _, f in ipairs(bios.folders) do rows[#rows + 1] = { folder = f } end
  for _, o in ipairs(bios.offers) do rows[#rows + 1] = { offer = o } end
  return rows
end

local function bios_buttons()
  return { { label = "Pick a folder", op = "pick_bios" }, bios_only() and DONE or { label = "Back", op = "bios_back" } }
end

local function found_rows()
  local rows = {}
  for _, g in ipairs((games_by_system())) do rows[#rows + 1] = g end
  local loose = unsorted_count()
  if loose > 0 then rows[#rows + 1] = { system = "", unsorted = loose } end
  return rows
end

local function list_rows()
  if screen == "shares" and srv then
    local rows = {}
    for _, name in ipairs(srv.shares or {}) do rows[#rows + 1] = { name = name } end
    return rows
  end
  if screen == "browse" and br then
    local rows = {}
    if br.path ~= br.base then rows[#rows + 1] = { up = true } end
    for _, f in ipairs((br.listing and br.listing.folders) or {}) do rows[#rows + 1] = { folder = f } end
    return rows
  end
  return {}
end

local function screen_buttons()
  if screen == "ways" then return way_buttons() end
  if screen == "found" then return found_buttons() end
  if screen == "bios" then return bios_buttons() end
  if screen == "scanning" then return { in_setup() and { label = "Continue", action = "setup_continue" } or DONE } end
  if screen == "browse" then
    local label = (replacing() or {}).id ~= "" and replacing() and "Use this folder instead" or "Use this folder"
    if bios_mode then label = "Use this folder for BIOS files" end
    return { { label = label, op = "use" }, { label = "Back", op = "back" } }
  end
  if screen == "shares" then return { { label = "Back", op = "back" } } end
  return {}
end

-- list_at is the focus on the shares and browse screens: a row, or past the
-- rows a button.
local list_at = 1

------------------------------------------------------------------------
-- Publishing what A does.

local function publish()
  -- Modal gives B to the room. On the BIOS picker alone it leaves the room.
  room.modal(screen ~= "ways" and not (screen == "bios" and bios_only()))
  local b
  if screen == "ways" then
    col = math.max(1, math.min(col, 4))
    local items = column(col)
    if #items == 0 then
      col = (col == 3 or col == 2) and 4 or col
      items = column(col)
    end
    at = math.max(1, math.min(at, #items))
    if col == 4 then b = items[at] end
  elseif screen == "found" then
    local rows, list = found_rows(), found_buttons()
    if not found_moved then found_at = #rows + 1 end
    found_at = math.max(1, math.min(found_at, #rows + #list))
    if found_at <= #rows and in_setup() then
      local row = rows[found_at]
      destination.set{ kind = "action", action = "games_folders", system = row.system, label = "Change folder", status = row.system ~= "" and system_label(row.system) or "Not sorted" }
      return
    end
    b = list[found_at - #rows]
  elseif screen == "scanning" then
    b = screen_buttons()[1]
  elseif screen == "bios" then
    local rows, list = bios_rows(), bios_buttons()
    bios_at = math.max(1, math.min(bios_at, #rows + #list))
    b = list[bios_at - #rows]
  elseif screen == "shares" or screen == "browse" then
    local n = #list_rows() + #screen_buttons()
    list_at = math.max(1, math.min(list_at, n))
  end
  if b and b.action then
    destination.set{ kind = "action", action = b.action, label = b.label, status = b.label }
  else
    destination.clear()
  end
end

------------------------------------------------------------------------
-- Host reads.

local function read_shares()
  if reading.shares then return end
  reading.shares = true
  library.network_shares(function(res, err)
    reading.shares = false
    if err then
      shares.known, shares.unavailable = true, true
    else
      shares.known, shares.unavailable = true, false
      shares.supported = res.supported == true
      shares.list = res.shares or {}
    end
    changed(); publish()
  end)
end

local function read_drives()
  if reading.drives then return end
  reading.drives = true
  library.usb_drives(function(list, err)
    reading.drives = false
    if err then
      drives.known, drives.unavailable = true, true
    else
      drives.known, drives.unavailable, drives.list = true, false, list or {}
    end
    changed(); publish()
  end)
end

local function read_scan()
  if reading.scan then return end
  reading.scan = true
  library.scan_status(function(sc, err)
    reading.scan = false
    if not err and sc then scan = sc end
    changed(); publish()
  end)
end

local function took_places(res)
  places, offers = res.places or {}, res.offers or {}
end

-- A host without games places answers an error: nothing to follow or offer.
local function read_places()
  if reading.places then return end
  reading.places = true
  library.places(function(res, err)
    reading.places = false
    if not err and res then took_places(res) end
    changed(); publish()
  end)
end

-- library.bios: the shared BIOS folders, and with_offers the shares named
-- BIOS on the open shares' servers, which takes a moment.
local function read_bios(with_offers)
  if reading.bios then return end
  reading.bios = true
  library.bios({ offers = with_offers }, function(res, err)
    reading.bios = false
    bios.loaded = true
    local before = #bios_rows()
    if err or not res then
      bios.err = said(err or "FES didn't answer.")
    else
      bios.err = nil
      bios.folders = res.folders or {}
      if with_offers then bios.offers = res.offers or {} end
    end
    -- Keep the focus on the same button when rows come or go above it.
    local after = #bios_rows()
    if bios_at > before then
      bios_at = bios_at + after - before
    elseif bios_at > after then
      bios_at = math.max(1, after)
    end
    changed(); publish()
  end)
end

local function find_servers()
  if finding or not shares.supported or shares.unavailable then return end
  finding = true
  changed()
  library.find_servers(function(list, err)
    finding, found_once = false, true
    if not err then servers = list or {} end
    changed(); publish()
  end)
end

local function read_folders(after)
  library.folders_state(function(state, err)
    if not err and state then
      libraries = state.libraries or {}
      if state.scan then scan = state.scan end
    end
    changed(); publish()
    if after then after() end
  end)
end

local function read_catalog()
  if catalog_read then return end
  catalog_read = true
  catalog.snapshot(false, function(snap, err)
    if err or not snap then return end
    for _, c in ipairs(snap.cores or {}) do
      local sys = c.system or ""
      if sys ~= "" and not catalog_labels[sys] then
        catalog_labels[sys] = (c.family_label ~= "" and c.family_label) or c.label or sys
      end
      for _, played in ipairs(c.systems) do catalog_plays[played] = true end
    end
    changed(); publish()
  end)
end

------------------------------------------------------------------------
-- Moving between screens.

local function go(to)
  screen = to
  note = ""
  list_at = 1
  if to == "found" then
    found_moved = false
    systems.refresh()
    read_catalog()
  end
  changed(); publish()
end

local function open_folder(title, base, path, signed_in)
  br = { title = title, base = base, path = path or base, signed_in = signed_in, loading = true }
  go("browse")
  local want = br
  library.browse(br.path, function(listing, err)
    if br ~= want then return end
    br.loading = false
    if err then
      br.err = said(err)
    else
      br.listing = listing
    end
    changed(); publish()
  end)
end

local function browse_to(path)
  open_folder(br.title, br.base, path, br.signed_in)
end

-- Change folder: the picked folder takes the place of that one, for the
-- same system; then back to Settings, where its scan shows.
local function replace_folder(path, r)
  busy = true
  note = "Saving…"
  changed(); publish()
  library.folders_state(function(state, state_err)
    if state_err or not state then
      busy = false
      note = said(state_err or "Can't read the games folders right now.")
      changed(); publish()
      return
    end
    local roots, found = {}, false
    for _, lib in ipairs(state.libraries or {}) do
      if lib.id == r.id then
        found = true
        roots[#roots + 1] = { id = lib.id, system = lib.system, root = path }
      else
        roots[#roots + 1] = { id = lib.id, system = lib.system, root = lib.root }
      end
    end
    if not found then roots[#roots + 1] = { system = r.system, root = path } end
    library.save_folders(roots, function(_, save_err)
      busy = false
      if save_err then
        note = said(save_err)
        changed(); publish()
        return
      end
      rooms.back()
    end)
  end)
end

-- The files FES found no system for: "3,696 files (.zip, .adf)", or nil.
local function left_files(left)
  local n, types, have = 0, {}, {}
  for _, l in ipairs(left) do
    if l.system == "" then
      n = n + l.files
      for _, ext in ipairs(l.types) do
        if #types < 3 and not have[ext] then have[ext] = true; types[#types + 1] = ext end
      end
    end
  end
  if n == 0 then return nil end
  return plural(n, "file") .. " (" .. table.concat(types, ", ") .. ")", types
end

-- What a system's own folder holds that its core can't use.
local function unreadable_words(left)
  local first, more = nil, 0
  for _, l in ipairs(left) do
    if l.system ~= "" then
      if first then more = more + 1 else first = l end
    end
  end
  if not first then return "" end
  return "FES can't read " .. table.concat(first.types, ", ") .. " files for " .. system_label(first.system) .. " (" .. plural(first.files, "file") .. " in " .. place_name(first.path) ..
    (more > 0 and (", and " .. plural(more, "other folder")) or "") .. ").  "
end

local function no_core_words(names)
  if #names == 0 then return "" end
  local shown = {}
  for i = 1, math.min(3, #names) do shown[i] = names[i] end
  return "FES has no core yet for " .. table.concat(shown, ", ") .. (#names > 3 and (" and " .. (#names - 3) .. " more") or "") .. ".  "
end

-- Why a folder gave no games. A ZIP says nothing about its system, so
-- only a folder's name places it.
local function no_games_words(path, found)
  local words = unreadable_words(found.left) .. no_core_words(found.no_core)
  local files, types = left_files(found.left)
  if files then
    words = words .. "FES can't tell the system of " .. files .. " in " .. place_name(path) .. "."
    for _, ext in ipairs(types) do
      if ext == ".zip" then return "No games added: " .. words .. " ZIPs need a folder named for a system FES knows, like NES." end
    end
  end
  if words ~= "" then return "No games added: " .. words end
  return "There are no game files in " .. place_name(path) .. " yet. Try another folder."
end

-- FES has been through the picked folder: say what it holds.
local function finish_pick()
  local path = picked
  picked = nil
  local place = path and place_of(path)
  if not place then go("found") return end
  local found = found_in(place, path)
  local away = place.state == "offline"
  if found.systems == 0 then
    go(br and br.path == path and "browse" or "ways")
    note = away and (place_name(path) .. " stopped answering. Check that it is still on; FES tries again by itself.") or no_games_words(path, found)
    changed(); publish()
    return
  end
  local files = left_files(found.left)
  after_pick = (away and (place_name(path) .. " stopped answering part way; FES goes on when it is back.  ") or "") ..
    (files and ("FES left out " .. files .. " in " .. place_name(path) .. ": it can't tell their system.  ") or "") ..
    unreadable_words(found.left) .. no_core_words(found.no_core)
  read_folders()
  go("found")
end

-- Use this folder: it becomes a games place, and FES does the rest.
local function add_place(path)
  if busy then return end
  busy = true
  note = "Adding " .. place_name(path) .. "…"
  changed(); publish()
  library.add_place(path, function(res, err)
    busy = false
    if err or not res then
      note = said(err or "FES didn't answer.")
      changed(); publish()
      return
    end
    took_places(res)
    picked, after_pick = path, ""
    go("scanning")
  end)
end

-- The BIOS screen, with what FES reads now.
local function open_bios()
  bios_mode, bios_at = false, 1
  go("bios")
  read_bios(true)
end

local function choose_bios_folder(path)
  if busy then return end
  busy = true
  note = "Adding " .. place_name(path) .. "…"
  changed(); publish()
  library.choose_bios(path, function(res, err)
    busy = false
    if err or not res then
      note = said(err or "FES didn't answer.")
      changed(); publish()
      return
    end
    bios.folders = res.folders or {}
    open_bios()
    -- The focus on the folder picked, so X takes it out again.
    for i, f in ipairs(bios.folders) do
      if f.path == path then bios_at = i end
    end
    note = "FES reads BIOS files from " .. place_name(path) .. " now."
    changed(); publish()
  end)
end

local function forget_bios_folder(path)
  if busy then return end
  busy = true
  library.forget_bios(path, function(res, err)
    busy = false
    if err or not res then
      note = said(err or "FES didn't answer.")
    else
      bios.folders, note = res.folders or {}, ""
    end
    changed(); publish()
  end)
end

-- A share named BIOS on a server FES already has a share of: open it with
-- the same account. FES reads an open share named BIOS by itself.
local function use_bios_share(offer)
  if busy then return end
  busy = true
  note = "Opening " .. offer.share .. "…"
  changed(); publish()
  library.use_bios_share({ from = offer.from, share = offer.share }, function(sh, err)
    busy = false
    if err or not sh or not sh.mounted then
      local words = said(err or (sh and sh.error) or "That share didn't open.")
      if string.find(tostring(err or ""), "NOT_FOUND", 1, true) then
        words = "There is no folder named BIOS at the top of " .. offer.share .. ". Pick a folder instead."
      end
      note = words
      changed(); publish()
      return
    end
    read_shares()
    open_bios()
  end)
end

local function use_folder(path)
  if busy then return end
  if bios_mode then choose_bios_folder(path) return end
  local r = replacing()
  if r then replace_folder(path, r) else add_place(path) end
end

-- A share was picked: mount it (FES remembers it) and open its folders.
local function pick_share(name)
  if busy or not srv then return end
  busy = true
  note = "Opening " .. name .. "…"
  changed(); publish()
  library.add_share({ server = srv.address, share = name, username = srv.username, password = srv.password, domain = srv.domain }, function(sh, err)
    busy = false
    if err or not sh or not sh.mounted or (sh.path or "") == "" then
      note = said(err or (sh and sh.error) or "That share didn't open.")
      changed(); publish()
      return
    end
    read_shares()
    open_folder(srv.name .. " › " .. name, sh.path, sh.path, srv.username ~= "" and srv.username or "guest")
  end)
end

local function list_server_shares()
  local want = srv
  srv.loading, srv.err, srv.login_needed = true, nil, false
  changed(); publish()
  library.list_shares({ address = srv.address, username = srv.username, password = srv.password, domain = srv.domain }, function(res, err)
    if srv ~= want then return end
    srv.loading = false
    if err then
      srv.err = said(err)
    else
      srv.shares = res.shares or {}
      srv.login_needed = res.login_needed == true
      if srv.want_share then
        for _, name in ipairs(srv.shares) do
          if string.lower(name) == string.lower(srv.want_share) then
            srv.want_share = nil
            pick_share(name)
            return
          end
        end
      end
    end
    changed(); publish()
  end)
end

local function open_server(address, name, share)
  srv = { address = address, name = (name ~= "" and name) or address, username = "", password = "", domain = "", want_share = share }
  go("shares")
  list_server_shares()
end

local function pick_drive(d)
  if busy then return end
  local label = (d.label ~= "" and d.label) or "USB drive"
  if d.mounted and (d.path or "") ~= "" then
    open_folder(label, d.path, d.path, nil)
    return
  end
  busy = true
  note = "Opening " .. label .. "…"
  changed(); publish()
  library.use_usb(d.id, function(drive, err)
    busy = false
    if err or not drive or (drive.path or "") == "" then
      note = said(err or (drive and drive.error) or "That drive didn't open.")
      changed(); publish()
      return
    end
    read_drives()
    open_folder(label, drive.path, drive.path, nil)
  end)
end

------------------------------------------------------------------------
-- On-screen keys, for those with no phone or computer to hand. A
-- keyboard's typing reaches on_text while the keys are up.

local KEY_ROWS = { "1234567890", "qwertyuiop", "asdfghjkl-", "zxcvbnm._@", "!#$%&*+=?~" }
local KEYS = {}
for r, row in ipairs(KEY_ROWS) do
  for c = 1, #row do
    KEYS[#KEYS + 1] = { text = row:sub(c, c), row = r, col = c - 1, span = 1 }
  end
end
KEYS[#KEYS + 1] = { label = "SHIFT", action = "shift", row = 6, col = 0, span = 2 }
KEYS[#KEYS + 1] = { text = "\\", row = 6, col = 2, span = 1 }
KEYS[#KEYS + 1] = { text = "/", row = 6, col = 3, span = 1 }
KEYS[#KEYS + 1] = { label = "SPACE", text = " ", row = 6, col = 4, span = 2 }
KEYS[#KEYS + 1] = { label = "DEL", action = "delete", row = 6, col = 6, span = 2 }
KEYS[#KEYS + 1] = { label = "DONE", action = "done", row = 6, col = 8, span = 2 }
local MAX_TYPED = 128

local function key_label(k)
  if k.label then return k.label end
  if keys and keys.shift then return string.upper(k.text) end
  return k.text
end

-- ask opens the keys: heading and hint say what to type, hidden masks it,
-- done(value) runs on DONE, and B on an empty field goes back to back_to.
local function ask(heading, hint, value, hidden, done)
  keys = { heading = heading, hint = hint, value = value or "", hidden = hidden, done = done, back_to = screen, at = 1, shift = false }
  room.text_input(true)
  go("keys")
end

local function close_keys()
  room.text_input(false)
  local back = keys and keys.back_to or "ways"
  keys = nil
  go(back)
end

local function delete_char()
  local v = keys.value
  local cut = #v
  while cut > 1 and v:byte(cut) >= 0x80 and v:byte(cut) < 0xC0 do cut = cut - 1 end
  keys.value = v:sub(1, cut - 1)
end

local function press_key(k)
  if k.action == "shift" then
    keys.shift = not keys.shift
  elseif k.action == "delete" then
    delete_char()
  elseif k.action == "done" then
    local done, value = keys.done, keys.value
    room.text_input(false)
    screen = keys.back_to
    keys = nil
    done(value)
    return
  elseif #keys.value < MAX_TYPED then
    keys.value = keys.value .. (keys.shift and string.upper(k.text) or k.text)
  end
  changed()
end

local function key_move(dx, dy)
  local k = KEYS[keys.at]
  if dx ~= 0 then
    for i, o in ipairs(KEYS) do
      if o.row == k.row and (dx > 0 and o.col == k.col + k.span or dx < 0 and o.col + o.span == k.col) then
        keys.at = i
        return
      end
    end
    return
  end
  for i, o in ipairs(KEYS) do
    if o.row == k.row + dy and k.col >= o.col and k.col < o.col + o.span then
      keys.at = i
      return
    end
  end
end

function on_text(text)
  if screen ~= "keys" or not keys then return end
  local left = MAX_TYPED - #keys.value
  if left <= 0 then return end
  keys.value = keys.value .. text:sub(1, left)
  changed()
end

-- \\NAS\Games\NES, smb://nas/games, //nas/games or a bare name: the
-- server and, when given, the share.
local function parse_address(text)
  local s = (text or ""):gsub("^%s+", ""):gsub("%s+$", "")
  s = s:gsub("^[Ss][Mm][Bb]:", ""):gsub("\\", "/"):gsub("^/+", "")
  local server, share = s:match("^([^/]+)/*([^/]*)")
  return server or "", share or ""
end

local function type_address()
  ask("TYPE THE SERVER'S ADDRESS", "Like \\\\NAS\\Games or 192.168.1.5. FES asks for a name and password if the server wants one.", "", false, function(value)
    local server, share = parse_address(value)
    if server == "" then go(keys and keys.back_to or "ways") return end
    open_server(server, server_name(server), share ~= "" and share or nil)
  end)
end

local function type_login()
  if not srv then return end
  local shown = srv.username
  if srv.domain ~= "" then shown = srv.domain .. "\\" .. shown end
  ask("NAME FOR " .. string.upper(srv.name), "The name you sign in to " .. srv.name .. " with. DOMAIN\\name works too.", shown, false, function(name)
    local domain, user = name:match("^([^\\]+)\\(.+)$")
    srv.domain, srv.username = domain or "", user or name
    ask("PASSWORD FOR " .. string.upper(srv.name), "Typed letters show as dots.", "", true, function(password)
      srv.password = password
      go("shares")
      list_server_shares()
    end)
  end)
end

------------------------------------------------------------------------
-- Input.

local function activate_ways()
  local items = column(col)
  local item = items[at]
  if not item then return false end
  if col == 4 then
    if item.op == "found" then
      read_scan()
      go(looking() and "scanning" or "found")
      return true
    elseif item.op == "offer" then
      add_place(offers[1])
      return true
    elseif item.op == "bios" then
      open_bios()
      return true
    end
    return false
  end
  if item.kind == "share" then
    local sh = item.share
    if sh.mounted and (sh.path or "") ~= "" then
      open_folder(server_name(sh.server) .. " › " .. (sh.share or ""), sh.path, sh.path, (sh.username or "") ~= "" and sh.username or "guest")
    else
      note = said(sh.error ~= "" and sh.error or "That share isn't open right now.")
      changed()
    end
    return true
  elseif item.kind == "server" then
    open_server(item.server.address, item.server.name or "", nil)
    return true
  elseif item.kind == "card" then
    open_folder("This FES's card", FAT_GAMES, FAT_GAMES, nil)
    return true
  elseif item.kind == "drive" then
    pick_drive(item.drive)
    return true
  end
  return false
end

local function activate_list()
  local rows, list = list_rows(), screen_buttons()
  if list_at <= #rows then
    local row = rows[list_at]
    if screen == "shares" then
      pick_share(row.name)
    elseif row.up then
      browse_to(br.path:match("^(.*)/[^/]+$") or br.base)
    else
      browse_to(row.folder.path)
    end
    return true
  end
  local b = list[list_at - #rows]
  if not b then return false end
  if b.op == "use" then
    use_folder(br.path)
  elseif b.op == "back" then
    go("ways")
  end
  return true
end

local function back()
  if screen == "keys" then
    if keys.value == "" then close_keys() else delete_char(); changed() end
  elseif screen == "browse" and br and br.path ~= br.base then
    browse_to(br.path:match("^(.*)/[^/]+$") or br.base)
  elseif screen == "bios" then
    -- Alone, the picker hands B to the launcher, which leaves it.
    if bios_only() then return false end
    go("found")
  elseif screen == "ways" and bios_mode then
    open_bios()
  else
    go("ways") -- a scan goes on by itself
  end
  return true
end

local function move_ways(cmd)
  if cmd == "left" or cmd == "right" then
    if col == 4 then
      local n = #way_buttons()
      at = math.max(1, math.min(n, at + (cmd == "left" and -1 or 1)))
    else
      local step = cmd == "left" and -1 or 1
      local c = col + step
      while c >= 1 and c <= 3 and #column(c) == 0 do c = c + step end
      if c >= 1 and c <= 3 then col, at = c, 1 end
    end
  elseif cmd == "up" then
    if col == 4 then
      col, at = 1, 1
      for c = 2, 3 do
        if #column(c) > 0 then col = c break end
      end
    else
      at = math.max(1, at - 1)
    end
  elseif cmd == "down" then
    if col ~= 4 and at < #column(col) then
      at = at + 1
    elseif col ~= 4 then
      col, at = 4, 1
    end
  else
    return false
  end
  changed(); publish()
  return true
end

function on_input(cmd)
  if cmd == "back" then return back() end
  if screen == "keys" then
    if cmd == "left" then key_move(-1, 0)
    elseif cmd == "right" then key_move(1, 0)
    elseif cmd == "up" then key_move(0, -1)
    elseif cmd == "down" then key_move(0, 1)
    elseif cmd == "select" then press_key(KEYS[keys.at]) return true
    elseif cmd == "text_done" then press_key({ action = "done" }) return true
    elseif cmd == "backspace" then delete_char()
    else return false end
    changed()
    return true
  end
  if cmd == "details" or cmd == "search" then
    -- Typing a server address only helps where this card opens shares.
    if (screen == "ways" or screen == "browse") and shares.supported and not shares.unavailable then type_address() return true end
    if screen == "shares" then type_login() return true end
    return false
  end
  if screen == "ways" then
    if cmd == "select" then return activate_ways() end
    return move_ways(cmd)
  end
  if screen == "shares" or screen == "browse" then
    local nrows, n = #list_rows(), #list_rows() + #screen_buttons()
    if cmd == "up" then
      list_at = list_at > nrows and math.max(1, nrows) or math.max(1, list_at - 1)
    elseif cmd == "down" then
      list_at = list_at < nrows and list_at + 1 or (list_at <= nrows and nrows + 1 or list_at)
    elseif cmd == "left" and list_at > nrows then
      list_at = math.max(nrows + 1, list_at - 1)
    elseif cmd == "right" and list_at > nrows then
      list_at = math.min(n, list_at + 1)
    elseif cmd == "select" then
      return activate_list()
    else
      return false
    end
    changed(); publish()
    return true
  end
  if screen == "found" then
    local nrows, n = #found_rows(), #found_rows() + #found_buttons()
    if cmd == "up" then
      found_at = found_at > nrows and math.max(1, nrows) or math.max(1, found_at - 1)
    elseif cmd == "down" then
      found_at = found_at < nrows and found_at + 1 or (found_at <= nrows and nrows + 1 or found_at)
    elseif cmd == "left" and found_at > nrows then
      found_at = math.max(nrows + 1, found_at - 1)
    elseif cmd == "right" and found_at > nrows then
      found_at = math.min(n, found_at + 1)
    elseif cmd == "select" then
      local b = found_buttons()[found_at - nrows]
      if b and b.op == "ways" then go("ways") return true end
      if b and b.op == "bios" then open_bios() return true end
      return false
    else
      return false
    end
    found_moved = true
    changed(); publish()
    return true
  end
  if screen == "bios" then
    local rows, list = bios_rows(), bios_buttons()
    local nrows, n = #rows, #rows + #list
    if cmd == "up" then
      bios_at = bios_at > nrows and math.max(1, nrows) or math.max(1, bios_at - 1)
    elseif cmd == "down" then
      bios_at = bios_at < nrows and bios_at + 1 or (bios_at <= nrows and nrows + 1 or bios_at)
    elseif cmd == "left" and bios_at > nrows then
      bios_at = math.max(nrows + 1, bios_at - 1)
    elseif cmd == "right" and bios_at > nrows then
      bios_at = math.min(n, bios_at + 1)
    elseif cmd == "sort" then
      local row = rows[bios_at]
      if row and row.folder and row.folder.chosen then forget_bios_folder(row.folder.path) return true end
      return false
    elseif cmd == "select" then
      local row = rows[bios_at]
      if row and row.offer then use_bios_share(row.offer) return true end
      local b = list[bios_at - nrows]
      if b and b.op == "pick_bios" then
        bios_mode, col, at = true, 1, 1
        for c = 2, 3 do
          if #column(c) > 0 then col = c break end
        end
        go("ways")
        return true
      elseif b and b.op == "bios_back" then
        go("found")
        return true
      end
      return false
    else
      return false
    end
    changed(); publish()
    return true
  end
  return false
end

local function hit(id, run)
  local c, i = string.match(id or "", "^item:(%d):(%d+)$")
  if c and screen == "ways" then
    col, at = tonumber(c), tonumber(i)
    changed(); publish()
    if run then activate_ways() end
    return
  end
  local n = tonumber(string.match(id or "", "^button:(%d+)$"))
  if n then
    if screen == "ways" then
      col, at = 4, n
      changed(); publish()
      if run then activate_ways() end
    elseif screen == "shares" or screen == "browse" then
      list_at = #list_rows() + n
      changed(); publish()
      if run then activate_list() end
    elseif screen == "found" then
      found_at, found_moved = #found_rows() + n, true
      changed(); publish()
      if run then on_input("select") end
    elseif screen == "bios" then
      bios_at = #bios_rows() + n
      changed(); publish()
      if run then on_input("select") end
    end
    return
  end
  local r = tonumber(string.match(id or "", "^row:(%d+)$"))
  if r then
    if screen == "found" then
      found_at, found_moved = r, true
    elseif screen == "bios" then
      bios_at = r
    else
      list_at = r
    end
    changed(); publish()
    if run and screen == "bios" then on_input("select")
    elseif run and screen ~= "found" then activate_list() end
    return
  end
  local k = tonumber(string.match(id or "", "^key:(%d+)$"))
  if k and screen == "keys" and KEYS[k] then
    keys.at = k
    changed()
    if run then press_key(KEYS[k]) end
  end
end

function on_hover(id) hit(id, false) end
function on_activate(id) hit(id, true) end

------------------------------------------------------------------------
-- Life cycle.

function load()
  systems.refresh()
  publish()
  read_folders()
  read_shares()
  read_drives()
  read_places()
  if bios_only() then open_bios() end
end

function on_resume()
  -- Back from Settings › Games folders: the folders may have changed.
  read_folders(function() if screen == "found" then read_scan() end end)
end

function update(dt)
  dt = dt or 0
  if screen == "scanning" then
    scan_wait = scan_wait + dt
    if scan_wait >= 0.5 and not polling_scan then
      scan_wait = 0
      polling_scan = true
      -- The places first: once one is ready, the scan of its folders runs.
      library.places(function(res, places_err)
        if not places_err and res then took_places(res) end
        library.scan_status(function(sc, err)
          polling_scan = false
          if screen ~= "scanning" then return end
          if err then note = said(err) go("found") return end
          scan = sc or scan
          if not looking() then finish_pick() return end
          changed()
        end)
      end)
    end
    return
  end
  if screen ~= "ways" and screen ~= "found" and screen ~= "bios" then return end
  poll_wait = poll_wait + dt
  if poll_wait >= POLL_EVERY then
    poll_wait = 0
    -- The BIOS screen follows the folders' state (reading, read).
    if screen == "bios" then read_bios(false) return end
    read_scan()
    if screen == "ways" then
      read_shares()
      read_drives()
      read_places()
    end
  end
  if screen == "ways" and shares.known and shares.supported and not shares.unavailable then
    find_wait = find_wait - dt
    if find_wait <= 0 and not finding then
      find_wait = FIND_EVERY
      find_servers()
    end
  end
end

------------------------------------------------------------------------
-- Drawing.

local function th() return room.theme end

-- A plate of two lines: name over a dimmer detail. Returns nothing.
local function plate(g, x, y, w, h, name, detail, focused, opts)
  opts = opts or {}
  local t = th()
  local under = "raised"
  if focused then
    retro.select_bar(g, x, y, w, h)
    under = "highlight"
  else
    retro.bevel(g, x, y, w, h)
  end
  local tx = x + 6
  if opts.fam then
    local mw = math.floor((h - 6) * 1.4)
    S.mark(g, F, opts.fam, x + 3, y + 3, mw, h - 6)
    tx = x + mw + 10
  elseif opts.tag then
    local tw = 30
    retro.rect(g, x + 3, y + 3, tw, h - 6, t.bevel_dark)
    retro.text(g, retro.fit(g, opts.tag, tw - 4), x + 3 + math.floor(tw / 2), y + math.floor((h - 8) / 2), { title = true, color = t.bevel_light, on = t.bevel_dark, align = "center" })
    tx = x + tw + 10
  end
  local right = x + w - 6
  if opts.chip then
    local cw = retro.measure(g, opts.chip, 8, t.title_face)
    retro.text(g, opts.chip, right, y + math.floor((h - 8) / 2), { title = true, color = t.on_accent, on = under, align = "right" })
    right = right - cw - 10
  end
  local avail = math.max(20, right - tx)
  if detail and detail ~= "" then
    retro.text(g, retro.fit(g, name or "", avail), tx, y + 2, { color = t.on_accent, on = under })
    retro.text(g, retro.fit(g, detail, avail), tx, y + 13, { color = t.on_accent, on = under, dim = true })
  else
    retro.text(g, retro.fit(g, name or "", avail), tx, y + math.floor((h - 10) / 2), { color = t.on_accent, on = under })
  end
  if focused then retro.focus(g, x, y, w, h) end
end

-- Wrapped text inside a card. Returns the y below it.
local function card_text(g, str, x, y, w, opts)
  return S.text(g, str, x, y, w, opts)
end

local function draw_qr(g, x, y, size, text)
  local code = room.qr(text)
  if not code then return false end
  local quiet = 2
  local n = code.size + quiet * 2
  local m = math.max(1, math.floor(size / n))
  local side = m * n
  retro.rect(g, x, y, side, side, "#FFFFFF")
  for r, row in ipairs(code.rows) do
    local c = 1
    while c <= #row do
      if row:sub(c, c) == "1" then
        local e = c
        while e < #row and row:sub(e + 1, e + 1) == "1" do e = e + 1 end
        retro.rect(g, x + (quiet + c - 1) * m, y + (quiet + r - 1) * m, (e - c + 1) * m, m, "#000000")
        c = e + 1
      else
        c = c + 1
      end
    end
  end
  return side
end

local function arrived_line()
  local list, total = games_by_system()
  if total == 0 then return "No games yet" end
  local parts = { plural(total, "game") }
  for i = 1, math.min(3, #list) do
    parts[#parts + 1] = system_label(list[i].system) .. " " .. list[i].games
  end
  return table.concat(parts, "  ·  ")
end

local function card_focus(c, i)
  return screen == "ways" and col == c and at == i
end

local function draw_page_card(g, x, y, w, h)
  local t = th()
  -- The card is a third of the screen: on a small one the long heading
  -- does not fit its bar, and the short one says the same.
  local heading = "FROM A COMPUTER OR PHONE"
  if retro.measure(g, heading, 8, t.title_face or "bold") > w - 12 then heading = "COMPUTER OR PHONE" end
  local cy = S.panel(g, x, y, w, h, heading)
  local st = room.setup_status()
  local page = st.games_page or ""
  local ix, iw = x + 8, w - 16
  -- "Arrived so far" sits at the bottom of the card; the text above gets
  -- only the lines left over, so nothing runs past the card on a small
  -- screen.
  local arrived = S.wrap(g, arrived_line(), iw, 2)
  local ay = y + h - 5 - 13 * (#arrived + 1)
  local function lines_above(top) return math.max(0, math.floor((ay - 4 - top) / 13)) end
  if page == "" then
    local n = lines_above(cy + 4)
    if n > 0 then
      card_text(g, "Turn on this FES's games page in Settings › Storage to drop games in from a browser.", ix, cy + 4, iw, { on = "raised", max_lines = n })
    end
  else
    local side = draw_qr(g, ix, cy + 2, math.min(72, math.floor(iw * 0.42)), page) or 0
    local tx = ix + side + 8
    local tw = x + w - 8 - tx
    -- Beside the code there may be only a narrow column. When the hint
    -- needs more than two lines there, it goes under the code instead, at
    -- the card's full width, just above the address it names.
    local hint = "Scan, or open the address below"
    local beside = S.wrap(g, hint, tw)
    local under = #beside > 2
    if not under then
      for i, line in ipairs(beside) do
        retro.text(g, line, tx, cy + 4 + 11 * (i - 1), { color = t.on_accent, on = "raised", dim = true })
      end
    end
    if (st.games_page_pin or "") ~= "" then
      retro.text(g, "PIN", tx, cy + 32, { color = t.on_accent, on = "raised", dim = true })
      retro.text(g, retro.fit(g, st.games_page_pin, tw), tx, cy + 44, { title = true, size = 16, color = t.on_accent, on = "raised" })
    end
    cy = cy + math.max(side, 64) + 6
    if under then
      for _, line in ipairs(S.wrap(g, hint, iw, 2)) do
        retro.text(g, line, ix, cy, { color = t.on_accent, on = "raised", dim = true })
        cy = cy + 11
      end
    end
    retro.text(g, retro.fit(g, (page:gsub("^https?://", "")), iw), ix, cy, { title = true, color = t.on_accent, on = "raised" })
    local n = math.min(4, lines_above(cy + 14))
    if n > 0 then
      card_text(g, "Drop game files into the page. FES sorts them by system.", ix, cy + 14, iw, { on = "raised", dim = true, max_lines = n })
    end
  end
  retro.text(g, "Arrived so far", ix, ay, { color = t.on_accent, on = "raised", dim = true })
  for i, line in ipairs(arrived) do
    retro.text(g, line, ix, ay + 13 * i, { color = t.on_accent, on = "raised" })
  end
  if card_focus(1, 1) then retro.focus(g, x, y, w, h) end
end

local function items_window(items, c, room_for)
  local first = 1
  if col == c and #items > room_for then
    first = math.max(1, math.min(at - room_for + 1, #items - room_for + 1))
  end
  return first, math.min(#items, first + room_for - 1)
end

local function draw_share_card(g, x, y, w, h)
  local cy = S.panel(g, x, y, w, h, "ON A NETWORK SHARE")
  local ix, iw = x + 8, w - 16
  if shares.unavailable then
    card_text(g, "Network shares open on a kit. This FES can't reach them.", ix, cy + 4, iw, { on = "raised" })
    return
  end
  if shares.known and not shares.supported then
    card_text(g, "This FES's card can't open network shares yet. A newer SD card adds them; until then use the games page or a USB drive.", ix, cy + 4, iw, { on = "raised" })
    return
  end
  local items = share_items()
  cy = card_text(g, #items > 0 and "Found on your network:" or "", ix, cy + 2, iw, { on = "raised", max_lines = 1 })
  local tail = 84
  local room_for = math.max(1, math.floor((y + h - tail - cy) / (ROW_H + ROW_GAP)))
  local first, last = items_window(items, 2, room_for - ((finding or not found_once) and 1 or 0))
  for i = first, last do
    local item = items[i]
    local name, detail
    if item.kind == "share" then
      name = server_name(item.share.server) .. " › " .. (item.share.share or "")
      detail = item.share.mounted and "Added" or ((item.share.error or "") ~= "" and said(item.share.error) or "Not open right now")
    else
      name = string.upper(item.server.name ~= "" and item.server.name or item.server.address)
      detail = item.server.address
    end
    plate(g, ix, cy, iw, ROW_H, name, detail, card_focus(2, i))
    retro.hit(g, "item:2:" .. i, ix, cy, iw, ROW_H)
    cy = cy + ROW_H + ROW_GAP
  end
  if finding or not found_once then
    plate(g, ix, cy, iw, ROW_H, "Looking…", "", false)
    cy = cy + ROW_H + ROW_GAP
  elseif #items == 0 then
    cy = card_text(g, "FES found no file servers. They show up here once they are on.", ix, cy, iw, { on = "raised", dim = true, max_lines = 2 })
  end
  cy = card_text(g, "Pick one, then a folder. Nothing is copied.", ix, cy + 4, iw, { on = "raised", dim = true, max_lines = 3 })
  card_text(g, "Not listed? Type its address on your phone, or press " .. room.hint("Y here."), ix, cy + 4, iw, { on = "raised", dim = true, max_lines = 3 })
end

local function draw_usb_card(g, x, y, w, h)
  local cy = S.panel(g, x, y, w, h, replacing() and "ON A DRIVE" or "ON A USB DRIVE")
  local ix, iw = x + 8, w - 16
  local items = drive_items()
  -- Changing a folder still offers this FES's card without USB drives.
  if drives.unavailable and #items == 0 then
    card_text(g, "USB drives for games work on a kit.", ix, cy + 4, iw, { on = "raised" })
    return
  end
  local room_for = math.max(1, math.floor((y + h - 60 - cy) / (ROW_H + ROW_GAP)))
  local first, last = items_window(items, 3, room_for)
  cy = cy + 2
  for i = first, last do
    local d = items[i].drive or { label = "This FES's card" }
    local detail = (d.error or "") ~= "" and said(d.error) or (not items[i].drive and "Its games folder") or (d.games and "Has games" or "No games found yet")
    plate(g, ix, cy, iw, ROW_H, string.upper((d.label ~= "" and d.label) or "USB drive"), detail, card_focus(3, i))
    retro.hit(g, "item:3:" .. i, ix, cy, iw, ROW_H)
    cy = cy + ROW_H + ROW_GAP
  end
  card_text(g, drives.unavailable and "USB drives for games work on a kit." or "Plug a drive into the FES and it shows up here. Nothing is copied; keep the drive plugged in to play.", ix, cy + 4, iw, { on = "raised", dim = true, max_lines = 6 })
end

local function draw_list(g, x, y, w, bottom, rows, focus_at)
  local room_for = math.max(1, math.floor((bottom - y + ROW_GAP) / (ROW_H + ROW_GAP)))
  local first = 1
  if focus_at <= #rows and #rows > room_for then
    first = math.max(1, math.min(focus_at - room_for + 1, #rows - room_for + 1))
  end
  for i = first, math.min(#rows, first + room_for - 1) do
    local row = rows[i]
    local ry = y + (i - first) * (ROW_H + ROW_GAP)
    plate(g, x, ry, w, ROW_H, row.name, row.detail, focus_at == i, { tag = row.tag, fam = row.fam, chip = row.chip })
    retro.hit(g, "row:" .. i, x, ry, w, ROW_H)
  end
  if first + room_for - 1 < #rows then
    retro.text(g, (#rows - (first + room_for - 1)) .. " more ▼", x + w, bottom + 2, { face = "pixel", color = th().highlight, on = "background", align = "right" })
  end
end

local function folder_detail(f)
  if f.uncounted then return "" end -- the share took too long to count it
  if f.no_core then return "FES has no core for it" end
  local files, usable = f.files or 0, f.usable or 0
  if files > 0 then
    local words = f.more and (thousands(files) .. "+ files") or plural(files, "file")
    -- A new folder for one system takes that system's files as they are.
    if usable == files or replacing() then return words end
    return words .. "  ·  " .. (usable == 0 and "FES can't sort these" or ("FES can sort " .. thousands(usable)))
  end
  if (f.folders or 0) > 0 then return plural(f.folders, "folder") end
  return "empty"
end

local function draw_side(g, x, y, w, h, heading, paragraphs)
  local cy = S.panel(g, x, y, w, h, heading)
  for _, p in ipairs(paragraphs) do
    cy = card_text(g, p, x + 8, cy + 4, w - 16, { on = "raised", dim = true }) + 6
  end
end

local function games_page_words()
  local st = room.setup_status()
  local page = (st.games_page or ""):gsub("^https?://", "")
  if page == "" then return "the FES's games page" end
  return page
end

local function draw_keys(g, x, y, w)
  local t = th()
  retro.bevel(g, x, y, w, 20)
  local shown = keys.hidden and string.rep("•", #keys.value) or keys.value
  retro.text(g, retro.fit(g, shown .. (retro.cursor_on() and "_" or ""), w - 12), x + 6, y + 6, { color = t.on_accent, on = "raised" })
  y = y + 28
  local cols = 10
  local kw = math.floor((w - (cols - 1) * 4) / cols)
  local kh = 18
  for i, k in ipairs(KEYS) do
    local kx = x + k.col * (kw + 4)
    local ky = y + (k.row - 1) * (kh + 4)
    local width = k.span * kw + (k.span - 1) * 4
    local under = "raised"
    if keys.at == i then
      retro.select_bar(g, kx, ky, width, kh)
      under = "highlight"
    else
      retro.bevel(g, kx, ky, width, kh)
    end
    retro.text(g, key_label(k), kx + math.floor(width / 2), ky + 5, { title = true, color = t.on_accent, on = under, align = "center" })
    retro.hit(g, "key:" .. i, kx, ky, width, kh)
    if keys.at == i then retro.focus(g, kx, ky, width, kh) end
  end
end

local function legend()
  if screen == "keys" then return "A Type   B Delete   D-pad Move" end
  if screen == "browse" then return "A Open   Y Type an address   B Back" end
  if screen == "shares" then return "A Open   Y Sign in   B Back" end
  if screen == "found" then return "A Choose   B Back   D-pad Move" end
  if screen == "scanning" then return "B Leave it running" end
  if screen == "bios" then
    local row = bios_rows()[bios_at]
    if row and row.folder and row.folder.chosen then return "X Remove   B Back   D-pad Move" end
    return "A Choose   B Back   D-pad Move"
  end
  if col ~= 4 then return "A Choose   Y Type an address   B Back   D-pad Move" end
  return "A Choose   B Back   D-pad Move"
end

local function looking_words()
  local place = picked and place_of(picked)
  if not being_listed(place) then
    return "FES is reading the folders you picked. A big collection takes a while; you can go on, and it carries on by itself."
  end
  local files, so_far = place.files or 0, {}
  if #(place.systems or {}) > 0 then so_far[1] = plural(#place.systems, "system folder") end
  if files > 0 then so_far[#so_far + 1] = plural(files, "file") end
  return "Finding the systems in " .. place_name(place.path) .. "…  " .. (#so_far > 0 and (table.concat(so_far, ", ") .. " so far.  ") or "") .. "You can go on; FES carries on by itself."
end

local function reuse_key()
  local st = room.setup_status()
  return table.concat({ screen, generation, col, at, list_at, found_at, bios_at, st.games_page or "", st.games_page_pin or "" }, "|")
end

function draw()
  if S.reuse(reuse_key()) then return end
  local g = S.grid()
  local t = th()
  S.frame(g, room.title, legend())
  local x, y = g.left, g.top
  local w = g.right - g.left
  local buttons_y = g.bottom - S.BUTTON_H
  local list = screen_buttons()

  if screen == "ways" then
    local r = replacing()
    local label = r and system_label(r.system) or ""
    local title = r and retro.fit(g, (r.id ~= "" and "A NEW FOLDER FOR " or "ADD A FOLDER FOR ") .. string.upper(label), w) or "WHERE ARE YOUR GAMES?"
    local intro = r and ("Pick the folder that holds your " .. label .. " games, on a network share, a USB drive or this FES's card. " .. (r.id ~= "" and "FES reads it instead of " .. place_name(r.root) .. "." or "FES takes every file there it can for that system."))
      or "Use any of these, as many as you like. FES sorts games by system itself and only reads your folders; it never moves or changes files."
    if bios_mode then
      title = "WHERE ARE YOUR BIOS FILES?"
      intro = "Pick the folder that holds them, on a network share, a USB drive or this FES's card. A folder per system inside it is fine; FES only reads it."
    end
    y = S.title(g, title, x, y, w)
    y = S.text(g, note ~= "" and note or intro, x, y, w, { color = note ~= "" and t.highlight or t.secondary, max_lines = 2 }) + 4
    local gap = 8
    local cw = math.floor((w - 2 * gap) / 3)
    local ch = buttons_y - 10 - y
    draw_page_card(g, x, y, cw, ch)
    draw_share_card(g, x + cw + gap, y, cw, ch)
    draw_usb_card(g, x + 2 * (cw + gap), y, w - 2 * (cw + gap), ch)
    S.buttons(g, x, buttons_y, list, col == 4 and at or 0, w)
  elseif screen == "shares" then
    y = S.title(g, "SHARES ON " .. string.upper(srv.name), x, y, w)
    y = S.text(g, note ~= "" and note or (bios_mode and "Pick the share that holds your BIOS files." or "Pick the share that holds your games."), x, y, w, { color = note ~= "" and t.highlight or t.secondary, max_lines = 2 }) + 4
    local lw = math.floor(w * 0.62)
    local rows = {}
    for _, r in ipairs(list_rows()) do rows[#rows + 1] = { name = r.name } end
    if srv.loading then
      S.text(g, "Asking " .. srv.name .. " for its shares…", x, y, lw)
    elseif srv.err then
      S.text(g, srv.err, x, y, lw, { color = t.highlight })
    elseif srv.login_needed then
      S.text(g, srv.name .. " wants a name and password before it lists its shares.", x, y, lw)
    elseif #rows == 0 then
      S.text(g, srv.name .. " listed no shares for this account.", x, y, lw)
    end
    draw_list(g, x, y, lw, buttons_y - 12, rows, list_at)
    local who = srv.username ~= "" and srv.username or "guest"
    local words = {}
    if srv.login_needed then
      words[1] = "Type the name and password on your phone or computer at " .. games_page_words() .. " › Network share."
    else
      words[1] = "FES asks the server as " .. who .. ". To sign in as someone else, use " .. games_page_words() .. " › Network share."
    end
    words[2] = "Only if you have no phone or computer: " .. room.hint("Y opens the on-screen keys here.")
    draw_side(g, x + lw + 12, y, w - lw - 12, buttons_y - 12 - y, "SIGNED IN AS " .. who, words)
    S.buttons(g, x, buttons_y, list, list_at > #list_rows() and (list_at - #list_rows()) or 0, w)
  elseif screen == "browse" then
    y = S.title(g, retro.fit(g, "PICK A FOLDER ON " .. string.upper((br.title:match("^[^›]+") or br.title):gsub("%s+$", "")), w), x, y, w)
    y = S.text(g, note ~= "" and note or (bios_mode and "Pick the folder that holds your BIOS files, even if they are split into a folder per system. FES reads the folders inside it too." or "Pick the folder that holds your games, even if they are split into a folder per system. FES looks inside for you."), x, y, w, { color = note ~= "" and t.highlight or t.secondary, max_lines = note ~= "" and 3 or 2 })
    local crumb = br.title
    if br.path ~= br.base then crumb = crumb .. " › " .. br.path:sub(#br.base + 2):gsub("/", " › ") end
    retro.text(g, retro.fit(g, crumb, w), x, y, { title = true, color = t.text, on = "background" })
    y = y + 14
    local lw = math.floor(w * 0.66)
    local rows = {}
    for _, r in ipairs(list_rows()) do
      if r.up then
        rows[#rows + 1] = { name = "Up one level", tag = "▲" }
      else
        rows[#rows + 1] = { name = r.folder.name, detail = folder_detail(r.folder), tag = "DIR" }
      end
    end
    if br.loading then
      S.text(g, "Opening…", x, y, lw)
    elseif br.err then
      S.text(g, br.err, x, y, lw, { color = t.highlight })
    elseif #rows == 0 or (#rows == 1 and rows[1].tag == "▲") then
      local files = br.listing and br.listing.files or 0
      local usable = br.listing and br.listing.usable or 0
      local say = "This folder is empty."
      if files > 0 and usable == 0 and not replacing() then
        say = "No folders here, " .. plural(files, "file") .. ". FES can't tell which system they are for, so it can't add them."
      elseif files > 0 then
        say = "No folders here, " .. plural(files, "file") .. (bios_mode and ". Use this folder if these are your BIOS files." or ". Use this folder if your games are these files.")
      end
      S.text(g, say, x, y + ((#rows == 1) and (ROW_H + ROW_GAP) or 0), lw)
    end
    draw_list(g, x, y, lw, buttons_y - 12, rows, list_at)
    local side = {}
    if br.signed_in then
      side[1] = br.signed_in == "guest" and "FES opened this share without a name or password." or ("FES signed in to this share as " .. br.signed_in .. ".")
      side[2] = "Use this folder adds every system in it, and FES picks up what you add there later. Nothing is copied: keep the share on to play."
      draw_side(g, x + lw + 12, y, w - lw - 12, buttons_y - 12 - y, "SIGNED IN AS " .. br.signed_in, side)
    else
      side[1] = "Use this folder adds every system in it, and FES picks up what you add there later. Nothing is copied: keep the drive plugged in to play."
      draw_side(g, x + lw + 12, y, w - lw - 12, buttons_y - 12 - y, "ON THIS DRIVE", side)
    end
    S.buttons(g, x, buttons_y, list, list_at > #list_rows() and (list_at - #list_rows()) or 0, w)
  elseif screen == "keys" then
    y = S.title(g, keys.heading, x, y, w)
    y = S.text(g, keys.hint, x, y, w, { color = t.secondary, max_lines = 2 }) + 6
    draw_keys(g, x + math.floor(w * 0.1), y, math.floor(w * 0.8))
  elseif screen == "scanning" then
    y = S.title(g, "LOOKING THROUGH YOUR GAMES", x, y, w)
    y = S.text(g, note ~= "" and note or looking_words(), x, y, w, { color = t.secondary, max_lines = 2 }) + 6
    local rows = {}
    for _, row in ipairs(scan_progress_rows()) do
      rows[#rows + 1] = { name = system_label(row.system), detail = row.detail, fam = system_art(row.system) }
    end
    draw_list(g, x, y, w, buttons_y - 12, rows, 0)
    S.buttons(g, x, buttons_y, list, 1, w)
  elseif screen == "bios" then
    y = S.title(g, "BIOS FILES", x, y, w)
    local sub = "FES reads a folder named BIOS beside your games, or at the top of a share or drive, by itself. If yours is somewhere else, pick it here."
    y = S.text(g, note ~= "" and note or sub, x, y, w, { color = note ~= "" and t.highlight or t.secondary, max_lines = 2 }) + 4
    local rows = {}
    for _, row in ipairs(bios_rows()) do
      if row.folder then
        local f = row.folder
        local state = ({ read = "FES reads it", reading = "Reading it…", offline = "Can't be read now" })[f.state] or ""
        rows[#rows + 1] = { name = place_name(f.path), detail = state, tag = "DIR", chip = f.chosen and "You picked it" or "Found" }
      else
        local o = row.offer
        if o.look then
          rows[#rows + 1] = { name = "Look in " .. server_name(o.server) .. " › " .. o.share, detail = "Another share on the same server: FES uses a BIOS folder at its top", tag = "?" }
        else
          rows[#rows + 1] = { name = "Use " .. server_name(o.server) .. " › " .. o.share, detail = "A share on the same server; FES opens it with the same sign-in", tag = "+" }
        end
      end
    end
    if #rows == 0 then
      S.text(g, bios.err or (bios.loaded and "FES hasn't found a BIOS folder yet." or "Looking…"), x, y, w)
    end
    draw_list(g, x, y, w, buttons_y - 12, rows, bios_at)
    S.buttons(g, x, buttons_y, list, bios_at > #rows and (bios_at - #rows) or 0, w)
  elseif screen == "found" then
    local rows_data, total = games_by_system()
    local from, seen = {}, {}
    for _, lib in ipairs(libraries) do
      local base = place_name(lib.root):match("^(.-) › ") or place_name(lib.root)
      if not seen[base] then seen[base] = true; from[#from + 1] = base end
    end
    y = S.title(g, total > 0 and ("FES FOUND " .. thousands(total) .. " " .. (total == 1 and "GAME" or "GAMES")) or "NO GAMES FOUND YET", x, y, w)
    local where = ""
    if #from > 0 then where = "In " .. table.concat(from, ", ") .. ". " end
    local sub = total > 0 and (where .. (in_setup() and "Check the list, then FES offers the systems these games need. BIOS files: FES reads a folder named BIOS near your games by itself. If yours is elsewhere, pick it in BIOS files." or "A system marked Needs the core is in Get More.")) or ((shares.supported and not shares.unavailable) and "Add games from your phone, a network share or a USB drive, or carry on and add them later." or "Add games from your phone or a USB drive, or carry on and add them later.")
    sub = after_pick .. sub
    y = S.text(g, note ~= "" and note or sub, x, y, w, { color = note ~= "" and t.highlight or t.secondary, max_lines = (after_pick ~= "" or in_setup()) and 3 or 2 }) + 4
    local rows = {}
    for _, row in ipairs(found_rows()) do
      if row.unsorted then
        rows[#rows + 1] = { name = "Not sorted", detail = plural(row.unsorted, "file") .. " FES couldn't place", tag = "?", chip = "Choose system" }
      else
        local srcs, sseen = {}, {}
        for _, lib in ipairs(libraries) do
          if lib.system == row.system then
            local p = place_name(lib.root)
            if not sseen[p] then sseen[p] = true; srcs[#srcs + 1] = p end
          end
        end
        local chip = "Ready"
        if not system_installed(row.system) then
          chip = catalog_plays[row.system] and "Needs the core" or "No core yet"
        end
        rows[#rows + 1] = {
          name = system_label(row.system),
          detail = plural(row.games, "game") .. (#srcs > 0 and ("  ·  " .. table.concat(srcs, ", ")) or ""),
          fam = system_art(row.system),
          chip = chip,
        }
      end
    end
    local _ = rows_data
    draw_list(g, x, y, w, buttons_y - 12, rows, found_at)
    S.buttons(g, x, buttons_y, list, found_at > #rows and (found_at - #rows) or 0, w)
  end
  S.painted()
end
