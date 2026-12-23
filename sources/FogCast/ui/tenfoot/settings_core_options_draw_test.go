package tenfoot

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func TestCoreOptionsSheetScrollAndFocus(t *testing.T) {
	app := pairedKitSettingsApp(t)
	target := coreOptionTargets()[1]
	schema := &target.Schema
	for i := 1; i < 16; i++ {
		option := schema.Options[0]
		option.Key = fmt.Sprintf("port-%d", i)
		option.Label = fmt.Sprintf("Input %d", i)
		schema.Options = append(schema.Options, option)
	}
	app.SetCoreOptions(func() []coreoptions.Target { return []coreoptions.Target{target} })
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, coreOptionPrefix+"port-15", now)
	for _, size := range [][2]int{{1280, 720}, {1024, 600}} {
		w, h := size[0], size[1]
		snap := app.Snapshot()
		snap.Screen.Safe = insetsFromPct(w, h, DefaultSafeAreaPct)
		snap.Screen.Layout(w, h)
		lay, ok := settingsControlPanelLayout(snap)
		if !ok || lay.ScopeBar.H != 0 || lay.RowsPanel.Start <= 3 {
			t.Fatalf("core options should scroll without the display scope bar: %+v", lay)
		}
		p := lay.RowsPanel
		hit := HitTest(snap, p.X+p.W/2, p.rowY(p.Visible-1)+p.RowH/2)
		if hit.Kind != PointerSettings || hit.Index != snap.Settings.Index {
			t.Fatalf("focused option no longer selectable at %dx%d: %+v", w, h, hit)
		}
		dev, err := gfx.NewSoftware(snap.Screen.Width, snap.Screen.Height)
		if err != nil {
			t.Fatal(err)
		}
		defer dev.Close()
		labels := map[string]gpuTexture{}
		presentFrame(dev, snap, map[string]gpuTexture{}, labels, false)
		visible := make(map[string]bool)
		for key := range labels {
			if suffix, ok := strings.CutPrefix(key, "room-text|"); ok {
				text, _, _ := strings.Cut(suffix, "|")
				visible[text] = true
			}
		}
		for _, want := range []string{"Next launch", "AUDIO", "Inherited from Default", "EDITING", target.CoreName + " · " + target.Title} {
			if !visible[want] {
				t.Errorf("missing %q while editing at %dx%d", want, w, h)
			}
		}
	}
}
