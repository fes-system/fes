package tenfoot

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// The in-game setup menu (example.system) in the retro look at both kit
// sizes: its own FES header and legend, no workbench footer, every control
// inside the room. Set FES_ROOM_SCREENSHOT_DIR to keep the PNGs.
func TestSystemRoomRetroRender(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			h := newRoomHost(t)
			h.mu.Lock()
			game := availableGame("c64-machine", "My Commodore 64", "fpga")
			game.CoreID = "fes.c64"
			h.games = []hostclient.Game{game}
			h.mu.Unlock()
			app := newTestApp(NewClient(h.server.URL, h.server.Client()), size.w, size.h)
			app.SetPrefsPath(filepath.Join(t.TempDir(), "tenfoot.json"))
			app.SetTheme(theme.Retro())
			app.SetRooms(rooms.NewIndex(rooms.Examples()), "")
			app.Start(t.Context())
			t.Cleanup(app.Stop)
			app.mu.Lock()
			// The first-use firmware card is its own test (firmware_card_test).
			app.firmwareCardSeen = map[string]bool{"c64": true, "fes.c64": true}
			app.openRoomWithSelectionLocked(systemRoomID, game.ID, roomModel{coreID: game.CoreID})
			app.mu.Unlock()
			s := waitFor(t, app, "system room", func(s Snapshot) bool {
				if s.Room.Err != "" {
					t.Fatalf("room failed: %s", s.Room.Err)
				}
				return s.Room.ID == systemRoomID && roomTextHas(s, "Media for next start") && roomTextHas(s, "My Commodore 64")
			})
			if s.FirmwareCard.Open {
				t.Fatal("firmware card covered the menu")
			}
			if !s.Room.NoPanel {
				t.Fatal("the in-game menu should draw its own panel")
			}
			if s.Room.Height != s.Screen.contentHeight() {
				t.Fatalf("room height %d, want the whole content box %d (no workbench footer)", s.Room.Height, s.Screen.contentHeight())
			}
			for _, want := range []string{"COMMODORE 64 SETUP", "SELECTED EXPANSION CARDS", "A Choose", "B Back"} {
				if !roomTextHas(s, want) {
					t.Fatalf("in-game menu is missing %q", want)
				}
			}
			for _, hit := range s.Room.Frame.Hits {
				if hit.X < 0 || hit.Y < 0 || hit.X+hit.W > float32(s.Room.Width)+1 || hit.Y+hit.H > float32(s.Room.Height)+1 {
					t.Fatalf("control %q outside the room: %+v", hit.ID, hit)
				}
			}
			if output := strings.TrimSpace(os.Getenv("FES_ROOM_SCREENSHOT_DIR")); output != "" {
				dev, err := gfx.NewSoftware(size.w, size.h)
				if err != nil {
					t.Fatal(err)
				}
				presentFrame(dev, s, map[string]gpuTexture{}, map[string]gpuTexture{}, false)
				if err := os.MkdirAll(output, 0o755); err != nil {
					t.Fatal(err)
				}
				file, err := os.Create(filepath.Join(output, fmt.Sprintf("in-game-menu-%dx%d.png", size.w, size.h)))
				if err != nil {
					t.Fatal(err)
				}
				err = png.Encode(file, dev.Snapshot())
				if closeErr := file.Close(); err == nil {
					err = closeErr
				}
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
