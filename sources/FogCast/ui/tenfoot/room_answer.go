package tenfoot

import (
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

const (
	// roomAnswerFor is how long an answer stays up unless a press ends it.
	roomAnswerFor = 8 * time.Second
	// roomHeldFor is how long a Confirm waits for its item to be checked.
	// After that the player has given up on it, and a late start would be a
	// surprise.
	roomHeldFor = 30 * time.Second
	// roomAnswerLines is the most lines an answer draws.
	roomAnswerLines = 2
)

// roomAnswer is what the launcher says back to a press that opened nothing.
// Rooms without the destination panel show it over their footer: the status
// line alone is not on their screen.
type roomAnswer struct {
	room  *rooms.Instance
	text  string
	until time.Time
}

// heldConfirm is a Confirm pressed while its item was still Checking. It is
// carried out once the item is checked, only while that same item stays
// selected and nothing else is pressed, so it can't start something the
// player did not choose.
type heldConfirm struct {
	room  *rooms.Instance
	item  string
	until time.Time
}

// destinationItem names what is selected, not its state, so that a held
// Confirm can tell whether it is still the same item.
func destinationItem(d rooms.Destination) string {
	if d.Kind == rooms.KindFamily {
		// The check itself fills in a system's core and machine.
		return strings.Join([]string{string(d.Kind), d.Label, d.RoomID}, "\x00")
	}
	return strings.Join([]string{string(d.Kind), d.Label, d.GameID, d.RoomID, d.PackageID, d.Query, d.Platform}, "\x00")
}

// pressRoomLocked runs one press on the open room and shows the reason it
// leaves in the status line, if that is all it did. Every refusal is shown
// this way, whichever step refused.
func (a *App) pressRoomLocked(press func()) {
	room, before := a.room, a.status
	a.status = ""
	press()
	said := strings.TrimSpace(a.status)
	if said == "" {
		a.status = before
		return
	}
	if a.room != room || a.settingsOpen || a.detailOpen || a.roomChoiceOpen || a.firmwarePickerOpen || a.tapePickerOpen || a.firmwareCard.Open || a.kitHostPreparing || a.roomHeld.room != nil || a.launchOverlayActiveLocked() {
		return
	}
	a.answerRoomLocked(said)
}

// answerRoomLocked sets the status line and shows it over the open room.
func (a *App) answerRoomLocked(text string) {
	a.status = text
	a.roomAnswer = roomAnswer{room: a.room, text: text, until: time.Now().Add(roomAnswerFor)}
}

// holdRoomConfirmLocked keeps a Confirm on an item that is still Checking.
// Its answer stays up for as long as it waits.
func (a *App) holdRoomConfirmLocked(d rooms.Destination) {
	a.roomHeld = heldConfirm{room: a.room, item: destinationItem(d), until: time.Now().Add(roomHeldFor)}
}

// clearRoomPressLocked ends the last press's answer and held Confirm: the
// player did something else.
func (a *App) clearRoomPressLocked() {
	a.roomAnswer, a.roomHeld = roomAnswer{}, heldConfirm{}
}

// tickHeldConfirmLocked carries out a held Confirm once its item is checked.
func (a *App) tickHeldConfirmLocked() {
	if a.roomHeld.room == nil {
		return
	}
	dest := a.roomDestinationLocked()
	if a.roomHeld.room != a.room || a.settingsOpen || destinationItem(dest) != a.roomHeld.item || time.Now().After(a.roomHeld.until) {
		a.roomHeld = heldConfirm{}
		return
	}
	if dest.Confirm() == rooms.ConfirmWait {
		return
	}
	a.clearRoomPressLocked()
	a.pressRoomLocked(func() { a.applyRoomDestinationConfirmLocked() })
}

func (a *App) roomAnswerTextLocked() string {
	if a.room != nil && a.roomHeld.room == a.room {
		return waitAckCopy
	}
	if a.room == nil || a.roomAnswer.room != a.room || time.Now().After(a.roomAnswer.until) {
		return ""
	}
	return a.roomAnswer.text
}

// drawRoomAnswer draws the answer in a bar across the bottom of the room,
// just above its footer legend.
func drawRoomAnswer(dev gfx.Device, snap Snapshot, labels map[string]gpuTexture, used map[string]struct{}) {
	room := snap.Room
	if room.Answer == "" || !room.NoPanel || snap.Detail.Open || room.Choice.Open || launchOverlayVisible(snap) || room.Answer == roomFooterStatus(snap) {
		return
	}
	l := retroLookFor(snap)
	s, face := l.s, l.pal.bodyFace
	step := l.step(firmwareCardText, face)
	lines := gfx.WrapTextWeight(room.Answer, l.px(firmwareCardText, face), room.Width-32*s, roomAnswerLines, face)
	h := len(lines)*step + 8*s
	gridBottom := room.OffsetY + (room.Height+room.Height/s*s)/2
	r := rectI{room.OffsetX + 8*s, gridBottom - 20*s - h, room.Width - 16*s, h}
	drawRetroBevel(dev, r, l.pal.panel, l.pal.bevelLight, l.pal.bevelDark, s, false)
	for i, line := range lines {
		drawRetroLine(dev, labels, used, fmt.Sprintf("room-answer-%d", i), r.X+8*s, r.Y+4*s+i*step, r.W-16*s, firmwareCardText*s, face, l.ink, line)
	}
}
