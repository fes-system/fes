package tenfoot

import (
	"slices"
)

// Internal screens are opened from their owning navigation flow, rather than
// offered as independent destinations or default Home rooms.
func userFacingRoom(id string) bool {
	if slices.ContainsFunc(setupSteps, func(s setupStep) bool { return s.room == id }) {
		return false
	}
	return id != systemRoomID && id != hardwareRoomID && id != coreRoomID && id != colecoArcadeRoomID && id != gameInfoRoomID
}

func (a *App) publicRoomCountLocked() int {
	count := 0
	if a.roomsIndex != nil {
		for _, p := range a.roomsIndex.Packs {
			if userFacingRoom(p.ID) && p.Valid() {
				count++
			}
		}
	}
	return count
}

func (a *App) goHomeNowLocked() {
	if a.sessionStopOfferedLocked() || a.launch.Phase == "launching" {
		a.settingsStatus = "stop the session to go home"
		a.status = a.settingsStatus
		return
	}
	a.closeSettingsLocked()
	if a.openHomeRoomAsRootLocked() {
		return
	}
	a.status = "Home could not open."
}
