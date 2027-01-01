-- First-run setup, last step (#1345): a summary of what setup found: the
-- games in the library, the machines ready to start, which machines still
-- need the user's firmware files, and the games per machine. Finish writes
-- the first-run marker and opens Home; Back (or B) returns to the step
-- before.

local F = require "families"
local S = require "setup"
local retro = require "retro"

local BUTTONS = {
  { label = "Finish", action = "setup_finish" },
  { label = "Back", action = "setup_back" },
}

local focus = 1
local generation = 0

-- Every game in the library, counted as Home's GAMES tab counts them (one
-- per game, folder games included), less the saved bare machines, which
-- are no game. nil until it is counted.
local all_games = nil
-- The library's systems with their game counts (library.platforms), so the
-- page can name the games no machine here plays. nil until it answers.
local platforms = nil
-- A count of a big library can take many seconds on a busy board. So only one
-- runs at a time, its two reads one after the other. One asked for meanwhile
-- replaces its answer, and one that fails for the moment is tried again.
local COUNT_RETRY, COUNT_RETRY_MAX = 5, 30
local counting, count_again = false, false
local count_due, count_wait = nil, COUNT_RETRY
local count_games
local function counted(total, transient)
  counting = false
  if count_again then
    count_again = false
    count_games()
    return
  end
  all_games = total
  if total then
    count_wait = COUNT_RETRY
  elseif transient then
    count_due = room.time + count_wait
    count_wait = math.min(count_wait * 2, COUNT_RETRY_MAX)
  end
end
function count_games()
  if library == nil or library.window == nil then return end
  if counting then count_again = true return end
  counting, count_due = true, nil
  if library.platforms then
    library.platforms(function(list, err) platforms = not err and list or nil end)
  end
  library.window({ by_game = true, limit = 1 }, function(all, err, transient)
    if err or not all then counted(nil, transient) return end
    library.window({ by_game = true, limit = 1, core_entry_kind = "machine" }, function(machines, machines_err, machines_transient)
      if machines_err or not machines then counted(nil, machines_transient) return end
      counted(math.max(0, (all.total or 0) - (machines.total or 0)))
    end)
  end)
end

-- Steps skipped earlier, other than this one, make the title "You can play
-- now".
local function skipped_any()
  for _, id in ipairs(room.setup.skipped or {}) do
    if id ~= "ready" then return true end
  end
  return false
end

local function publish()
  local b = BUTTONS[focus]
  destination.set{ kind = "action", action = b.action, label = b.label, status = b.label }
end

function load()
  F.load(function() generation = generation + 1 end)
  count_games()
  publish()
end

function on_resume()
  F.reload()
  count_games()
end

-- Setup goes on while the games folders are still being listed and read, so
-- the page follows the scan: it says that FES still looks, how many files it
-- has seen and the games so far. Those numbers come with the scan; counting
-- the library meanwhile would slow the scan down, so that waits for its end.
-- The page keeps asking, because the scan starts only once a folder is listed.
local SCAN_EVERY, FAMILIES_EVERY = 2, 10
local scan_due, families_due = 0, 0
local looking, files_seen, games_seen = false, 0, 0
local revision = nil
local function watch_scan()
  if library == nil or library.scan_status == nil or room.time < scan_due then return end
  scan_due = math.huge
  library.scan_status(function(scan, err)
    scan_due = room.time + SCAN_EVERY
    if err or not scan then return end
    local before, moved = looking, revision ~= nil and scan.library_revision ~= revision
    revision = scan.library_revision
    looking = scan.running == true or scan.listing == true
    if not looking and not before then
      if moved then on_resume() end
      return
    end
    if looking and not before then files_seen, games_seen, families_due = 0, 0, 0 end
    local files, games = 0, 0
    for _, row in pairs(scan.by_system or {}) do
      files, games = files + (row.checked or 0), games + (row.games or 0)
    end
    -- The files are listed first and read after that: the count never falls.
    files_seen, games_seen = math.max(files_seen, files, scan.listing_files or 0), games
    -- The machines' own lines count their games in the library again.
    if not looking or room.time >= families_due then
      families_due = room.time + FAMILIES_EVERY
      F.library_scan(scan)
    end
    if not looking then
      all_games = nil
      on_resume()
    end
  end)
end

function update()
  F.update()
  watch_scan()
  if count_due and room.time >= count_due then count_games() end
end

function on_input(cmd)
  if cmd == "left" or cmd == "up" then
    focus = 1
  elseif cmd == "right" or cmd == "down" then
    focus = #BUTTONS
  else
    return false
  end
  publish()
  return true
end

local function focus_hit(id)
  local n = tonumber(string.match(id or "", "^button:(%d+)$"))
  if not n or not BUTTONS[n] then return end
  focus = n
  publish()
end
function on_hover(id) focus_hit(id) end
function on_activate(id) focus_hit(id) end

-- What a family has, after its name.
local function detail(f)
  local state = F.state(f)
  if state == "checking" then return "Checking…" end
  if state == "firmware" then return (F.games(f) or "No games yet") .. "  ·  needs your firmware files" end
  if state == "missing" then return "Not on this FES" end
  if state == "blocked" then
    local _, line = F.tile(f)
    return line
  end
  return F.games(f) or "Ready"
end


-- The summary, rebuilt each draw from the families (a handful of tables).
local function summary()
  local out = { checking = not F.settled(), games = 0, more = false, known = false, ready = 0, on_kit = 0, firmware = {}, by_system = {} }
  for _, f in ipairs(F.list) do
    local state = F.state(f)
    if state ~= "missing" and state ~= "checking" then
      out.on_kit = out.on_kit + 1
      if state == "ready" then
        out.ready = out.ready + 1
      elseif state == "firmware" then
        out.firmware[#out.firmware + 1] = f
      end
    end
    local n, capped = F.title_count(f)
    if n then
      out.known = true
      out.games = out.games + n
      if capped then out.more = true end
      if n > 0 then out.by_system[#out.by_system + 1] = { fam = f, line = F.games(f) } end
    end
  end
  -- Games of a system no installed machine plays: the total counts them, so
  -- the page says where they are and how to play them.
  out.unplayed = {}
  if platforms then
    local played = {}
    for _, f in ipairs(F.list) do
      if F.state(f) ~= "missing" then
        for _, v in ipairs(f.variants or {}) do
          for _, id in ipairs(v.systems or {}) do played[id] = true end
          if v.system then played[v.system] = true end
        end
      end
    end
    for _, p in ipairs(platforms) do
      local n = p.game_count or 0
      -- "fpga" is the host's grouping of saved core entries (machines and
      -- their titles), not a system: those games already have their core.
      if n > 0 and p.id ~= "fpga" and not played[p.id] then
        out.unplayed[#out.unplayed + 1] = { label = (p.label ~= "" and p.label) or p.id, line = n == 1 and "1 game" or (n .. " games") }
      end
    end
  end
  return out
end

local function stat_box(g, x, y, w, h, number, label, sub)
  local t = room.theme
  retro.bevel(g, x, y, w, h)
  retro.text(g, number, x + 8, y + 6, { title = true, size = 16, color = t.on_accent, on = "raised" })
  retro.text(g, label, x + 8, y + 26, { title = true, color = t.on_accent, on = "raised" })
  retro.text(g, retro.fit(g, sub, w - 16), x + 8, y + 36, { color = t.on_accent, on = "raised", dim = true })
end

local function draw_screen(sum)
  local g = S.grid()
  local t = room.theme
  S.frame(g, room.title, "A Choose   B Back   D-pad Move")
  local x, y = g.left, g.top
  local w = g.right - g.left
  y = S.title(g, skipped_any() and "YOU CAN PLAY NOW" or "YOU'RE READY TO PLAY", x, y, w)
  y = S.text(g, looking and "FES is still looking for games. Finish opens Home, and it carries on by itself."
    or "Finish opens Home. Change any of this later in Settings.", x, y, w, { color = t.secondary, dim = true })
  y = y + 4

  local bw = math.floor((w - 16) / 3)
  local bh = 54
  -- No count from any machine is an unreachable library only when the
  -- read failed; a kit with no machines yet simply has nothing to count.
  local games = sum.number
  local unreachable = games == "?"
  local games_label = sum.games == 1 and "GAME FOUND" or "GAMES FOUND"
  local games_sub = "in your library"
  if unreachable then
    games_sub = "Library not reachable"
  elseif looking then
    if sum.games == 0 then games, games_label = "…", "LOOKING FOR GAMES" else games_label = sum.games == 1 and "GAME SO FAR" or "GAMES SO FAR" end
    games_sub = files_seen > 0 and F.files_line(files_seen) or "Still looking"
  elseif sum.uncounted then
    games_sub = "Counting…"
  elseif sum.on_kit == 0 then
    games_sub = "Add systems from Get More"
  elseif sum.games == 0 then
    games_sub = "Add folders later"
  end
  stat_box(g, x, y, bw, bh, games, games_label, games_sub)
  stat_box(g, x + bw + 8, y, bw, bh, sum.checking and "…" or tostring(sum.ready), "READY TO START", "of " .. sum.on_kit .. " on this FES")
  stat_box(g, x + (bw + 8) * 2, y, w - (bw + 8) * 2, bh, sum.checking and "…" or tostring(#sum.firmware), "NEED FIRMWARE", #sum.firmware > 0 and "see below" or "none")
  y = y + bh + 10

  local buttons_y = g.bottom - S.BUTTON_H
  if #sum.firmware > 0 then
    retro.text(g, "NEEDS YOUR FIRMWARE FILES", x, y, { title = true, color = t.secondary, on = "background" })
    y = y + 12
    local hint = "Open it on SYSTEMS, then " .. room.hint("Y Menu") .. " › Firmware says which files and where they go."
    for _, f in ipairs(sum.firmware) do
      if y + 22 > buttons_y - 30 then break end
      retro.bevel(g, x, y, w, 18)
      S.mark(g, F, f, x + 2, y + 2, 20, 14)
      retro.text(g, retro.fit(g, f.label, 120), x + 28, y + 2, { color = t.on_accent, on = "raised" })
      retro.text(g, retro.fit(g, detail(f), w - 160), x + 154, y + 2, { color = t.on_accent, on = "raised", dim = true })
      y = y + 22
    end
    y = S.text(g, hint, x, y, w, { color = t.text, max_lines = 2 }) + 4
  end
  local unplayed = sum.unplayed or {}
  if (#sum.by_system > 0 or #unplayed > 0) and y + 30 <= buttons_y - 4 then
    retro.text(g, "GAMES BY MACHINE", x, y, { title = true, color = t.secondary, on = "background" })
    y = y + 12
    local cx, room_left = x, true
    for _, item in ipairs(sum.by_system) do
      local label = item.fam.label .. "  " .. (item.line or "")
      local lw = retro.measure(g, label, 8, t.body_face) + 30
      if cx + lw > g.right then
        cx, y = x, y + 18
        if y + 16 > buttons_y - 4 then room_left = false; break end
      end
      S.mark(g, F, item.fam, cx, y, 20, 14)
      retro.text(g, label, cx + 24, y, { color = t.text, on = "background" })
      cx = cx + lw + 8
    end
    -- Then a line for each system whose games no machine here plays: the
    -- total counts them, so the page says why they are not listed above.
    for i, item in ipairs(unplayed) do
      if not room_left then break end
      if #sum.by_system > 0 or i > 1 then y = y + 18 end
      if y + 16 > buttons_y - 4 then break end
      local line = item.label .. "  " .. item.line .. "  ·  install its core in Get More"
      retro.text(g, retro.fit(g, line, w), x, y, { color = t.text, on = "background", dim = true })
    end
  end

  S.buttons(g, x, buttons_y, BUTTONS, focus)
end

-- The summary with the library total, which also counts games no machine
-- here plays, and a game that two machines play once.
local function full_summary()
  local sum = summary()
  if all_games then sum.games, sum.known, sum.more, sum.total = all_games, true, false, true end
  -- What the scan found stands in until the library is counted after it.
  if (looking or not all_games) and games_seen > sum.games then
    sum.games, sum.known, sum.more, sum.total = games_seen, true, false, true
  end
  -- The machines' own counts can hold a game twice, so they don't stand in.
  sum.uncounted = not sum.total and (counting or count_due ~= nil)
  if not sum.known and F.library_failed() then
    sum.number = "?"
  elseif sum.uncounted or (sum.checking and not sum.total) then
    sum.number = "…"
  else
    sum.number = sum.games .. (sum.more and "+" or "")
  end
  return sum
end

-- An unchanged screen keeps the frame already presented. The key holds
-- everything the page shows, so a slow draw on a busy DE25 costs one
-- frame, not every frame.
function draw()
  local sum = full_summary()
  local parts = { focus, tostring(skipped_any()), tostring(sum.checking), sum.number, tostring(sum.uncounted),
    sum.ready, sum.on_kit, tostring(looking), files_seen }
  for _, f in ipairs(sum.firmware) do
    parts[#parts + 1] = table.concat({ "fw", f.label, detail(f) or "", tostring(F.icon(f) ~= nil) }, "\2")
  end
  for _, item in ipairs(sum.by_system) do
    parts[#parts + 1] = table.concat({ "sys", item.fam.label, item.line or "", tostring(F.icon(item.fam) ~= nil) }, "\2")
  end
  for _, item in ipairs(sum.unplayed) do
    parts[#parts + 1] = table.concat({ "none", item.label, item.line }, "\2")
  end
  if S.reuse(table.concat(parts, "\1")) then return end
  draw_screen(sum)
  S.painted()
end
