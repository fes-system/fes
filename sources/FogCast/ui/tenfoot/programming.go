package tenfoot

import (
	"errors"
	"image"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// Only the preference is persistent. No keyboard reports leave the local
// presentation path. The sampled rows are USB HID usages plus modifiers.
type programmingMode struct {
	enabled map[string]bool
	picture func(coreID, packageID string, generation uint64) image.Rectangle
	keys    func(packageID string, generation uint64) (held, pressed, last [9]uint16)
	pulse   [9]uint16
	until   time.Time
}

// SetProgrammingKeyboard connects a native compositor and its local keyboard.
// The callbacks are read under App.mu and must not enter the input event loop.
func (a *App) SetProgrammingKeyboard(picture func(string, string, uint64) image.Rectangle, keys func(string, uint64) (held, pressed, last [9]uint16)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.programming.picture, a.programming.keys = picture, keys
}

// A package name or a keyboard illustration alone cannot authorize shrinking
// the picture. The running compositor must accept this exact binding.
func (a *App) programmingPictureLocked() image.Rectangle {
	p := a.session.CorePackage
	m := &a.programming
	if !a.nativeSessionDisplay || m.picture == nil || m.keys == nil || a.guestKeyTap == nil ||
		a.session.State != "active" || p == nil || p.CoreID == "" ||
		!hostclient.CpuHdmiCapable(p) || !a.guestHIDLocked() {
		return image.Rectangle{}
	}
	return m.picture(p.CoreID, p.PackageID, p.Generation)
}

func (a *App) programmingEnabledLocked() bool {
	p := a.session.CorePackage
	return p != nil && a.programming.enabled[p.CoreID] && !a.programmingPictureLocked().Empty()
}

func (a *App) programmingAvailableLocked() bool {
	return samePlayHIDSession(a.sessionDisplayBinding, a.session) && !a.playHIDFailClosedLocked() && !a.programmingPictureLocked().Empty()
}

// ToggleRunningProgramming handles Ctrl+Alt+F12 while the guest owns input.
func (a *App) ToggleRunningProgramming() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.toggleRunningProgrammingLocked()
}

func (a *App) toggleRunningProgrammingLocked() bool {
	if a.roomDuringPlay || a.sessionDisplayBusy || a.displayShuttingDown || a.stopPhase == "stopping" || a.retryStopLock || !a.programmingAvailableLocked() {
		return false
	}
	a.toggleProgrammingLocked()
	return true
}

func (a *App) toggleProgrammingLocked() {
	if !a.programmingAvailableLocked() {
		return
	}
	id := a.session.CorePackage.CoreID
	if a.programming.enabled == nil {
		a.programming.enabled = make(map[string]bool)
	}
	if a.programming.enabled[id] {
		delete(a.programming.enabled, id)
	} else {
		a.programming.enabled[id] = true
	}
	if err := a.persistPrefsLocked("programming"); err != nil && !errors.Is(err, ErrPreferencesPending) {
		a.guestKeyboard.Status = "Session only · Esc / " + a.padHintLocked("B") + " to play"
		return
	}
	if a.roomDuringPlay {
		a.resumeRoomSessionLocked()
	}
}

func (a *App) programmingSnapshotLocked(s *Snapshot, now time.Time) {
	m := &a.programming
	p := a.session.CorePackage
	if s.Surround.Active || s.GuestKeyboard.Machine != "" {
		s.Surround.ProgrammingAvailable = a.programmingAvailableLocked()
	}
	if s.GuestKeyboard.Machine != "" && s.Surround.ProgrammingAvailable {
		s.GuestKeyboard.ProgrammingAvailable = true
		s.GuestKeyboard.ProgrammingEnabled = m.enabled[p.CoreID]
	}
	if !s.Surround.Active || p == nil || !m.enabled[p.CoreID] || a.sessionDisplayUncertain || a.sessionDisplayBusy ||
		!samePlayHIDSession(a.sessionDisplayBinding, a.session) {
		m.until = time.Time{}
		return
	}
	picture := a.programmingPictureLocked()
	if picture.Empty() {
		m.until = time.Time{}
		return
	}
	k := &s.Programming
	k.Machine = canonicalOverrideSystemKey(p.CoreID)
	k.PackageID, k.Generation = p.PackageID, p.Generation
	if art := a.overlayCoreLocked().Presentation; art != nil {
		k.Model = strings.TrimSpace(art.Model)
		if k.Machine == "spectrum" {
			k.Model = spectrumModelSuffix(k.Model)
		}
	}
	s.Surround.Picture = picture
	k.Held, k.Pressed, k.Last = m.keys(p.PackageID, p.Generation)
	// Preserve even taps completed between frames. Replace the whole pulse on
	// the next press so a released modifier never shifts the following key.
	if k.Pressed != ([9]uint16{}) {
		m.pulse, m.until = k.Pressed, now.Add(130*time.Millisecond)
	} else if k.Last != ([9]uint16{}) && now.Before(m.until) {
		k.Pressed = m.pulse
	} else {
		m.until = time.Time{}
	}
}
