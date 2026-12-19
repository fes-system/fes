package tenfoot

import (
	"testing"

	"github.com/fes-system/fes/sources/software/ui/theme"
)

func TestAppCatalogHelpers(t *testing.T) {
	app := NewApp(nil, 1280, 720, 100)

	var gotChannel string
	app.SetCatalogChannelSetter(func(ch string) { gotChannel = ch })
	app.mu.Lock()
	app.setUpdateChannelLocked("nightly")
	app.mu.Unlock()
	if gotChannel != "nightly" {
		t.Fatalf("gotChannel = %q, want nightly", gotChannel)
	}

	if id := app.ActiveRoomID(); id != "" {
		t.Fatalf("ActiveRoomID = %q, want empty", id)
	}
	if err := app.ApplyThemeBySpec(theme.NameRetro); err != nil {
		t.Fatalf("ApplyThemeBySpec(retro): %v", err)
	}
	if name := app.ActiveThemeName(); name != theme.NameRetro {
		t.Fatalf("ActiveThemeName = %q, want %q", name, theme.NameRetro)
	}
	if err := app.ApplyThemeBySpec(""); err == nil {
		t.Fatal("expected error for empty theme spec")
	}
}
