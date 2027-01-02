package tenfoot

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// tickSetupLocked keeps an open setup room's room.setup_status() fresh and
// grows the data partition once per run: a downloaded image is smaller than
// the card, and growth is blocked while an OS update waits, so it goes
// before any update.
func (a *App) tickSetupLocked(now time.Time) {
	// Settings over setup owns Bluetooth: its Pair and Stop stay as the
	// person left them until setup is back on screen.
	a.followSetupPairingLocked(now, a.setupRoomOpenLocked() && !a.settingsOpen)
	if !a.setupRoomOpenLocked() {
		// The games screen opened from Settings shows the games page
		// address and PIN from room.setup_status() too.
		if a.room != nil && a.room.ID() == gamesPlacesRoomID && now.Sub(a.setup.statusAt) >= setupStatusEvery {
			a.publishSetupStatusLocked(now)
		}
		return
	}
	a.growDataPartitionForSetupLocked()
	if now.Sub(a.setup.statusAt) >= setupStatusEvery {
		a.publishSetupStatusLocked(now)
	}
}

// bluetoothPairingExtender is a BluetoothController that can keep an open
// pairing window open without restarting it, and for the next device once one
// has paired (the Linux fes-bluetooth agent).
type bluetoothPairingExtender interface {
	ExtendBluetoothPairing(duration time.Duration) error
}

// followSetupPairingLocked keeps setup's pairing window open while setup
// is on screen and closes it otherwise.
func (a *App) followSetupPairingLocked(now time.Time, onScreen bool) {
	if onScreen {
		a.keepSetupPairingLocked(now)
	} else {
		a.closeSetupPairingLocked()
	}
}

// keepSetupPairingLocked keeps a Bluetooth pairing window open while setup
// shows. The agent call runs off the frame; the window only ever pairs
// gamepads, keyboards and mice.
func (a *App) keepSetupPairingLocked(now time.Time) {
	bt, ok := a.bluetooth.(bluetoothPairingExtender)
	if !ok || a.setupPairingBusy.Load() || (!a.setup.pairingAt.IsZero() && now.Sub(a.setup.pairingAt) < setupPairingAskEvery) {
		return
	}
	st := a.bluetooth.BluetoothStatus()
	if !st.DongleConnected || (st.PairingActive && st.PairingRemaining >= setupPairingRenewBelow) {
		return
	}
	a.setup.pairingAt = now
	a.setup.pairing = true
	a.setupPairingBusy.Store(true)
	go func() {
		defer a.setupPairingBusy.Store(false)
		if err := bt.ExtendBluetoothPairing(setupPairingWindow); err != nil {
			log.Printf("tenfoot: setup bluetooth pairing window: %v", err)
		}
	}()
}

// closeSetupPairingLocked closes the pairing window setup opened once no
// setup room shows (setup ended, or Settings or a game took the screen).
// A window the person opened in Settings is not setup's and stays.
func (a *App) closeSetupPairingLocked() {
	if !a.setup.pairing || a.bluetooth == nil || a.setupPairingBusy.Load() {
		return
	}
	a.setup.pairing = false
	a.setup.pairingAt = time.Time{}
	bt := a.bluetooth
	a.setupPairingBusy.Store(true)
	go func() {
		defer a.setupPairingBusy.Store(false)
		if err := bt.StopBluetoothPairing(); err != nil {
			log.Printf("tenfoot: setup bluetooth pairing stop: %v", err)
		}
	}()
}

func (a *App) growDataPartitionForSetupLocked() {
	if a.setup.growTried || !a.settingsStorageAvailableLocked() {
		return
	}
	st := &a.storage
	if !st.loaded {
		if !st.loading && !a.setup.storageAsked {
			a.setup.storageAsked = true
			a.refreshSettingsStorageLocked()
		}
		return
	}
	dp := st.usage.DataPartition
	if st.busy || st.expanding || dp == nil || !dp.CanExpand {
		return
	}
	a.setup.growTried = true
	a.startDataPartitionExpandLocked()
}

// publishSetupStatusLocked stores what room.setup_status() answers.
func (a *App) publishSetupStatusLocked(now time.Time) {
	a.setup.statusAt = now
	a.setupShown.Store(a.setupStatusLocked())
}

// shownSetupStatus is room.setup_status(): safe to call from a room
// without a.mu.
func (a *App) shownSetupStatus() rooms.SetupStatus {
	st, _ := a.setupShown.Load().(rooms.SetupStatus)
	return st
}

func (a *App) setupStatusLocked() rooms.SetupStatus {
	var st rooms.SetupStatus
	wired := a.kitWiredStatusLocked()
	st.Address = kitWiredAddressFrom(wired)
	switch {
	case st.Address != "":
		st.Network = "connected"
	case strings.HasPrefix(wired, "Connected"):
		st.Network = "waiting"
	case wired == "No wired port":
		st.Network = "none"
	default:
		st.Network = "down"
	}
	st.Offline = a.setup.offline
	st.StaticAddress = a.kitNetworkAvailableLocked() && a.network.supported
	st.Storage, st.StorageText = a.setupStorageLocked()
	st.Channel = normalizeUpdateChannel(a.updateChannel)
	st.KitSoftware, st.KitSoftwareText = a.setupKitSoftwareLocked()
	st.OSImage, st.OSImageText = a.setupOSImageLocked()
	st.Cores, st.CoresText = a.setupCoresLocked()
	st.Next, st.NextLabel = setupNext(st)
	if a.setup.updateNoted {
		st.Note = a.settingsStatus
	}
	if page := a.storage.page; a.kitDisplay {
		st.GamesPage = contentPageURL(page, st.Address)
		if st.GamesPage != "" && contentPagePINRequired(page) {
			st.GamesPagePIN = page.PIN
		}
	}
	if r := a.gamesPlacesReplace; r != nil {
		st.ReplaceID, st.ReplaceSystem, st.ReplaceRoot = r.ID, r.System, r.Root
	}
	if a.gamesPlacesFromSettings {
		st.Pick = a.gamesPlacesPick
	}
	return st
}

func (a *App) setupStorageLocked() (string, string) {
	if !a.settingsStorageAvailableLocked() {
		return "unknown", ""
	}
	s := &a.storage
	if s.expanding {
		return "growing", "Growing the data partition to fill the card..."
	}
	if !s.loaded {
		if s.failed {
			return "failed", "Couldn't read the card. Settings > Storage can grow it later."
		}
		return "checking", "Checking the card..."
	}
	dp := s.usage.DataPartition
	switch {
	case dp == nil || !dp.Available:
		return "unknown", ""
	case s.restart:
		return "restart", "The data partition fills the card after the next restart."
	case dp.CanExpand && a.setup.growTried:
		return "failed", "Couldn't grow the data partition. Settings > Storage can try again."
	case dp.CanExpand:
		return "growing", "Growing the data partition to fill the card..."
	case dp.BlockedReason != "":
		return "later", "The data partition grows once the update has finished."
	}
	size := dp.CurrentBytes
	if size == 0 && s.usage.DiskTotalBytes > 0 {
		size = uint64(s.usage.DiskTotalBytes)
	}
	if size == 0 {
		return "full", "The data partition fills the card."
	}
	return "full", fmt.Sprintf("The data partition fills the card (%s).", formatStorageUint64(size))
}

func (a *App) setupKitSoftwareLocked() (string, string) {
	if a.kitSoftware == nil {
		return "none", ""
	}
	if progress := a.kitSoftwareProgressLocked(); progress != "" {
		return "busy", "FES software: " + progress + "."
	}
	if !a.kitSoftwareHaveView {
		if a.kitSoftwareErr != "" {
			return "failed", "Couldn't check FES software."
		}
		return "checking", "Checking FES software..."
	}
	v := a.kitSoftwareView
	switch v.State {
	case "current":
		return "current", "FES software " + versionOr(v.RunningVersion) + " is up to date."
	case "available":
		if text := v.outcomeText(); text != "" {
			return "available", text + " Try again."
		}
		return "available", "FES software " + v.Version + " is ready to install."
	case "pending":
		return "pending", "FES software " + v.Version + " switches over when your FES is idle. Setup carries on afterwards."
	}
	return "none", "This channel has no FES software."
}

func (a *App) setupOSImageLocked() (string, string) {
	if a.osImage == nil {
		return "none", ""
	}
	if progress := a.osImageProgressLocked(); progress != "" {
		return "busy", "System image: " + progress + "."
	}
	if !a.osImageHaveView {
		if a.osImageErr != "" {
			return "failed", "Couldn't check the system image."
		}
		return "checking", "Checking the system image..."
	}
	v := a.osImageView
	switch v.State {
	case "current":
		return "current", "System image " + versionOr(v.RunningVersion) + " is up to date."
	case "available":
		return "available", "System image " + v.Version + " is ready to download."
	case "staged":
		return "staged", "System image " + v.Version + " is downloaded. Your FES restarts to use it."
	case "trial":
		return "busy", "Checking the new system image..."
	case "software-first":
		return "pending", "System image " + v.Version + " needs the new FES software first."
	case "failed":
		return "failed", "System image " + v.Version + " did not start. Try again."
	}
	return "none", "This channel has no system image."
}

func (a *App) setupCoresLocked() (string, string) {
	if a.catalogSvc == nil {
		return "none", ""
	}
	if a.updatesBulkBusy {
		return "busy", "Queueing updates..."
	}
	if !a.updatesHaveSnap {
		if a.updatesErr != "" && !a.updatesLoading {
			return "failed", "Couldn't reach the catalog."
		}
		return "checking", "Checking the catalog..."
	}
	// A source that failed hides every update (collectBulkUpdateTargets),
	// so it must not read as up to date.
	if errs, _ := snapshotSourceErrors(a.updatesSnap); errs > 0 {
		return "failed", "Couldn't check the catalog."
	}
	cores, roomsCount, themes, active := a.updatesCountsLocked()
	switch n := cores + roomsCount + themes; {
	case n == 1:
		return "available", "1 update for what is installed."
	case n > 1:
		return "available", fmt.Sprintf("%d updates for what is installed.", n)
	case a.updateRun.active():
		return "busy", a.updateRun.text() + "."
	case active > 0:
		return "busy", fmt.Sprintf("%d downloads running.", active)
	}
	return "current", "Everything installed is up to date."
}

func versionOr(v string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return "on this FES"
}

// setupNext is what the Update step's update action does next. Storage
// grows first; then kit software, the system image (which may need that
// software) and the installed cores, in that order.
func setupNext(st rooms.SetupStatus) (string, string) {
	if st.Storage == "growing" {
		return "wait", "Growing storage..."
	}
	for _, s := range []string{st.KitSoftware, st.OSImage, st.Cores} {
		if s == "busy" {
			return "wait", "Working..."
		}
	}
	switch {
	case st.KitSoftware == "available":
		return "kit-software", "Update FES software"
	case st.OSImage == "available" || st.OSImage == "failed":
		return "os-image", "Download system image"
	case st.OSImage == "staged":
		return "restart", "Restart to update"
	case st.Cores == "available":
		return "cores", "Update systems"
	}
	if st.KitSoftware == "checking" || st.OSImage == "checking" || st.Cores == "checking" {
		return "wait", "Checking..."
	}
	if st.KitSoftware == "failed" || st.Cores == "failed" {
		return "check", "Check again"
	}
	return "", "Up to date"
}

// runSetupUpdateLocked is the Update step's update action: the next thing
// setupNext names.
func (a *App) runSetupUpdateLocked() {
	next, _ := setupNext(a.setupStatusLocked())
	a.setup.updateNoted = true
	switch next {
	case "kit-software":
		a.installKitSoftwareLocked()
	case "os-image", "restart":
		a.selectOSImageLocked()
	case "cores":
		a.updateAllCompatibleLocked()
	case "check", "":
		a.refreshSettingsUpdatesLocked(true)
	}
	a.publishSetupStatusLocked(a.clockNowLocked())
}
