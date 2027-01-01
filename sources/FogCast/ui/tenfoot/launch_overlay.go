package tenfoot

import (
	"fmt"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// LaunchOverlayCopy is the FES-owned launch chrome shown over a room.
// Progress is a real phase string (launch message or session stage); it
// never invents a percentage.
type LaunchOverlayCopy struct {
	Visible    bool
	Failed     bool
	Heading    string
	Title      string
	Phase      string
	Reason     string
	BIOSAction string
	Hint       string // empty while no button does anything
	Elapsed    string
}

func launchOverlayVisible(snap Snapshot) bool {
	if !snap.Room.Open || snap.GPUParked {
		return false
	}
	if preparing(snap) {
		return true
	}
	switch snap.Launch.Phase {
	case "launching", "error", "host":
		return true
	default:
		return false
	}
}

func preparing(snap Snapshot) bool { return !snap.Prepare.StartedAt.IsZero() }

func launchOverlayCopy(snap Snapshot) LaunchOverlayCopy {
	if !launchOverlayVisible(snap) {
		return LaunchOverlayCopy{}
	}
	if preparing(snap) {
		return LaunchOverlayCopy{
			Visible: true,
			Heading: "Getting ready",
			Title:   snap.Prepare.Title,
			Phase:   snap.Prepare.Line,
			Elapsed: formatLaunchElapsed(snap.Prepare.StartedAt),
		}
	}
	failed := snap.Launch.Phase == "error" || snap.Launch.Phase == "host"
	copy := LaunchOverlayCopy{
		Visible: true,
		Failed:  failed,
		Heading: "Launching",
		Title:   launchOverlayTitle(snap),
		Phase:   honestLaunchPhase(snap),
		Elapsed: formatLaunchElapsed(snap.Launch.StartedAt),
	}
	if snap.HostPresentsPaused && !failed {
		// The menu's last frame stays up through the launch, over the core too
		// while it is sent its game, so a time on it would stand still.
		copy.Elapsed = "Loading"
	}
	if failed {
		copy.Heading = "Launch failed"
		copy.Reason = launchOverlayReason(snap)
		if copy.Reason != "" {
			// The phase of a failed launch repeats the reason after
			// "launch failed: "; the heading already says it failed.
			copy.Phase = ""
		}
		copy.Hint = launchOverlayFailHint(snap.Affinity)
		if snap.LaunchBIOS != "" {
			copy.BIOSAction = detailsWord(snap.Affinity) + "  Add BIOS"
			if snap.Affinity == InputMouse {
				copy.BIOSAction = "Add BIOS"
			}
		}
	}
	return copy
}

func formatLaunchElapsed(start time.Time) string {
	if start.IsZero() {
		return ""
	}
	d := time.Since(start)
	if d < 0 {
		d = 0
	}
	seconds := int(d / time.Second)
	return fmt.Sprintf("Loading · %d:%02d", seconds/60, seconds%60)
}

func launchOverlayTitle(snap Snapshot) string {
	if title := strings.TrimSpace(snap.Session.Title); title != "" {
		return title
	}
	// The game Play started, not the room's selection now: a room that
	// rereads behind the box can move it.
	if title := strings.TrimSpace(snap.Launch.Title); title != "" {
		return title
	}
	if label := strings.TrimSpace(snap.Room.Destination.Label); label != "" {
		return label
	}
	if id := strings.TrimSpace(snap.Launch.GameID); id != "" {
		return id
	}
	return "this title"
}

// honestLaunchPhase reports a real host/session phase. It does not
// synthesize completion percentages.
func honestLaunchPhase(snap Snapshot) string {
	if progress := strings.TrimSpace(snap.Session.Progress); progress != "" {
		return progress
	}
	if msg := strings.TrimSpace(snap.Launch.Message); msg != "" {
		return msg
	}
	switch snap.Launch.Phase {
	case "launching":
		return "launching"
	case "error", "host":
		return "launch failed"
	default:
		return strings.TrimSpace(snap.Launch.Phase)
	}
}

// launchOverlayReason is the host's own words for a failed launch, which
// say what to do (which BIOS file to put where). The error code is for logs;
// it shows only when the host gave no words.
func launchOverlayReason(snap Snapshot) string {
	if msg := strings.TrimSpace(snap.Launch.ErrorMessage); msg != "" {
		return msg
	}
	if code := strings.TrimSpace(snap.Launch.ErrorCode); code != "" {
		return code
	}
	return strings.TrimSpace(snap.Launch.Message)
}

// Launch overlay reason text: size, line step and most lines.
const (
	launchReasonSize     = 16
	launchReasonStep     = 20
	launchReasonMaxLines = 5
)

// launchOverlayReasonLines wraps the reason to the panel's text width,
// measured in the face its labels draw with.
func launchOverlayReasonLines(reason string, panelW int) []string {
	return wrapLabel(reason, launchReasonSize, panelW-40, launchReasonMaxLines)
}

func launchOverlayFailHint(kind InputKind) string {
	return selectWord(kind) + " retry  " + backWord(kind) + " back to room  " + settingsWord(kind) + " settings"
}

// A rejected package selection, preparation or launch can all ask for a
// BIOS. The host names the system, which can differ from the selected game.
func (a *App) launchBIOSLocked() string {
	if !a.hasBIOSPickerLocked() || (a.launch.Phase != "error" && a.launch.Phase != "host") {
		return ""
	}
	return string(protocol.MissingBIOSSystem(a.launch.ErrorMessage))
}

func launchBIOSButton(panel rectI) rectI {
	return rectI{X: panel.X + 20, Y: panel.Y + panel.H - 82, W: min(192, panel.W-40), H: 36}
}

func (a *App) launchOverlayActiveLocked() bool {
	if a == nil || a.room == nil {
		return false
	}
	switch a.launch.Phase {
	case "launching", "error", "host":
		return true
	default:
		return false
	}
}

func (a *App) handleLaunchOverlayLocked(cmd Command) {
	switch a.launch.Phase {
	case "launching":
		if cmd == CmdBack {
			a.status = "launch in progress"
		}
		return
	case "error", "host":
		switch cmd {
		case CmdSearch, CmdDetails:
			if system := a.launchBIOSLocked(); system != "" {
				a.openSystemBIOSCardLocked(system)
			}
		case CmdSelect:
			a.retryLaunchOverlayLocked()
		case CmdBack:
			a.dismissLaunchOverlayLocked()
		}
	}
}

func (a *App) retryLaunchOverlayLocked() {
	if a.launch.Phase == "launching" {
		return
	}
	if game := a.launch.ndsRetry; game != nil {
		a.dismissLaunchOverlayLocked()
		if a.room != nil && !a.sessionStopOfferedLocked() {
			a.openRoomDetailsForLocked(*game)
			a.openNDSSetupLocked()
		}
		return
	}
	if start := a.launch.kitHostRetry; start != nil {
		if !a.hostAwaitStatus && !a.sessionStopOfferedLocked() {
			a.dismissLaunchOverlayLocked()
			a.startKitHostEntryLocked(start.packages, start.gameID, start.label, start.disc, start.anyCopy, start.model)
		}
		return
	}
	dest := rooms.Destination{}
	if a.room != nil {
		dest = a.roomDestinationLocked()
	}
	if want := a.launch.roomGame; want != "" && dest.GameID != want {
		// The room's selection moved off the game this box is for (its
		// list was reread); start that game, not the one selected now.
		dest = rooms.Destination{}
	}
	packageID, expectedPackageID := a.launchPackageID, a.launchExpectedPackageID
	if game, ok := dest.Game(); ok {
		if a.kitHost && game.KitHostCartridgeEligible() {
			// The launch that failed was of the entry prepared for this
			// cartridge. The scanned file can't start by itself, so go the way
			// Play goes.
			if !a.hostAwaitStatus {
				a.dismissLaunchOverlayLocked()
				a.applyRoomDestinationConfirmLocked()
			}
			return
		}
		a.startLaunchGameWithPackageLocked(game, packageID, expectedPackageID)
		return
	}
	if id := strings.TrimSpace(a.launch.GameID); id != "" {
		a.launchFromRoomWithPackageLocked(id, packageID, expectedPackageID)
		return
	}
	if dest.GameID != "" {
		a.launchFromRoomWithPackageLocked(dest.GameID, packageID, expectedPackageID)
	}
}

func (a *App) dismissLaunchOverlayLocked() {
	if a.launch.Phase == "launching" {
		a.status = "launch in progress"
		return
	}
	a.launch.ndsRetry = nil
	a.launch.kitHostRetry = nil
	a.launch.roomGame = ""
	a.launch.Title = ""
	a.launch.Phase = "idle"
	a.launchLeaseRefusal = false
	a.launch.Message = ""
	a.launch.ErrorCode = ""
	a.launch.ErrorMessage = ""
	a.launch.HTTPStatus = 0
	a.launch.State = ""
	a.launchPackageID = ""
	a.launchExpectedPackageID = ""
}
