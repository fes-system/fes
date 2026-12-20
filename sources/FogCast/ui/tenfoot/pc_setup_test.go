package tenfoot

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// First-run setup fits every supported size: each step, and Ready's
// summary once it knows what is on the kit, keep their text clear of the
// buttons.
func TestFirstRunFitsAtSupportedSizes(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1152, 648}, {1024, 600}, {854, 480}, {768, 432}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			app := startFirstRun(t, t.TempDir(), size.w, size.h)
			for _, step := range []struct{ id, text string }{
				{"example.setup-controllers", "PICK UP A CONTROLLER"},
				{"example.setup-update", "YOUR KIT IS UP TO DATE"},
				{"example.setup-start", "HOW DO YOU WANT TO START?"},
				{"example.setup-systems", "Can't reach the catalog"},
				{"example.setup-folders", "WHERE ARE YOUR GAMES?"},
			} {
				snap := waitFor(t, app, step.id, func(s Snapshot) bool { return s.Room.ID == step.id && roomTextHas(s, step.text) })
				assertSetupTextClearOfButtons(t, snap)
				writeHomeScreenshot(t, snap, "fit-"+strings.TrimPrefix(step.id, "example.setup-"))
				app.HandleCommand(CmdSelect, time.Now())
			}
			ready := waitFor(t, app, "Ready settled", func(s Snapshot) bool {
				return s.Room.ID == "example.setup-ready" && roomTextHas(s, "READY TO START") && !roomTextIs(s, "…") && !roomTextHas(s, "Checking")
			})
			assertSetupTextClearOfButtons(t, ready)
			writeHomeScreenshot(t, ready, "fit-ready")
		})
	}
}

// roomTextIs reports a text op that is exactly text.
func roomTextIs(s Snapshot, text string) bool {
	for _, op := range s.Room.Frame.Ops {
		if op.Kind == rooms.OpText && op.Text == text {
			return true
		}
	}
	return false
}
