//go:build sdl3

package tenfoot

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

// The -smoke run drives Home with keyboard, mouse and a virtual gamepad,
// then launches a title through Confirm.
func TestSDLSmokeOnHome(t *testing.T) {
	a, b := availableGame("sms-one", "SMS test one", "sms"), availableGame("sg-two", "SG-1000 test two", "sg1000")
	a.GameKey, b.GameKey = "sms test one", "sg-1000 test two"
	h := coreScreenHost(t, []hostclient.Game{a, b})
	err := Run(t.Context(), Options{
		GFX:          "sdl",
		Smoke:        true,
		SmokeTimeout: 20 * time.Second,
		APIBase:      h.server.URL,
		Width:        1280,
		Height:       720,
		NoAttract:    true,
		PrefsPath:    filepath.Join(t.TempDir(), "prefs.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.launches) != 1 {
		t.Fatalf("smoke launches = %v, want one POST /api/v1/session/launch", h.launches)
	}
}
