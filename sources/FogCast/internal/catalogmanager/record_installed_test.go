package catalogmanager

import (
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
)

func TestRecordInstalledCoresFillsMissingAndKeepsSource(t *testing.T) {
	first := corecatalog.IndexV2{Cores: []corecatalog.CoreV2{
		{CoreID: "fes.zx81", Label: "Sinclair ZX81"},
		{CoreID: "fes.c64", Label: "Commodore 64 (first)"},
	}}
	second := corecatalog.IndexV2{Cores: []corecatalog.CoreV2{
		{CoreID: "fes.c64", Label: "Commodore 64 (second)"},
		{CoreID: "fes.pong", Label: "Pong"},
	}}
	store := coreinfo.New(filepath.Join(t.TempDir(), "core-info"))
	// fes.c64 was installed from the second source, so the first must not take it over.
	if err := store.Put(coreinfo.Entry{SourceID: "second", PackageID: "old", Core: corecatalog.CoreV2{CoreID: "fes.c64", Label: "stale"}}); err != nil {
		t.Fatal(err)
	}
	mgr := &Manager{
		coreInfo: store,
		sources: []SourceState{
			{Source: corecatalog.Source{ID: "first", Enabled: true}, Index: &first},
			{Source: corecatalog.Source{ID: "off", Enabled: true}},
			{Source: corecatalog.Source{ID: "second", Enabled: true}, Index: &second},
		},
		jobs: map[string]*jobEntry{},
	}
	installed := map[string]string{"fes.zx81": "p1", "fes.c64": "p2", "fes.pong": "p3", "fes.sms": "p4"}
	if err := mgr.RecordInstalledCores(installed, ""); err != nil {
		t.Fatal(err)
	}
	for coreID, want := range map[string]struct{ source, pkg, label string }{
		"fes.zx81": {"first", "p1", "Sinclair ZX81"},
		"fes.c64":  {"second", "p2", "Commodore 64 (second)"},
		"fes.pong": {"second", "p3", "Pong"},
	} {
		got, ok, err := store.Get(coreID)
		if err != nil || !ok || got.SourceID != want.source || got.PackageID != want.pkg || got.Core.Label != want.label {
			t.Fatalf("%s = %+v, %v, %v; want %+v", coreID, got, ok, err, want)
		}
	}
	if _, ok, err := store.Get("fes.sms"); ok || err != nil {
		t.Fatalf("fes.sms recorded with no catalog entry: %v, %v", ok, err)
	}
}

func TestRecordInstalledCoresPicksTheInstalledPlatformVariant(t *testing.T) {
	variant := func(platform, packageID string) corecatalog.CoreV2 {
		return corecatalog.CoreV2{
			CoreID: "fes.c64", Label: "Commodore 64 " + platform,
			Compatibility: corecatalog.CompatibilityV2{Platform: platform},
			Artifact:      corecatalog.ArtifactV2{Kind: corecatalog.ArtifactFCore, PackageID: packageID},
		}
	}
	idx := corecatalog.IndexV2{Cores: []corecatalog.CoreV2{variant("de10_nano", "p10"), variant("de25_nano", "p25")}}
	for _, tc := range []struct {
		name, packageID, platform, want string
	}{
		{"installed package wins", "p25", "de10_nano", "Commodore 64 de25_nano"},
		{"target platform", "other", "de25_nano", "Commodore 64 de25_nano"},
		{"ambiguous without platform", "other", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := coreinfo.New(filepath.Join(t.TempDir(), "core-info"))
			mgr := &Manager{coreInfo: store, sources: []SourceState{{Source: corecatalog.Source{ID: "s", Enabled: true}, Index: &idx}}, jobs: map[string]*jobEntry{}}
			if err := mgr.RecordInstalledCores(map[string]string{"fes.c64": tc.packageID}, tc.platform); err != nil {
				t.Fatal(err)
			}
			got, ok, err := store.Get("fes.c64")
			if err != nil || ok != (tc.want != "") || got.Core.Label != tc.want {
				t.Fatalf("entry = %+v, %v, %v; want label %q", got, ok, err, tc.want)
			}
		})
	}
}
