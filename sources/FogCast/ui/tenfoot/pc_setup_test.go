package tenfoot

import (
	"fmt"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// First-run setup fits every supported size: Welcome once it knows what is
// on the kit, and Ready's summary, keep their text clear of the buttons.
func TestFirstRunFitsAtSupportedSizes(t *testing.T) {
	for _, size := range []struct{ w, h int }{{1280, 720}, {1152, 648}, {1024, 600}, {854, 480}, {768, 432}} {
		t.Run(fmt.Sprintf("%dx%d", size.w, size.h), func(t *testing.T) {
			app := startFirstRun(t, t.TempDir(), size.w, size.h)
			welcome := waitFor(t, app, "Welcome settled", func(s Snapshot) bool {
				return s.Room.ID == "example.welcome" && roomTextHas(s, "Computers") && !roomTextHas(s, "Checking")
			})
			assertSetupTextClearOfButtons(t, welcome)
			writeHomeScreenshot(t, welcome, "fit-welcome")
			app.HandleCommand(CmdSelect, time.Now())
			waitRoom(t, app, "example.setup-controllers")
			app.HandleCommand(CmdSelect, time.Now())
			waitRoom(t, app, "example.setup-folders")
			app.HandleCommand(CmdSelect, time.Now())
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
