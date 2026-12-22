package tenfoot

import (
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"

	"github.com/fes-system/fes/sources/software/internal/zx81keys"
)

func TestCommandFromKeyBrowseNav(t *testing.T) {
	t.Parallel()
	cases := map[string]Command{
		"up":        CmdUp,
		"down":      CmdDown,
		"left":      CmdLeft,
		"right":     CmdRight,
		"return":    CmdSelect,
		"escape":    CmdBack,
		"tab":       CmdTab,
		"shift-tab": CmdTabPrev,
		"/":         CmdSearch,
		"f":         CmdSearch,
		"i":         CmdDetails,
		"o":         CmdSettings,
		"g":         CmdFilters,
		"l":         CmdLayoutCycle,
	}
	for name, want := range cases {
		if got := CommandFromKey(name); got != want {
			t.Fatalf("%s = %s want %s", name, got, want)
		}
	}
	if CommandFromKey("tab").String() != "tab" || CommandFromKey("shift-tab").String() != "tab-prev" {
		t.Fatal("tab command names")
	}
}

func TestKeyboardMappingIsNotZX81Matrix(t *testing.T) {
	t.Parallel()
	if CommandFromKey("return") == Command(zx81keys.KeyEnter) {
		t.Fatal("browse Enter must not be the ZX81 enter code")
	}
	if zx81keys.KeyEnter == 0 || zx81keys.Letter('A') == 0 {
		t.Fatal("zx81 matrix codes")
	}
}

func TestUSBKeyboardRepeatDoesNotSurviveZX81Forward(t *testing.T) {
	t.Parallel()
	app := catalogApp()
	now := time.Unix(0, 0)
	if app.Press(CmdRight, now) != CmdRight {
		t.Fatal("press right")
	}
	if app.repeat.Held() != CmdRight {
		t.Fatalf("held = %s", app.repeat.Held())
	}
	app.session = hostclient.SessionResult{
		State:        "active",
		CoreKeyboard: true,
		Input:        &hostclient.SessionInput{State: "attached", Ready: true},
	}
	if !app.ForwardsCoreKeyboard() {
		t.Fatal("expected fes.keyboard forward")
	}
	if got := app.Tick(now.Add(repeatDelay + repeatEvery)); got != CmdNone {
		t.Fatalf("zx81 forward leaked sofa repeat %s", got)
	}
	if app.repeat.Held() != CmdNone {
		t.Fatalf("held after forward = %s", app.repeat.Held())
	}
	app.session = hostclient.SessionResult{State: "idle"}
	if got := app.Tick(now.Add(2 * (repeatDelay + repeatEvery))); isHoldable(got) {
		t.Fatalf("ghost walk after zx81 stop: %s", got)
	}
}

func TestUSBKeyboardTabCyclesSettingsRows(t *testing.T) {
	t.Parallel()
	app := catalogApp()
	app.settingsOpen = true
	app.settingsIndex = 0
	now := time.Now()
	app.Press(CommandFromKey("tab"), now)
	if got := app.Snapshot().Settings.Index; got != 1 {
		t.Fatalf("tab settings index = %d want 1", got)
	}
	app.Press(CommandFromKey("shift-tab"), now)
	if got := app.Snapshot().Settings.Index; got != 0 {
		t.Fatalf("shift-tab settings index = %d want 0", got)
	}
	app.Press(CommandFromKey("escape"), now)
	if app.Snapshot().Settings.Open {
		t.Fatal("esc should close settings")
	}
}
