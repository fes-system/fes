package tenfoot

import (
	"context"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/sessiondisplayipc"
	"github.com/fes-system/fes/sources/software/protocol"
)

// The same catalog record supplies the machine family, model and drive on
// Linux and on FesOS cards with staged core records.
func (a *App) overlayCoreLocked() corecatalog.CoreV2 {
	p := a.session.CorePackage
	if p != nil && a.coreInfo != nil && p.CoreID != "" {
		if entry, ok, err := a.coreInfo.Get(p.CoreID); err == nil && ok {
			return entry.Core
		}
	}
	return corecatalog.CoreV2{}
}

// Active media interfaces select a built-in presentation even when the kit
// has no catalog. A capture-only persona may have just a family.
// Neither a family name nor artwork grants media or keyboard operations.
func (a *App) machineArtLocked() string {
	p := a.session.CorePackage
	if p == nil || a.session.State != "active" {
		return ""
	}
	for _, i := range p.ActiveInterfaces {
		switch (protocol.RuntimeContract{ID: i.ID, Major: i.Major, Minor: i.Minor}) {
		case protocol.C64TapeInterface(), protocol.C64DiskInterface():
			return "c64"
		case protocol.SpectrumTapeInterface(), protocol.SpectrumDiskInterface():
			return "spectrum"
		}
	}
	// The Sega tower also accepts cartridge games.
	if p.CoreID == protocol.MisterMegaCDCore && a.directSystemLocked() == protocol.Sega32XPlatform {
		return ""
	}
	// PC and Amiga share a floppy interface. Prefer the actual model.
	if id := desktopCase(p.CoreID); id != "" {
		return id
	}
	family := a.overlayCoreLocked().FamilyID
	if family == "" {
		family = p.CoreID
	}
	switch key := canonicalOverrideSystemKey(family); key {
	case "c64", "spectrum":
		return key
	}
	return desktopCase(family)
}

// SetRunningMachineModel supplies the model applied at launch, including
// media overrides. The provider runs under App.mu and must only read memory.
func (a *App) SetRunningMachineModel(model func(coreID, packageID string, generation uint64) (uint16, bool)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.runningMachineModel = model
}

// Gameplay and the Programming dock share the running case. Input and
// media controls retain their own capability checks and machine family.
func (a *App) surroundCaseLocked() string {
	p := a.session.CorePackage
	if a.nativeSessionDisplay && a.runningMachineModel != nil && a.session.State == "active" &&
		p != nil && p.PackageID != "" && p.Generation != 0 {
		if model, ok := a.runningMachineModel(p.CoreID, p.PackageID, p.Generation); ok {
			// Word 0 of each family's fes.machine.model layout.
			switch p.CoreID {
			case "fes.zx81":
				names := [...]string{"zx81", "zx80", "ts1000", "ts1500"}
				if int(model) < len(names) {
					return names[model]
				}
			case "fes.spectrum":
				if model == 2 {
					return "spectrum-plus3"
				}
			case "fes.c64":
				if model == 4 || model == 5 {
					return "c64c"
				}
			}
		}
	}
	return a.machineArtLocked()
}

func mediumArt(i protocol.RuntimeContract) string {
	switch i {
	case protocol.C64DiskInterface():
		return "d64"
	case protocol.C64TapeInterface(), protocol.SpectrumTapeInterface():
		return "tape"
	case protocol.SpectrumDiskInterface():
		return "disk"
	}
	return ""
}

// Prefer live unit state, including explicit eject/loading, over filenames
// and the native launcher's independent list of mounted slots.
func mountedArt(s hostclient.SessionResult, machine string) string {
	if machine == "" || s.CorePackage == nil {
		return ""
	}
	// Normalize the case for unit checks without changing the controls.
	switch machine {
	case "spectrum-plus3":
		machine = "spectrum"
	case "c64c":
		machine = "c64"
	case "zx80", "ts1000", "ts1500":
		machine = "zx81"
	}
	var disk, tape bool
	for _, u := range hostclient.LiveMediaUnits(s.CorePackage) {
		if u.State != protocol.MediaUnitReady {
			continue
		}
		if machine == "zx81" && u.Interface == protocol.Zx81TapeInterface() {
			return "zx81-tape"
		}
		switch mediumArt(u.Interface) {
		case "d64":
			disk = true
		case "tape":
			tape = !protocol.AdmitSpectrumSnapshotName(s.MediaNameForUnit(u.Unit))
		case "disk":
			disk = true
		}
	}
	if len(s.CorePackage.MediaUnits) == 0 {
		for _, u := range s.MountedMedia {
			if !u.Mounted {
				continue
			}
			switch u.Format {
			case "":
				// FesOS omits format for ZX81 tapes. The file extension
				// belongs to the picker, not the mounted unit.
				iface := protocol.Zx81TapeInterface()
				if machine == "zx81" && u.Unit == protocol.Zx81TapeUnit && sessionHasCoreInterface(s, iface.ID, iface.Major) {
					return "zx81-tape"
				}
			case "c64-d64":
				disk = machine == "c64" && u.Unit == protocol.C64DiskUnit
			case "c64-tap":
				tape = machine == "c64" && u.Unit == protocol.C64TapeUnit
			case "spectrum-tape", "spectrum-pzx":
				tape = machine == "spectrum" && u.Unit == 0
			case "spectrum-dsk":
				disk = machine == "spectrum" && u.Unit == protocol.SpectrumDiskUnit
			}
		}
	}
	switch {
	case tape && disk:
		return "tape+disk"
	case tape:
		return "tape"
	case disk && machine == "c64":
		return "d64"
	case disk:
		return "disk"
	}
	return ""
}

func (a *App) directSystemLocked() protocol.System {
	p := a.session.CorePackage
	if p == nil {
		return ""
	}
	if system := a.directMedia.For(p.PackageID, p.Generation); system != "" {
		return system
	}
	if a.session.MediaSystem != "" {
		return a.session.MediaSystem
	}
	return sessiondisplayipc.DirectSystem(p.CoreID, a.session.GameID)
}

func (a *App) surroundSnapshotLocked() SurroundSnapshot {
	s := SurroundSnapshot{Active: a.surroundShownLocked()}
	if !s.Active && !(a.mediaControlsDirect && a.roomOverlayLocked() && a.sessionReturnDisplayLocked().Visible) {
		return s
	}
	if s.Active && time.Now().Before(a.diskNoticeUntil) {
		s.Notice = a.diskNotice
	}
	s.Machine = a.surroundCaseLocked()
	if s.Active {
		s.Pad = a.surroundPadLocked(s.Machine)
	}
	if _, ok := desktopProfiles[s.Machine]; ok {
		s.Drives = desktopDrives(a.session, s.Machine, a.directSystemLocked())
	} else {
		s.Medium = mountedArt(a.session, s.Machine)
	}
	if a.nativeSessionPicture != nil {
		s.Picture = a.nativeSessionPicture()
	}
	return s
}

// SetGuestKeyTap connects the focused keyboard to a kit-local HID tap service.
// A nil service offers the keyboard as a layout reference in the media picker.
func (a *App) SetGuestKeyTap(tap func(context.Context, string, uint64, uint8, uint8) error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.guestKeyTap = tap
}

// PadMenuAvailable gates the native Select hold on the same live controls
// as Home. A disk-only machine can have a picker without a guest keyboard.
func (a *App) PadMenuAvailable() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.sessionKeypadLocked() && a.playingHardwareRoomAvailableLocked()
}

// GuestKeyboardAvailable reports a running machine with a playable keyboard.
func (a *App) GuestKeyboardAvailable() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.guestKeyTap != nil && a.guestKeyboardMachineLocked() != ""
}

func (a *App) guestHIDLocked() bool {
	p := a.session.CorePackage
	if !a.hasKitDisplayLocked() || !hostclient.SessionDisplayCapable(p) ||
		!protocol.ComputerABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) ||
		sessionHasCoreInterface(a.session, protocol.KeyboardEventsInterface().ID, 1) {
		return false
	}
	for _, i := range p.ActiveInterfaces {
		if (protocol.RuntimeContract{ID: i.ID, Major: i.Major, Minor: i.Minor}) == protocol.KeyboardHIDInterface() {
			return true
		}
	}
	return false
}

func (a *App) guestKeyboardMachineLocked() string {
	if !a.guestHIDLocked() {
		return ""
	}
	if canonicalOverrideSystemKey(a.session.CorePackage.CoreID) == "zx81" && !a.programmingPictureLocked().Empty() {
		return "zx81"
	}
	switch machine := a.machineArtLocked(); machine {
	case "spectrum", "c64":
		return machine
	}
	return ""
}

func (a *App) openGuestKeyboardLocked() {
	machine := a.guestKeyboardMachineLocked()
	if machine == "" || !a.roomDuringPlay || !a.roomOverlayLocked() || a.tapePickerBusy {
		return
	}
	a.guestKeyboard = newGuestKeyboard(machine)
	a.guestKeyboard.Reference = a.guestKeyTap == nil
	if p := a.overlayCoreLocked().Presentation; p != nil {
		a.guestKeyboard.Model = strings.TrimSpace(p.Model)
	}
	if !a.tapePickerOpen && a.roomsIndex != nil && a.session.CorePackage.CoreID != "" {
		room, ok := a.roomsIndex.Find(systemRoomID)
		a.guestKeyboard.Setup = ok && room.Valid()
	}
	a.repeat.Clear()
	a.hold.Clear()
}

func (a *App) closeGuestKeyboardLocked() {
	if a.guestKeyCancel != nil {
		a.guestKeyCancel()
		a.guestKeyCancel = nil
	}
	a.guestKeyboard = GuestKeyboard{}
}

func (a *App) handleGuestKeyboardLocked(cmd Command) {
	switch cmd {
	case CmdStop:
		a.startStopLocked()
		return
	case CmdBack, CmdHome, CmdLayoutCycle:
		a.resumeRoomSessionLocked()
		return
	case CmdSortCycle, CmdTab:
		if a.guestKeyboard.Busy {
			return
		}
		if a.tapePickerOpen {
			a.closeGuestKeyboardLocked()
		} else if a.guestKeyboard.Setup && a.session.CorePackage != nil {
			// A local machine without a live media picker keeps its existing setup room.
			a.rememberPlayingSetupLocked(a.session.CorePackage.CoreID)
			a.mediaControlsDirect = false
			a.closeGuestKeyboardLocked()
			if !a.openPlayingSetupLocked() {
				a.mediaControlsDirect = true
				a.openGuestKeyboardLocked()
			}
		}
		return
	}
	k := &a.guestKeyboard
	if k.Busy || k.Machine == "" || k.Machine != a.guestKeyboardMachineLocked() ||
		!a.roomDuringPlay || !a.roomOverlayLocked() || a.sessionDisplayBusy || a.displayShuttingDown ||
		a.retryStopLock || a.stopPhase == "stopping" {
		return
	}
	// FesOS sends the pad's north button as the Info key ("i"). Only
	// reinterpret it here, while the guest keyboard owns focus.
	if cmd == CmdSearch || cmd == CmdDetails {
		a.toggleProgrammingLocked()
		return
	}
	usage, mods := k.command(cmd)
	if usage == 0 && mods == 0 || k.Reference {
		return
	}
	if a.guestKeyTap == nil || a.playHIDFailClosedLocked() || !samePlayHIDSession(a.sessionDisplayBinding, a.session) {
		k.Status = "Keyboard unavailable"
		return
	}
	a.tapGuestKeyLocked(usage, mods)
}

// A tap owns a place on the existing input queue so Stop and focus handoff
// wait for its neutral report. Never hold App.mu during a hardware operation.
func (a *App) tapGuestKeyLocked(usage, mods uint8) {
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	a.guestKeyCancel = cancel
	a.guestKeyboard.Busy = true
	prior, send := a.session, a.guestKeyTap
	previous, done := a.playHIDTail, make(chan struct{})
	a.guestKeyWait = done
	a.playHIDTail = done
	go func() {
		defer close(done)
		defer cancel()
		if previous != nil {
			<-previous
		}
		err := ctx.Err()
		if err == nil {
			err = send(ctx, prior.CorePackage.PackageID, prior.CorePackage.Generation, usage, mods)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.guestKeyWait != done {
			return
		}
		a.guestKeyWait = nil
		if !samePlayHIDSession(prior, a.session) || !a.guestKeyboard.Busy {
			return
		}
		a.guestKeyCancel = nil
		a.guestKeyboard.Busy = false
		if err != nil {
			a.guestKeyboard.Status = "Key not confirmed"
		}
	}()
}
