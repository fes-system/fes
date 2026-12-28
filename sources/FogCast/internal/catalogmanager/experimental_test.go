package catalogmanager

import (
	"context"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func experimentalTestIndex(channel, packageID string) *corecatalog.IndexV2 {
	return &corecatalog.IndexV2{SchemaVersion: 2, Channel: channel, Cores: []corecatalog.CoreV2{{
		CoreID: "fes.pong", System: "pong", Label: "Pong", Standing: corecatalog.StandingSupported,
		ReleaseScope: corecatalog.ReleaseV2,
		Compatibility: corecatalog.CompatibilityV2{
			Platform: "de25_nano", ProgrammingProfile: "p", ABI: corecatalog.ABIContract{ID: "fes.application", Major: 1},
		},
		Artifact: corecatalog.ArtifactV2{Kind: corecatalog.ArtifactFCore, PackageID: packageID},
	}}}
}

// A core follows the feed it was installed from. The other feed's build of it
// stays on offer as a separate choice and never as an update.
func TestCoreFollowsTheSourceItWasInstalledFrom(t *testing.T) {
	const official, experimental = corecatalog.OfficialSourceID, corecatalog.ExperimentalSourceID
	oldPkg, nightlyPkg, pushedPkg := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	for _, tc := range []struct {
		name         string
		from         string // the recorded source; "" when nothing is recorded
		over         string // the recorded package when it is not the installed one
		installed    string
		experimental func(*SourceState)
		wantSource   string // the row that shows as installed
		wantUpdate   bool
	}{
		{name: "nightly core ignores a newer push", from: official, installed: nightlyPkg, wantSource: official},
		{name: "nightly core updates from nightly", from: official, installed: oldPkg, wantSource: official, wantUpdate: true},
		{name: "experimental core ignores nightly", from: experimental, installed: pushedPkg, wantSource: experimental},
		{name: "experimental core updates from a push", from: experimental, installed: oldPkg, wantSource: experimental, wantUpdate: true},
		{name: "switched off, back to nightly", from: experimental, installed: pushedPkg, wantSource: official, wantUpdate: true,
			experimental: func(s *SourceState) { s.Source.Enabled, s.Index = false, nil }},
		{name: "feed unreadable, nothing offered over it", from: experimental, installed: pushedPkg, wantSource: official,
			experimental: func(s *SourceState) { s.Index, s.Error = nil, "offline" }},
		{name: "no longer in the feed", from: experimental, installed: pushedPkg, wantSource: official, wantUpdate: true,
			experimental: func(s *SourceState) { s.Index.Cores = nil }},
		{name: "nightly still lists what experimental moved past", from: experimental, installed: nightlyPkg, wantSource: experimental, wantUpdate: true},
		{name: "unrecorded core is matched by its package", installed: pushedPkg, wantSource: experimental},
		{name: "nightly package put over an experimental one", from: experimental, over: pushedPkg, installed: nightlyPkg, wantSource: official},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := coreinfo.New(t.TempDir())
			if tc.from != "" {
				recorded := tc.installed
				if tc.over != "" {
					recorded = tc.over
				}
				entry := experimentalTestIndex("stable", recorded).Cores[0]
				if err := info.Put(coreinfo.Entry{SourceID: tc.from, PackageID: recorded, Core: entry}); err != nil {
					t.Fatal(err)
				}
			}
			exp := corecatalog.ExperimentalSource()
			exp.Enabled = true
			mgr, err := New(Config{WorkDir: t.TempDir(), CoreInfo: info,
				Sources: []corecatalog.Source{corecatalog.DefaultOfficialSource("nightly"), exp}})
			if err != nil {
				t.Fatal(err)
			}
			defer mgr.Close()
			mgr.sources[0].Index = experimentalTestIndex("nightly", nightlyPkg)
			mgr.sources[1].Index = experimentalTestIndex("experimental", pushedPkg)
			if tc.experimental != nil {
				tc.experimental(&mgr.sources[1])
			}
			// As a refresh does before it lists the cores.
			if err := mgr.RecordInstalledCores(context.Background(), map[string]string{"fes.pong": tc.installed}, "de25_nano"); err != nil {
				t.Fatal(err)
			}
			adapter := &RoomsAdapter{Manager: mgr,
				Capabilities: func(context.Context) (corecatalog.RuntimeCapabilities, error) {
					return corecatalog.RuntimeCapabilities{Platform: "de25_nano", ProgrammingProfiles: []string{"p"},
						ABIs: []corecatalog.RuntimeABI{{ID: "fes.application", Major: 1}}}, nil
				},
				InstalledCores: func(context.Context) (map[string]string, error) {
					return map[string]string{"fes.pong": tc.installed}, nil
				},
			}
			snap, err := adapter.Snapshot(context.Background(), false)
			if err != nil || len(snap.Cores) == 0 {
				t.Fatalf("Snapshot = %+v, %v", snap, err)
			}
			var got []rooms.CatalogCoreItem
			for _, c := range snap.Cores {
				if c.Installed {
					got = append(got, c)
				} else if c.UpdateAvailable {
					t.Fatalf("%s offers an update for a core that follows another source", c.SourceID)
				}
			}
			if len(got) != 1 || got[0].SourceID != tc.wantSource || got[0].UpdateAvailable != tc.wantUpdate || got[0].InstalledPackageID != tc.installed {
				t.Fatalf("installed rows = %+v, want one from %s, update %v", got, tc.wantSource, tc.wantUpdate)
			}
		})
	}
}

func TestExperimentalSourceIsBuiltInAndKeepsItsChannel(t *testing.T) {
	src := corecatalog.ExperimentalSource()
	if src.Enabled || src.Official || !src.Delegates(src.Channel) ||
		src.ResolvedBaseURL() != "https://catalog.fes-system.org/v2/experimental-cores" {
		t.Fatalf("experimental source = %+v", src)
	}
	mgr, err := New(Config{WorkDir: t.TempDir(), Sources: []corecatalog.Source{corecatalog.DefaultOfficialSource("stable"), src}})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	mgr.SetChannel("nightly")
	if got := mgr.Sources(); got[0].Source.Channel != "nightly" || got[1].Source.Channel != "experimental" {
		t.Fatalf("channels after SetChannel = %q, %q", got[0].Source.Channel, got[1].Source.Channel)
	}
	if err := mgr.RemoveSource(src.ID); err == nil {
		t.Fatal("RemoveSource removed the built-in experimental source")
	}
	if err := mgr.AddSource(src); err == nil {
		t.Fatal("AddSource replaced the built-in experimental source")
	}
}
