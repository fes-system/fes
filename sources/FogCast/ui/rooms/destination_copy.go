package rooms

import (
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// applyMeshFacts copies ReadyHere onto the destination and keeps a
// not-ready title from staying Ready. Phase 0 games leave this unchanged.
func (d *Destination) applyMeshFacts() {
	if d == nil {
		return
	}
	game, ok := d.Game()
	if !ok || game.ReadyHere == nil {
		return
	}
	d.ReadyBlock = game.ReadyBlock
	d.NextAction = game.NextAction
	if *game.ReadyHere {
		return
	}
	if game.ReadyBlock == string(hostclient.LaunchLeaseHeld) {
		d.LeaseHeld = true
	}
	if d.Availability != AvailReady && d.Availability != "" {
		return
	}
	if game.LaunchBlock() == hostclient.LaunchEnsureProgress {
		d.Availability = AvailChecking
		return
	}
	d.Availability = AvailUnavailable
}

const (
	// InUseStatus is the short label when someone else holds this machine.
	InUseStatus = "In use"
	// InUseDetail is the action line under InUseStatus.
	InUseDetail = "Someone else is playing on this machine. You can play when they're done."
	// CheckingStatus is the sofa sentence while play is still unresolved.
	CheckingStatus = "Still resolving whether this title can play here."
	// CorePendingStatus is a remembered core while the kit lists its cores.
	CorePendingStatus = "Still checking the machines on this FES."
	// CheckingAction is Confirm on Checking: wait, never launch.
	CheckingAction = "Wait. Do not launch."
	// EditionChoiceStatus is Needs a choice among playable editions.
	EditionChoiceStatus = "Several editions match. Choose one."
	// EditionChoiceAction is Confirm on an edition choice.
	EditionChoiceAction = "Choose an edition."
	// BackendChoiceStatus is Needs a choice among playable backends.
	BackendChoiceStatus = "This title can play in more than one way. Choose one."
	// BackendChoiceAction is Confirm on a backend choice.
	BackendChoiceAction = "Choose how to play."
)

func meshUnavailableCopy(block string) (status, action string, ok bool) {
	switch hostclient.LaunchBlock(block) {
	case hostclient.LaunchDistant:
		return "This title is not on this machine.", "Bring it here before Play.", true
	case hostclient.LaunchVersionSkew:
		return "Can't play here yet.", "Do not launch.", true
	case hostclient.LaunchContentMissing:
		return "A required part of this title is missing.", "Supply the missing part.", true
	case hostclient.LaunchNoExecutor, hostclient.LaunchMeshInvalid:
		return "This title cannot play on the current setup.", "See why this title cannot play.", true
	default:
		return "", "", false
	}
}

// FillCopy sets distinct Status and Action strings for the compact panel.
func (d *Destination) FillCopy() {
	if d == nil {
		return
	}
	d.applyMeshFacts()
	if d.Availability != AvailNeedsChoice {
		d.Choice = ChoiceNone
	}
	switch d.Kind {
	case KindRoom:
		d.Status = "Enter room."
		d.Action = "Enter room."
		return
	case KindFamily:
		// The room writes the family's own headline and explanation.
		if d.Availability == AvailChecking && d.Status == "" {
			d.Status = CheckingStatus
		}
		return
	case KindAction:
		switch d.LauncherAction {
		case "settings":
			d.Status = "Open settings."
			d.Action = "Open settings."
		case "controllers":
			d.Status = "Open controller settings."
			d.Action = d.Status
		case "games_folders":
			d.Status = "Open games folders."
			d.Action = d.Status
		case "kit_hold":
			if d.Status == "" {
				d.Status = "Keep test jobs off this kit, or let them on."
			}
			d.Action = d.Status
		case "local_shell":
			if d.Status == "" {
				d.Status = "Open the local command shell."
			}
			d.Action = d.Status
		case "setup_continue", "setup_back", "setup_skip", "setup_finish", "setup_resume", "setup_swap_ab",
			"setup_offline", "setup_update", "setup_channel", "setup_guided", "setup_manual":
			// The setup room writes its own copy; Status keeps a fallback.
			if d.Status == "" {
				d.Status = "Continue setup."
			}
			d.Action = d.Status
		default:
			d.Status = "This action is not available."
			d.Action = "This action is not available."
		}
		return
	case KindCore:
		if d.CorePending {
			d.Status = CorePendingStatus
			d.Action = "Play"
			return
		}
		if d.CoreLaunchable {
			d.Status = "Ready to play."
			d.Action = "Play"
			return
		}
		block := strings.TrimSpace(d.CoreBlock)
		if block == "" {
			block = "This core cannot launch."
		}
		d.Status = block
		d.Action = block
		return
	case KindUnresolved:
		if d.Availability == "" {
			d.Status = "Choose a title from this location."
			d.Action = "Open the title list."
			return
		}
	}
	switch d.Availability {
	case AvailChecking:
		d.Status = CheckingStatus
		d.Action = CheckingAction
	case AvailMissing:
		label := strings.TrimSpace(d.Query)
		if label == "" {
			label = strings.TrimSpace(d.Label)
		}
		if label != "" {
			d.Status = "Not in this household's library (" + label + ")."
		} else {
			d.Status = "Not in this household's library."
		}
		d.Action = "Add it to a games folder in Settings."
	case AvailNeedsChoice:
		d.Choice = PlayChoiceKind(d.Matches)
		if d.Choice == ChoiceBackend {
			d.Status = BackendChoiceStatus
			d.Action = BackendChoiceAction
			break
		}
		d.Choice = ChoiceEdition
		d.Status = EditionChoiceStatus
		d.Action = EditionChoiceAction
	case AvailUnavailable:
		if d.LeaseHeld || d.ReadyBlock == string(hostclient.LaunchLeaseHeld) {
			d.Status = InUseStatus
			d.Action = InUseDetail
			break
		}
		if status, action, ok := meshUnavailableCopy(d.ReadyBlock); ok {
			d.Status = status
			d.Action = action
			break
		}
		d.Status = "This title cannot play on the current setup."
		d.Action = "See why this title cannot play."
		if len(d.Matches) > 0 {
			if reason := LaunchBlockCopy(d.Matches[0]); reason != "" {
				d.Status = reason
			}
			if d.Matches[0].LaunchBlock() == hostclient.LaunchMissingFirmware {
				d.Action = "Import firmware."
			}
		}
	case AvailReady:
		d.Status = "Ready to play."
		d.Action = "Play"
	default:
		d.Status = CheckingStatus
		d.Action = CheckingAction
	}
}

// LaunchBlockCopy is sofa copy for a catalog-side launch block.
func LaunchBlockCopy(game hostclient.Game) string {
	switch game.LaunchBlock() {
	case hostclient.LaunchBrowseOnly:
		return "This platform is browse-only on this host."
	case hostclient.LaunchSourceOffline:
		return "This game's source is offline."
	case hostclient.LaunchUnreadable:
		return "This ROM can't be read."
	case hostclient.LaunchNotReady:
		return "This game isn't ready to launch."
	case hostclient.LaunchMissingPackage:
		return "Needs the installed core package"
	case hostclient.LaunchMissingFirmware:
		return "Required machine firmware is missing. Import it before Play."
	case hostclient.LaunchMissingROM:
		return "Needs a cartridge"
	case hostclient.LaunchMissingVideo:
		return "Needs a matching video part"
	case hostclient.LaunchDistant:
		return "This title is not on this machine."
	case hostclient.LaunchLeaseHeld:
		return InUseStatus
	case hostclient.LaunchVersionSkew:
		return "Can't play here yet."
	case hostclient.LaunchContentMissing:
		return "A required part of this title is missing."
	case hostclient.LaunchNoExecutor, hostclient.LaunchMeshInvalid:
		return "This title cannot play on the current setup."
	case hostclient.LaunchEnsureProgress:
		return CheckingStatus
	case hostclient.LaunchPlacementUnresolved, hostclient.LaunchPlacementFailClosed:
		return "This title cannot play on the current setup."
	case "":
		return ""
	default:
		return "This game isn't ready to launch."
	}
}
