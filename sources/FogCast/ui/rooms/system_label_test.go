package rooms

import (
	"strings"
	"testing"
	"time"
)

// Scanned games of a computer family are named for it, as on the setup
// games step's "Arrived so far" and on Home's tiles, not "ATARI-ST".
func TestRoomsNameComputerFamiliesBySystem(t *testing.T) {
	src := `
local retro = require "retro"
function draw()
  gfx.clear("#000000")
  log(room.system_label("atari-st") .. "|" .. room.system_label("c64") .. "|" .. room.system_label("spectrum") .. "|" .. room.system_label("nope"))
  retro.cover(retro.grid(), {title = "Elite", system = "atari-st"}, 0, 0, 80, 100, {})
end
`
	inst, err := New(memPack(t, "test.system-label", src, nil), withPresentations(Options{Width: 640, Height: 360}))
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	if err := inst.Load(); err != nil {
		t.Fatal(err)
	}
	inst.Step(time.Now())
	if inst.Err() != nil {
		t.Fatal(inst.Err())
	}
	logs := strings.Join(inst.Logs(), "\n")
	if !strings.Contains(logs, "Atari ST|Commodore 64|ZX Spectrum|") {
		t.Fatalf("system labels = %q", logs)
	}
	if text := frameText(inst.Frame()); strings.Contains(text, "ATARI-ST") {
		t.Fatalf("tile mark is the raw id:\n%s", text)
	}
}
