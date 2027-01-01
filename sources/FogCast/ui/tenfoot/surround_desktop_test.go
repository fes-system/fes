package tenfoot

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/sessiondisplayipc"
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
		{"cdi", "cdi", "atapi-cd", 3, desktopDrive{"cdi-disc", "CD-i"}},
		{"cdi", "cdi", "atapi-cd", 1, desktopDrive{}},
		{"amiga-cd32", "amiga-cd32", "atapi-cd", 3, desktopDrive{"cd32-disc", "CD"}},
		{"amiga-cd32-ntsc", "amiga-cd32", "atapi-cd", 3, desktopDrive{"cd32-disc", "CD"}},
		{"cdi", "cdi", "atapi-cd", 3, desktopDrive{"cdi-disc", "CD-i"}},
		{"cdi", "cdi", "atapi-cd", 1, desktopDrive{}},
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

func TestDirectDiscSurrounds(t *testing.T) {
	for _, tc := range []struct{ core, game, machine, medium string }{
		{protocol.MisterPsxCore, "psx-disc-123", "psx", "psx-disc"},
		{protocol.MisterPsxCore, "segacd-disc-123", "psx", ""},
		{protocol.MisterMegaCDCore, "segacd-disc-123", "segacd", "segacd-disc"},
		{protocol.MisterMegaCDCore, "32x-game-123", "", ""},
		{protocol.MisterMegaCDCore, "", "segacd", ""},
		{protocol.MisterPsxCore, "", "psx", ""},
	} {
		s := programmingSession("console")
		s.CorePackage.CoreID = tc.core
		s.GameID = tc.game
		a := &App{session: s, nativeSessionDisplay: true, gpuParked: true, sessionDisplay: protocol.SessionDisplayShown}
		got := a.surroundSnapshotLocked()
		if got.Machine != tc.machine || got.Drives[0].medium != tc.medium || a.guestKeyboardMachineLocked() != "" || a.sessionLiveMediaOfferedLocked() {
			t.Fatalf("%s %q: %+v", tc.core, tc.game, got)
		}
		a.session.MediaEjected = true
		if a.surroundSnapshotLocked().Drives != [3]desktopDrive{} {
			t.Fatal("stale disc after eject")
		}
	}
}

func TestCDiSurroundFollowsLiveDrive(t *testing.T) {
	s := programmingSession("cdi")
	s.CorePackage = pc386SessionPackage(s.CorePackage.PackageID)
	s.CorePackage.CoreID = "fes.cdi"
	s.MountedMedia = []hostclient.MountedMedium{{Mounted: true, Format: "atapi-cd", Unit: 3}}
	for _, state := range []string{protocol.MediaUnitEmpty, protocol.MediaUnitLoading, protocol.MediaUnitReady, protocol.MediaUnitEmpty} {
		s.CorePackage.MediaUnits[3].State = state
		got := desktopDrives(s, "cdi", "")
		var want [3]desktopDrive
		if state == protocol.MediaUnitReady {
			want[2] = desktopDrive{"cdi-disc", "CD-i"}
		}
		if got != want {
			t.Fatalf("%s: %+v", state, got)
		}
	}
}

func TestRemoteDiscSurroundBoundToLoad(t *testing.T) {
	for _, tc := range []struct{ core, game, machine, medium string }{
		{protocol.MisterPsxCore, "psx-point-blank-usa-07e96a2d0a7d", "psx", "psx-disc"},
		{protocol.MisterMegaCDCore, "segacd-lunar-123", "segacd", "segacd-disc"},
		{protocol.MisterMegaCDCore, "32x-game-123", "", ""},
	} {
		s := programmingSession("console")
		s.GameID = ""
		p := s.CorePackage
		p.CoreID = tc.core
		system := sessiondisplayipc.DirectSystem(p.CoreID, tc.game)
		a := &App{session: s, nativeSessionDisplay: true, gpuParked: true, sessionDisplay: protocol.SessionDisplayShown,
			directMedia: sessiondisplayipc.DirectMedia{PackageID: p.PackageID, Generation: p.Generation, System: system}}
		if got := a.surroundSnapshotLocked(); got.Machine != tc.machine || got.Drives[0].medium != tc.medium {
			t.Fatalf("%s: %+v", tc.game, got)
		}
		p.Generation++
		if a.directSystemLocked() != "" {
			t.Fatal("disc survived reload")
		}
		p.Generation--
		p.PackageID = "other"
		if a.directSystemLocked() != "" {
			t.Fatal("disc survived package change")
		}
	}
}

func TestCartridgeSurround(t *testing.T) {
	for _, machine := range []string{"megadrive", "n64", "neogeo"} {
		s := programmingSession("console")
		s.CorePackage.CoreID = "mister." + machine
		s.GameID = machine + "-title"
		a := &App{session: s, nativeSessionDisplay: true, gpuParked: true, sessionDisplay: protocol.SessionDisplayShown}
		check := func(want string) {
			t.Helper()
			got := a.surroundSnapshotLocked()
			if got.Machine != machine || got.Drives[0].medium != want || a.guestKeyboardMachineLocked() != "" || a.sessionLiveMediaOfferedLocked() {
				t.Fatalf("%s: want %q got %+v", machine, want, got)
			}
		}
		check("")
		a.session.CorePackage.CartridgeLoaded = true
		check(machine + "-cart")
		a.session.CorePackage.CartridgeLoaded = false
		a.session.CorePackage.PackageID = "test"
		a.session.CorePackage.Generation = 7
		a.directMedia = sessiondisplayipc.DirectMedia{PackageID: "test", Generation: 6, System: protocol.System(machine)}
		check("")
		a.directMedia.Generation = 7
		check(machine + "-cart")
		a.session.MediaEjected = true
		check("")
	}
}

func TestSessionMediaSystemSurroundAnd32XIsolation(t *testing.T) {
	for _, tc := range []struct {
		core    string
		sys     protocol.System
		machine string
		medium  string
	}{
		{protocol.MisterPsxCore, "", "psx", ""},
		{protocol.MisterPsxCore, protocol.PsxPlatform, "psx", "psx-disc"},
		{protocol.MisterMegaCDCore, "", "segacd", ""},
		{protocol.MisterMegaCDCore, protocol.MegaCDPlatform, "segacd", "segacd-disc"},
		{protocol.MisterMegaCDCore, protocol.Sega32XPlatform, "", ""},
	} {
		s := programmingSession("console")
		s.GameID = ""
		s.MediaSystem = tc.sys
		s.CorePackage.CoreID = tc.core
		a := &App{session: s, nativeSessionDisplay: true, gpuParked: true, sessionDisplay: protocol.SessionDisplayShown}
		if got := a.surroundSnapshotLocked(); got.Machine != tc.machine || got.Drives[0].medium != tc.medium {
			t.Fatalf("core=%s media_system=%q: got %+v", tc.core, tc.sys, got)
		}
	}
}
