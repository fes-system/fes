package tenfoot

import (
	"strings"

	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// Lounge colours: the light seed roles in docs/ux/visual-language.md, used
// by Tenfoot's own Library, Details, cards, buttons and room footers.
var (
	loungeBackground = gfx.RGBA(0xF4, 0xF0, 0xE8, 0xFF)
	loungeSurface    = gfx.RGBA(0xFF, 0xFC, 0xF5, 0xFF)
	loungeRaised     = gfx.RGBA(0xE9, 0xE6, 0xDC, 0xFF)
	loungeText       = gfx.RGBA(0x24, 0x36, 0x31, 0xFF)
	loungeSecondary  = gfx.RGBA(0x53, 0x62, 0x5A, 0xFF)
	loungeDivider    = gfx.RGBA(0xCE, 0xCF, 0xC0, 0xFF)
	loungeAccent     = gfx.RGBA(0x23, 0x5A, 0x46, 0xFF)
	loungeOnAccent   = gfx.RGBA(0xFC, 0xFC, 0xF3, 0xFF)
)

// Lounge type roles at the 1280×720 baseline, from the visual-language
// seeds.
const (
	loungeKickerPx = 16
	loungeStatePx  = 20
	loungeButtonPx = 22
)

// Readiness names. Missing is a reason within Unavailable.
const (
	loungeStateChecking    = "Checking"
	loungeStateReady       = "Ready"
	loungeStateNeedsChoice = "Needs a choice"
	loungeStateUnavailable = "Unavailable"
)

// playsOnThisTV is the destination of a kit-host core: the kit's own
// HDMI output, the screen this menu is on.
const playsOnThisTV = "Plays on this TV"

// pendingCoreCopy is a remembered core shown before the kit lists its cores.
const pendingCoreCopy = "Play now and it starts once this kit has checked it."

// waitAckCopy answers a Confirm received while Checking.
func waitAckCopy(snap Snapshot) string {
	return "Still checking. Press " + snap.padHint(selectWord(snap.Affinity)) + " again once it has finished."
}

func readinessName(a rooms.Availability) string {
	switch a {
	case rooms.AvailChecking:
		return loungeStateChecking
	case rooms.AvailReady:
		return loungeStateReady
	case rooms.AvailNeedsChoice:
		return loungeStateNeedsChoice
	case rooms.AvailUnavailable, rooms.AvailMissing:
		return loungeStateUnavailable
	default:
		return ""
	}
}

// coreBlockedCopy turns an installed core's requirement into a consequence
// and the remedy that exists from this screen. The verbatim block stays in
// Details.
func coreBlockedCopy(d rooms.Destination) (headline, explain string) {
	switch {
	case d.LeaseHeld || d.Status == rooms.InUseStatus:
		return rooms.InUseStatus, rooms.InUseDetail
	case d.CoreBlock == machineStatusUnknown:
		return machineStatusUnknown, "Wait for the kit to answer before starting anything."
	}
	switch d.CoreNeeds {
	case "parts":
		return "Display setup incomplete", "This screen can't add its video part. Start it from the FogCast library instead."
	case "firmware":
		return "Needs its system firmware", "Import the firmware in FogCast on the computer that manages your library."
	case "media":
		return "Needs a cartridge", "Choose a game for it from the Library."
	}
	block := strings.TrimSpace(d.CoreBlock)
	if block == "" {
		block = strings.TrimSpace(d.Status)
	}
	if block == "" {
		block = "This can't start here."
	}
	return block, "It can't start from this screen."
}

// loungeLine draws one line of text in colour and returns its height.
func loungeLine(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, x, y, maxW, size int, bold bool, color gfx.Color, text string) int {
	text = strings.TrimSpace(text)
	if text == "" || maxW < 1 {
		return 0
	}
	weight := gfx.WeightRegular
	if bold {
		weight = gfx.WeightBold
	}
	text = gfx.FitTextWeight(text, size, maxW, weight)
	line, ok := roomText(labels, used, rooms.Op{Kind: rooms.OpText, Text: text, Size: size, Face: weight})
	if !ok {
		return gfx.TextHeightWeight(size, weight)
	}
	drawMask(dev, line, x, y, color)
	return line.h
}

func loungeOutline(dev gfx.Device, x, y, w, h, t int, c gfx.Color) {
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(t)}, c)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y + h - t), W: float32(w), H: float32(t)}, c)
	dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(t), H: float32(h)}, c)
	dev.FillRect(gfx.Rect{X: float32(x + w - t), Y: float32(y), W: float32(t), H: float32(h)}, c)
}

// loungeButton draws one action with its prompt word and returns its width.
// Filled is the primary action; an outline is a secondary one.
func loungeButton(snap Snapshot, dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, x, y, h int, prompt, label string, filled bool) int {
	prompt = snap.padHint(prompt)
	text := strings.TrimSpace(prompt + "  " + label)
	w := loungeButtonWidth(snap, prompt, label)
	fg := loungeText
	if filled {
		dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, loungeAccent)
		fg = loungeOnAccent
	} else {
		dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, loungeSurface)
		loungeOutline(dev, x, y, w, h, 2, loungeDivider)
	}
	th := gfx.TextHeightWeight(loungeButtonPx, gfx.WeightBold)
	loungeLine(dev, labels, used, x+20, y+(h-th)/2, w-40, loungeButtonPx, true, fg, text)
	return w
}

// pillStyle is the readiness pill's palette and size.
type pillStyle struct {
	px                     int
	ready, onReady         gfx.Color
	unavailable, bar, text gfx.Color
	outline                gfx.Color
}

var loungePill = pillStyle{px: loungeStatePx, ready: loungeAccent, onReady: loungeOnAccent,
	unavailable: loungeRaised, bar: loungeText, text: loungeText, outline: loungeSecondary}

// Details and its labelled cover plates share the warm Library surfaces.
var detailPill = loungePill

func statePillWidth(state string, st pillStyle) int {
	if state == "" {
		return 0
	}
	lead := st.px * 7 / 10
	if state == loungeStateUnavailable {
		lead = st.px * 6 / 5
	}
	return gfx.MeasureTextWeight(state, st.px, gfx.WeightBold) + lead + st.px*7/10
}

func statePill(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, x, y int, state string, st pillStyle) (int, int) {
	th := gfx.TextHeightWeight(st.px, gfx.WeightBold)
	h := th + st.px/2
	lead := st.px * 7 / 10
	if state == loungeStateUnavailable {
		lead = st.px * 6 / 5
	}
	w := statePillWidth(state, st)
	fg := st.text
	switch state {
	case loungeStateReady:
		dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, st.ready)
		fg = st.onReady
	case loungeStateUnavailable:
		dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)}, st.unavailable)
		dev.FillRect(gfx.Rect{X: float32(x), Y: float32(y), W: float32(st.px * 2 / 5), H: float32(h)}, st.bar)
	default:
		loungeOutline(dev, x, y, w, h, 2, st.outline)
	}
	loungeLine(dev, labels, used, x+lead, y+(h-th)/2, w-lead, st.px, true, fg, state)
	return w, h
}

// Action button geometry.
const (
	loungeButtonH   = 48
	loungeButtonGap = 14
)

func loungeButtonWidth(snap Snapshot, prompt, label string) int {
	return gfx.MeasureTextWeight(strings.TrimSpace(snap.padHint(prompt)+"  "+label), loungeButtonPx, gfx.WeightBold) + 40
}

func lineStep(size int, w gfx.Weight) int { return gfx.TextHeightWeight(size, w) + size/6 }

// roomFooterStatus is the footer's left line: only conditions a player can
// act on. Lease generations and routine health stay in Settings/Details.
func roomFooterStatus(snap Snapshot) string {
	if snap.Room.ID == systemRoomID || snap.Room.ID == hardwareRoomID {
		// The machine workbenches report the session, health and lease
		// conditions that bear on their Start and Stop. Their own title is
		// already the room's heading.
		if status := hardwareRoomStatus(snap); status != snap.Room.Title {
			if snap.Room.CoreSettings && (status == playingHardwareRoomStatus || status == "") {
				return snap.padHint(westWord(snap.Affinity) + " Core settings  ·  Machine keeps running")
			}
			return status
		}
		return ""
	}
	if snap.Session.KeyboardUnavailable {
		return kitLocalKeyboardUnavailableStatus
	}
	if snap.Room.ID == colecoArcadeRoomID && snap.Room.DuringPlay && snap.Session.Coleco {
		// The running cartridge is fixed: say so where the room's legend
		// offers Play, before and after a refused Confirm.
		if strings.TrimSpace(snap.Room.Notice) == colecoCartridgeSessionStatus || strings.TrimSpace(snap.Status) == colecoCartridgeSessionStatus {
			return colecoCartridgeSessionStatus
		}
		if snap.Session.State == "active" {
			return colecoRunningDestinationStatus
		}
	}
	if snap.Room.NoPanel && strings.TrimSpace(snap.Status) == setupBlockedStatus {
		return setupBlockedStatus
	}
	if !launchOverlayVisible(snap) {
		switch snap.Launch.Phase {
		case "launching", "error", "host":
			if msg := strings.TrimSpace(snap.Launch.Message); msg != "" {
				return msg
			}
		}
	}
	status := strings.TrimSpace(snap.Status)
	if strings.HasPrefix(status, "room failed") || status == localInUseCopy || status == machineStatusUnknown {
		return status
	}
	switch status {
	case "Settings are unavailable during play.", "That action is not available.", staleBrowseActionStatus:
		return status
	}
	if snap.Health.Line != "" && (snap.Health.HostUnreachable || !snap.Health.TargetReachable) {
		return snap.Health.Line
	}
	// A foreign lease is the destination's In use; the raw lease line stays in
	// Settings. An unreachable lease service is still worth saying here.
	if snap.KitLease.Line != "" && snap.KitLease.Unreachable {
		return snap.KitLease.Line
	}
	return ""
}
