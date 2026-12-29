package tenfoot

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestDesktopSurroundNativeMounts(t *testing.T) {
	for _, tc := range []struct {
		core, machine, format string
		unit                  uint8
		drive                 desktopDrive
	}{
		{"atari-st", "atari-st", "atari-st-floppy", 0, desktopDrive{"st-floppy", "A:"}},
		{"pcxt-dos", "pcxt", "pcxt-floppy", 0, desktopDrive{"pc-525", "A:"}},
		{"pc286", "pc286", "pc-floppy", 1, desktopDrive{"pc-35", "A:"}},
		{"pc386", "pc386", "pc-floppy", 2, desktopDrive{"pc-525", "B:"}},
		{"pcp5", "pcp5", "atapi-cd", 3, desktopDrive{"cd-rom", "CD-ROM"}},
		{"amiga-ntsc", "amiga", "pc-floppy", 1, desktopDrive{"amiga-floppy", "DF0:"}},
		{"amiga-500plus", "amiga-500plus", "pc-floppy", 2, desktopDrive{"amiga-floppy", "DF1:"}},
		{"amiga-600", "amiga-600", "pc-floppy", 1, desktopDrive{"amiga-floppy", "DF0:"}},
		{"amiga-1200-030-fpu-ntsc", "amiga-1200", "pc-floppy", 2, desktopDrive{"amiga-floppy", "DF1:"}},
		{"amiga-cd32", "amiga-cd32", "atapi-cd", 3, desktopDrive{"cd32-disc", "CD"}},
		{"amiga-cd32-ntsc", "amiga-cd32", "atapi-cd", 3, desktopDrive{"cd32-disc", "CD"}},
		{"amiga-cd32", "amiga-cd32", "pc-floppy", 1, desktopDrive{}},
		{"dreamcast", "dreamcast", "dreamcast-gdi", 0, desktopDrive{"gd-rom", "GD-ROM"}},
		{"dreamcast", "dreamcast", "dreamcast-gdi", 1, desktopDrive{}},
		{"dreamcast", "dreamcast", "atapi-cd", 3, desktopDrive{}},
		{"pc386", "pc386", "ata-disk", 0, desktopDrive{}},
		{"atari-st", "atari-st", "pc-floppy", 1, desktopDrive{}},
	} {
		s := programmingSession(tc.core)
		s.MountedMedia = []hostclient.MountedMedium{{Mounted: true, Format: tc.format, Unit: tc.unit}}
		a := &App{session: s, nativeSessionDisplay: true, gpuParked: true, sessionDisplay: protocol.SessionDisplayShown}
		got := a.surroundSnapshotLocked()
		var want [3]desktopDrive
		want[max(0, int(tc.unit)-1)] = tc.drive
		if got.Machine != tc.machine || got.Drives != want || a.guestKeyboardMachineLocked() != "" || a.sessionLiveMediaOfferedLocked() {
			t.Fatalf("%s: %+v, want %s %+v without input or swaps", tc.core, got, tc.machine, want)
		}
		s.MountedMedia[0].Mounted = false
		if a.surroundSnapshotLocked().Drives != [3]desktopDrive{} {
			t.Fatalf("%s: stale mount", tc.core)
		}
	}
}

func TestDesktopSurroundPickerFollowsFloppiesAndCD(t *testing.T) {
	s := programmingSession("pc386")
	display := s.CorePackage.ActiveInterfaces
	s.CorePackage = pc386SessionPackage(s.CorePackage.PackageID)
	s.CorePackage.ActiveInterfaces = append(s.CorePackage.ActiveInterfaces, display...)
	s.CorePackage.CoreID = "community.desktop"
	s.MountedMedia = []hostclient.MountedMedium{{Mounted: true, Format: "pc-floppy", Unit: 1}}
	a := &App{session: s, nativeSessionDisplay: true, gpuParked: true, sessionDisplay: protocol.SessionDisplayShown}
	a.SetCoreRecords([]corecatalog.CoreRecord{{Core: corecatalog.CoreV2{CoreID: s.CorePackage.CoreID, FamilyID: "fes.pc386"}}})
	units := s.CorePackage.MediaUnits
	units[1].State = protocol.MediaUnitLoading
	if got := a.surroundSnapshotLocked(); got.Machine != "pc386" || got.Drives != [3]desktopDrive{} {
		t.Fatalf("stale launch media %+v", got)
	}
	for i := 1; i <= 3; i++ {
		units[i].State = protocol.MediaUnitReady
	}
	want := [3]desktopDrive{{"pc-35", "A:"}, {"pc-525", "B:"}, {"cd-rom", "CD-ROM"}}
	if got := a.surroundSnapshotLocked(); got.Drives != want {
		t.Fatalf("live drives %+v", got)
	}
	units[1].State = protocol.MediaUnitEmpty
	if got := a.surroundSnapshotLocked(); got.Drives[0].medium != "" || got.Drives[1] != want[1] || got.Drives[2] != want[2] {
		t.Fatalf("eject changed another slot %+v", got)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionDisplay = protocol.SessionDisplayFocused
	a.roomDuringPlay, a.mediaControlsDirect = true, true
	a.openTapePickerLocked()
	for _, d := range want {
		got := a.tapePickerSnapshotLocked()
		if got.Medium != d.medium || got.DriveLabel != d.label || got.KeyboardHint != "" {
			t.Fatalf("picker %q %q, want %+v", got.Medium, got.DriveLabel, d)
		}
		a.handleTapePickerLocked(CmdDown)
	}
}
