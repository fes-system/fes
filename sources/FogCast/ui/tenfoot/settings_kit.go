package tenfoot

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"

	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

// SetKitDisplay marks the kit's own menu display, whose Settings shows the
// kit's wired link and its target ID.
func (a *App) SetKitDisplay(targetID string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.kitDisplay = true
	a.kitID = strings.TrimSpace(targetID)
	a.publishKitNameLocked()
}

// SetKitWiredStatus installs an optional wired-network status supplier used by
// bare-metal runtimes without Linux sysfs / netlink. Passing nil clears it.
func (a *App) SetKitWiredStatus(fn func() string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.kitWiredStatusFn = fn
	a.mu.Unlock()
}

// SetKitDefaultName installs an optional default kit name supplier (e.g.
// derived from the kit's hardware MAC) for bare-metal runtimes.
func (a *App) SetKitDefaultName(fn func() string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.kitDefaultNameFn = fn
	a.publishKitNameLocked()
	a.mu.Unlock()
}

func (a *App) kitWiredStatusLocked() string {
	if a != nil && a.kitWiredStatusFn != nil {
		return a.kitWiredStatusFn()
	}
	return kitWiredStatus()
}

func (a *App) kitDefaultNameLocked() string {
	if a != nil && a.kitDefaultNameFn != nil {
		return a.kitDefaultNameFn()
	}
	return kitDefaultName()
}

// maxKitNameRunes bounds a kit name so it fits beside Home's title.
const maxKitNameRunes = 24

func normalizeKitName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if runes := []rune(name); len(runes) > maxKitNameRunes {
		name = strings.TrimSpace(string(runes[:maxKitNameRunes]))
	}
	return name
}

// SetKitName sets the saved kit name (kit display only).
func (a *App) SetKitName(name string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.kitName = normalizeKitName(name)
	a.publishKitNameLocked()
}

// publishKitNameLocked refreshes the name rooms read.
func (a *App) publishKitNameLocked() {
	a.kitShown.Store(a.kitDisplayNameLocked())
}

// shownKitName is room.kit_name(): safe to call from a room without a.mu.
func (a *App) shownKitName() string {
	name, _ := a.kitShown.Load().(string)
	return name
}

// kitDefaultName names a kit that was never named: "Kit " and the last four
// hex digits of its wired port's MAC address, which differ between boards.
var kitDefaultName = func() string {
	iface, err := net.InterfaceByName("eth0")
	if err != nil || len(iface.HardwareAddr) < 2 {
		return ""
	}
	mac := iface.HardwareAddr
	return fmt.Sprintf("Kit %02X%02X", mac[len(mac)-2], mac[len(mac)-1])
}

// kitDisplayNameLocked is the name Home shows: empty off the kit display.
func (a *App) kitDisplayNameLocked() string {
	if !a.kitDisplay {
		return ""
	}
	if a.kitName != "" {
		return a.kitName
	}
	return a.kitDefaultNameLocked()
}

func (a *App) openKitNameOSKLocked() {
	a.settingsOSKKind = settingsOSKKitName
	a.settingsOSKIndex = 0
	a.settingsOSKIsAdd = false
	a.settingsOSKField = shared.TextField{Buffer: a.kitName}
	a.settingsOSKField.OSK.Reset()
}

// submitKitNameOSKLocked saves the typed name; an empty name returns to the
// default.
func (a *App) submitKitNameOSKLocked() {
	a.kitName = normalizeKitName(a.settingsOSKField.Buffer)
	a.publishKitNameLocked()
	a.closeSettingsOSKLocked()
	if err := a.persistPrefsLocked("kit-name"); err != nil {
		a.settingsStatus = "Could not save the kit name: " + err.Error()
		a.status = a.settingsStatus
		return
	}
	a.status = "Kit name saved"
}

// kitWiredStatus reads the kit's wired port. The image brings up eth0 with
// DHCP and has no Wi-Fi.
var kitWiredStatus = func() string {
	state, err := os.ReadFile("/sys/class/net/eth0/operstate")
	if err != nil {
		return "No wired port"
	}
	if strings.TrimSpace(string(state)) != "up" {
		return "Not connected"
	}
	iface, err := net.InterfaceByName("eth0")
	if err != nil {
		return "Connected"
	}
	addrs, _ := iface.Addrs()
	for _, addr := range addrs {
		if ip, ok := addr.(*net.IPNet); ok && ip.IP.To4() != nil {
			return "Connected  ·  " + ip.IP.String()
		}
	}
	return "Connected  ·  waiting for an address"
}

func (a *App) refreshSettingsWiredLocked() {
	if a.kitDisplay {
		a.settingsWired = a.kitWiredStatusLocked()
	}
}

// factoryResetLocked erases tenfoot.json and puts the menu settings back to
// their defaults, then starts setup again. Images, software, cores, the
// library and the user's files are untouched. A pad keeps its remap until it
// is plugged in again, when tenfoot reads its (now absent) saved profile.
func (a *App) factoryResetLocked() {
	a.settingsConfirm = ""
	// The reset replaces Home with setup, so it waits for a running or
	// starting machine, as setup does.
	if a.sessionStopOfferedLocked() || a.launch.Phase == "launching" {
		a.settingsStatus = "Stop the running machine before a factory reset."
		a.status = a.settingsStatus
		return
	}
	if err := a.forgetLocalDrivesLocked(); err != nil {
		a.settingsStatus = "Could not erase remembered drives: " + err.Error()
		a.status = a.settingsStatus
		return
	}
	if a.preferenceStore != nil {
		resetPrefs := tenfootPrefs{
			SafeAreaPct: DefaultSafeAreaPct,
			Layout:      LayoutGrid.String(),
			KitName:     a.kitName,
		}
		data, err := encodeTenfootPrefs(resetPrefs)
		if err == nil {
			err = a.preferenceStore.WritePreferences(data)
		}
		if err != nil && !errors.Is(err, ErrPreferencesPending) {
			a.warnPreferenceWriteLocked(err)
			a.settingsStatus = "Could not erase settings: " + err.Error()
			a.status = a.settingsStatus
			return
		}
	} else {
		path := a.prefsPath
		if path == "" {
			path = defaultPrefsPath()
		}
		if path != "" {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				a.settingsStatus = "Could not erase settings: " + err.Error()
				a.status = a.settingsStatus
				return
			}
		}
		// The kit's name says which board this is, not how it is set up.
		if a.kitName != "" {
			_ = a.persistPrefsLocked("kit-name")
		}
	}
	a.padProfiles = map[string]inputmap.Profile{}
	a.padProfilesUnread = false
	a.padProfileGen++
	for id := range a.pads {
		a.refreshPadPromptsLocked(id)
	}
	a.themeSpec = ""
	a.setSafeAreaPctLocked(DefaultSafeAreaPct, false)
	a.setLayoutLocked(LayoutGrid, false)
	a.setReducedMotionLocked(false, false)
	a.setSurroundLocked(true, false)
	a.setPcMidiSynthLocked(true, false)
	a.setDisplayResolutionLocked("auto", false)
	a.setDisplayRefreshLocked("auto", false)
	a.setCpuHdmiModeLocked("beam", false)
	a.setCpuHdmiCRTLocked("none", false)
	a.setCpuHdmiScaleLocked("bilinear", false)
	a.settingsOverrides = SettingsOverrides{}
	a.settingsScopeKind = SettingsScopeDefault
	a.settingsScopeSystem = ""
	a.settingsScopeGame = ""
	a.setAllCoresLocked(false, false)
	if !a.attractForcedOff {
		a.setAttractPrefLocked(true, false)
	}
	a.pinnedRooms = nil
	a.firmwareCardSeen = map[string]bool{}
	a.setup.done = false
	a.setup.skipped = nil
	a.setup.resume, a.setup.guided, a.setup.offline = "", false, false
	a.setup.loaded = true
	a.closeSettingsLocked()
	a.discardLibraryOriginLocked()
	a.status = "Settings erased"
	if a.setup.firstRun && a.openSetupStepLocked(0) {
		return
	}
	a.closeAllRoomsLocked()
	a.goHomeNowLocked()
}
