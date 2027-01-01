package tenfoot

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/testwait"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

type hardwareRenderServices struct {
	roomServices
	snapshot hostclient.HardwareSnapshot
}

func (s hardwareRenderServices) Hardware(context.Context) (hostclient.HardwareSnapshot, error) {
	return s.snapshot, nil
}

type hardwareMissingArtwork struct{ fs.FS }

func assertWorkshopLabelFits(t *testing.T, f rooms.Frame, shown string, extras ...string) {
	t.Helper()
	var op rooms.Op
	var found bool
	for _, candidate := range f.Ops {
		if candidate.Kind == rooms.OpText && candidate.Text == shown {
			op = candidate
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("missing %q", shown)
	}
	for _, label := range append([]string{shown}, extras...) {
		for _, weight := range []gfx.Weight{gfx.WeightRegular, gfx.WeightBold} {
			if width := gfx.MeasureTextWeight(label, op.Size, weight); width > op.MaxW {
				t.Fatalf("%q size %d is %dpx, button max %d", label, op.Size, width, op.MaxW)
			}
		}
	}
}

func (f hardwareMissingArtwork) Open(name string) (fs.File, error) {
	if strings.HasPrefix(name, "assets/") {
		return nil, fs.ErrNotExist
	}
	return f.FS.Open(name)
}

// These tests verify rendering and refresh behavior, not execution speed.
// Race instrumentation and shared CI scheduling can exceed production deadlines.
func hardwareRenderTestBudget() rooms.Budget {
	return rooms.Budget{Load: 2 * time.Second, Frame: 2 * time.Second, Input: 2 * time.Second}
}

// TestHardwareRoomNativeRender uses the embedded production Lua, real display
// list replay and native software renderer. Fixtures are host data, not hardware
// acceptance. Set FES_ROOM_SCREENSHOT_DIR to retain the rendered PNGs for review.
func TestHardwareRoomNativeRender(t *testing.T) {
	index := rooms.NewIndex(rooms.Examples())
	pack, ok := index.Find(hardwareRoomID)
	if !ok || !pack.Valid() {
		t.Fatal("embedded hardware room is missing")
	}
	pkg, expansion := strings.Repeat("a", 64), strings.Repeat("b", 64)
	snapshot := hostclient.HardwareSnapshot{
		Machines: []hostclient.HardwareMachine{{
			GameID: "fpga-zx81", Title: "My ZX81", CoreID: "fes.zx81", PackageID: pkg,
			PackageReady: true, FirmwareReady: true, Ready: true,
			Socket:           hostclient.HardwareSocket{ID: "rear", Label: "Rear expansion socket", Supported: true},
			DraftExpansionID: expansion,
			Choices: []hostclient.HardwareExpansion{
				{ExpansionID: expansion, Label: "16K RAM pack", Description: "Adds 16K of memory for larger ZX81 programs. Its sealed package fits this machine's rear connector.", Ready: true},
				{ExpansionID: strings.Repeat("c", 64), Label: "Sound expansion", Description: "A fixture card with host-authored feature copy. The room makes no historical compatibility claim.", Ready: true},
				{ExpansionID: strings.Repeat("d", 64), Label: "Expansion unavailable", Description: "The host has retained this selection for inspection.", UnavailableReason: "Install its matching package before fitting it."},
			},
		}},
		Session: &hostclient.SessionResult{State: "idle"},
	}
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		for _, scene := range []string{"idle", "running", "no-artwork", "preview"} {
			t.Run(fmt.Sprintf("%s-%dx%d", scene, size.w, size.h), func(t *testing.T) {
				data := snapshot
				selectedPack := pack
				if scene == "running" {
					data.Session = &hostclient.SessionResult{
						ID: "fixture-session", Target: "dev", State: "active", GameID: "fpga-zx81",
						CorePackage: &hostclient.SessionCorePackage{
							PackageID: pkg, Generation: 9, Composition: &hostclient.SessionComposition{PackageID: pkg},
							ABI:              hostclient.SessionCoreABI{ID: "fes.simple-computer", Major: 1},
							ActiveInterfaces: []hostclient.SessionCoreInterface{{ID: "fes.media.blob", Major: 1}},
						},
					}
				}
				if scene == "no-artwork" {
					selectedPack.FS = hardwareMissingArtwork{pack.FS}
				}
				app := newTestApp(nil, size.w, size.h)
				app.SetTheme(theme.Retro())
				app.session = *data.Session
				app.roomDuringPlay = scene == "running"
				w, h := app.roomContentSizeLocked(hardwareRoomID)
				inst, err := rooms.New(selectedPack, rooms.Options{Width: w, Height: h, Services: hardwareRenderServices{snapshot: data}, Index: index, Budget: hardwareRenderTestBudget(), Theme: theme.Retro()})
				if err != nil {
					t.Fatal(err)
				}
				defer inst.Close()
				app.room = inst
				if err := inst.Load(); err != nil {
					t.Fatal(err)
				}
				waitFor(t, app, "hardware shelf", func(s Snapshot) bool {
					if s.Room.Err != "" {
						t.Fatalf("room failed: %s", s.Room.Err)
					}
					var shelf, tools bool
					for _, op := range s.Room.Frame.Ops {
						if op.Kind != rooms.OpText {
							continue
						}
						if op.Text == "16K RAM pack" {
							shelf = true
						}
						if op.Text == "Import expansion" {
							tools = true
						}
					}
					return shelf && tools
				})
				// Async image load is independent of the host read. Give its result
				// a frame to arrive, while the no-artwork case proves the fallback.
				if scene != "no-artwork" {
					deadline := time.Now().Add(testwait.Timeout)
					for len(inst.Images()) == 0 && time.Now().Before(deadline) {
						time.Sleep(time.Millisecond)
						app.Tick(time.Now())
					}
				}
				if scene == "preview" {
					// Inspect an unsaved card. The saved card stays marked
					// while the outlined preview appears beside it.
					app.mu.Lock()
					inst.Hover("card:2")
					inst.Input("select")
					app.mu.Unlock()
					waitFor(t, app, "preview", func(s Snapshot) bool {
						var saved, preview, caption bool
						for _, op := range s.Room.Frame.Ops {
							if op.Kind != rooms.OpText {
								continue
							}
							switch op.Text {
							case "Next start":
								saved = true
							case "Preview":
								preview = true
							}
							if strings.Contains(op.Text, "(not saved)") {
								caption = true
							}
						}
						return saved && preview && caption
					})
				}
				snap := app.Snapshot()
				assertWorkshopLabelFits(t, snap.Room.Frame, "Import expansion")
				assertWorkshopLabelFits(t, snap.Room.Frame, "Refresh", "Checking...")
				for _, hit := range snap.Room.Frame.Hits {
					if hit.X < 0 || hit.Y < 0 || hit.X+hit.W > float32(snap.Room.Width)+1 || hit.Y+hit.H > float32(snap.Room.Height)+1 {
						t.Fatalf("control %q outside safe room area: %+v", hit.ID, hit)
					}
				}
				dev, err := gfx.NewSoftware(size.w, size.h)
				if err != nil {
					t.Fatal(err)
				}
				presentFrame(dev, snap, map[string]gpuTexture{}, map[string]gpuTexture{}, false)
				assertRoomOpaque(t, dev.Snapshot())
				if output := strings.TrimSpace(os.Getenv("FES_ROOM_SCREENSHOT_DIR")); output != "" {
					if err := os.MkdirAll(output, 0o755); err != nil {
						t.Fatal(err)
					}
					name := filepath.Join(output, fmt.Sprintf("hardware-%s-%dx%d.png", scene, size.w, size.h))
					file, err := os.Create(name)
					if err != nil {
						t.Fatal(err)
					}
					err = png.Encode(file, dev.Snapshot())
					closeErr := file.Close()
					if err != nil {
						t.Fatal(err)
					}
					if closeErr != nil {
						t.Fatal(closeErr)
					}
					t.Log(name)
				}
			})
		}
	}
}

// assertRoomOpaque: a room covers the whole screen, so no pixel is see-through.
func assertRoomOpaque(t *testing.T, img *image.RGBA) {
	t.Helper()
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 255 {
			t.Fatalf("pixel %d has alpha %d", i/4, img.Pix[i])
		}
	}
}
