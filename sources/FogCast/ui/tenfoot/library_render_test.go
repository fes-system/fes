package tenfoot

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// renderApp is a launcher with no room open, for tests that draw overlays
// over the plain frame.
func renderApp(t *testing.T, w, h int) *App {
	t.Helper()
	app := newTestApp(nil, w, h)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.ctx = ctx
	app.attractDisabled = true
	return app
}

func writeLibraryScreenshot(t *testing.T, app *App, name string) Snapshot {
	t.Helper()
	app.mu.Lock()
	app.setSafeAreaPctLocked(DefaultSafeAreaPct, false)
	app.mu.Unlock()
	snap := app.Snapshot()
	dev, err := gfx.NewSoftware(snap.Screen.Width, snap.Screen.Height)
	if err != nil {
		t.Fatal(err)
	}
	presentFrame(dev, snap, map[string]gpuTexture{}, map[string]gpuTexture{}, false)
	output := strings.TrimSpace(os.Getenv("FES_ROOM_SCREENSHOT_DIR"))
	if output == "" {
		return snap
	}
	if err := os.MkdirAll(output, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(output, fmt.Sprintf("library-%s-%dx%d.png", name, snap.Screen.Width, snap.Screen.Height))
	file, err := os.Create(path)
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
	t.Log(path)
	return snap
}

func TestRoomDetailsKeepsLongSummaryAndCuratorNoteInsidePane(t *testing.T) {
	for _, size := range [][2]int{{1024, 600}, {1280, 720}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			snap := renderApp(t, size[0], size[1]).Snapshot()
			snap.Screen.Safe = insetsFromPct(size[0], size[1], DefaultSafeAreaPct)
			snap.Screen.Layout(size[0], size[1])
			snap.Detail.Open, snap.Detail.Count = true, 1
			snap.FocusDetail.Title = "A long selected title with a special anniversary edition and additional adventures"
			snap.FocusDetail.Summary = strings.Repeat("A detailed history of this game and its many different adventures. ", 18)
			snap.DetailPlay = rooms.Destination{Kind: rooms.KindGame, Availability: rooms.AvailUnavailable, Status: "Choose the required firmware before starting this title on the selected machine."}
			snap.Room = RoomSnapshot{Open: true, Width: snap.Screen.contentWidth(), Height: snap.Screen.contentHeight(),
				OffsetX: snap.Screen.contentLeft(), OffsetY: snap.Screen.contentTop(), Frame: rooms.Frame{HasClear: true, Clear: loungeBackground},
				Destination: rooms.Destination{History: rooms.History{Played: true, Completed: true}, NoteBy: "The room curator", Note: strings.Repeat("Look for the hidden route and explore the bonus stages. ", 8)}}
			geom, ok := detailGeomOf(snap)
			if !ok || geom.Carousel.W == 0 {
				t.Fatal("fixture needs the narrow Details text column")
			}
			rec := gfx.NewRecorder()
			labels := map[string]gpuTexture{}
			drawDetail(rec, snap, labels, map[string]struct{}{}, map[string]gpuTexture{})
			attribution, note := false, false
			for key := range labels {
				attribution = attribution || strings.HasPrefix(key, "d-note-attr\x1f")
				note = note || strings.HasPrefix(key, "d-note-0\x1f")
			}
			if !attribution || !note {
				t.Fatal("long general summary displaced the curator attribution or note")
			}
			for _, call := range rec.Calls {
				if call.Op != "DrawMask" {
					continue
				}
				if call.X < geom.Pane.X || call.Y < geom.Pane.Y || call.X+call.MaskSrc.Dx() > geom.Pane.X+geom.Pane.W || call.Y+call.MaskSrc.Dy() > geom.Pane.Y+geom.Pane.H {
					t.Fatalf("Details text escapes its pane/safe area: x=%d y=%d mask=%v pane=%+v", call.X, call.Y, call.MaskSrc, geom.Pane)
				}
			}
			writeHomeScreenshot(t, snap, "curator-notes")
		})
	}
}

func TestLibraryCellTagsNameEachBlock(t *testing.T) {
	ready := func(id, title, system string) hostclient.Game { return availableGame(id, title, system) }
	coleco := ready("coleco-dk", "Donkey Kong", "coleco")
	coleco.FirmwareRequired = true
	browse := ready("snes-mario", "Super Mario World", "snes")
	browse.Launchable = false
	offline := ready("sms-wonder", "Wonder Boy in Monster Land", "sms")
	offline.RootOnline = false
	cart := ready("sg1000-flicky", "Flicky", "sg1000")
	cart.ROMRequired = true
	games := []hostclient.Game{ready("sms-data-storm", "Data Storm", "sms"), coleco, browse, offline, cart}
	want := map[string]string{"sms-data-storm": "", "coleco-dk": "Needs BIOS", "snes-mario": "Browse only", "sms-wonder": "Offline", "sg1000-flicky": "Needs a cartridge"}
	for _, g := range games {
		if w, ok := want[g.ID]; ok && libraryBlockTag(g.LaunchBlock()) != w {
			t.Fatalf("%s tag %q, want %q", g.ID, libraryBlockTag(g.LaunchBlock()), w)
		}
	}
}

func TestUnknownKitStatusNamesTheHeadline(t *testing.T) {
	app := renderApp(t, 1280, 720)
	app.client = &Client{paired: true}
	app.mu.Lock()
	d := app.gamePlayDestinationLocked(availableGame("sms-data-storm", "Data Storm", "sms"))
	app.mu.Unlock()
	c := detailReadiness(d)
	if d.Status != machineStatusUnknown || c.Headline != machineStatusUnknown || c.Headline == "Can't play here" || !strings.Contains(c.Explain, "Wait for your FES") {
		t.Fatalf("unknown headline dest=%+v readiness=%+v", d, c)
	}
	if libraryDetailHint(InputGamepad, 0, d) != "B back  Y search  GUIDE settings" {
		t.Fatalf("unknown status offers an action: %q", libraryDetailHint(InputGamepad, 0, d))
	}
}

func TestReadyDetailsSaysWhereAPairedLaunchPlays(t *testing.T) {
	kit := availableGame("pong", "Pong", "pong")
	paired := kitPlayState{Paired: true}
	if c := detailReadiness(classifyLibraryGame(kit, paired)); c.State != loungeStateReady || c.Headline != playsOnThisTV {
		t.Fatalf("paired kit title %+v", c)
	}
	// An unpaired launcher does not know where the host will send it.
	if c := detailReadiness(classifyLibraryGame(kit, kitPlayState{})); c.Headline != "" {
		t.Fatalf("unpaired title %+v", c)
	}
}
