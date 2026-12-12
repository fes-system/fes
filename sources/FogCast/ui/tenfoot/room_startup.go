package tenfoot

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/fes-system/fes/sources/software/ui/rooms"
)

const roomStartupGrace = 5 * time.Second

var roomStartupBackoff = [...]time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second}

// Only the first root opened by Start gets a grace period. Neither replacing
// its VM nor spending time inside a callback extends the original deadline.
type roomStartup struct {
	awaitHost bool
	room      *rooms.Instance
	until     time.Time
	due       time.Time
	reopens   int
}

func (a *App) startupRetryPendingLocked() bool {
	return a.roomStartup.room == a.room && !a.roomStartup.due.IsZero()
}

// Instance.fail has already logged the callback error and stopped the VM.
// Show the startup screen only when there is time for another attempt.
func (a *App) roomFailedLocked(now time.Time) {
	err := a.room.Err()
	a.roomFrame = rooms.Frame{}
	a.roomErr = err.Error()
	s := &a.roomStartup
	if s.room == a.room && errors.Is(err, rooms.ErrBudget) && s.reopens < len(roomStartupBackoff) &&
		(!a.rootHomeLocked() || a.homeRecovery.reopens < homeAutoReopenMax) {
		// The tick timestamp predates a possibly long wait for CPU or I/O.
		if end := time.Now(); end.After(now) {
			now = end
		}
		if due := now.Add(roomStartupBackoff[s.reopens]); due.Before(s.until) {
			s.due = due
			if a.status == "room failed: "+a.roomErr {
				a.status = a.room.Title()
			}
			return
		}
	}
	a.roomStartup = roomStartup{}
	a.recoverHomeLocked(now)
}

// tickRoomStartupLocked returns false while waiting. A due retry runs its
// first step on this same tick, so there is no intervening empty frame.
func (a *App) tickRoomStartupLocked(now time.Time) bool {
	s := &a.roomStartup
	if s.room != a.room || !now.Before(s.until) || a.roomDuringPlay || len(a.roomStack) != 0 ||
		(!a.rootHomeLocked() && !a.setupRoomOpenLocked()) || a.setupSessionBusyLocked() {
		a.roomStartup = roomStartup{}
		return true
	}
	if s.due.IsZero() {
		return true
	}
	if now.Before(s.due) || a.roomPickerOpen || a.settingsOpen {
		return false
	}

	// Retry the selected revision directly. A timeout is not a request to
	// install an update, roll back the pack or advance first-run setup.
	pack, ok := a.roomsIndex.Find(a.room.ID())
	if !ok || !pack.Valid() || pack.Revision != a.room.Revision() || !time.Now().Before(s.until) {
		a.roomStartup = roomStartup{}
		return true
	}
	fresh, err := a.newRoomInstanceLocked(pack, "")
	if err != nil {
		fmt.Fprintf(os.Stderr, "tenfoot: startup room %s reopen failed: %v\n", pack.ID, err)
		a.roomStartup = roomStartup{}
		return true
	}
	s.reopens++
	if a.rootHomeLocked() {
		a.noteHomeReopenLocked(a.room)
	} else {
		fmt.Fprintf(os.Stderr, "tenfoot: reopening startup room %s after budget failure (attempt %d of %d)\n", pack.ID, s.reopens, len(roomStartupBackoff))
	}
	a.room.Discard()
	a.roomWaitAck = false
	s.room, s.due = fresh, time.Time{}
	a.loadRoomLocked(fresh)
	return true
}
