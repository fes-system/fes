package catalogpublish

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

// officialSpec loads the official catalog spec from the distribution
// checkout FES_DISTRIBUTION names (ADR 0015), whose checks run these tests
// with fes's own spec parser at its pinned fes commit. fes alone has no spec.
func officialSpec(t *testing.T) Spec {
	t.Helper()
	root := os.Getenv("FES_DISTRIBUTION")
	if root == "" {
		t.Skip("FES_DISTRIBUTION does not name a distribution checkout")
	}
	spec, err := LoadSpec(filepath.Join(root, "config", "catalog-v2", "official.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestOfficialSpecValidates(t *testing.T) {
	spec := officialSpec(t)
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
		switch corecatalog.ReleaseScope(c.ReleaseScope) {
		case corecatalog.ReleaseV1, corecatalog.ReleaseV2, corecatalog.ReleaseHeldBack:
		default:
			t.Errorf("%s release_scope %q", c.CoreID, c.ReleaseScope)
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
}

func TestOfficialSpecCoreOptions(t *testing.T) {
	spec := officialSpec(t)
	p := &publisher{baseDir: filepath.Join(os.Getenv("FES_DISTRIBUTION"), "config", "catalog-v2")}
	for _, c := range spec.Cores {
		if c.OptionsFile == "" {
			continue
		}
		schema, err := p.readOptions(c.OptionsFile)
		if err != nil {
			t.Fatalf("%s options: %v", c.CoreID, err)
		}
		if err := schema.Validate(); err != nil {
			t.Errorf("%s options: %v", c.CoreID, err)
		}
	}
}

func TestOfficialSpecCarriesPresentation(t *testing.T) {
	spec := officialSpec(t)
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

// de25OnlyCores are native cores that exist only on the DE25, so their DE25
// row has no DE10 row to match.
var de25OnlyCores = map[string]bool{
	"fes.pcp5": true,
	// The Amigas (fes-system/fes-amiga).
	"fes.amiga": true, "fes.amiga-ntsc": true,
	"fes.amiga-500plus": true, "fes.amiga-500plus-ntsc": true,
	"fes.amiga-600": true, "fes.amiga-600-ntsc": true,
	"fes.amiga-1200": true, "fes.amiga-1200-ntsc": true,
	"fes.amiga-1200-030": true, "fes.amiga-1200-030-ntsc": true,
	"fes.amiga-1200-030-fpu": true, "fes.amiga-1200-030-fpu-ntsc": true,
	"fes.amiga-4000": true, "fes.amiga-4000-ntsc": true,
	"fes.amiga-4000-fast": true, "fes.amiga-4000-fast-ntsc": true,
	"fes.amiga-cd32": true, "fes.amiga-cd32-ntsc": true,
	"fes.amiga-next": true,
	// Sega Model 3 Step 1.0 (fes-system/fes-model3).
	"fes.model3": true,
	"fes.nds":    true,
}

// The paired rows share names, family, scope, licence and presentation across kits.
func TestOfficialSpecDE25RowsMatchDE10(t *testing.T) {
	spec := officialSpec(t)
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
		if de25OnlyCores[c.CoreID] {
			if ok {
				t.Errorf("%s is listed as DE25-only but has a DE10 row", c.CoreID)
			}
			continue
		}
		if !ok {
			t.Errorf("%s has a DE25 row but no DE10 row", c.CoreID)
			continue
		}
		base.Archive, base.Compatibility = c.Archive, c.Compatibility
		if c.MediaProfile.FirmwareFile == "" {
			// A board's package may build its ROM in and take none, as the
			// DE25 ZX81 does.
			base.MediaProfile.FirmwareFile = ""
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
