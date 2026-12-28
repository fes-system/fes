package tenfoot

import (
	"testing"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// The games step's three cards keep their text inside them, also on a
// small screen with shares, drives and games already listed.
func TestSetupGamesCardsKeepTheirTextInside(t *testing.T) {
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		host := newRoomHost(t)
		host.contentPage = `{"port":8080,"pin":"123456","pin_required":true}`
		host.replies = map[string]string{
			"/api/v1/library/network-shares": `{"supported":true,"shares":[{"id":"a","server":"192.168.10.5","share":"Games","path":"/run/fogcast/shares/a","mounted":true}]}`,
			"/api/v1/library/shares":         `{"servers":[{"name":"DEANOS-NAS-WITH-A-LONG-NAME","address":"192.168.10.5"},{"name":"PLEX","address":"192.168.10.9"},{"name":"BACKUP","address":"192.168.10.11"}]}`,
			"/api/v1/library/usb-drives":     `{"drives":[{"id":"x","label":"SANDISK ULTRA FIT 128GB","present":true},{"id":"y","label":"KINGSTON","present":true}]}`,
			"/api/v1/library/settings":       `{"libraries":[{"id":"l1","system":"psx","root":"/media/fat/games/PSX"}]}`,
			"/api/v1/library/scan":           `{"generation":3,"roots":[{"system":"psx","state":"done","games":1234},{"system":"megadrive","state":"done","games":845},{"system":"snes","state":"done","games":712},{"system":"nes","state":"done","games":40}]}`,
		}
		app := startFirstRunWithHost(t, host, t.TempDir(), size[0], size[1])
		app.SetKitDisplay("fes-kit-native")
		waitRoom(t, app, "example.setup-controllers")
		app.mu.Lock()
		app.openSetupStepLocked(setupStepIndex("folders"))
		app.mu.Unlock()
		snap := waitFor(t, app, "games screen with drives and games", func(s Snapshot) bool {
			return s.Room.ID == "example.setup-folders" && roomTextIs(s, "KINGSTON") && roomTextIs(s, "Continue") && roomTextIs(s, "192.0.2.7:8080")
		})
		writeHomeScreenshot(t, snap, "setup-folders-busy")
		var cards []rooms.Op
		for _, op := range snap.Room.Frame.Ops {
			if op.Kind == rooms.OpRect && op.W > 200 && op.H > 200 && op.W < float32(size[0])/2 {
				cards = append(cards, op)
			}
		}
		if len(cards) != 3 {
			t.Fatalf("%dx%d: %d cards drawn", size[0], size[1], len(cards))
		}
		for _, op := range snap.Room.Frame.Ops {
			if op.Kind != rooms.OpText {
				continue
			}
			for _, c := range cards {
				if op.X < c.X || op.X >= c.X+c.W || op.Y < c.Y || op.Y >= c.Y+c.H {
					continue
				}
				if bottom := op.Y + float32(op.Size); bottom > c.Y+c.H {
					t.Errorf("%dx%d: %q ends at %v, past its card's bottom %v", size[0], size[1], op.Text, bottom, c.Y+c.H)
				}
			}
		}
	}
}
