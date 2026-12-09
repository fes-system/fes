package tenfoot

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func TestHeroNotReadyAndEmptyStatesFitAt720pSafeAnd1024x600(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"1280x720", 1280, 720},
		{"1280x720 safe", 1152, 648},
		{"1024x600", 1024, 600},
	}
	destinations := []struct {
		name         string
		dest         rooms.Destination
		wantFilled   bool
		wantPrimary  string
		wantHeadline string
	}{
		{
			name: "family-checking",
			dest: rooms.Destination{
				Kind: rooms.KindFamily, Label: "Sinclair ZX81", Models: "4 models: ZX81, ZX80, TS1000, TS1500",
				Availability: rooms.AvailChecking, Status: "Checking what's on this kit…",
			},
			wantHeadline: "Checking what's on this kit…",
		},
		{
			name: "family-no-games-multi",
			dest: rooms.Destination{
				Kind: rooms.KindFamily, Label: "ZX Spectrum", Models: "4 models: 48K, 128K, +3, Pentagon 128",
				Availability: rooms.AvailReady, Status: "No games yet", Action: "Open it to choose a model, or add games in Settings.",
			},
			wantFilled: true, wantPrimary: "Open", wantHeadline: "No games yet",
		},
		{
			name: "family-needs-firmware-c64",
			dest: rooms.Destination{
				Kind: rooms.KindFamily, Label: "Commodore 64", Models: "C64 (PAL)",
				Availability: rooms.AvailUnavailable, FamilyNeeds: "firmware",
				Status: "Add your Commodore 64 ROM files to play", Action: "Open it to see which ROM files to add and where they go.",
			},
			wantFilled: true, wantPrimary: "Open", wantHeadline: "Add your Commodore 64 ROM files to play",
		},
		{
			name: "family-not-installed",
			dest: rooms.Destination{
				Kind: rooms.KindFamily, Label: "Atari ST", Models: "520ST",
				Availability: rooms.AvailUnavailable, Status: "Not installed on this kit", Action: "This kit's software doesn't include it.",
			},
			wantFilled: false, wantPrimary: "Open", wantHeadline: "Not installed on this kit",
		},
		{
			name: "family-display-incomplete",
			dest: rooms.Destination{
				Kind: rooms.KindFamily, Label: "Sinclair ZX81", Models: "4 models: ZX81, ZX80, TS1000, TS1500",
				Availability: rooms.AvailUnavailable, Status: "Display setup incomplete", Action: "Check the video setup in Details.",
			},
			wantFilled: false, wantPrimary: "Open", wantHeadline: "Display setup incomplete",
		},
		{
			name: "family-kit-error",
			dest: rooms.Destination{
				Kind: rooms.KindFamily, Label: "Atari ST", Models: "520ST",
				Availability: rooms.AvailUnavailable, Status: "Can't check this kit", Action: "Wait for the kit to answer, or check Settings.",
			},
			wantFilled: false, wantPrimary: "Open", wantHeadline: "Can't check this kit",
		},
		{
			name: "family-in-use",
			dest: rooms.Destination{
				Kind: rooms.KindFamily, Label: "ZX Spectrum", Models: "4 models: 48K, 128K, +3, Pentagon 128",
				Availability: rooms.AvailUnavailable, Status: "In use", Action: "Someone else is playing on this machine.",
			},
			wantFilled: false, wantPrimary: "Open", wantHeadline: "In use",
		},
	}

	for _, size := range sizes {
		layout, ok := rooms.HeroPanel(size.w, size.h)
		if !ok {
			t.Fatalf("%s has no hero layout", size.name)
		}
		for _, tc := range destinations {
			t.Run(tc.name+"-"+size.name, func(t *testing.T) {
				snap := Snapshot{
					Grid: Grid{Width: size.w, Height: size.h},
					Room: RoomSnapshot{Open: true, Hero: true, WaitAck: tc.dest.Availability == rooms.AvailChecking, Destination: tc.dest},
				}
				c := heroDestinationCopy(snap)
				if c.Primary != tc.wantPrimary || c.Filled != tc.wantFilled {
					t.Fatalf("primary=%q filled=%t, want %q/%t", c.Primary, c.Filled, tc.wantPrimary, tc.wantFilled)
				}
				avail := heroTextBudget(c, layout.Text.H)
				plan := planHero(c, layout.Text.W, avail)
				if used := usedHeroPlan(c, plan); used > avail {
					t.Fatalf("hero text used %d px over %d px available (plan=%+v)", used, avail, plan)
				}
				dev, err := gfx.NewSoftware(size.w, size.h)
				if err != nil {
					t.Fatal(err)
				}
				labels := map[string]gpuTexture{}
				used := map[string]struct{}{}
				drawHeroDestination(dev, snap, rectI{X: layout.Text.X, Y: layout.Text.Y, W: layout.Text.W, H: layout.Text.H}, labels, used)

				// Verify the full headline appears without truncation by FitTextWeight.
				wantKeyPrefix := "room-text|" + tc.wantHeadline + "|"
				if plan.headlineBelow && len(plan.headlineLines) > 0 {
					wantKeyPrefix = "room-text|" + plan.headlineLines[0] + "|"
				}
				foundHeadline := false
				for key := range labels {
					if strings.HasPrefix(key, wantKeyPrefix) {
						foundHeadline = true
					}
					if strings.HasPrefix(key, "room-text|") && strings.Contains(key, "…") && !strings.HasSuffix(tc.wantHeadline, "…") {
						t.Fatalf("hero text truncated at %s for %s: %s", size.name, tc.name, key)
					}
				}
				if !foundHeadline {
					t.Fatalf("hero headline %q missing from rendered labels at %s: %v", tc.wantHeadline, size.name, labels)
				}
				if plan.headlineBelow {
					joined := strings.Join(plan.headlineLines, " ")
					if !strings.HasPrefix(joined, tc.wantHeadline) && joined != tc.wantHeadline {
						t.Fatalf("wrapped headline = %q, want %q", joined, tc.wantHeadline)
					}
				}
			})
		}
	}
}

func TestHomeRendersFourV1FamilyIconTexturesAtBothResolutions(t *testing.T) {
	cores := []localcores.Core{
		{PackageID: strings.Repeat("1", 64), CoreID: "fes.zx81", Name: "ZX81", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("2", 64), CoreID: "fes.spectrum", Name: "Spectrum", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("3", 64), CoreID: "fes.atari-st", Name: "Atari ST", Needs: "none", Launchable: true},
		{PackageID: strings.Repeat("4", 64), CoreID: "fes.c64", Name: "C64", Needs: "firmware"},
	}
	for _, size := range []struct{ w, h int }{{1280, 720}, {1024, 600}} {
		app := startHomeLounge(t, &fakeLocalCores{cores: cores}, size.w, size.h)
		snap := waitFor(t, app, "settled", func(s Snapshot) bool {
			return homeFamilySettled(s) && roomHit(s, "family:4").ID != ""
		})
		for _, key := range []string{
			"stdlib:icons/zx81.png",
			"stdlib:icons/spectrum.png",
			"stdlib:icons/atari-st.png",
			"stdlib:icons/c64.png",
		} {
			if snap.Room.Images[key] == nil {
				t.Fatalf("%dx%d missing decoded family icon texture %q", size.w, size.h, key)
			}
		}
		writeHomeScreenshot(t, snap, "v1-icons")
	}
}
