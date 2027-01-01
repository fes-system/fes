package tenfoot

import (
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/inputmap"
	"testing"
)

func TestSurroundPadProfile(t *testing.T) {
	_, a, _ := newSurroundKit(t, programmingSession("amiga"))
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pads = map[int]PadInfo{3: {Player: 1, GUID: "test", Family: gfx.PromptXbox}}
	a.padProfiles = map[string]inputmap.Profile{"test": {Bindings: map[string]string{"x": "a", "a": "x", "select": "l", "l": "select"}}}
	a.session.CoreMouse = true
	got := a.surroundPadLocked("amiga")
	for _, label := range []*string{&got.Fire1, &got.Fire2, &got.Menu, &got.MouseLeft, &got.MouseRight} {
		*label = gfx.PromptWords(*label)
	}
	if got.Player != 1 || got.Fire1 != "X" || got.Fire2 != "B" || got.Menu != "LB" || got.MouseLeft != "VIEW" || got.MouseRight != "RB" {
		t.Fatalf("profile %+v", got)
	}
	if a.surroundPadLocked("spectrum").Player != 0 {
		t.Fatal("Amiga legend on Spectrum")
	}
}

func TestDiskOnlyPadMenu(t *testing.T) {
	s := programmingSession("amiga")
	display := s.CorePackage.ActiveInterfaces
	s.CorePackage = pc386SessionPackage(s.CorePackage.PackageID)
	s.CorePackage.CoreID = "fes.amiga"
	s.CorePackage.ActiveInterfaces = append(s.CorePackage.ActiveInterfaces, display...)
	a := &App{session: s, nativeSessionDisplay: true}
	if !a.PadMenuAvailable() || a.GuestKeyboardAvailable() || !a.surroundPadLocked("amiga").Disks {
		t.Fatal("no disk shortcut without a guest keyboard")
	}
}
