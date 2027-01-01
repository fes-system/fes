package tenfoot

import (
	"context"
	"image"
	"reflect"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

func machineDisplaySession() hostclient.SessionResult {
	s := computerTapeDisplaySession()
	s.CoreKeyboard, s.CoreKeyboardHID = false, true
	s.CorePackage.CoreID = "fes.c64"
	disk := protocol.C64DiskInterface()
	s.CorePackage.ActiveInterfaces[0] = hostclient.SessionCoreInterface{ID: disk.ID, Major: disk.Major, Minor: disk.Minor}
	s.CorePackage.ActiveInterfaces[1] = hostclient.SessionCoreInterface{ID: "fes.keyboard.hid", Major: 1}
	s.CorePackage.MediaUnits = []protocol.MediaUnitStatus{{Unit: protocol.C64DiskUnit, Interface: disk, MinBytes: 174848, MaxBytes: 174848, ChunkBytes: 512, State: protocol.MediaUnitReady}}
	s.MediaName = "Side A.d64"
	return s
}

func TestMachineMediaKeyboardAndPlayShareFocus(t *testing.T) {
	prior := machineDisplaySession()
	kit, app, _ := newSurroundKit(t, prior)
	started, release := make(chan struct{}, 1), make(chan struct{})
	app.SetGuestKeyTap(func(ctx context.Context, id string, generation uint64, usage, mods uint8) error {
		if id != prior.CorePackage.PackageID || generation != prior.CorePackage.Generation || usage != 0x28 || mods != guestShiftBit {
			t.Errorf("wrong tap %q %d %x %x", id, generation, usage, mods)
		}
		started <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	waitFor(t, app, "C64 disk", func(s Snapshot) bool {
		return s.Surround.Active && s.Surround.Machine == "c64" && s.Surround.Medium == "d64"
	})
	app.HandleCommand(CmdHome, time.Now())
	choosePlayMenuRow(t, app, playMenuMedia)
	waitFor(t, app, "drive panel", func(s Snapshot) bool {
		return machineMediaPanel(s) && s.TapePicker.KeyboardHint != "" && !s.TapePicker.Busy
	})
	original := app.Snapshot().TapePicker
	if original.Medium != "d64" || original.Current != "Inserted: Side A.d64" {
		t.Fatalf("drive %+v", original)
	}
	app.HandleCommand(CmdSortCycle, time.Now())
	s := app.Snapshot()
	if s.GuestKeyboard.Machine != "c64" || s.GuestKeyboard.Reference || s.TapePicker.Open || !s.Session.ControlsOpen || app.coreOwnsPadInput() {
		t.Fatalf("keyboard did not take focus %+v", s.GuestKeyboard)
	}
	app.HandleCommand(CmdSortCycle, time.Now())
	if got := app.Snapshot().TapePicker; !got.Open || original.Index != got.Index || original.Path != got.Path || !reflect.DeepEqual(original.Rows, got.Rows) {
		t.Fatalf("picker lost position %+v", got)
	}
	app.HandleCommand(CmdSortCycle, time.Now())
	app.HandleCommand(CmdFilterPrev, time.Now())
	app.HandleCommand(CmdSelect, time.Now())
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no tap")
	}
	app.HandleCommand(CmdBack, time.Now())
	if !app.Snapshot().GuestKeyboard.Busy {
		t.Fatal("Back cut off a key tap")
	}
	app.HandleCommand(CmdHome, time.Now())
	app.mu.Lock()
	waiting := app.sessionDisplayBusy && app.launcherDisplayFocusedLocked() && app.guestKeyboard.Busy
	app.mu.Unlock()
	if !waiting || len(kit.requests()) != 2 {
		t.Fatal("display handed off before neutral")
	}
	close(release)
	waitFor(t, app, "back in play", func(s Snapshot) bool {
		return s.GuestKeyboard.Machine == "" && !s.Session.ControlsOpen && s.Surround.Active
	})
	want := []protocol.SessionDisplay{protocol.SessionDisplayShown, protocol.SessionDisplayFocused, protocol.SessionDisplayShown}
	if got := kit.requests(); !reflect.DeepEqual(got, want) {
		t.Fatalf("requests %v", got)
	}
}

func TestMachineKeyboardReferenceAndPointer(t *testing.T) {
	_, app, _ := newSurroundKit(t, machineDisplaySession())
	app.SetCoreRecords([]corecatalog.CoreRecord{{Core: corecatalog.CoreV2{
		CoreID: "fes.c64", FamilyID: "fes.c64", Label: "Commodore 64C",
		Presentation: &corecatalog.PresentationV2{Model: "64C PAL", Drive: "Drive 8"},
	}}})
	waitFor(t, app, "surround", func(s Snapshot) bool { return s.Surround.Active })
	app.HandleCommand(CmdHome, time.Now())
	choosePlayMenuRow(t, app, playMenuMedia)
	waitFor(t, app, "picker", func(s Snapshot) bool { return s.TapePicker.Open && !s.TapePicker.Busy })
	s := app.Snapshot()
	if s.TapePicker.Device != "Commodore 64C · Drive 8" {
		t.Fatalf("device %q", s.TapePicker.Device)
	}
	p, ok := tapePickerPanel(s)
	if !ok {
		t.Fatal("missing picker")
	}
	if s.TapePicker.KeyboardHint != "X Keyboard" {
		t.Fatalf("layout-only hint %q", s.TapePicker.KeyboardHint)
	}
	shortcut := s.keyboardShortcutRect(p)
	app.PointerClickFrom(1, shortcut.X+30, shortcut.Y+18, time.Now())
	s = app.Snapshot()
	if !s.GuestKeyboard.Reference || s.TapePicker.Open || s.GuestKeyboard.Model != "64C PAL" {
		t.Fatalf("no layout %+v", s.GuestKeyboard)
	}
	key := s.GuestKeyboard.keyRect(guestKeyboardPanel(s.Screen), 1, 1)
	app.PointerClickFrom(1, key.Min.X+6, key.Min.Y+6, time.Now())
	k := app.Snapshot().GuestKeyboard
	if k.row != 1 || k.col != 1 || k.Busy || k.Status != "" {
		t.Fatalf("reference tap %+v", k)
	}
	app.PointerClickFrom(1, 12, 12, time.Now())
	if s := app.Snapshot(); s.GuestKeyboard.Machine != "" || !s.TapePicker.Open {
		t.Fatal("a click outside did not go back to the picker")
	}
	app.HandleCommand(CmdHome, time.Now())
	waitFor(t, app, "play", func(s Snapshot) bool { return s.Surround.Active })
}

func TestMachineKeyboardWithoutLiveMedia(t *testing.T) {
	prior := machineDisplaySession()
	prior.CorePackage.ActiveInterfaces = prior.CorePackage.ActiveInterfaces[1:]
	prior.CorePackage.CoreID = "fes.spectrum128"
	prior.CorePackage.MediaUnits = nil
	prior.MediaName = ""
	_, app, _ := newSurroundKit(t, prior)
	app.SetGuestKeyTap(func(context.Context, string, uint64, uint8, uint8) error { t.Error("unexpected tap"); return nil })
	waitFor(t, app, "family surround", func(s Snapshot) bool { return s.Surround.Active && s.Surround.Machine == "spectrum" })
	app.SetSurround(false)
	waitFor(t, app, "closed plane", func(s Snapshot) bool { return !s.Surround.Active })
	app.HandleCommand(CmdHome, time.Now())
	choosePlayMenuRow(t, app, playMenuKeyboard)
	waitFor(t, app, "keyboard", func(s Snapshot) bool { return s.GuestKeyboard.Machine == "spectrum" })
	s := app.Snapshot()
	if !s.Session.OverPlay || !s.Session.ControlsOpen || s.TapePicker.Open || s.Surround.Machine != "" || s.Session.LoadTape {
		t.Fatal("keyboard needs focus without offering media or overriding TV surround")
	}
	app.mu.Lock()
	app.sessionDisplayBinding.CorePackage = &hostclient.SessionCorePackage{}
	app.mu.Unlock()
	app.HandleCommand(CmdSelect, time.Now())
	if got := app.Snapshot().GuestKeyboard.Status; got != "Keyboard unavailable" {
		t.Fatalf("stale binding: %s", got)
	}
	app.mu.Lock()
	app.sessionDisplayBinding = app.session
	app.mu.Unlock()
	app.HandleCommand(CmdBack, time.Now())
	if s := app.Snapshot(); s.GuestKeyboard.Machine != "" || !s.PlayMenu.Open || s.PlayMenu.Rows[s.PlayMenu.Index].ID != playMenuKeyboard {
		t.Fatalf("Back did not return to the menu's Keyboard row: %+v", s.PlayMenu)
	}
	app.HandleCommand(CmdBack, time.Now())
	waitFor(t, app, "closed controls", func(s Snapshot) bool { return !s.Session.ControlsOpen })
}

func TestMachineArtUsesSlotsAndReadOnlyMounts(t *testing.T) {
	s := machineDisplaySession()
	s.CorePackage.CoreID = "community.machine"
	s.MountedMedia = []hostclient.MountedMedium{{Mounted: true, Format: "c64-d64"}}
	a := &App{session: s, nativeSessionDisplay: true, nativeSessionPicture: func() image.Rectangle { return image.Rect(160, 0, 1120, 720) }}
	if a.machineArtLocked() != "c64" {
		t.Fatal("active interface did not select machine")
	}
	for _, state := range []string{protocol.MediaUnitEmpty, protocol.MediaUnitLoading} {
		s.CorePackage.MediaUnits[0].State = state
		if got := mountedArt(s, "c64"); got != "" {
			t.Fatalf("state %s showed %s", state, got)
		}
	}
	s.CorePackage.MediaUnits = nil
	if got := mountedArt(s, "c64"); got != "d64" || a.sessionLiveMediaOfferedLocked() {
		t.Fatalf("read-only mount %q", got)
	}
	s.CorePackage.ActiveInterfaces = s.CorePackage.ActiveInterfaces[1:]
	if a.machineArtLocked() != "" || a.guestKeyboardMachineLocked() != "" {
		t.Fatal("unknown core got a keyboard")
	}
	a.SetCoreRecords([]corecatalog.CoreRecord{{Core: corecatalog.CoreV2{CoreID: s.CorePackage.CoreID, FamilyID: "spectrum"}}})
	if a.machineArtLocked() != "spectrum" || a.guestKeyboardMachineLocked() != "spectrum" {
		t.Fatal("a family member without media did not inherit the Spectrum overlay")
	}
	s.MountedMedia = []hostclient.MountedMedium{{Mounted: true, Format: "spectrum-tape"}, {Mounted: true, Format: "spectrum-dsk", Unit: protocol.SpectrumDiskUnit}}
	if got := mountedArt(s, "spectrum"); got != "tape+disk" {
		t.Fatalf("native media %s", got)
	}
	tape, disk := protocol.SpectrumTapeInterface(), protocol.SpectrumDiskInterface()
	s.CorePackage.ActiveInterfaces = append(s.CorePackage.ActiveInterfaces, hostclient.SessionCoreInterface{ID: tape.ID, Major: tape.Major, Minor: tape.Minor}, hostclient.SessionCoreInterface{ID: disk.ID, Major: disk.Major, Minor: disk.Minor})
	s.CorePackage.MediaUnits = []protocol.MediaUnitStatus{
		{Interface: tape, MinBytes: uint32(protocol.SpectrumTapeMinBytes), MaxBytes: uint32(protocol.SpectrumTapeMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady},
		{Unit: protocol.SpectrumDiskUnit, Interface: disk, MinBytes: uint32(protocol.SpectrumDiskMinBytes), MaxBytes: uint32(protocol.SpectrumDiskMaxBytes), ChunkBytes: 512, State: protocol.MediaUnitReady}}
	s.MediaName = "first.tap"
	if got := mountedArt(s, "spectrum"); got != "tape+disk" {
		t.Fatalf("both drives %s", got)
	}
	s.MediaName = "state.z80"
	if got := mountedArt(s, "spectrum"); got != "disk" {
		t.Fatalf("snapshot: %s", got)
	}
	// Opening the picker starts a background refresh of the storage roots.
	a.mu.Lock()
	defer a.mu.Unlock()
	a.session = s
	a.sessionDisplay = protocol.SessionDisplayFocused
	a.roomDuringPlay = true
	a.openTapePickerLocked()
	if got := a.tapePickerSnapshotLocked().Medium; got != "tape" {
		t.Fatalf("initial slot %q", got)
	}
	a.handleTapePickerLocked(CmdDown)
	if got := a.tapePickerSnapshotLocked().Medium; got != "disk" {
		t.Fatalf("second slot %q", got)
	}
}

func TestC64BothMediaVisible(t *testing.T) {
	s := machineDisplaySession()
	s.CorePackage.ABI.Minor = 1
	s.CorePackage.ActiveInterfaces = append(s.CorePackage.ActiveInterfaces, hostclient.SessionCoreInterface{ID: protocol.C64TapeInterface().ID, Major: 1})
	s.CorePackage.MediaUnits = append(s.CorePackage.MediaUnits, protocol.MediaUnitStatus{Unit: 1, Interface: protocol.C64TapeInterface(), MinBytes: 21, MaxBytes: 1 << 24, ChunkBytes: 512, State: protocol.MediaUnitReady})
	for _, model := range []string{"c64", "c64c"} {
		if got := mountedArt(s, model); got != "tape+disk" {
			t.Fatalf("%s mounted %q", model, got)
		}
	}
	s.CorePackage.MediaUnits[0].State = protocol.MediaUnitEmpty
	if got := mountedArt(s, "c64"); got != "tape" {
		t.Fatal(got)
	}
}
