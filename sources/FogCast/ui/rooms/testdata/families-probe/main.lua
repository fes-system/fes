-- Test-only room for the stdlib families module, which the GAMES / SYSTEMS
-- Home (example.home) builds its SYSTEMS wall on. One row per family:
-- label, state and the tile line, hit "family:<i>". Left and Right walk
-- the families and publish the focused one. Not shipped.

local F = require "families"
local C = F.colors
local families = F.list
local i = 1

local function publish()
  local f = families[i]
  if f then
    F.publish(f)
  else
    destination.set{ kind = "unresolved", label = "Home", status = "No computers are registered." }
  end
end

local function changed()
  if i > #families then i = math.max(1, #families) end
  publish()
end

function load()
  F.load(changed, true)
  publish()
end

function update()
  F.update()
end

function on_resume()
  F.reload()
end

function on_input(cmd)
  if cmd == "right" and i < #families then
    i = i + 1
  elseif cmd == "left" and i > 1 then
    i = i - 1
  else
    return false
  end
  publish()
  return true
end

function on_activate(id)
  local n = tonumber(string.match(id, "^family:(%d+)$") or "")
  if n and families[n] then
    i = n
    publish()
  end
end

function draw()
  gfx.clear(C.background)
  for n, f in ipairs(families) do
    local y = 8 + (n - 1) * 30
    local state, line = F.tile(f)
    F.text(f.label, 8, y, 16, n == i, C.text, 400)
    F.text(state, 420, y, 16, nil, C.secondary, 300)
    if line ~= "" then F.text(line, 740, y, 16, nil, C.secondary, 500) end
    gfx.hit("family:" .. n, 0, y, 1280, 28)
  end
end
