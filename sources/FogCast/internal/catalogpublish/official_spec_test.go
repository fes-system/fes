package catalogpublish

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/DeanoC/FogCast/corecatalog"
	"github.com/DeanoC/FogCast/internal/release"
)

// The official spec carries release scope as catalog data. Until Tenfoot
// reads it from there, it must agree with the internal/release table.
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
		want := string(release.Of(c.CoreID))
		if c.ReleaseScope != want {
			t.Errorf("%s release_scope = %q, internal/release says %q", c.CoreID, c.ReleaseScope, want)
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
	for _, id := range []string{"fes.zx81", "fes.spectrum", "fes.c64", "fes.atari-st", "fes.pc386", "fes.pcxt-dos"} {
		if !seen[id] {
			t.Errorf("release core %s missing from the official spec", id)
		}
	}
}
