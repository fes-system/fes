package tenfoot

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func TestHomeRendersFourV1FamilyIconTexturesAtBothResolutions(t *testing.T) {
	cores := []localcores.Core{
		{PackageID: strings.Repeat("1", 64), CoreID: "fes.zx81", Name: "ZX81", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("2", 64), CoreID: "fes.spectrum", Name: "Spectrum", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("3", 64), CoreID: "fes.atari-st", Name: "Atari ST", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("4", 64), CoreID: "fes.c64", Name: "C64", Needs: "firmware"},
	}
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		app := startHomeLounge(t, &fakeLocalCores{cores: cores}, size.w, size.h)
		openKitHomeSystems(t, app)
		keys := []string{
			"stdlib:icons/zx81.png",
			"stdlib:icons/spectrum.png",
			"stdlib:icons/atari-st.png",
			"stdlib:icons/c64.png",
		}
		// Sinclair is the last maker on the wall: walking to it scrolls past
		// Atari and Commodore, so every icon has been drawn once.
		snap := focusSystemsTile(t, app, "ZX Spectrum", func(s Snapshot) bool {
			for _, key := range keys {
				if s.Room.Images[key] == nil {
					return false
				}
			}
			return true
		})
		writeHomeScreenshot(t, snap, "v1-icons")
	}
}
