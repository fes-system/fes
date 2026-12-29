package catalogmanager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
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
	if err := mgr.RecordInstalledCores(context.Background(), installed, ""); err != nil {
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
			if err := mgr.RecordInstalledCores(context.Background(), map[string]string{"fes.c64": tc.packageID}, tc.platform); err != nil {
				t.Fatal(err)
			}
			got, ok, err := store.Get("fes.c64")
			if err != nil || ok != (tc.want != "") || got.Core.Label != tc.want {
				t.Fatalf("entry = %+v, %v, %v; want label %q", got, ok, err, tc.want)
			}
		})
	}
}

// Recording an installed core also fetches the icon its catalog entry names
// into the core info store, and a failed fetch leaves the entry recorded.
func TestRecordInstalledCoresFetchesIcons(t *testing.T) {
	base := t.TempDir()
	png := []byte("\x89PNG catalog icon")
	if err := os.MkdirAll(filepath.Join(base, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "blobs", "zx81.png"), png, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(png)
	idx := corecatalog.IndexV2{Cores: []corecatalog.CoreV2{
		{CoreID: "fes.zx81", Label: "Sinclair ZX81", Icon: &corecatalog.BlobRef{URL: "blobs/zx81.png", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(png))}},
		{CoreID: "fes.c64", Label: "Commodore 64", Icon: &corecatalog.BlobRef{URL: "blobs/missing.png", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(png))}},
	}}
	store := coreinfo.New(filepath.Join(t.TempDir(), "core-info"))
	mgr := &Manager{
		remote:   &corecatalog.RemoteClient{},
		coreInfo: store,
		sources:  []SourceState{{Source: corecatalog.Source{ID: "official", BaseURL: base, Enabled: true}, Index: &idx}},
		jobs:     map[string]*jobEntry{},
	}
	if err := mgr.RecordInstalledCores(context.Background(), map[string]string{"fes.zx81": "p1", "fes.c64": "p2"}, ""); err != nil {
		t.Fatal(err)
	}
	if got, ok := store.Icon("fes.zx81"); !ok || string(got) != string(png) {
		t.Fatalf("zx81 icon = %q, %v", got, ok)
	}
	if _, ok := store.Icon("fes.c64"); ok {
		t.Fatal("c64 icon present though its blob is missing")
	}
	if _, ok, err := store.Get("fes.c64"); !ok || err != nil {
		t.Fatalf("c64 entry not recorded: %v %v", ok, err)
	}
}

func TestAPickedCoreStaysChosenAndABulkUpdateChoosesNothing(t *testing.T) {
	amiga := corecatalog.CoreV2{CoreID: "fes.amiga-1200", Label: "Amiga 1200", ReleaseScope: corecatalog.ReleaseHeldBack}
	pong := corecatalog.CoreV2{CoreID: "fes.pong", Label: "Pong", ReleaseScope: corecatalog.ReleaseHeldBack}
	index := corecatalog.IndexV2{Cores: []corecatalog.CoreV2{amiga, pong}}
	store := coreinfo.New(t.TempDir())
	mgr := &Manager{
		coreInfo: store,
		sources:  []SourceState{{Source: corecatalog.Source{ID: "first", Enabled: true}, Index: &index}},
		jobs:     map[string]*jobEntry{},
	}
	record := func(entry corecatalog.CoreV2, packageID string, chosen bool) {
		t.Helper()
		if err := mgr.recordCoreInfo("first", packageID, entry, chosen); err != nil {
			t.Fatal(err)
		}
	}
	record(amiga, "a1", true)
	record(pong, "p1", false)
	record(amiga, "a2", false)
	// The start-up refresh rewrites both entries for new packages.
	if err := mgr.RecordInstalledCores(context.Background(), map[string]string{"fes.amiga-1200": "a3", "fes.pong": "p3"}, ""); err != nil {
		t.Fatal(err)
	}
	if e, _, _ := store.Get("fes.amiga-1200"); e.PackageID != "a3" || !e.Chosen {
		t.Fatalf("picked core = %+v", e)
	}
	if e, _, _ := store.Get("fes.pong"); e.PackageID != "p3" || e.Chosen {
		t.Fatalf("core nobody picked = %+v", e)
	}
}

func TestARefreshKeepsAnInstallOrRemovalThatOverlapsIt(t *testing.T) {
	const id = "fes.c64"
	core := corecatalog.CoreV2{CoreID: id}
	m := &Manager{coreInfo: coreinfo.New(filepath.Join(t.TempDir(), "core-info"))}

	// The refresh saw no entry; the first install finishes before it writes.
	if err := m.recordCoreInfo("s", "pkg", core, true); err != nil {
		t.Fatal(err)
	}
	current, err := m.refreshCoreInfo(coreinfo.Entry{}, false, coreinfo.Entry{SourceID: "s", PackageID: "pkg", Core: core})
	if err != nil || current || !m.coreInfo.Listed(id) {
		t.Fatalf("a refresh hid a new install: current %v, listed %v, %v", current, m.coreInfo.Listed(id), err)
	}

	// The refresh saw the installed entry; a removal finishes before it writes.
	seen, _, _ := m.coreInfo.Get(id)
	if err := m.coreInfo.Unchoose(id); err != nil {
		t.Fatal(err)
	}
	next := seen
	next.Core.Label = "new"
	if current, err := m.refreshCoreInfo(seen, true, next); err != nil || current || m.coreInfo.Listed(id) {
		t.Fatalf("a refresh brought back a removed core: current %v, %v", current, err)
	}

	// With nothing in between, the refresh is saved.
	seen, _, _ = m.coreInfo.Get(id)
	if current, err := m.refreshCoreInfo(seen, true, next); err != nil || !current {
		t.Fatalf("an undisturbed refresh was not saved: %v, %v", current, err)
	}
	if e, _, _ := m.coreInfo.Get(id); e.Core.Label != "new" {
		t.Fatalf("entry = %+v", e)
	}
}
