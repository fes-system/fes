package catalogpublish

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/DeanoC/FogCast/corecatalog"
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
		if seen[c.CoreID] {
			t.Fatalf("%s listed twice", c.CoreID)
		}
		seen[c.CoreID] = true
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
		if !seen[id] {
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
	orders := map[int]string{}
	for _, c := range spec.Cores {
		p := c.Presentation
		if p == nil || p.FamilyLabel == "" || p.Order == 0 || p.Mark == "" {
			t.Fatalf("%s: presentation %+v", c.CoreID, p)
		}
		if other, dup := orders[p.Order]; dup {
			t.Fatalf("%s and %s share order %d", c.CoreID, other, p.Order)
		}
		orders[p.Order] = c.CoreID
	}
}
