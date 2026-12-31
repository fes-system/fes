package rooms

import (
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// Availability is the play-availability family rooms, tenfoot, and the
// browser show. Play uses Checking, Ready, Needs a choice, and
// Unavailable. Missing is the Unavailable reason when no title matches;
// Confirm still opens the library.
type Availability string

const (
	AvailChecking    Availability = "checking"
	AvailMissing     Availability = "missing"
	AvailNeedsChoice Availability = "needs_choice"
	AvailUnavailable Availability = "unavailable"
	AvailReady       Availability = "ready"
)

// Label is the four-state name every surface shows. Missing is Unavailable.
func (a Availability) Label() string {
	switch a {
	case AvailReady:
		return "Ready"
	case AvailNeedsChoice:
		return "Needs a choice"
	case AvailUnavailable, AvailMissing:
		return "Unavailable"
	default:
		return "Checking"
	}
}

// ChoiceKind is why Needs a choice opened. Fail-closed rows never use it.
type ChoiceKind string

const (
	ChoiceNone    ChoiceKind = ""
	ChoiceEdition ChoiceKind = "edition"
	ChoiceBackend ChoiceKind = "backend"
)

// Kind is the selected location the compact info panel identifies.
type Kind string

const (
	KindGame       Kind = "game"
	KindRoom       Kind = "room"
	KindAction     Kind = "action"
	KindCore       Kind = "core"
	KindUnresolved Kind = "unresolved"
	// KindFamily is a computer family on Home. Confirm opens its workbench
	// (RoomID, with CoreID and GameID as the opening model), where the
	// model is chosen.
	KindFamily Kind = "family"
)

// ValidPackageID reports whether id is a lowercase SHA-256 hex package id,
// matching the inventory package identity.
func ValidPackageID(id string) bool {
	return localcores.SHA256Hex(id)
}

// validCoreID reports a safe manifest core id. Callers allow an empty id;
// a present id must match the room-id token rule.
func validCoreID(id string) bool {
	return id != "" && ValidRoomID(id)
}

// launcherActions is the fixed set of launcher-internal operations a room
// may name. Ids are not commands: there is no shell, path, network, or
// parameter. Rooms cannot extend this set.
var launcherActions = map[string]struct{}{
	"settings": {},
	// Settings › Controllers, which returns to the room when it closes.
	"controllers": {},
	// Settings › Games folders, which returns to the room when it closes.
	"games_folders": {},
	// The games screen's Done, opened from Settings › Games folders: back
	// to that list.
	"games_places_done": {},
	// First-run setup (ui/tenfoot/setup.go): the next step, the step
	// before, Skip setup, Finish, and Home's Finish setup.
	"setup_continue": {},
	"setup_back":     {},
	"setup_skip":     {},
	"setup_finish":   {},
	"setup_resume":   {},
	// Setup's Network step: carry on without a network, or open Settings ›
	// Network to type a static address.
	"setup_offline": {},
	"setup_static":  {},
	// Setup's Update step: the next update, and the next update channel.
	"setup_update":  {},
	"setup_channel": {},
	// Setup's Start step: the guided path or setting up by hand.
	"setup_guided": {},
	"setup_manual": {},
	// Setup's Games step: go on without Pick your systems.
	"setup_skip_systems": {},
	// Setup's Controllers step: Swap A / B on the first listed pad.
	"setup_swap_ab": {},
	// Home in developer mode: keep new test jobs off the kit, or let them on.
	"kit_hold": {},
	// Local on-screen system shell overlay (no SSH/network/password).
	"local_shell": {},
}

// LauncherActionAllowed reports whether id is one of those operations.
func LauncherActionAllowed(id string) bool {
	_, ok := launcherActions[strings.TrimSpace(id)]
	return ok
}

// ConfirmIntent is what Confirm must do so it never silently no-ops.
type ConfirmIntent int

const (
	ConfirmNone ConfirmIntent = iota
	ConfirmWait
	ConfirmChoose
	ConfirmExplain
	ConfirmImportFirmware
	ConfirmLaunch
	ConfirmEnterRoom
	ConfirmLauncherAction
	ConfirmLaunchCore
	// ConfirmLaunchKitCartridge prepares a present cartridge as a host entry.
	ConfirmLaunchKitCartridge
)

// Destination is the selected location a room publishes to the launcher.
type Destination struct {
	Kind   Kind
	Label  string
	System string
	GameID string
	RoomID string
	// LauncherAction is the allowlisted operation id when Kind is KindAction.
	// It is not the Action copy line.
	LauncherAction string
	// PackageID and CoreID identify an installed core when Kind is KindCore.
	// On a game, CoreID is the core the player chose for a scanned file.
	// CoreLaunchable and CoreBlock describe package inventory readiness
	// for host-owned setup (such as "Needs a cartridge" or "Needs firmware").
	PackageID      string
	CoreID         string
	CoreLaunchable bool
	CoreBlock      string
	// CorePending is a remembered package shown before the kit has listed
	// its cores. The kit host checks readiness before preparing the entry.
	CorePending bool
	// CoreNeeds is the kit inventory's requirement class for a core
	// ("none", "media", "firmware", "parts", "unsupported", "unavailable").
	// "unavailable" is an omitted optional core. It has a synthetic package
	// id and no package in the image.
	CoreNeeds string
	// Inputs are input devices the selected item requires, from package
	// metadata ("keyboard", "mouse"). A pad is not listed: its presence does
	// not establish a mapping.
	Inputs       []string
	Availability Availability
	Status       string
	Action       string
	Note         string
	NoteBy       string
	Query        string
	Platform     string
	// Matches is the play rows Confirm may use. When any sibling can play,
	// this is only those viable rows. It is not the full candidate set.
	Matches []hostclient.Game
	// Candidates is every query match, including blocked siblings. A blocked
	// sibling stays here as Unavailable (its launch block is the reason) and
	// is not a choice. Refresh reclassifies this set, so a sibling that
	// becomes viable can turn Ready or Needs a choice.
	Candidates []hostclient.Game
	History    History
	// LeaseHeld is a foreign kit lease. The same shell's Soft-stop retained
	// grant leaves this false so that shell stays Ready.
	LeaseHeld bool
	// KitHostCartridge is a present cartridge prepared as a host entry before
	// launching. Host-eligible rows leave this false.
	KitHostCartridge bool
	// ReadyBlock and NextAction are ReadyHere when the mesh seam is on.
	// Empty when that seam is off.
	ReadyBlock string
	NextAction string
	// Choice is edition or backend when Availability is Needs a choice.
	Choice ChoiceKind
	// Kicker is the room's own line above the hero title ("Recently
	// played"). Empty uses the launcher's line for the kind.
	Kicker string
	// Models, Details and FamilyNeeds describe a KindFamily destination: the
	// line of model names, one line per model for Details, and "firmware"
	// when no model can start until the user adds firmware.
	// OneModel is set when the item is one model of the family (CoreID), not
	// the family.
	Models      string
	OneModel    bool
	Details     []string
	FamilyNeeds string
}

// Confirm reports the required Confirm behaviour for this destination.
func (d Destination) Confirm() ConfirmIntent {
	switch d.Kind {
	case KindRoom:
		return ConfirmEnterRoom
	case KindFamily:
		if d.Availability == AvailChecking {
			return ConfirmWait
		}
		return ConfirmEnterRoom
	case KindAction:
		return ConfirmLauncherAction
	case KindCore:
		if d.LeaseHeld {
			return ConfirmExplain
		}
		if d.CorePending {
			return ConfirmLaunchCore
		}
		if d.Availability == AvailChecking {
			return ConfirmWait
		}
		if d.CoreLaunchable {
			return ConfirmLaunchCore
		}
		return ConfirmExplain
	}
	switch d.Availability {
	case AvailChecking:
		return ConfirmWait
	case AvailMissing:
		return ConfirmExplain
	case AvailNeedsChoice:
		return ConfirmChoose
	case AvailUnavailable:
		if d.LeaseHeld {
			return ConfirmExplain
		}
		if len(d.Matches) > 0 && d.Matches[0].LaunchBlock() == hostclient.LaunchMissingFirmware {
			return ConfirmImportFirmware
		}
		return ConfirmExplain
	case AvailReady:
		// A selected placement stays on this launch. Confirm does not
		// ask which machine. A cartridge is prepared by the kit host.
		if d.KitHostCartridge {
			return ConfirmLaunchKitCartridge
		}
		return ConfirmLaunch
	default:
		if d.Kind == KindUnresolved && d.Availability != "" {
			return ConfirmWait
		}
		return ConfirmNone
	}
}

// CuratorAttribution is the Details-panel credit for a room-authored note.
func (d Destination) CuratorAttribution() string {
	note := strings.TrimSpace(d.Note)
	if note == "" {
		return ""
	}
	by := strings.TrimSpace(d.NoteBy)
	if by == "" {
		by = "this room"
	}
	return "Note from " + by
}

// Game returns the single matched catalog row when one is selected.
func (d Destination) Game() (hostclient.Game, bool) {
	if id := strings.TrimSpace(d.GameID); id != "" {
		for _, g := range d.Matches {
			if g.ID == id {
				return g, true
			}
		}
	}
	if len(d.Matches) == 1 {
		return d.Matches[0], true
	}
	return hostclient.Game{}, false
}

// Set reports whether the room has published a selected location.
func (d Destination) Set() bool {
	return d.Kind != "" || d.Availability != "" || strings.TrimSpace(d.Label) != "" || strings.TrimSpace(d.GameID) != "" || strings.TrimSpace(d.RoomID) != "" || strings.TrimSpace(d.LauncherAction) != "" || strings.TrimSpace(d.PackageID) != "" || strings.TrimSpace(d.CoreID) != ""
}

// displayDestination keeps label projection separate from the raw candidates
// used by classification, saved edition selection and launch.
func displayDestination(d Destination) Destination {
	if game, ok := d.Game(); ok {
		game.Title = d.Label
		d.Label = game.Title
	}
	return d
}
