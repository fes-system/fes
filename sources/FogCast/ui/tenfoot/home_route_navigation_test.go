package tenfoot

import (
	"fmt"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// Release Home exposes only Settings in its header. The development-only
// Library and Systems routes above must not become a prerequisite for it.
func TestReleaseHomeDirectionalSettingsAndReturn(t *testing.T) {
	for _, size := range [][2]int{{1024, 600}, {470, 350}} {
		for _, input := range []struct {
			name                           string
			kind                           InputKind
			up, left, right, confirm, back Command
		}{
			{"keyboard", InputKeyboard, CommandFromKey("up"), CommandFromKey("left"), CommandFromKey("right"), CommandFromKey("return"), CommandFromKey("escape")},
			{"gamepad", InputGamepad, CommandFromButton(ButtonDPadUp), CommandFromButton(ButtonDPadLeft), CommandFromButton(ButtonDPadRight), CommandFromButton(ButtonSouth), CommandFromButton(ButtonEast)},
		} {
			t.Run(fmt.Sprintf("%s-%dx%d", input.name, size[0], size[1]), func(t *testing.T) {
				app := startHomeLounge(t, &fakeLocalCores{cores: homeFixtureCores()}, size[0], size[1])
				app.NoteInput(input.kind, 1)
				waitFor(t, app, "release Home", homeFamilySettled)
				upToHeader(t, app, input.up)
				for _, command := range []Command{input.left, input.right} {
					app.HandleCommand(command, time.Now())
					if got := app.Snapshot().Room.Destination; got.Kind != rooms.KindAction || got.Label != "Settings" {
						t.Fatalf("release Home header = %+v, want Settings only", got)
					}
				}
				app.HandleCommand(input.confirm, time.Now())
				waitFor(t, app, "Settings", func(s Snapshot) bool { return s.Settings.Open })
				app.HandleCommand(input.back, time.Now())
				waitFor(t, app, "back to release Home", func(s Snapshot) bool {
					return s.Room.Open && s.Room.ID == defaultHomeID && !s.Settings.Open && !s.RoomPicker.Open
				})
			})
		}
	}
}

// upToHeader presses up until Home focuses a header route.
func upToHeader(t *testing.T, app *App, up Command) {
	t.Helper()
	for i := 0; i < 16; i++ {
		switch app.Snapshot().Room.Destination.Kind {
		case rooms.KindLibrary, rooms.KindRoom, rooms.KindAction:
			return
		}
		app.HandleCommand(up, time.Now())
	}
	t.Fatalf("Up did not reach the header: %+v", app.Snapshot().Room.Destination)
}
