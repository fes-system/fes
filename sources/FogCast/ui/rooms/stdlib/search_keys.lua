-- The on-screen keys a pad types a search with, shared by Home's Search and
-- the system view's. It holds the layout and the edits; each room draws the
-- keys in its own look.
local M = {}

M.MAX = 40 -- longest search text, in bytes
M.ROWS = { "ABCDEFGHIJ", "KLMNOPQRST", "UVWXYZ0123", "456789-'.&" }
M.COLUMNS = 10

-- keys lists every key with its row, first column and column span. It is
-- built on first use, so a room pays nothing for it while it opens.
local list
function M.keys()
  if list then return list end
  list = {}
  for r, row in ipairs(M.ROWS) do
    for c = 1, #row do
      local char = string.sub(row, c, c)
      list[#list + 1] = { label = char, text = char, row = r, col = c - 1, span = 1 }
    end
  end
  list[#list + 1] = { label = "SPACE", text = " ", row = 5, col = 0, span = 4 }
  list[#list + 1] = { label = "DELETE", action = "delete", row = 5, col = 4, span = 3 }
  list[#list + 1] = { label = "DONE", action = "done", row = 5, col = 7, span = 3 }
  return list
end

-- move returns the key beside key i, or i at an edge. The key above or below
-- is the one in that row whose span covers this key's first column.
function M.move(i, dx, dy)
  local keys = M.keys()
  local k = keys[i]
  for j, o in ipairs(keys) do
    if dx ~= 0 then
      if o.row == k.row and (dx > 0 and o.col == k.col + k.span or dx < 0 and o.col + o.span == k.col) then return j end
    elseif o.row == k.row + dy and k.col >= o.col and k.col < o.col + o.span then
      return j
    end
  end
  return i
end

-- add appends what fits of more, never part of a character.
function M.add(text, more)
  local n = math.min(#more, M.MAX - #text)
  if n <= 0 then return text end
  while n > 0 and n < #more and string.byte(more, n + 1) >= 0x80 and string.byte(more, n + 1) < 0xC0 do n = n - 1 end
  return text .. string.sub(more, 1, n)
end

-- delete removes the last character, not the last byte of one.
function M.delete(text)
  local cut = #text
  while cut > 1 and string.byte(text, cut) >= 0x80 and string.byte(text, cut) < 0xC0 do cut = cut - 1 end
  return string.sub(text, 1, cut - 1)
end

return M
