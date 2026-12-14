package tenfoot

import (
	"testing"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// retroSampler draws a GAMES-shaped screen from the stdlib retro kit: the
// gradient field, chrome strips, bevelled rail, a cover shelf of generated
// box art with focus, and the button legend.
const retroSampler = `
local retro = require "retro"
local covers = {
  { "Lunar Courier", "ZX", "computers" }, { "Bit Garden", "ZX81", "computers" },
  { "Neon Kestrel", "SMS", "consoles" }, { "Tin Comet", "ARC", "arcade" },
  { "Glass Orbit", "GB", "handhelds" }, { "Salt Road", "64", "computers" },
  { "Fogbound", "ST", "computers" }, { "Moss Engine", "XT", "computers" },
  { "Harbour Mail", "+3", "computers" }, { "A Very Long Title That Wraps Twice", "C64", "computers" },
}
function load() end
function draw()
  local g = retro.grid()
  local th = room.theme
  gfx.clear(th.background)
  retro.background(g)
  retro.rect(g, 0, 0, g.w, 20, th.header_bar)
  retro.rect(g, 0, 20, g.w, 1, th.secondary)
  retro.text(g, "FES", 8, 6, { title = true, color = th.highlight })
  retro.select_bar(g, g.w / 2 - 70, 3, 52, 14)
  retro.text(g, "GAMES", g.w / 2 - 64, 6, { title = true, color = th.on_accent })
  retro.text(g, "SYSTEMS", g.w / 2 + 2, 6, { title = true, color = th.bevel_light })
  retro.text(g, room.kit_name(), g.w - 8, 6, { title = true, color = th.bevel_light, align = "right" })
  retro.bevel(g, 8, 28, 112, g.h - 52)
  local filters = { "All", "Favourites", "Recent", "Computers", "Consoles", "Handhelds", "Arcade" }
  for i, f in ipairs(filters) do
    local y = 36 + (i - 1) * 20
    if i == 4 then
      retro.select_bar(g, 12, y - 2, 104, 18)
      retro.text(g, f, 18, y, { color = th.on_accent })
    else
      retro.text(g, f, 18, y, { color = th.on_accent })
    end
  end
  local cols = math.floor((g.w - 136) / 98)
  local ch = math.floor((g.h - 34 - 70) / 2) - 8
  for i = 1, cols * 2 do
    local c = covers[i]
    local col, row = (i - 1) % cols, math.floor((i - 1) / cols)
    local x, y = 136 + col * 98, 34 + row * (ch + 10)
    retro.boxart(g, x, y, 84, ch, { title = c[1], mark = c[2], class = c[3] })
    if i == 3 then retro.focus(g, x, y, 84, ch) end
  end
  retro.bevel(g, 136, g.h - 58, g.w - 144, 34, { inset = true, fill = th.label_bar })
  retro.text(g, "Neon Kestrel  1989  Fogworks", 144, g.h - 52, { color = th.text })
  retro.rect(g, 0, g.h - 17, g.w, 1, th.secondary)
  retro.rect(g, 0, g.h - 16, g.w, 16, th.footer_bar)
  retro.text(g, "A Play   B Back   X Filter   Y Info", 8, g.h - 15, { color = th.text })
end`

func TestRetroThemeDrawsOnThePixelGrid(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		host := newRoomHost(t)
		app := newTestApp(NewClient(host.server.URL, host.server.Client()), size.w, size.h, 50)
		app.SetTheme(theme.Retro())
		app.SetKitDisplay("")
		app.SetKitName("Bench DE25")
		app.SetRooms(rooms.NewIndex([]rooms.Pack{testRoomPack(t, "test.retro", retroSampler)}), t.TempDir())
		app.mu.Lock()
		app.openRoomLocked("test.retro")
		app.mu.Unlock()
		snap := waitFor(t, app, "retro sampler drawn", func(s Snapshot) bool {
			return s.Room.Open && s.Room.ID == "test.retro" && roomTextHas(s, "Neon Kestrel  1989")
		})
		if snap.Room.Err != "" {
			t.Fatal(snap.Room.Err)
		}
		gradients, pixel, terminal := 0, 0, 0
		for _, op := range snap.Room.Frame.Ops {
			switch {
			case op.Kind == rooms.OpImage:
				gradients++
			case op.Kind == rooms.OpText && op.Face == gfx.WeightPixel:
				pixel++
				if op.Size%gfx.PixelGrid(gfx.WeightPixel) != 0 {
					t.Fatalf("pixel text %q at %d px is off the grid", op.Text, op.Size)
				}
			case op.Kind == rooms.OpText && op.Face == gfx.WeightTerminal:
				terminal++
			}
			if op.Kind == rooms.OpRect && (int(op.X)%2 != 0 || int(op.W)%2 != 0) {
				t.Fatalf("rect %+v is off the 2× grid", op)
			}
		}
		if gradients < 8 || pixel == 0 || terminal == 0 {
			t.Fatalf("gradients %d, pixel text %d, terminal text %d", gradients, pixel, terminal)
		}
		writeHomeScreenshot(t, snap, "retro-sampler")
	}
}
