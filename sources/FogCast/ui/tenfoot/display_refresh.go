package tenfoot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// displayRefreshRevertDuration is how long a new kit-wide rate waits to be
// kept. The kit cannot read the TV's EDID, so a TV that shows nothing at
// 50 Hz must come back without anyone seeing the menu.
const (
	displayRefreshRevertDuration = 15 * time.Second
	displayRefreshRetryDelay     = 5 * time.Second
	displayRefresh50             = "50hz"
	displayRefresh60             = "60hz"
)

// ErrDisplayRefreshUnsupported means the loaded core outputs 60 Hz only. The
// platform remembers the rate for a later core that offers it.
var ErrDisplayRefreshUnsupported = errors.New("this core outputs 60 Hz only")

// DisplayRefreshSetter gives the platform the HDMI refresh rate, 50 or 60 Hz,
// for this and every later core.
type DisplayRefreshSetter func(ctx context.Context, hz int) error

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
		a.status = fmt.Sprintf("Refresh rate %s · A keep / B revert (%ds)", displayRefreshLabel(hz), int(displayRefreshRevertDuration/time.Second))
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
	a.syncDisplayRefreshLocked()
}

func (a *App) settingsDisplayRefreshValueLocked(hz string) string {
	base := displayRefreshLabel(hz)
	if a.settingsScopeKind == SettingsScopeDefault && a.displayRefreshRevertActiveLocked() {
		left := a.displayRefreshRevertAt.Sub(a.clockNowLocked())
		return fmt.Sprintf("%s  ·  A keep / B revert (%ds)", base, max(0, int((left+time.Second-1)/time.Second)))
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
	rate := normalizeDisplayRefresh(a.displayRefresh)
	if a.session.State == "active" || a.session.State == "launching" {
		rate = normalizeDisplayRefresh(a.activeSessionEffectiveSettingsLocked().DisplayRefresh)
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
