package tenfoot

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

// catalogRenderSvc records removals so Y can be traced to the room.
type catalogRenderSvc struct {
	fakeUpdatesCatalogSvc
	mu      sync.Mutex
	removed []string
}

func (f *catalogRenderSvc) RemoveCore(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}

func (f *catalogRenderSvc) removedCores() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}

func catalogFrameText(s Snapshot) string {
	var b strings.Builder
	for _, op := range s.Room.Frame.Ops {
		if op.Kind == rooms.OpText {
			b.WriteString(op.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// Get More in the retro look at both kit sizes: it draws its own legend
// (no FES destination strip) under the top bar, and Y reaches the room to
// remove an installed core. Set FES_ROOM_SCREENSHOT_DIR to keep the PNGs.
func TestGetMoreRetroRender(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			svc := &catalogRenderSvc{}
			svc.snap = rooms.CatalogSnapshot{
				CanRemoveCore: true,
				Cores: []rooms.CatalogCoreItem{
					{SourceID: "org.fes.official", CoreID: "fes.zx81", Label: "Sinclair ZX81", Description: "The 1981 home computer, with 16K RAM pack and ZX Printer expansions.", CoreClass: "computer", Origin: "fes-native", Standing: "stable", Version: "1.4.0", Size: 3 << 20, Status: "ready", Installed: true},
					{SourceID: "org.fes.official", CoreID: "fes.spectrum", Label: "ZX Spectrum 48K", Description: "Sinclair's colour home computer.", CoreClass: "computer", Origin: "fes-native", Standing: "stable", Version: "1.2.0", Size: 4 << 20, Status: "ready"},
					{SourceID: "org.fes.official", CoreID: "mister.nes", Label: "Nintendo Entertainment System", Description: "A MiSTer port.", CoreClass: "console", Origin: "mister-port", Standing: "beta", Version: "0.9.0", Size: 2 << 20, Status: "needs-software-update", StatusReason: "Needs a newer FES software bundle."},
				},
				Themes: []rooms.CatalogPackItem{{SourceID: "org.fes.official", ID: "amber", Title: "Amber", Author: "FES", Version: "1", Description: "Warm amber terminal colours."}},
			}
			app := newTestApp(nil, size.w, size.h)
			app.SetTheme(theme.Retro())
			app.SetRooms(rooms.NewIndex(rooms.Examples()), "")
			app.SetCatalogService(svc)
			app.mu.Lock()
			app.openRoomLocked("example.catalog")
			app.mu.Unlock()
			s := waitFor(t, app, "catalog rows", func(s Snapshot) bool {
				if s.Room.Err != "" {
					t.Fatalf("room failed: %s", s.Room.Err)
				}
				return strings.Contains(catalogFrameText(s), "ZX Spectrum 48K\n")
			})
			if !s.Room.NoPanel || s.Room.Destination.Set() {
				t.Fatalf("Get More should draw its own panel and publish nothing: nopanel=%v destination=%+v", s.Room.NoPanel, s.Room.Destination)
			}
			text := catalogFrameText(s)
			for _, want := range []string{"GAMES\n", "SYSTEMS\n", "Get More\n", "Settings\n", "CORES\n", "Sinclair ZX81\n", "Installed\n", "A Reinstall   Y Remove   X Refresh   LB/RB Menu   B Back\n"} {
				if !strings.Contains(text, want) {
					t.Fatalf("Get More is missing %q:\n%s", want, text)
				}
			}
			legend := usePlayStationPad(app).apply("A Reinstall   Y Remove   X Refresh   LB/RB Menu   B Back")
			s = waitFor(t, app, "the pad's own glyphs", func(s Snapshot) bool { return roomTextHas(s, legend) })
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
				file, err := os.Create(filepath.Join(output, fmt.Sprintf("get-more-%dx%d.png", size.w, size.h)))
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

			// Y on the installed core reaches the room: it removes the core.
			app.HandleCommand(CmdDetails, time.Now())
			waitFor(t, app, "remove", func(Snapshot) bool { return len(svc.removedCores()) == 1 })
			if got := svc.removedCores(); got[0] != "fes.zx81" {
				t.Fatalf("removed %v", got)
			}
			// Up reaches the tabs, where Right moves to the next one.
			for _, cmd := range []Command{CmdUp, CmdUp, CmdRight} {
				app.HandleCommand(cmd, time.Now())
			}
			waitFor(t, app, "rooms tab", func(s Snapshot) bool {
				return strings.Contains(catalogFrameText(s), "Nothing listed here yet.\n")
			})
		})
	}
}
