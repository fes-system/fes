package tenfoot

import (
	"errors"
	"io/fs"
	"slices"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// setupStep is one first-run setup screen. The flow is the first-run plan's:
// controls, network (shown only when the kit has no address), update
// (storage grows on its own first), the Start fork, the guided steps, and
// Ready.
type setupStep struct {
	id, room string
}

var setupSteps = []setupStep{
	{id: "controllers", room: "example.setup-controllers"},
	{id: "network", room: "example.setup-network"},
	{id: "update", room: "example.setup-update"},
	{id: "start", room: "example.setup-start"},
	// The guided path's steps; Set up myself goes from Start to Ready.
	{id: "systems", room: "example.setup-systems"},
	{id: "folders", room: "example.setup-folders"},
	{id: "ready", room: "example.setup-ready"},
}

const setupBlockedStatus = "Stop the running machine to continue setup."

// setupStatusEvery is how often an open setup room's room.setup_status()
// is read again.
const setupStatusEvery = 500 * time.Millisecond

// While a setup room shows, setup keeps a Bluetooth pairing window open so a
// pad, keyboard or mouse in pairing mode just appears: it asks for
// setupPairingWindow at a time whenever under setupPairingRenewBelow is left,
// at most every setupPairingAskEvery.
const (
	setupPairingWindow     = 2 * time.Minute
	setupPairingRenewBelow = time.Minute
	setupPairingAskEvery   = 10 * time.Second
)

// setupUpdatesEvery is how often the Update step asks the catalog again
// while downloads run.
const setupUpdatesEvery = 3 * time.Second

// setupState is first-run setup. done is the first-run marker; skipped
// lists the steps Skip setup left, which Home's banner offers to finish.
// step is the open setup room's index, or -1. resume is the step id an
// unfinished first run reopens at after a restart; guided is the path the
// Start step picked; offline is set once the person carried on without a
// network.
type setupState struct {
	firstRun, loaded, done bool
	skipped                []string
	step                   int
	resume                 string
	guided, offline        bool
	deferredNotice         string
	// storageAsked and growTried make setup read the card once and grow
	// the data partition once per run; updateNoted shows the update
	// action's outcome in room.setup_status().
	storageAsked, growTried, updateNoted bool
	statusAt, updatesAt                  time.Time
	// pairing is set while setup holds a Bluetooth pairing window open and
	// pairingAt is when it last asked (App.setupPairingBusy is set while
	// that ask runs off the frame).
	pairing   bool
	pairingAt time.Time
}

// SetFirstRun turns the first-run gate on: with no marker in tenfoot.json,
// starting Home opens setup instead. The kit enables it for a rooms Home;
// other launchers and tests start Home directly.
func (a *App) SetFirstRun(on bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setup.firstRun = on
}

func (a *App) loadSetupLocked() {
	if a.setup.loaded {
		return
	}
	a.setup.loaded = true
	path := a.prefsPath
	if path == "" {
		path = defaultPrefsPath()
	}
	if path == "" {
		return
	}
	prefs, err := loadTenfootPrefs(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		warnPrefsWrite(path, err)
	}
	a.setup.done = prefs.SetupDone
	a.setup.skipped = append([]string(nil), prefs.SetupSkipped...)
	a.setup.resume, a.setup.guided = prefs.SetupStep, prefs.SetupGuided
}

// setupPendingLocked reports that starting Home must open setup.
func (a *App) setupPendingLocked() bool {
	if !a.setup.firstRun {
		return false
	}
	a.loadSetupLocked()
	return !a.setup.done
}

func setupStepIndex(id string) int {
	return slices.IndexFunc(setupSteps, func(s setupStep) bool { return s.id == id })
}

// setupStartStepLocked is the step a pending setup opens at: the open one,
// else the one an unfinished first run saved, else the first.
func (a *App) setupStartStepLocked() int {
	if a.setup.step >= 0 {
		return a.setup.step
	}
	return max(setupStepIndex(a.setup.resume), 0)
}

// roomSetupLocked is what a room opened as pack sees in room.setup.
func (a *App) roomSetupLocked(packID string) rooms.Setup {
	a.loadSetupLocked()
	s := rooms.Setup{Unfinished: a.setup.firstRun && a.setup.done && len(a.setup.skipped) > 0, Skipped: append([]string(nil), a.setup.skipped...)}
	if i := a.setup.step; i >= 0 && i < len(setupSteps) && setupSteps[i].room == packID {
		s.Step, s.Steps, s.ID, s.Guided = i+1, len(setupSteps), setupSteps[i].id, a.setup.guided
	}
	return s
}

// setupRoomOpenLocked reports that the current room is the open setup step.
func (a *App) setupRoomOpenLocked() bool {
	i := a.setup.step
	return a.room != nil && i >= 0 && i < len(setupSteps) && a.room.ID() == setupSteps[i].room
}

// openSetupStepLocked opens step i as the root room. Setup replaces Home
// rather than nesting under it, so Home opens fresh, with the new setup
// state, when setup ends.
func (a *App) openSetupStepLocked(i int) bool {
	if i < 0 || i >= len(setupSteps) || a.setupBlockedLocked() {
		return false
	}
	if _, ok := a.roomsIndex.Find(setupSteps[i].room); !ok {
		return false
	}
	a.closeSettingsLocked()
	a.roomPickerOpen = false
	a.closeAllRoomsLocked()
	a.setup.step = i
	// A first run remembers where it is, so a restart for an update lands
	// back on this step. The first step is where it starts anyway.
	resume := setupSteps[i].id
	if i == 0 {
		resume = ""
	}
	if !a.setup.done && a.setup.resume != resume {
		a.setup.resume = resume
		a.persistSetupLocked()
	}
	if setupSteps[i].id == "network" {
		// Whether the kit host can take a static address.
		a.refreshKitNetworkLocked()
	}
	if setupSteps[i].id == "update" {
		a.setup.updateNoted = false
		a.refreshSettingsUpdatesLocked(true)
		// Kit software is checked with the catalog; ask here too in case
		// no catalog is set (a second ask while one runs is dropped).
		a.refreshKitSoftwareLocked(true)
	}
	a.publishSetupStatusLocked(a.clockNowLocked())
	a.openRoomLocked(setupSteps[i].room)
	return a.room != nil
}

func (a *App) persistSetupLocked() {
	a.persistPrefsLocked("setup")
}

// setupBlockedLocked is a running or starting session: setup's rooms
// replace Home, so they wait for it to stop.
func (a *App) setupSessionBusyLocked() bool {
	return a.sessionStopOfferedLocked() || a.session.State == "launching" || a.launch.Phase == "launching" ||
		a.developmentLoadingLocked() || a.gpuParked
}

// setLibraryStatusLocked records the library's own status line. A setup room
// keeps the blocking explanation visible while a session is busy, then shows
// the library result that arrived during the block.
func (a *App) setLibraryStatusLocked(status string) {
	a.libraryStatus = status
	if a.setupRoomOpenLocked() && a.status == setupBlockedStatus && a.setupSessionBusyLocked() {
		a.setup.deferredNotice = status
		return
	}
	if a.room != nil {
		return
	}
	a.status = status
}

// showRoomStatusLocked puts the room's own line back when a room regains the
// screen while the footer still shows the library's line or the line of the
// room it replaced (left, or ""). Other messages, such as a launch error or an
// action's notice, stay.
func (a *App) showRoomStatusLocked(left string) {
	if a.room != nil && (a.status == a.libraryStatus || (left != "" && a.status == left)) {
		a.status = a.room.Title()
	}
}

// setLibraryNoticeLocked shows the outcome of a user action, in a room too.
// The setup action's explanation defers it until the blocking session ends.
func (a *App) setLibraryNoticeLocked(notice string) {
	if a.setupRoomOpenLocked() && a.status == setupBlockedStatus && a.setupSessionBusyLocked() {
		a.setup.deferredNotice = notice
		return
	}
	a.status = notice
}

func (a *App) setupBlockedLocked() bool {
	if a.setupSessionBusyLocked() {
		if a.status != setupBlockedStatus {
			a.setup.deferredNotice = ""
		}
		a.status = setupBlockedStatus
		return true
	}
	return false
}

// endSetupLocked writes the marker, keeps skipped for Home's banner, and
// opens Home.
func (a *App) endSetupLocked(skipped []string) {
	if a.setupBlockedLocked() {
		return
	}
	a.loadSetupLocked()
	a.setup.done = true
	a.setup.skipped = skipped
	a.setup.step = -1
	a.setup.resume = ""
	a.persistSetupLocked()
	a.closeAllRoomsLocked()
	a.goHomeNowLocked()
}

// setupStepShownLocked reports whether moving through setup stops at step
// i: Network only when the kit has no address, Update only with a network,
// and the guided steps only on the guided path.
func (a *App) setupStepShownLocked(i int) bool {
	switch setupSteps[i].id {
	case "network":
		return kitWiredAddressFrom(a.kitWiredStatusLocked()) == ""
	case "update":
		return !a.setup.offline
	case "systems":
		// Systems come from the catalog, so an offline kit skips the step.
		return a.setup.guided && !a.setup.offline
	case "folders":
		return a.setup.guided
	}
	return true
}

// setupMoveLocked opens the next shown step from i in direction dir (+1 or
// -1). Past the last step, setup ends.
func (a *App) setupMoveLocked(i, dir int) {
	for j := i + dir; j >= 0 && j < len(setupSteps); j += dir {
		if a.setupStepShownLocked(j) {
			a.openSetupStepLocked(j)
			return
		}
	}
	if dir > 0 {
		a.endSetupLocked(nil)
	}
}

// runSetupActionLocked handles the setup_* launcher actions.
func (a *App) runSetupActionLocked(id string) {
	a.loadSetupLocked()
	i := a.setup.step
	open := i >= 0 && i < len(setupSteps)
	switch id {
	case "setup_continue":
		if !open || a.setupBlockedLocked() {
			return
		}
		a.setup.skipped = slices.DeleteFunc(a.setup.skipped, func(s string) bool { return s == setupSteps[i].id })
		if setupSteps[i].id == "network" && kitWiredAddressFrom(a.kitWiredStatusLocked()) != "" {
			a.setup.offline = false
		}
		a.setupMoveLocked(i, 1)
	case "setup_back":
		if open {
			a.setupMoveLocked(i, -1)
		}
	case "setup_skip":
		if !open {
			return
		}
		// Skipping Run setup again keeps what the finished setup left.
		if a.setup.done {
			a.endSetupLocked(a.setup.skipped)
			return
		}
		var left []string
		for _, s := range setupSteps[i:] {
			left = append(left, s.id)
		}
		a.endSetupLocked(left)
	case "setup_finish":
		a.endSetupLocked(nil)
	case "setup_resume":
		a.openSetupStepLocked(a.firstUnfinishedStepLocked())
	case "setup_offline":
		if open && setupSteps[i].id == "network" {
			a.setup.offline = true
			a.setupMoveLocked(i, 1)
		}
	case "setup_static":
		// The address form lives in Settings › Network; Back returns here.
		if open && setupSteps[i].id == "network" {
			a.openSettingsLocked()
			if a.settingsOpen {
				a.openSettingsSectionLocked(settingsSectionNetwork)
			}
		}
	case "setup_update":
		if open && setupSteps[i].id == "update" {
			a.runSetupUpdateLocked()
		}
	case "setup_channel":
		if open && setupSteps[i].id == "update" {
			a.setup.updateNoted = false
			a.setUpdateChannelLocked(setupNextChannel(a.updateChannel))
			a.publishSetupStatusLocked(a.clockNowLocked())
		}
	case "setup_guided", "setup_manual":
		if !open || setupSteps[i].id != "start" || a.setupBlockedLocked() {
			return
		}
		a.setup.guided = id == "setup_guided"
		a.persistSetupLocked()
		a.setupMoveLocked(i, 1)
	}
}

// setupNextChannel is the Update step's channel choice: Stable or Nightly.
// Experimental is for test kits and stays in Settings.
func setupNextChannel(channel string) string {
	if normalizeUpdateChannel(channel) == "stable" {
		return "nightly"
	}
	return "stable"
}

// firstUnfinishedStepLocked is where Finish setup resumes: the first
// skipped step, else the start.
func (a *App) firstUnfinishedStepLocked() int {
	for i, s := range setupSteps {
		if slices.Contains(a.setup.skipped, s.id) {
			return i
		}
	}
	return 0
}

// runSetupAgainLocked is Settings' Run setup again: step 1, clearing
// nothing.
func (a *App) runSetupAgainLocked() {
	if a.setupBlockedLocked() {
		a.settingsStatus = a.status
		return
	}
	if !a.openSetupStepLocked(0) {
		a.settingsStatus = "setup is not installed"
		a.status = a.settingsStatus
	}
}
