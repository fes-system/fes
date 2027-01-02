-- The Sinclair setup: fit an expansion and choose a cassette before
-- starting a ZX81, ZX80 or Timex Sinclair, in the late-90s look of Home and
-- the system view (stdlib retro's grid, theme colours and faces).
-- Hardware facts and saved selections come from the host. Only navigation
-- belongs in store. A saved setup is the next launch, never a RAM snapshot.
-- Focus is a frame and a ▶, never colour alone.
local T, K, TITLE, BODY, overlay = {}, {}, "bold", "regular", false
-- The connector cards keep their own colours in every theme: a card is
-- hardware, not a theme surface. An unavailable card is drawn dull.
local CARD, CARD_OFF, BRASS = "#5c7a6b", "#53625a", "#b69252"
-- The scrim drawn over a running machine (background()).
local SCRIM = "#080810"
local function ink(c, surface, dim)
  if not room.ink or type(c) ~= "string" then return c end
  return room.ink(c, surface, dim)
end
-- Each picture is painted in one appearance.
local function appearance()
  overlay = room.overlay and true or false
  T = room.theme or {}
  TITLE = T.title_face or "bold"
  BODY = T.body_face or "regular"
  -- The inks this room uses, worked out once per appearance.
  K = {}
  -- Over a running machine the page is the dark scrim, not the theme's
  -- background, so text on it is read against the scrim.
  local page = overlay and SCRIM or "background"
  K.bevel_dark_surface_dim = ink(T.bevel_dark, "surface", true)
  K.highlight_background = ink(T.highlight, page)
  K.highlight_header_bar = ink(T.highlight, "header_bar")
  K.on_accent_highlight = ink(T.on_accent, "highlight")
  K.on_accent_raised = ink(T.on_accent, "raised")
  K.secondary_background_dim = ink(T.secondary, page, true)
  K.secondary_header_bar_dim = ink(T.secondary, "header_bar", true)
  K.secondary_raised_dim = ink(T.secondary, "raised", true)
  K.secondary_surface_dim = ink(T.secondary, "surface", true)
  K.text_background = ink(T.text, page)
  K.text_footer_bar = ink(T.text, "footer_bar")
  K.text_raised = ink(T.text, "raised")
  K.text_surface = ink(T.text, "surface")
end
-- A presented frame may be reused only in the appearance it was painted in.
local function same_appearance()
  return (room.overlay and true or false) == overlay
end
local data, machine, art
local systems = require "systems"
local initial_core_id = room.initial_core_id or "fes.zx81"
local function model()
  local id = machine and machine.core_id or initial_core_id
  if id == "" then id = "fes.zx81" end
  local family = systems.family_by_core[id]
  if not family then return systems.row(id) end
  return family.id == "zx81" and systems.by_id[id] or systems.row("fes.zx81")
end
local function workshop_title() return model().label .. " setup" end
-- The launcher shows the family's firmware card: once on its first opening,
-- and again from the Firmware button.
local function firmware_info(first_use)
  local family = systems.family(model().id)
  local ids = {}
  for _, variant in ipairs(family.variants) do ids[#ids + 1] = variant.id end
  hardware.firmware_info({core_id=model().id, family_id=family.id, family_label=family.label, core_ids=ids, first_use=first_use})
end
local opening_message = "Finding your " .. model().label .. " setups..."
local initial_game_id = room.initial_game_id or ""
local initial_selection_pending = false
local chosen, inspected = "", ""
local focus = "socket"
local controls = {}
local loading, saving, stale = false, false, true
local refresh_pending = false
local message, read_error = opening_message, ""
local last_read, page = 0, 1
-- The logical grid (see stdlib retro): whole-pixel layout at an integer scale.
local scale, ox, oy, W, H = 1, 0, 0, 640, 360
local function measure_grid()
  local RW, RH = room.width or 1280, room.height or 720
  scale = math.max(1, math.floor(math.min(RW / 512, RH / 300)))
  W, H = math.floor(RW / scale), math.floor(RH / scale)
  ox, oy = math.floor((RW - W * scale) / 2), math.floor((RH - H * scale) / 2)
end
local HEAD_H, TOP = 20, 56
local cmds, pool = {}, {}
local heights, widths, fit_cache, wrap_cache = {}, {}, {}, {}
local bars = {}
-- Last presented picture. draw() reuses it until one of these changes.
local held_w, held_h = -1, -1
local held_focus, held_page, held_inspected, held_chosen
local held_loading, held_saving, held_stale
local held_message, held_read_error
local held_art, held_data, held_machine, held_overlay

-- Command rows are reused across pictures. A fresh open still fills them
-- once; the refresh that follows a later visit writes into the same rows.
local function take()
  local n = #pool
  if n == 0 then return {} end
  local row = pool[n]
  pool[n] = nil
  return row
end
local function recycle()
  for i = #cmds, 1, -1 do
    pool[#pool+1] = cmds[i]
    cmds[i] = nil
  end
end
-- sink is set while the lower half is appended to a picture already presented.
local sink
local function push(row)
  local dest = sink or cmds
  dest[#dest+1] = row
end
local function clear_row(c)
  local row = take()
  row[1], row[2] = "c", c
  row[3], row[4], row[5], row[6], row[7], row[8], row[9] = nil, nil, nil, nil, nil, nil, nil
  push(row)
end
local function rect(x,y,w,h,c)
  local row = take()
  row[1], row[2], row[3], row[4], row[5], row[6] = "r", ox+x*scale, oy+y*scale, w*scale, h*scale, c
  row[7], row[8], row[9] = nil, nil, nil
  push(row)
end
-- Text sizes are logical, as in stdlib retro: 8 is the pixel face's design
-- size and the terminal face's half size.
local function px(size, face) return size * scale * (face == "terminal" and 2 or 1) end
local function text(s,x,y,size,c,w,face,align)
  if not s or s == "" then return end
  local row = take()
  row[1], row[2], row[3], row[4] = "t", s, ox+x*scale, oy+y*scale
  row[5], row[6], row[7], row[8], row[9] = px(size, face or BODY), c or T.text, (w or 0)*scale, face or BODY, align or "left"
  push(row)
end
local function hit(id,x,y,w,h)
  local row = take()
  row[1], row[2], row[3], row[4], row[5], row[6] = "h", id, ox+x*scale, oy+y*scale, w*scale, h*scale
  row[7], row[8], row[9] = nil, nil, nil
  push(row)
end
local function blit(img,x,y,w,h)
  local row = take()
  row[1], row[2], row[3], row[4], row[5], row[6] = "i", img, ox+x*scale, oy+y*scale, w*scale, h*scale
  row[7], row[8], row[9] = nil, nil, nil
  push(row)
end
-- Glyph height depends on the size and face, not the words. Measured once.
local function text_height(size, face)
  local p = px(size, face)
  local key = face .. p
  local h = heights[key]
  if not h then
    local _, measured = gfx.measure("Ag", p, face)
    h = measured
    heights[key] = h
  end
  return math.ceil(h / scale)
end
local function text_width(s, size, face)
  local p = px(size, face)
  local key = face .. p .. "\0" .. s
  local w = widths[key]
  if not w then
    w = gfx.measure(s, p, face)
    widths[key] = w
  end
  return math.ceil(w / scale)
end
-- Keep a host label inside w logical pixels. A label that does not fit
-- keeps its start and its end, so two long labels stay distinct.
local function fit_name(s, size, w, face)
  s = s or ""
  local p = px(size, face)
  local limit = w * scale
  local key = s .. "\0" .. p .. "\0" .. math.floor(limit) .. face
  local cached = fit_cache[key]
  if cached then return cached end
  if gfx.measure(s, p, face) <= limit then fit_cache[key] = s return s end
  local chars = {}
  for ch in s:gmatch("[%z\1-\127\194-\244][\128-\191]*") do chars[#chars+1] = ch end
  if #chars < 2 then fit_cache[key] = s return s end
  local ell = "…"
  local function piece(i, j) return table.concat(chars, "", i, j) end
  local function width(candidate) return gfx.measure(candidate, p, face) end
  local keep = 1
  while keep < #chars and width(ell .. piece(#chars - keep, #chars)) <= limit do keep = keep + 1 end
  local best = ell .. piece(#chars - keep + 1, #chars)
  local head = 0
  while head < #chars - keep do
    local candidate = piece(1, head + 1) .. ell .. piece(#chars - keep + 1, #chars)
    if width(candidate) > limit then break end
    head = head + 1
    best = candidate
  end
  fit_cache[key] = best
  return best
end
local function wrapped(s, size, max_lines, w, face)
  s = s or ""
  local p = px(size, face)
  local limit = w*scale
  local key = s .. "\0" .. p .. "\0" .. math.floor(limit) .. "\0" .. max_lines .. face
  local cached = wrap_cache[key]
  if cached then return cached end
  cached = {}
  local line, n, done = "", 0, false
  for word in s:gmatch("%S+") do
    local next_line = line == "" and word or line.." "..word
    if gfx.measure(next_line, p, face) > limit and line ~= "" then
      if n + 1 >= max_lines then
        -- Last allowed line: say that the text continues.
        cached[#cached+1] = line.." …"
        done = true
        break
      end
      cached[#cached+1] = line
      n = n + 1
      line = word
    else line = next_line end
  end
  if not done and line ~= "" then cached[#cached+1] = line end
  wrap_cache[key] = cached
  return cached
end
-- One line, cut at a word with "…" when it does not fit.
local function line_of(s, w)
  return wrapped(s, 8, 1, w, BODY)[1] or ""
end
local function lines(s,x,y,w,max_lines,c)
  for i, line in ipairs(wrapped(s, 8, max_lines, w, BODY)) do text(line, x, y+(i-1)*10, 8, c, w, BODY) end
end
local function outline(x,y,w,h,t,c)
  rect(x,y,w,t,c) rect(x,y+h-t,w,t,c) rect(x,y,t,h,c) rect(x+w-t,y,t,h,c)
end
local function bevel(x, y, w, h, fill, inset)
  local light, dark = T.bevel_light, T.bevel_dark
  if inset then light, dark = dark, light end
  -- Three rects: light frame, dark lower-right edge, fill.
  rect(x, y, w, h, light)
  rect(x + 1, y + 1, w - 1, h - 1, dark)
  rect(x + 1, y + 1, w - 2, h - 2, fill or T.raised)
end
local function select_bar(x, y, w, h)
  local top_c, bottom_c = T.highlight, T.highlight_end or T.highlight
  if top_c == bottom_c then
    rect(x, y, w, h, top_c)
    return
  end
  local key = w .. "x" .. h .. top_c .. bottom_c
  local img = bars[key]
  if not img then
    img = image.gradient(w, h, top_c, bottom_c, math.max(2, math.min(h, 8)))
    bars[key] = img
  end
  blit(img, x, y, w, h)
end
-- Focus: retro.focus's 2-logical-px highlight frame outside the control and a
-- ▶ before it where there is room (held steady: this room reuses pictures).
local function focus_mark(x, y, w, h)
  outline(x - 2, y - 2, w + 4, h + 4, 2, T.highlight)
  if x >= 12 then text("▶", x - 11, y + math.floor((h - 8) / 2), 8, T.highlight, 0, "pixel") end
end
-- primary marks the main action; it is a highlight bar while enabled.
local function button(id,label,x,y,w,h,enabled,fn,primary)
  local on = enabled and true or false
  local filled = primary and on
  if filled then select_bar(x, y, w, h) else bevel(x, y, w, h, on and T.raised or T.surface) end
  text(label, x + 2, y + math.floor((h - 16) / 2) + 1, 8, (filled and K.on_accent_highlight or (on and K.on_accent_raised or K.bevel_dark_surface_dim)), w - 4, BODY, "center")
  if id == focus then focus_mark(x, y, w, h) end
  hit(id,x,y,w,h)
  controls[#controls+1] = {id=id,x=x+w/2,y=y+h/2,fn=fn,enabled=enabled}
end
local function scene_same_except_art()
  if room.width ~= held_w or room.height ~= held_h or focus ~= held_focus or page ~= held_page then return false end
  if loading ~= held_loading or saving ~= held_saving or stale ~= held_stale then return false end
  if message ~= held_message or read_error ~= held_read_error or inspected ~= held_inspected or chosen ~= held_chosen then return false end
  if data ~= held_data or machine ~= held_machine then return false end
  if (room.overlay and true or false) ~= held_overlay then return false end
  return true
end
local function scene_same()
  local ready = art and art.ready and true or false
  return ready == held_art and scene_same_except_art()
end
local function remember_scene()
  held_w, held_h = room.width, room.height
  held_focus, held_page = focus, page
  held_inspected, held_chosen = inspected, chosen
  held_loading, held_saving, held_stale = loading, saving, stale
  held_message, held_read_error = message, read_error
  held_art = art and art.ready and true or false
  held_data, held_machine = data, machine
  held_overlay = overlay
end
local function remember()
  store.set("navigation",{game_id=chosen,inspected=inspected,focus=focus,page=page})
end
local function current_session()
  return data and data.session
end
local function running()
  local s = current_session()
  return s and s.state == "active"
end
local function current()
  return running() and machine and current_session().game_id == machine.game_id
end
local function label(id)
  if not id or id == "" then return "Empty socket" end
  for _,c in ipairs(machine and machine.choices or {}) do if c.expansion_id == id then return c.label end end
  return "Expansion "..id:sub(1,8)
end
local function choice()
  for _,c in ipairs(machine and machine.choices or {}) do if c.expansion_id == inspected then return c end end
end
local function pending()
  local launch_package=machine and machine.launch_package_id ~= "" and machine.launch_package_id or machine and machine.package_id
  return current() and current_session().hardware_known and (current_session().package_id ~= launch_package or (current_session().expansion_id or "") ~= machine.draft_expansion_id)
end
local function read()
  if loading or saving then refresh_pending=true return end
  refresh_pending=false
  loading = true
  last_read = room.time
  hardware.read(function(value,err)
    loading = false
    if refresh_pending then
      if not saving then read() end
      return
    end
    if err then
      stale=true read_error="Cannot refresh the host. "..err
    else
      stale=false read_error="" data=value
      machine=nil
      local list=value.machines or {}
      for _,m in ipairs(list) do if m.game_id == chosen then machine=m end end
      if not machine and value.session then
        for _,m in ipairs(list) do if m.game_id == value.session.game_id then machine=m end end
      end
      if not machine then machine=list[1] end
      if machine then
        chosen=machine.game_id
        if not choice() then inspected=machine.draft_expansion_id end
        page=math.max(1,math.min(page,math.ceil(math.max(1,#machine.choices)/3)))
      elseif initial_selection_pending then
        read_error="The selected "..model().label.." setup is no longer available."
      end
      initial_selection_pending=false
      if message == opening_message then message="Choose a card to see what it adds." end
    end
  end)
end
local function save(id)
  if not machine or stale or loading or saving then return end
  saving=true
  message="Saving your hardware setup..."
  hardware.select_expansion({game_id=machine.game_id,package_id=machine.package_id,expected_expansion_id=machine.draft_expansion_id,expansion_id=id},function(value,err)
    saving=false
    if err then message="Setup was not confirmed. Refreshing; please choose again. "..err
    else message="Setup saved on the host. Running memory is not saved." end
    -- A failed or ambiguous write is never replayed. Read the host again.
    read()
  end)
end
local function next_machine()
  if not data or #data.machines < 2 then return end
  local i=1
  for n,m in ipairs(data.machines) do if m.game_id == chosen then i=n end end
  machine=data.machines[i % #data.machines + 1]
  chosen=machine.game_id inspected=machine.draft_expansion_id page=1
  remember()
end

function load()
  destination.clear()
  local nav=store.get("navigation",{})
  chosen=initial_game_id ~= "" and initial_game_id or nav.game_id or ""
  initial_selection_pending=initial_game_id ~= ""
  inspected=nav.inspected or "" focus=nav.focus or "socket" page=nav.page or 1
  art=image.load("assets/zx81.png")
  firmware_info(true)
  read()
end
function on_resume() read() end
function unload() remember() end
function update(dt)
  if room.time-last_read >= 15 then read() end
end
local function activate(id)
  for _,c in ipairs(controls) do
    if c.id == id then
      focus=id remember()
      if c.enabled then c.fn() end
      return
    end
  end
end
function on_hover(id)
  for _,c in ipairs(controls) do if c.id == id then focus=id remember() return end end
end
function on_activate(id)
  -- The footer's B Back is a pointer target, not a focus stop.
  if id == "back" then rooms.back() return end
  activate(id)
end
function on_input(cmd)
  if cmd == "select" then activate(focus) return true end
  if cmd == "details" then message="Choose a card on the shelf. Its description appears beside the machine." return true end
  local index=1
  for i,c in ipairs(controls) do if c.id == focus then index=i end end
  if #controls == 0 then return false end
  if cmd == "tab" or cmd == "tab_prev" then
    index=(index-1+(cmd == "tab" and 1 or -1)) % #controls + 1
    focus=controls[index].id remember() return true
  end
  local dx,dy=0,0
  if cmd == "left" then dx=-1 elseif cmd == "right" then dx=1 elseif cmd == "up" then dy=-1 elseif cmd == "down" then dy=1 else return false end
  local here,best,score=controls[index],nil,math.huge
  for _,c in ipairs(controls) do
    local x,y=c.x-here.x,c.y-here.y
    local forward=x*dx+y*dy
    if forward > 1 then
      local cross=math.abs(dx ~= 0 and y or x)
      local distance=forward+cross*3
      if distance < score then score=distance best=c end
    end
  end
  if best then focus=best.id remember() end
  return true
end


-- A card on the rear connector. "fitted" is a ready saved card. "unavailable"
-- is a saved selection the host will not admit, drawn dull. "preview" is an
-- unsaved ready card, outlined and labelled.
local function connector_card(x,y,style)
  if style == "fitted" then
    rect(x,y,15,16,CARD) rect(x+2,y+13,11,3,BRASS)
  elseif style == "unavailable" then
    rect(x,y,15,16,CARD_OFF) rect(x+2,y+13,11,3,BRASS)
  else
    outline(x,y,15,16,1,CARD) rect(x+2,y+13,11,3,T.bevel_light)
  end
end

local function background()
  if overlay then
    -- A translucent scrim: the running machine stays visible behind it.
    clear_row({r = 8, g = 8, b = 16, a = 200})
    return
  end
  clear_row(T.background)
  local top_c, bottom_c = T.background, T.background_end or T.background
  if top_c ~= bottom_c then
    local key = "bg" .. W .. "x" .. H .. top_c .. bottom_c
    local img = bars[key]
    if not img then
      img = image.gradient(W, H, top_c, bottom_c)
      bars[key] = img
    end
    blit(img, 0, 0, W, H)
  end
end
local function header()
  rect(0, 0, W, HEAD_H, T.header_bar)
  rect(0, HEAD_H, W, 1, T.secondary)
  text("FES", 8, 6, 8, K.highlight_header_bar, 0, TITLE)
  text("SYSTEMS", 8 + text_width("FES", 8, TITLE) + 12, 6, 8, K.secondary_header_bar_dim, 0, TITLE)
end
local function footer()
  rect(0, H - 17, W, 1, T.secondary)
  rect(0, H - 16, W, 16, T.footer_bar)
  local x = 8
  for _, p in ipairs({{"A Choose"}, {"B Back", "back"}}) do
    local word = room.hint(p[1])
    local w = text_width(word, 8, BODY)
    text(word, x, H - 15, 8, K.text_footer_bar, 0, BODY)
    if p[2] then hit(p[2], x - 2, H - 16, w + 4, 16) end
    x = x + w + 16
  end
end

-- Cold opens used to build this whole picture inside the first draw, which
-- sat on the kit's 48ms hard budget. boot spreads that work:
-- 0 opening frame, 1 row cache and text metrics, 2 upper half, 3 lower half.
-- Focus, size, status or selection can change between those halves. The
-- upper half is painted again before the lower half is appended.
local boot = 0
local staged_controls, staged_art
local warm_done_flag, warm_upper_flag = false, false
local pool_rows = 160
local function warm_more()
  text_height(8, BODY)
  text_height(8, TITLE)
  text_height(16, TITLE)
  wrapped("Choose an expansion on the shelf. The host checks that it fits this exact machine.", 8, 2, math.floor(W * 0.5) - 16, BODY)
  warm_done_flag = true
end
local function paint_opening()
  controls = {}
  recycle()
  appearance()
  measure_grid()
  background()
  header()
  text(string.upper(workshop_title()), 8, 26, 16, K.highlight_background, W - 16, TITLE)
  text("Opening the workshop…", 8, TOP, 8, K.text_background, W - 16, BODY)
  gfx.paint(cmds)
end
local function picture(part)
  if part ~= "lower" and part ~= "append" then
    controls = {}
    recycle()
    sink = nil
    appearance()
    measure_grid()
    background()
  elseif part == "lower" then
    -- The upper half is already presented. Recycle its rows, then append.
    recycle()
    sink = {}
  end
  local c=choice()
  local saved_id=machine and machine.draft_expansion_id or ""
  local previewing=machine and inspected ~= "" and inspected ~= saved_id
  local has_socket=machine and machine.socket.supported
  -- A refreshed package can remove the focused socket, import action or card.
  -- Keep keyboard and controller focus on a visible, safe action in that case.
  local card_index=tonumber(string.match(focus or "", "^card:(%d+)$") or "")
  local missing_card=card_index and (not machine or (page-1)*3+card_index > #machine.choices)
  if data and ((not has_socket and (focus == "socket" or focus == "import_card" or card_index)) or missing_card) then
    focus="refresh" remember()
  end
  -- Rows from the bottom: footer, machine buttons, cassette, shelf.
  local by2 = H - 36
  local by = by2 - 18
  local cy = by - 14
  local sy = cy - 34
  local upper_end = sy - 18
  local lw = math.floor(W * 0.48)
  local readonly=data and data.expansion_selection == false
  local ty = TOP
  local rx = 8 + lw + 8
  local rw = W - 8 - rx
  if part ~= "lower" and part ~= "append" then

  -- Header: FES identity, the setup's name and the machine it is for.
  header()
  local title = string.upper(workshop_title())
  text(title, 8, 26, 16, K.highlight_background, W - 16, TITLE)
  local tw = text_width(title, 16, TITLE)
  text(fit_name(machine and machine.title or model().label, 8, W - 32 - tw, BODY), 24 + tw, 31, 8, K.text_background, W - 32 - tw, BODY, "right")
  local info=read_error ~= "" and read_error or (data and data.session_error ~= "" and "Session unavailable. Refresh before controlling the machine." or message)
  if machine and not machine.ready and read_error == "" then info=machine.unavailable_reason end
  -- Status stays under the title so lifecycle consequences never disappear.
  text(line_of(info, W - 16), 8, 44, 8, K.secondary_background_dim, W - 16, BODY)

  -- Machine card: the saved next start stays on the connector. A ready
  -- preview is outlined beside it and never replaces the saved card. Over a
  -- running machine the real one shows through instead of card and artwork.
  local ph = upper_end - TOP
  if not overlay then bevel(8, TOP, lw, ph, T.surface, true) end
  local panel_ink = overlay and "background" or "surface"
  text("Setup preview", 14, TOP + 4, 8, (overlay and K.secondary_background_dim or K.secondary_surface_dim), lw - 12, BODY)
  text(has_socket and "1 rear connector" or (machine and "No expansion socket" or "Socket unknown"), 14, TOP + 4, 8, (overlay and K.secondary_background_dim or K.secondary_surface_dim), lw - 12, BODY, "right")
  local ay, ah = TOP + 18, ph - 18 - 14
  local aw = math.min(lw - 12, math.floor(ah * 1.5))
  ah = math.floor(aw / 1.5)
  local ax = 8 + math.floor((lw - aw) / 2)
  if overlay then
    -- No artwork or silhouette: the running machine is behind the room.
  elseif model().id == "fes.zx81" and art and art.ready then
    blit(art, ax, ay, aw, ah)
  else
    -- A labelled machine silhouette keeps the room usable without artwork.
    local sw, sh = math.floor(aw * 0.8), math.floor(ah * 0.6)
    local sx, sy2 = 8 + math.floor((lw - sw) / 2), ay + ah - sh
    rect(sx, sy2, sw, sh, T.bevel_dark)
    rect(sx + 6, sy2 + 6, math.floor(sw * 0.5), math.floor(sh * 0.45), T.raised)
    local mw = math.floor(sw * 0.5) - 16
    text(fit_name(model().mark, 8, mw, TITLE), sx + sw - 8 - mw, sy2 + 8, 8, ink(T.text, T.bevel_dark), mw, TITLE, "right")
    text(line_of("Machine illustration unavailable", sw), sx, sy2 + sh - 12, 8, ink(T.text, T.bevel_dark), sw, BODY, "center")
  end
  local cx, cyc = ax + math.floor(aw * 0.45), ay + 14
  -- A supported package has one rear connector, not numbered internal slots.
  if has_socket then
    rect(cx + 15, cyc + 7, 12, 2, T.highlight)
  end
  -- Solid means the host still admits the saved card. An unavailable saved
  -- selection keeps its Next start label and is drawn dull. Only a ready
  -- preview is drawn beside it.
  local preview_ready=previewing and c and c.ready
  local saved_ready=false
  if machine and saved_id ~= "" then
    for _,item in ipairs(machine.choices or {}) do
      if item.expansion_id == saved_id and item.ready then saved_ready=true end
    end
  end
  local label_ink = overlay and "background" or "surface"
  if has_socket and saved_id ~= "" then
    connector_card(cx, cyc, saved_ready and "fitted" or "unavailable")
    text("Next start", cx, cyc - 11, 8, (overlay and K.text_background or K.text_surface), 0, BODY)
  end
  if has_socket and preview_ready then
    if saved_id ~= "" then
      connector_card(cx - 20, cyc, "preview")
      text("Preview", cx - 24, cyc + 4, 8, (overlay and K.text_background or K.text_surface), 0, BODY, "right")
    else
      connector_card(cx, cyc, "preview")
      text("Preview", cx, cyc - 11, 8, (overlay and K.text_background or K.text_surface), 0, BODY)
    end
  end
  if not machine or has_socket then
    local bw = math.min(96, 8 + lw - 6 - (cx + 29))
    button("socket","Rear expansion",cx + 29,cyc,bw,16,has_socket,function() focus="card:1" end)
  end
  local save_guidance=readonly and ("Open the "..workshop_title().." on the host computer to choose Fit & save.") or "A saved setup remembers the machine, not its running memory."
  text(line_of(save_guidance, lw - 12), 14, upper_end - 12, 8, (overlay and K.secondary_background_dim or K.secondary_surface_dim), lw - 12, BODY)

  -- Setup column: the three states together, then the change and its cost.
  -- Running is an observation. Without a session reading it is unknown,
  -- never "not running". A running machine whose load receipt does not say
  -- what is on the socket is still running; only its setup is unknown.
  local running_line
  local s=current_session()
  if not data then running_line="Running: checking…"
  elseif data.session_error ~= "" or not s then running_line="Running: unknown"
  elseif current() then running_line=s.hardware_known and ("Running: "..label(s.expansion_id)) or "Machine running · setup unavailable"
  elseif running() then running_line="Running: another title"
  elseif s.state == "idle" then running_line="Running: not running"
  else running_line="Running: "..(s.state ~= "" and s.state or "unknown") end
  if stale and data then running_line=running_line.." (may be out of date)" end
  text(running_line, rx, ty, 8, K.text_background, rw, BODY)
  text(machine and ("Next start: "..label(saved_id)) or "Next start: no machine setup", rx, ty + 11, 8, K.text_background, rw, BODY)
  if previewing then text("Previewing: "..label(inspected).." (not saved)", rx, ty + 22, 8, K.secondary_background_dim, rw, BODY)
  elseif pending() then text("Restart needed: Stop, then Start, to use Next start", rx, ty + 22, 8, K.highlight_background, rw, BODY) end
  rect(rx, ty + 34, rw, 1, T.secondary)
  local no_socket=machine and not machine.socket.supported
  text(no_socket and "NO EXPANSION SOCKET" or (c and ("REAR CONNECTOR · ONE EXPANSION"..(c.in_progress and " · IN PROGRESS" or "")) or "REAR CONNECTOR · ONE EXPANSION"), rx, ty + 38, 8, K.secondary_background_dim, rw, BODY)
  text(no_socket and "Expansion unavailable" or (c and c.label or "Empty socket"), rx, ty + 50, 8, K.highlight_background, rw, TITLE)
  local description=no_socket and "This machine package has no expansion socket." or (c and c.description or "Choose an expansion on the shelf. The host checks that it fits this exact machine.")
  if c and not c.ready then description=c.unavailable_reason end
  lines(description, rx, ty + 62, rw, 2, K.text_background)
  -- expansion_selection is this listener's save permission. Content
  -- readiness stays on the socket and the card. An omitted field is an
  -- older unpaired host and keeps the existing save.
  local save_here=not data or data.expansion_selection ~= false
  local can_edit=machine and machine.socket.supported and save_here and not stale and not loading and not saving
  local fit=c and c.ready and c.expansion_id ~= saved_id
  local fw = math.floor((rw - 6) * 0.58)
  button("fit","Fit & save setup", rx, ty + 86, fw, 16, can_edit and fit, function() save(inspected) end, not running())
  button("remove","Remove & save", rx + fw + 6, ty + 86, rw - fw - 6, 16, can_edit and saved_id ~= "", function() inspected="" save("") end)
  end
  if part == "upper" then return end

  local setup_notice=pending() and "Restart needed: the running machine still uses its old setup." or (readonly and "Inspect only. This FES cannot save Next start." or "Changing the setup needs a restart.")
  local ny = ty + 108
  if ny + 24 <= upper_end + 4 then
    bevel(rx, ny, rw, 24, T.surface, true)
    rect(rx, ny, 3, 24, T.highlight)
    text(line_of(setup_notice, rw - 12), rx + 7, ny + 2, 8, K.text_surface, rw - 12, BODY)
    text(line_of("Stopping clears memory. Saving a setup never saves RAM.", rw - 12), rx + 7, ny + 12, 8, K.secondary_surface_dim, rw - 12, BODY)
  else
    -- Compact (1024x600) has one line. While a machine runs, Stop is one
    -- press away, so its consequence wins; the restart need is already in
    -- the Running / Next start lines above.
    local only = running() and "Stopping clears memory." or setup_notice
    text(line_of(only, rw), rx, ny, 8, K.highlight_background, rw, BODY)
  end

  -- Expansion shelf: inspecting a card changes only the preview.
  text("EXPANSION SHELF", 8, sy - 13, 8, K.secondary_background_dim, 200, TITLE)
  local choices=machine and machine.choices or {}
  local start=(page-1)*3+1
  local cw = math.floor((W - 16 - 12) / 3)
  for n=1,3 do
    local item=choices[start+n-1]
    if item then
      local x=8+(n-1)*(cw+6)
      local id="card:"..n
      local looking = inspected == item.expansion_id
      bevel(x, sy, cw, 30, looking and T.surface or T.raised, looking)
      if focus == id then focus_mark(x, sy, cw, 30) end
      -- Deliberately generic card art; appearance is not a feature claim.
      rect(x+5, sy+6, 10, 14, item.ready and CARD or CARD_OFF)
      rect(x+6, sy+17, 8, 3, BRASS)
      text(fit_name(item.label, 8, cw - 24, BODY), x+20, sy+4, 8, (looking and K.text_surface or K.text_raised), cw - 24, BODY)
      local card_status=item.expansion_id == saved_id and "Saved for next start" or (item.ready and "Fits this machine" or "Unavailable")
      if looking and item.expansion_id ~= saved_id then card_status="Preview · "..card_status end
      if item.in_progress then card_status="In progress · "..card_status end
      text(fit_name(card_status, 8, cw - 24, BODY), x+20, sy+16, 8, (looking and K.secondary_surface_dim or K.secondary_raised_dim), cw - 24, BODY)
      hit(id, x, sy, cw, 30)
      local preview_note="Previewing. Choose Fit & save setup to use it at the next start."
      if data and data.expansion_selection == false then preview_note="Previewing. This FES cannot save it." end
      controls[#controls+1]={id=id,x=x+cw/2,y=sy+15,enabled=true,fn=function() inspected=item.expansion_id message=item.ready and preview_note or item.unavailable_reason remember() end}
    end
  end
  if #choices == 0 then
    local nw = W - 16
    if not machine then
      text(line_of("Add a "..model().label.." setup in the FPGA library to begin.", nw), 8, sy + 4, 8, K.text_background, nw, BODY)
    elseif machine.socket.supported then
      text("RAM, Zon X and QS expansions supported.", 8, sy + 4, 8, K.text_background, nw, BODY)
      text("Import a card archive to add it to this shelf.", 8, sy + 16, 8, K.secondary_background_dim, nw, BODY)
    else
      text("Expansions are unavailable for this machine package.", 8, sy + 4, 8, K.text_background, nw, BODY)
    end
  end
  -- Shelf tools on the heading's line, right-aligned, in reading order.
  local tw_more, tw_refresh, tw_import = 88, 96, 144
  local tx = W - 8 - tw_import - 6 - tw_refresh - 6 - tw_more
  local ty2 = sy - 16
  button("shelf_page","More cards", tx, ty2, tw_more, 13, #choices > 3, function() page=page % math.ceil(#choices/3)+1 remember() end)
  button("refresh",loading and "Checking..." or "Refresh", tx + tw_more + 6, ty2, tw_refresh, 13, not loading and not saving, function() read() end)
  if not machine or has_socket then
    button("import_card","Import expansion", W - 8 - tw_import, ty2, tw_import, 13, has_socket and not running() and not stale, function() hardware.import_expansion{game_id=machine.game_id,package_id=machine.package_id} end)
  end

  -- The host cassette label, on its own row above the machine controls.
  -- A starter uses its display name. An import uses its recorded basename;
  -- the digest label is the fallback when no filename is recorded. A long
  -- label keeps its start and its end.
  rect(8, cy - 3, W - 16, 1, T.secondary)
  local tape_name=machine and machine.media_name ~= "" and machine.media_name or "No cassette"
  text("Cassette", 8, cy, 8, K.secondary_background_dim, 60, BODY)
  local nx = 8 + text_width("Cassette", 8, BODY) + 10
  text(fit_name(tape_name, 8, W - 8 - nx, BODY), nx, cy, 8, K.text_background, W - 8 - nx, BODY)
  local can_control=not stale and not loading and data and data.session_error == ""
  local can_play=machine and machine.ready and not stale and not loading and not saving and data and data.session and data.session.state == "idle" and data.session_error == ""
  -- Two rows of three: the start row, then the setup row.
  local bw = math.floor((W - 16 - 2 * 6) / 3)
  local function at(i) return 8 + ((i - 1) % 3) * (bw + 6) end
  local function row_y(i) return i <= 3 and by or by2 end
  button("power",running() and (current() and "Stop machine" or "Machine in use") or "Start machine",at(1),row_y(1),bw,16,(current() and can_control and current_session().hardware_known) or can_play,function()
    if running() then session.stop(current_session())
    elseif machine.launch_package_id and machine.launch_package_id ~= "" then session.launch(machine.game_id,machine.launch_package_id,machine.package_id)
    else session.launch(machine.game_id) end
  end,not previewing and not running())
  button("tape",running() and "Choose / eject tape" or "Choose cassette",at(2),row_y(2),bw,16,(current() and can_control and current_session().tape_available) or (machine and machine.ready and data and data.session and data.session.state == "idle" and data.session_error == "" and not stale and not loading and not saving),function()
    if running() then session.open_tape(current_session())
    else hardware.open_tapes{game_id=machine.game_id,core_id=machine.core_id,package_id=machine.package_id,expected_media_id=machine.media_id or ""} end
  end)
  button("resume","Return to play",at(3),row_y(3),bw,16,running(),function() session.resume() end,running())
  button("setup","Next setup",at(4),row_y(4),bw,16,data and #data.machines > 1,function() next_machine() end)
  button("setup_library","Set up "..model().mark,at(5),row_y(5),bw,16,not running(),function() hardware.setup{core_id=model().id} end)
  button("firmware","Firmware",at(6),row_y(6),bw,16,true,function() firmware_info(false) end)
  footer()
  if part == "lower" then
    gfx.extend(sink)
    for i = 1, #sink do cmds[#cmds+1] = sink[i] end
    sink = nil
  end
end
local function boot_step()
  if boot == 0 then
    paint_opening()
    boot = 1
    return
  end
  if boot == 1 then
    if #pool < pool_rows then
      recycle()
      local add = math.min(40, pool_rows - #pool)
      for _ = 1, add do pool[#pool+1] = {} end
    elseif not warm_done_flag then
      warm_more()
    elseif not warm_upper_flag then
      -- Dry run of the upper half on its own callback: it fills the
      -- measure caches so the first presented upper half only paints.
      warm_upper_flag = true
      picture("upper")
      recycle()
      controls = {}
      -- picture() re-read the appearance, so repaint the opening in it.
      paint_opening()
      return
    else
      boot = 2
    end
    if room.presented and same_appearance() and gfx.reuse() then return end
    paint_opening()
    return
  end
  if boot == 2 then
    picture("upper")
    gfx.paint(cmds)
    -- remember_scene records the inputs this half used. The next draw
    -- appends the lower half only while those inputs still match.
    remember_scene()
    boot = 3
    return
  end
  if not scene_same() then
    boot = 2
    if not same_appearance() then
      -- Never keep the upper half over a machine it was not painted for.
      paint_opening()
      return
    end
    if room.presented and gfx.reuse() then return end
    return
  end
  picture("lower")
  boot = 4
  remember_scene()
end
function draw()
  -- The kit draw callback has a 12ms soft budget and a 48ms hard budget.
  -- After the first picture, rebuild only when its inputs change.
  -- An image can finish decoding after the picture is on screen. Build its
  -- replacement in two draws while keeping the complete old picture and its
  -- controls live. This bounds cold-open work without showing half a UI.
  local art_ready = art and art.ready and true or false
  if boot == 4 and art_ready ~= held_art and room.presented and scene_same_except_art() then
    local previous_controls = controls
    picture("upper")
    staged_controls = controls
    controls = previous_controls
    staged_art = art_ready
    boot = 5
    gfx.reuse()
    return
  end
  if boot == 5 then
    if not room.presented or not same_appearance() then
      staged_controls, staged_art = nil, nil
      boot = 0
      paint_opening()
      return
    end
    if not scene_same_except_art() or art_ready ~= staged_art then
      staged_controls, staged_art = nil, nil
      boot = 4
      gfx.reuse()
      return
    end
    controls = staged_controls
    staged_controls, staged_art = nil, nil
    picture("append")
    gfx.paint(cmds)
    boot = 4
    remember_scene()
    return
  end
  if boot == 4 and scene_same() and room.presented and gfx.reuse() then return end
  if boot < 4 then
    boot_step()
    return
  end
  picture("all")
  gfx.paint(cmds)
  remember_scene()
end
