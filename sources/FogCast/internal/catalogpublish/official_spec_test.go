package catalogpublish

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

// The official spec carries release scope as catalog data, which Tenfoot
// reads from each installed core's saved entry. The release plan: the v1
// families and the v2 PC lane; every other core is held back.
var officialReleasePlan = map[string]corecatalog.ReleaseScope{
	"fes.zx81": corecatalog.ReleaseV1, "fes.zx80": corecatalog.ReleaseV1,
	"fes.ts1000": corecatalog.ReleaseV1, "fes.ts1500": corecatalog.ReleaseV1,
	"fes.spectrum": corecatalog.ReleaseV1, "fes.spectrum128": corecatalog.ReleaseV1,
	"fes.spectrum-plus3": corecatalog.ReleaseV1, "fes.pentagon": corecatalog.ReleaseV1,
	"fes.c64": corecatalog.ReleaseV1, "fes.atari-st": corecatalog.ReleaseV1,
	"fes.pc386": corecatalog.ReleaseV2, "fes.pcxt-dos": corecatalog.ReleaseV2,
}

func TestOfficialSpecMatchesReleaseScopeAndValidates(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "config", "catalog-v2", "official.toml")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("official spec not in this checkout: %v", err)
	}
	spec, err := LoadSpec(path)
	if err != nil {
		t.Fatal(err)
	}
	if spec.PublisherID != corecatalog.OfficialSourceID {
		t.Fatalf("publisher_id = %q", spec.PublisherID)
	}
	seen := map[string]bool{}
	for _, c := range spec.Cores {
		key := c.CoreID + "@" + specPlatform(c)
		if seen[key] {
			t.Fatalf("%s listed twice", key)
		}
		seen[key] = true
		want, ok := officialReleasePlan[c.CoreID]
		if !ok {
			want = corecatalog.ReleaseHeldBack
		}
		if corecatalog.ReleaseScope(c.ReleaseScope) != want {
			t.Errorf("%s release_scope = %q, release plan says %q", c.CoreID, c.ReleaseScope, want)
		}
		switch corecatalog.CoreStanding(c.Standing) {
		case corecatalog.StandingTier1, corecatalog.StandingSupported, corecatalog.StandingExperimental, corecatalog.StandingDiagnostic:
		default:
			t.Errorf("%s standing %q", c.CoreID, c.Standing)
		}
		if c.Archive == "" || c.License == "" || c.CoreClass == "" || c.System == "" || c.Label == "" {
			t.Errorf("%s is missing archive, license, core_class, system or label", c.CoreID)
		}
	}
	for id := range officialReleasePlan {
		if !seen[id+"@de10_nano"] {
			t.Errorf("release core %s missing from the official spec", id)
		}
	}
}

func TestOfficialSpecCarriesPresentation(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "config", "catalog-v2", "official.toml")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("official spec not in this checkout: %v", err)
	}
	spec, err := LoadSpec(path)
	if err != nil {
		t.Fatal(err)
	}
	// A kit lists only its own platform's rows, so Home order is unique
	// per platform.
	orders := map[string]string{}
	for _, c := range spec.Cores {
		p := c.Presentation
		if p == nil || p.FamilyLabel == "" || p.Order == 0 || p.Mark == "" {
			t.Fatalf("%s: presentation %+v", c.CoreID, p)
		}
		key := fmt.Sprintf("%s/%d", specPlatform(c), p.Order)
		if other, dup := orders[key]; dup {
			t.Fatalf("%s and %s share order %s", c.CoreID, other, key)
		}
		orders[key] = c.CoreID
	}
}

// The paired rows share names, family, scope and presentation across kits.
// The DE25 pc386 row also reflects its distinct firmware licence.
func TestOfficialSpecDE25RowsMatchDE10(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "config", "catalog-v2", "official.toml")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("official spec not in this checkout: %v", err)
	}
	spec, err := LoadSpec(path)
	if err != nil {
		t.Fatal(err)
	}
	de10 := map[string]CoreSpec{}
	for _, c := range spec.Cores {
		if specPlatform(c) == "de10_nano" {
			de10[c.CoreID] = c
		}
	}
	de25 := 0
	for _, c := range spec.Cores {
		platform := specPlatform(c)
		if want := "fcore/" + platform + "/" + c.CoreID + ".fcore"; c.Archive != want {
			t.Errorf("%s@%s archive = %q, want %q", c.CoreID, platform, c.Archive, want)
		}
		if platform != "de25_nano" {
			continue
		}
		de25++
		base, ok := de10[c.CoreID]
		if !ok {
			t.Errorf("%s has a DE25 row but no DE10 row", c.CoreID)
			continue
		}
		base.Archive, base.Compatibility = c.Archive, c.Compatibility
		if c.CoreID == "fes.pc386" {
			if base.License != "GPL-3.0-or-later" || c.License != "GPL-3.0-only" {
				t.Errorf("pc386 licences: DE10 %q, DE25 %q", base.License, c.License)
			}
			base.License = c.License
		}
		if !reflect.DeepEqual(base, c) {
			t.Errorf("%s DE25 row differs from its DE10 row beyond the expected platform-specific fields", c.CoreID)
		}
	}
	if de25 == 0 {
		t.Fatal("no DE25 rows")
	}
}

// specPlatform is the platform a spec row publishes for: its compatibility
// platform, else DE10 (the publish checks it against each archive).
func specPlatform(c CoreSpec) string {
	if c.Compatibility.Platform != "" {
		return c.Compatibility.Platform
	}
	return "de10_nano"
}
