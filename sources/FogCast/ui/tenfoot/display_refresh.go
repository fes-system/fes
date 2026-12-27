package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/edid"
)

// displayRefreshRevertDuration is how long a new kit-wide rate waits to be
// kept. A TV's EDID can be missing or wrong, so a TV that shows nothing at
// 50 Hz must come back without anyone seeing the menu.
const (
	displayRefreshRevertDuration = 15 * time.Second
	displayRefreshRetryDelay     = 5 * time.Second
	displayEDIDInterval          = 5 * time.Second
	displayRefresh50             = "50hz"
	displayRefresh60             = "60hz"
)

// ErrDisplayRefreshUnsupported means the loaded core outputs 60 Hz only. The
// platform remembers the rate for a later core that offers it.
var ErrDisplayRefreshUnsupported = errors.New("this core outputs 60 Hz only")

// DisplayRefreshSetter gives the platform the HDMI refresh rate, 50 or 60 Hz,
// for this and every later core.
type DisplayRefreshSetter func(ctx context.Context, hz int) error

// DisplayEDIDReader returns the EDID of the display as it is now, or nil when
// the display has none. An error says nothing about the display: the loaded
// core may not read EDIDs, or a new display may still be answering.
type DisplayEDIDReader func(ctx context.Context) ([]byte, error)

var displayRefreshOptions = []cpuHdmiOption{
	{id: displayRefresh60, label: "60 Hz"},
	{id: displayRefresh50, label: "50 Hz (PAL)"},
}

func normalizeDisplayRefresh(v string) string {
	return normalizeCpuHdmiOption(v, displayRefreshOptions)
}
func displayRefreshLabel(v string) string {
	return cpuHdmiOptionLabel(v, displayRefreshOptions)
}
func stepDisplayRefresh(v string, delta int) string {
	return stepCpuHdmiOption(v, delta, displayRefreshOptions)
}

// SetDisplayModesEnabled shows the refresh-rate selector in Settings › Display
// and lets it drive the output. It stays off until the sealed cores offer it.
func (a *App) SetDisplayModesEnabled(enabled bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.displayModesEnabled = enabled
	a.syncDisplayRefreshLocked()
}

// SetDisplayRefresh sets the kit-wide default display refresh rate.
func (a *App) SetDisplayRefresh(hz string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setDisplayRefreshLocked(hz)
}

// SetDisplayRefreshSetter installs the platform's output control. Nil leaves
// the output alone.
func (a *App) SetDisplayRefreshSetter(set DisplayRefreshSetter) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.displayRefreshSet = set
	a.displayRefreshApplied = ""
	a.syncDisplayRefreshLocked()
}

// SetDisplayEDIDReader lets Settings offer only the rates the display lists.
// Without one, or without a readable EDID, it offers both.
func (a *App) SetDisplayEDIDReader(read DisplayEDIDReader) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.displayEDIDRead = read
	a.displayEDIDAt = time.Time{}
}

// pollDisplayEDIDLocked follows the display while the menu shows; a running
// game's core may not read it, and keeps what the menu last learned.
func (a *App) pollDisplayEDIDLocked(now time.Time) {
	if !a.displayModesEnabled || a.displayEDIDRead == nil || a.displayEDIDBusy || now.Before(a.displayEDIDAt) ||
		a.session.State == "active" || a.session.State == "launching" {
		return
	}
	read := a.displayEDIDRead
	a.displayEDIDBusy = true
	a.displayEDIDAt = now.Add(displayEDIDInterval)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		raw, err := read(ctx)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.displayEDIDBusy = false
		if err != nil {
			return
		}
		display, err := edid.Parse(raw)
		a.displayLacks50 = err == nil && !display.Supports720p(50)
		seen := "tenfoot: display EDID unknown; offering 50 and 60 Hz"
		if err == nil {
			seen = fmt.Sprintf("tenfoot: display EDID %q lists 720p50=%t 720p60=%t", display.MonitorName, display.Supports720p(50), display.Supports720p(60))
		}
		if seen != a.displayEDIDSeen {
			a.displayEDIDSeen = seen
			fmt.Fprintln(os.Stderr, seen)
		}
		if a.displayLacks50 {
			a.revertDisplayRefreshLocked()
		}
		a.syncDisplayRefreshLocked()
	}()
}

// outputDisplayRefreshLocked is the rate to output for a chosen one. The
// choice itself is kept for a display that lists it.
func (a *App) outputDisplayRefreshLocked(hz string) string {
	if a.displayLacks50 {
		return displayRefresh60
	}
	return normalizeDisplayRefresh(hz)
}

// refuseDisplayRefreshStepLocked reports whether the display leaves nothing to
// step to from the chosen rate. A saved 50 Hz can still be set back.
func (a *App) refuseDisplayRefreshStepLocked(chosen string) bool {
	if !a.displayLacks50 || normalizeDisplayRefresh(chosen) == displayRefresh50 {
		return false
	}
	a.status = "This TV does not list 720p at 50 Hz"
	a.settingsStatus = a.status
	return true
}

func (a *App) setDisplayRefreshLocked(hz string) {
	a.displayRefresh = normalizeDisplayRefresh(hz)
	a.displayRefreshRevertAt = time.Time{}
	a.syncDisplayRefreshLocked()
}

// chooseDisplayRefreshLocked applies a kit-wide rate picked in Settings. 50 Hz
// is saved only once it is kept; 60 Hz, which every kit starts with, at once.
func (a *App) chooseDisplayRefreshLocked(hz string, now time.Time) {
	hz = normalizeDisplayRefresh(hz)
	if hz == a.displayRefresh {
		return
	}
	trying := !a.displayRefreshRevertAt.IsZero()
	a.setDisplayRefreshLocked(hz)
	if hz == displayRefresh50 {
		a.displayRefreshRevertAt = now.Add(displayRefreshRevertDuration)
		a.status = fmt.Sprintf("Refresh rate %s · %s (%ds)", displayRefreshLabel(hz), a.padHintLocked("A keep  B revert"), int(displayRefreshRevertDuration/time.Second))
		return
	}
	if !trying {
		a.persistPrefsLocked("display-refresh")
	}
	a.status = "Refresh rate " + displayRefreshLabel(hz)
}

func (a *App) displayRefreshRevertActiveLocked() bool { return !a.displayRefreshRevertAt.IsZero() }

func (a *App) confirmDisplayRefreshLocked() {
	if !a.displayRefreshRevertActiveLocked() {
		return
	}
	a.displayRefreshRevertAt = time.Time{}
	a.persistPrefsLocked("display-refresh")
	a.settingsStatus = "Refresh rate kept: " + displayRefreshLabel(a.displayRefresh)
	a.status = "Refresh rate " + displayRefreshLabel(a.displayRefresh)
}

func (a *App) revertDisplayRefreshLocked() {
	if !a.displayRefreshRevertActiveLocked() {
		return
	}
	a.setDisplayRefreshLocked(displayRefresh60)
	a.settingsStatus = "Refresh rate reverted to " + displayRefreshLabel(displayRefresh60)
	a.status = a.settingsStatus
}

func (a *App) tickDisplayRefreshLocked(now time.Time) {
	if a.displayRefreshRevertActiveLocked() && !now.Before(a.displayRefreshRevertAt) {
		a.revertDisplayRefreshLocked()
	}
	a.pollDisplayEDIDLocked(now)
	a.syncDisplayRefreshLocked()
}

func (a *App) settingsDisplayRefreshValueLocked(hz string) string {
	base := displayRefreshLabel(a.outputDisplayRefreshLocked(hz))
	if a.displayLacks50 {
		return base + "  ·  no 50 Hz on this TV"
	}
	if a.settingsScopeKind == SettingsScopeDefault && a.displayRefreshRevertActiveLocked() {
		left := a.displayRefreshRevertAt.Sub(a.clockNowLocked())
		return fmt.Sprintf("%s  ·  %s (%ds)", base, a.padHintLocked("A keep  B revert"), max(0, int((left+time.Second-1)/time.Second)))
	}
	return base
}

// syncDisplayRefreshLocked gives the platform the rate of the running game, or
// the kit's in the menu. It sends once per rate and session, so a restarted
// runtime learns the rate again at the next launch or stop.
func (a *App) syncDisplayRefreshLocked() {
	if !a.displayModesEnabled || a.displayRefreshSet == nil || a.displayRefreshBusy {
		return
	}
	rate := a.outputDisplayRefreshLocked(a.displayRefresh)
	if a.session.State == "active" || a.session.State == "launching" {
		rate = a.outputDisplayRefreshLocked(a.activeSessionEffectiveSettingsLocked().DisplayRefresh)
	}
	key := strings.Join([]string{rate, a.session.State, a.session.GameID}, "|")
	if key == a.displayRefreshApplied || key == a.displayRefreshFailed && a.clockNowLocked().Before(a.displayRefreshRetryAt) {
		return
	}
	hz := 60
	if rate == displayRefresh50 {
		hz = 50
	}
	set := a.displayRefreshSet
	a.displayRefreshBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		err := set(ctx, hz)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.displayRefreshBusy = false
		if err != nil && !errors.Is(err, ErrDisplayRefreshUnsupported) {
			// The output may have changed before the failure, so no rate is
			// known to be applied. Only repeating this request has to wait.
			a.displayRefreshApplied, a.displayRefreshFailed = "", key
			a.displayRefreshRetryAt = a.clockNowLocked().Add(displayRefreshRetryDelay)
			if hz != 60 {
				a.status = fmt.Sprintf("Refresh rate not applied: %s", err)
			}
			a.syncDisplayRefreshLocked()
			return
		}
		a.displayRefreshApplied, a.displayRefreshFailed = key, ""
		if err != nil && hz != 60 {
			a.status = "Refresh rate stays 60 Hz: " + ErrDisplayRefreshUnsupported.Error()
		}
		a.syncDisplayRefreshLocked()
	}()
}
