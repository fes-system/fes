package catalogmanager

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/catalogmanager/kitinstaller"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
	"github.com/fes-system/fes/sources/software/systems"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	uitheme "github.com/fes-system/fes/sources/software/ui/theme"
)

func TestRoomsAdapterSnapshotAndInstall(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fcoreBytes, fcoreIns, fcoreSHA := buildFCoreFixture(t, "fes.pong", []byte("pong-rbf"))
	themeBytes := []byte("name = \"Paper Light\"\nbackground = \"#f4f0e8\"\nhighlight = \"#235a46\"\n")
	themeSum := sha256.Sum256(themeBytes)

	idx := corecatalog.IndexV2{
		SchemaVersion: 2,
		PublisherID:   "org.fes.official",
		Channel:       "stable",
		PublishedAt:   "2026-11-29T22:00:00Z",
		Cores: []corecatalog.CoreV2{{
			CoreID:    "fes.pong",
			System:    "pong",
			FamilyID:  "pong",
			Label:     "Pong",
			CoreClass: corecatalog.ClassConsole,
			Origin:    corecatalog.OriginFESNative,
			Standing:  corecatalog.StandingTier1,
			Version:   "1.0.0",
			License:   "MIT",
			Homepage:  "https://github.com/fes-system/fes",
			Source:    &corecatalog.SourceV2{Repo: "https://github.com/fes-system/fes", Commit: strings.Repeat("c", 40)},
			Credits:   []string{"FES"},
			Compatibility: corecatalog.CompatibilityV2{
				Platform:           "de10_nano",
				ProgrammingProfile: "fes-gp-v1",
				ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
				RequiredInterfaces: []corecatalog.InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
			},
			Artifact: corecatalog.ArtifactV2{
				Kind:      corecatalog.ArtifactFCore,
				URL:       "blobs/pong.fcore",
				SHA256:    fcoreSHA,
				Size:      int64(len(fcoreBytes)),
				PackageID: fcoreIns.PackageID,
			},
		}},
		Themes: []corecatalog.ThemeV2{{
			ID:          "paper-light",
			Title:       "Paper Light",
			Author:      "FogCast",
			Version:     "1.0.0",
			MinUIAPI:    1,
			Description: "Warm paper",
			URL:         "blobs/paper.toml",
			SHA256:      hex.EncodeToString(themeSum[:]),
			Size:        int64(len(themeBytes)),
		}, {
			ID: "future-theme", Title: "Future Theme", Author: "FogCast", Version: "1.0.0", MinUIAPI: SupportedUIAPI + 1,
			Description: "Future callbacks", URL: "blobs/paper.toml", SHA256: hex.EncodeToString(themeSum[:]), Size: int64(len(themeBytes)),
		}},
		Rooms: []corecatalog.RoomV2{{
			ID: "future-room", Title: "Future Room", Author: "FogCast", Version: "1.0.0", MinUIAPI: SupportedUIAPI + 1,
			Description: "Future callbacks", URL: "blobs/future.zip", SHA256: hex.EncodeToString(themeSum[:]), Size: int64(len(themeBytes)),
		}},
	}
	rawIdx, _ := json.Marshal(idx)
	sig, err := corecatalog.SignIndexV2(rawIdx, priv)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write(rawIdx)
		case "/index.json.sig":
			_, _ = w.Write([]byte(sig))
		case "/blobs/pong.fcore":
			_, _ = w.Write(fcoreBytes)
		case "/blobs/paper.toml":
			_, _ = w.Write(themeBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tmpBase := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(tmpBase, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				return os.Chmod(path, 0o700)
			}
			return nil
		})
	})

	kitStore, err := kitpackages.New(filepath.Join(tmpBase, "core-library"))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := New(Config{
		Remote:    &corecatalog.RemoteClient{HTTPClient: srv.Client()},
		Cores:     kitinstaller.KitStoreInstaller{Store: kitStore},
		RoomsDir:  filepath.Join(tmpBase, "rooms"),
		ThemesDir: filepath.Join(tmpBase, "themes"),
		Sources: []corecatalog.Source{{
			ID:        "official",
			Label:     "FES",
			BaseURL:   srv.URL,
			Channel:   "stable",
			PublicKey: pub,
			Official:  true,
			Enabled:   true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, err := uitheme.InstallTheme(mgr.themesDir, "paper-light", []byte("name = \"Older Paper\"\n"), ".toml"); err != nil {
		t.Fatal(err)
	}

	applied := ""
	adapter := &RoomsAdapter{
		Manager: mgr,
		Capabilities: func(context.Context) (corecatalog.RuntimeCapabilities, error) {
			return corecatalog.RuntimeCapabilities{
				Platform:            "de10_nano",
				ProgrammingProfiles: []string{"fes-gp-v1"},
				ABIs:                []corecatalog.RuntimeABI{{ID: "fes.application", Major: 1, Minor: 0, Interfaces: []corecatalog.InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}}}},
			}, nil
		},
		InstalledCores: func(ctx context.Context) (map[string]string, error) {
			sels, err := kitStore.Selections(ctx)
			if err != nil {
				return nil, err
			}
			out := map[string]string{}
			for _, s := range sels {
				out[s.CoreID] = s.PackageID
			}
			return out, nil
		},
		RemoveCoreByID: func(ctx context.Context, coreID string) error {
			_, err := kitStore.Deselect(ctx, coreID, fcoreIns.PackageID)
			return err
		},
		ActiveThemeName:  func() string { return applied },
		ApplyThemeByName: func(id string) error { applied = id; return nil },
	}

	snap, err := adapter.Snapshot(context.Background(), false)
	if err != nil || !snap.CanRemoveCore || len(snap.Cores) != 1 || snap.Cores[0].Installed || len(snap.Themes) != 1 || !snap.Themes[0].UpdateAvailable || len(snap.Rooms) != 0 {
		t.Fatalf("Snapshot = %+v, %v", snap, err)
	}
	if got := snap.Cores[0]; got.Homepage != "https://github.com/fes-system/fes" || got.SourceRepo != "https://github.com/fes-system/fes" ||
		got.SourceCommit != strings.Repeat("c", 40) || got.UpstreamRepo != "" || len(got.Credits) != 1 || got.Credits[0] != "FES" {
		t.Fatalf("source fields = %+v", got)
	}
	if _, err := adapter.InstallRoom(context.Background(), "official", "future-room"); err == nil {
		t.Fatal("InstallRoom accepted a pack requiring a newer UI API")
	}
	if _, err := adapter.InstallTheme(context.Background(), "official", "future-theme"); err == nil {
		t.Fatal("InstallTheme accepted a pack requiring a newer UI API")
	}
	withoutCaps := *adapter
	withoutCaps.Capabilities = func(context.Context) (corecatalog.RuntimeCapabilities, error) {
		return corecatalog.RuntimeCapabilities{}, errors.New("target offline")
	}
	localSnap, err := withoutCaps.Snapshot(context.Background(), false)
	if err != nil || len(localSnap.Themes) != 1 || len(localSnap.Cores) != 0 {
		t.Fatalf("Snapshot without capabilities = %+v, %v", localSnap, err)
	}
	localThemeJob, err := withoutCaps.InstallTheme(context.Background(), "official", "paper-light")
	if err != nil {
		t.Fatalf("InstallTheme without capabilities: %v", err)
	}
	if done := waitForJob(t, mgr, localThemeJob.ID); done.Phase != PhaseReady {
		t.Fatalf("theme job without capabilities = %+v", done)
	}

	job, err := adapter.InstallCore(context.Background(), "official", "fes.pong")
	if err != nil {
		t.Fatal(err)
	}
	if done := waitForJob(t, mgr, job.ID); done.Phase != PhaseReady {
		t.Fatalf("core job = %+v", done)
	}
	thJob, err := adapter.InstallTheme(context.Background(), "official", "paper-light")
	if err != nil {
		t.Fatal(err)
	}
	if done := waitForJob(t, mgr, thJob.ID); done.Phase != PhaseReady {
		t.Fatalf("theme job = %+v", done)
	}
	if err := adapter.ApplyTheme(context.Background(), "paper-light"); err != nil || applied != "paper-light" {
		t.Fatalf("ApplyTheme = %v, applied=%q", err, applied)
	}

	snap2, err := adapter.Snapshot(context.Background(), false)
	if err != nil || !snap2.Cores[0].Installed || !snap2.Themes[0].Installed || snap2.Themes[0].UpdateAvailable || !snap2.Themes[0].Active {
		t.Fatalf("Snapshot2 = %+v, %v", snap2, err)
	}
	if err := adapter.RemoveCore(context.Background(), "fes.pong"); err != nil {
		t.Fatalf("RemoveCore: %v", err)
	}
}

func TestRoomsAdapterShowsOriginAndStandingOnlyForConfiguredTrustedSource(t *testing.T) {
	idx := corecatalog.IndexV2{
		PublisherID: "org.fes.official",
		Cores: []corecatalog.CoreV2{{
			CoreID: "fes.pong", System: "pong", FamilyID: "pong", Label: "Pong",
			CoreClass: corecatalog.ClassConsole,
			Origin:    corecatalog.OriginFESNative, Standing: corecatalog.StandingTier1,
			Compatibility: corecatalog.CompatibilityV2{
				Platform: "de10_nano", ProgrammingProfile: "fes-gp-v1",
				ABI: corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
			},
		}},
	}
	caps := corecatalog.RuntimeCapabilities{
		Platform:            "de10_nano",
		ProgrammingProfiles: []string{"fes-gp-v1"},
		ABIs:                []corecatalog.RuntimeABI{{ID: "fes.application", Major: 1, Minor: 0}},
	}
	for _, tc := range []struct {
		name     string
		official bool
		want     bool
	}{
		{name: "configured trusted source", official: true, want: true},
		{name: "untrusted publisher claim", official: false, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := &Manager{
				sources: []SourceState{{
					Source: corecatalog.Source{ID: "source", Label: "Source", Official: tc.official, Enabled: true},
					Index:  &idx,
				}},
				jobs: map[string]*jobEntry{},
			}
			adapter := &RoomsAdapter{
				Manager: mgr,
				Capabilities: func(context.Context) (corecatalog.RuntimeCapabilities, error) {
					return caps, nil
				},
			}
			snap, err := adapter.Snapshot(context.Background(), false)
			if err != nil || len(snap.Cores) != 1 {
				t.Fatalf("Snapshot = %+v, %v", snap, err)
			}
			core := snap.Cores[0]
			if tc.want {
				if core.Origin != string(corecatalog.OriginFESNative) || core.Standing != string(corecatalog.StandingTier1) {
					t.Fatalf("trusted provenance = origin %q standing %q", core.Origin, core.Standing)
				}
			} else if core.Origin != "" || core.Standing != "" {
				t.Fatalf("untrusted provenance was displayed: origin %q standing %q", core.Origin, core.Standing)
			}
		})
	}
}

func TestRoomsAdapterInstallCoreSelectsPlatformReadyEntry(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	de10Bytes, de10Ins, de10SHA := buildFCoreFixture(t, "fes.shared", []byte("de10-rbf"))
	de25Bytes, de25Ins, de25SHA := buildFCoreFixtureForPlatform(t, "fes.shared", "de25_nano", "A5EB013BB23BE4SCS", "de25-linux-menu-v1", []byte("de25-rbf-distinct"))

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/de10.fcore":
			_, _ = w.Write(de10Bytes)
		case "/de25.fcore":
			_, _ = w.Write(de25Bytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	idx := corecatalog.IndexV2{
		PublisherID: "org.fes.official",
		Channel:     "stable",
		Cores: []corecatalog.CoreV2{
			{
				CoreID: "fes.shared", System: "pong", FamilyID: "pong", Label: "Shared DE10",
				CoreClass: corecatalog.ClassConsole, Origin: corecatalog.OriginFESNative, Standing: corecatalog.StandingTier1,
				Version: "1.0.0", License: "MIT",
				Compatibility: corecatalog.CompatibilityV2{
					Platform: "de10_nano", ProgrammingProfile: "fes-gp-v1",
					ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
					RequiredInterfaces: []corecatalog.InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
				},
				Artifact: corecatalog.ArtifactV2{
					Kind: corecatalog.ArtifactFCore, URL: "de10.fcore",
					SHA256: de10SHA, Size: int64(len(de10Bytes)), PackageID: de10Ins.PackageID,
				},
			},
			{
				CoreID: "fes.shared", System: "pong", FamilyID: "pong", Label: "Shared DE25",
				CoreClass: corecatalog.ClassConsole, Origin: corecatalog.OriginFESNative, Standing: corecatalog.StandingTier1,
				Version: "1.0.0", License: "MIT",
				Compatibility: corecatalog.CompatibilityV2{
					Platform: "de25_nano", ProgrammingProfile: "de25-linux-menu-v1",
					ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
					RequiredInterfaces: []corecatalog.InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
				},
				Artifact: corecatalog.ArtifactV2{
					Kind: corecatalog.ArtifactFCore, URL: "de25.fcore",
					SHA256: de25SHA, Size: int64(len(de25Bytes)), PackageID: de25Ins.PackageID,
				},
			},
		},
	}

	tmpBase := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(tmpBase, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				return os.Chmod(path, 0o700)
			}
			return nil
		})
	})

	kitStore, err := kitpackages.New(filepath.Join(tmpBase, "core-library"))
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := New(Config{
		Remote: &corecatalog.RemoteClient{HTTPClient: srv.Client()},
		Cores:  kitinstaller.KitStoreInstaller{Store: kitStore},
		Sources: []corecatalog.Source{{
			ID: "official", Label: "FES", BaseURL: srv.URL, Channel: "stable", PublicKey: pub, Official: true, Enabled: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	mgr.mu.Lock()
	mgr.sources[0].Index = &idx
	mgr.mu.Unlock()

	capsErr := errors.New("target offline")
	caps := corecatalog.RuntimeCapabilities{
		Platform:            "de25_nano",
		ProgrammingProfiles: []string{"de25-linux-menu-v1"},
		ABIs:                []corecatalog.RuntimeABI{{ID: "fes.application", Major: 1, Minor: 0}},
	}
	adapter := &RoomsAdapter{
		Manager: mgr,
		Capabilities: func(context.Context) (corecatalog.RuntimeCapabilities, error) {
			if capsErr != nil {
				return corecatalog.RuntimeCapabilities{}, capsErr
			}
			return caps, nil
		},
	}

	waits := installCapabilityWaits
	installCapabilityWaits = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { installCapabilityWaits = waits }()
	if _, err := adapter.InstallCore(context.Background(), "official", "fes.shared"); err == nil {
		t.Fatal("expected InstallCore to fail when capabilities are unavailable")
	}

	capsErr = nil
	caps.ABIs = nil
	if _, err := adapter.InstallCore(context.Background(), "official", "fes.shared"); err == nil {
		t.Fatal("expected InstallCore to reject incompatible/not-ready core")
	}

	caps.ABIs = []corecatalog.RuntimeABI{{ID: "fes.application", Major: 1, Minor: 0, Interfaces: []corecatalog.InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}}}}
	job, err := adapter.InstallCore(context.Background(), "official", "fes.shared")
	if err != nil {
		t.Fatalf("InstallCore(de25): %v", err)
	}
	done := waitForJob(t, mgr, job.ID)
	if done.Phase != PhaseReady || done.PackageID != de25Ins.PackageID {
		t.Fatalf("installed job = %+v, want DE25 PackageID %s", done, de25Ins.PackageID)
	}
}

func TestRoomsAdapterFolderOnboardingDelegatesCoreMediaHints(t *testing.T) {
	mgr, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	mgr.mu.Lock()
	mgr.sources = []SourceState{{
		Source: corecatalog.Source{ID: "official", Enabled: true},
		Index: &corecatalog.IndexV2{
			Cores: []corecatalog.CoreV2{{
				CoreID: "mister.gameboy",
				System: "gb",
				MediaProfile: corecatalog.MediaProfileV2{
					SuggestedFolders: []string{"games/Gameboy", "games/gb"},
					Extensions:       []string{".gb", ".gbc"},
				},
			}},
		},
	}}
	mgr.mu.Unlock()

	var gotSystem string
	var gotSuggested, gotExt []string
	var addedSystem, addedPath string
	adapter := &RoomsAdapter{
		Manager: mgr,
		DetectFolders: func(_ context.Context, system string, suggested, extensions []string) ([]rooms.CatalogFolderMatch, error) {
			gotSystem = system
			gotSuggested = suggested
			gotExt = extensions
			return []rooms.CatalogFolderMatch{{
				Path:      "/usb/games/Gameboy",
				Label:     "usb/games/Gameboy",
				System:    system,
				GameCount: 12,
			}}, nil
		},
		AddFolder: func(_ context.Context, system, path string) error {
			addedSystem = system
			addedPath = path
			return nil
		},
	}

	snap, err := adapter.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if !snap.CanOnboardFolders {
		t.Fatal("expected CanOnboardFolders == true when both DetectFolders and AddFolder are wired")
	}
	if len(snap.Cores) != 1 || strings.Join(snap.Cores[0].Extensions, " ") != ".gb .gbc" {
		t.Fatalf("snapshot cores %+v", snap.Cores)
	}

	matches, err := adapter.DetectCoreFolders(context.Background(), "official", "mister.gameboy")
	if err != nil {
		t.Fatalf("DetectCoreFolders: %v", err)
	}
	if gotSystem != "gb" || len(gotSuggested) != 2 || len(gotExt) != 2 || len(matches) != 1 || matches[0].GameCount != 12 {
		t.Fatalf("DetectCoreFolders mismatch: sys=%q sug=%v ext=%v matches=%+v", gotSystem, gotSuggested, gotExt, matches)
	}
	if missing, err := adapter.DetectCoreFolders(context.Background(), "official", "mister.unknown"); err != nil || len(missing) != 0 {
		t.Fatalf("expected nil,nil for unknown core, got matches=%+v err=%v", missing, err)
	}

	// Duplicate core_id across two sources restricts hints strictly to the installed sourceID.
	mgr.mu.Lock()
	mgr.sources = []SourceState{
		{
			Source: corecatalog.Source{ID: "source-a", Enabled: true},
			Index: &corecatalog.IndexV2{Cores: []corecatalog.CoreV2{{
				CoreID:       "shared.core",
				System:       "nes",
				MediaProfile: corecatalog.MediaProfileV2{SuggestedFolders: []string{"games/NES"}, Extensions: []string{".nes"}},
			}}},
		},
		{
			Source: corecatalog.Source{ID: "source-b", Enabled: true},
			Index: &corecatalog.IndexV2{Cores: []corecatalog.CoreV2{{
				CoreID:       "shared.core",
				System:       "snes",
				MediaProfile: corecatalog.MediaProfileV2{SuggestedFolders: []string{"games/SNES"}, Extensions: []string{".sfc"}},
			}}},
		},
	}
	mgr.mu.Unlock()
	if _, err := adapter.DetectCoreFolders(context.Background(), "source-b", "shared.core"); err != nil {
		t.Fatalf("DetectCoreFolders(source-b): %v", err)
	}
	if gotSystem != "snes" || len(gotSuggested) != 1 || gotSuggested[0] != "games/SNES" || len(gotExt) != 1 || gotExt[0] != ".sfc" {
		t.Fatalf("expected source-b hints only, got sys=%q sug=%v ext=%v", gotSystem, gotSuggested, gotExt)
	}
	if wrongSrc, err := adapter.DetectCoreFolders(context.Background(), "source-c", "shared.core"); err != nil || len(wrongSrc) != 0 {
		t.Fatalf("expected unknown source-c to return nil without fallback, got matches=%+v err=%v", wrongSrc, err)
	}

	if err := adapter.AddCoreFolder(context.Background(), "gb", "/usb/games/Gameboy"); err != nil {
		t.Fatalf("AddCoreFolder: %v", err)
	}
	if addedSystem != "gb" || addedPath != "/usb/games/Gameboy" {
		t.Fatalf("AddCoreFolder forwarded (%q, %q)", addedSystem, addedPath)
	}
}

func TestRoomsAdapterAddCoreFolderRequiresServerDetectedMatch(t *testing.T) {
	searchRoot := t.TempDir()
	validPath := filepath.Join(searchRoot, "games", "Gameboy")
	if err := os.MkdirAll(validPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(validPath, "tetris.gb"), []byte("rom"), 0o644); err != nil {
		t.Fatal(err)
	}

	arbitraryPath := filepath.Join(searchRoot, "unrelated")
	if err := os.MkdirAll(arbitraryPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(arbitraryPath, "not-a-gameboy.gb"), []byte("rom"), 0o644); err != nil {
		t.Fatal(err)
	}

	outsideRoot := t.TempDir()
	outsidePath := filepath.Join(outsideRoot, "games", "Gameboy")
	if err := os.MkdirAll(outsidePath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsidePath, "outside.gb"), []byte("rom"), 0o644); err != nil {
		t.Fatal(err)
	}

	linkTarget := filepath.Join(t.TempDir(), "linked-gameboy")
	if err := os.MkdirAll(linkTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linkTarget, "linked.gb"), []byte("rom"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(searchRoot, "games", "LinkedBoy")
	if err := os.Symlink(linkTarget, symlinkPath); err != nil {
		t.Fatal(err)
	}

	manager := &Manager{sources: []SourceState{{
		Source: corecatalog.Source{ID: "official", Enabled: true},
		Index: &corecatalog.IndexV2{Cores: []corecatalog.CoreV2{{
			CoreID: "mister.gameboy",
			System: "gb",
			MediaProfile: corecatalog.MediaProfileV2{
				SuggestedFolders: []string{"games/Gameboy", "games/LinkedBoy"},
				Extensions:       []string{".gb"},
			},
		}}},
	}}}
	added := 0
	adapter := &RoomsAdapter{
		Manager: manager,
		DetectFolders: func(_ context.Context, system string, suggested, extensions []string) ([]rooms.CatalogFolderMatch, error) {
			var matches []rooms.CatalogFolderMatch
			for _, match := range systems.MatchSuggestedFolders(searchRoot, protocol.System(system), suggested, extensions, 500) {
				matches = append(matches, rooms.CatalogFolderMatch{
					Path:      match.Path,
					System:    system,
					GameCount: match.GameCount,
				})
			}
			return matches, nil
		},
		AddFolder: func(context.Context, string, string) error {
			added++
			return nil
		},
	}

	for _, test := range []struct {
		name   string
		system string
		path   string
	}{
		{name: "arbitrary existing directory", system: "gb", path: arbitraryPath},
		{name: "unknown system", system: "not-a-system", path: validPath},
		{name: "symlink", system: "gb", path: symlinkPath},
		{name: "outside search roots", system: "gb", path: outsidePath},
		{name: "path traversal", system: "gb", path: searchRoot + string(os.PathSeparator) + "games" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "games" + string(os.PathSeparator) + "Gameboy"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := adapter.AddCoreFolder(context.Background(), test.system, test.path); err == nil {
				t.Fatalf("AddCoreFolder(%q, %q) accepted an unverified folder", test.system, test.path)
			}
		})
	}
	if added != 0 {
		t.Fatalf("AddFolder called %d times for rejected paths", added)
	}
	if err := adapter.AddCoreFolder(context.Background(), "gb", validPath); err != nil {
		t.Fatalf("AddCoreFolder(valid detected folder): %v", err)
	}
	if added != 1 {
		t.Fatalf("AddFolder calls = %d, want 1 for the detected folder", added)
	}
}

func buildRoomZipFixture(t *testing.T, id, title string, version int, mainLua string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	manifest := "id = \"" + id + "\"\ntitle = \"" + title + "\"\nauthor = \"FogCast\"\nversion = " + string(rune('0'+version)) + "\nmain = \"main.lua\"\n"
	for name, body := range map[string]string{
		"room.toml": manifest,
		"main.lua":  mainLua,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func TestRoomsAdapterRoomInstallAndUpdateAvailable(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	zipV1, shaV1 := buildRoomZipFixture(t, "example.testroom", "Test Room", 1, "function render() end\n")
	zipV1_1, shaV1_1 := buildRoomZipFixture(t, "example.testroom", "Test Room", 1, "function render() return 1 end\n")
	zipV2, shaV2 := buildRoomZipFixture(t, "example.testroom", "Test Room", 2, "function render() return 2 end\n")

	var mu sync.Mutex
	curZip := zipV1
	curRoom := corecatalog.RoomV2{
		ID:          "example.testroom",
		Title:       "Test Room",
		Author:      "FogCast",
		Version:     "1.0.0",
		MinUIAPI:    1,
		Description: "v1",
		URL:         "blobs/testroom.zip",
		SHA256:      shaV1,
		Size:        int64(len(zipV1)),
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rm := curRoom
		blob := curZip
		mu.Unlock()
		switch r.URL.Path {
		case "/index.json":
			idx := corecatalog.IndexV2{
				SchemaVersion: 2,
				PublisherID:   corecatalog.OfficialSourceID,
				Channel:       "stable",
				PublishedAt:   "2026-12-02T07:00:00Z",
				Rooms:         []corecatalog.RoomV2{rm},
			}
			raw, _ := json.Marshal(idx)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		case "/index.json.sig":
			idx := corecatalog.IndexV2{
				SchemaVersion: 2,
				PublisherID:   corecatalog.OfficialSourceID,
				Channel:       "stable",
				PublishedAt:   "2026-12-02T07:00:00Z",
				Rooms:         []corecatalog.RoomV2{rm},
			}
			raw, _ := json.Marshal(idx)
			sig, err := corecatalog.SignIndexV2(raw, priv)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(sig))
		case "/blobs/testroom.zip":
			_, _ = w.Write(blob)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	mgr, err := New(Config{
		Remote: &corecatalog.RemoteClient{
			HTTPClient:     srv.Client(),
			BlobHTTPClient: srv.Client(),
			CacheDir:       filepath.Join(dir, "cache"),
		},
		RoomsDir: filepath.Join(dir, "rooms"),
		WorkDir:  filepath.Join(dir, "work"),
		Sources: []corecatalog.Source{{
			ID:        corecatalog.OfficialSourceID,
			Label:     "Official",
			BaseURL:   srv.URL,
			Channel:   "stable",
			PublicKey: pub,
			Official:  true,
			Enabled:   true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	adapter := &RoomsAdapter{Manager: mgr}
	ctx := context.Background()
	waitReady := func(jobID string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			j, ok := mgr.Job(jobID)
			if ok && j.Phase == PhaseReady {
				return
			}
			if ok && (j.Phase == PhaseFailed || j.Phase == PhaseCanceled) {
				t.Fatalf("job %s failed: %+v", jobID, j)
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for job %s", jobID)
	}

	snap0, err := adapter.Snapshot(ctx, true)
	if err != nil || len(snap0.Rooms) != 1 || snap0.Rooms[0].Installed || snap0.Rooms[0].UpdateAvailable {
		t.Fatalf("initial snap = %+v, err=%v", snap0.Rooms, err)
	}
	job1, err := adapter.InstallRoom(ctx, corecatalog.OfficialSourceID, "example.testroom")
	if err != nil {
		t.Fatal(err)
	}
	waitReady(job1.ID)

	snap1, err := adapter.Snapshot(ctx, false)
	if err != nil || len(snap1.Rooms) != 1 || !snap1.Rooms[0].Installed || snap1.Rooms[0].UpdateAvailable {
		t.Fatalf("after v1 install snap = %+v, err=%v", snap1.Rooms, err)
	}

	// Same manifest version=1 with minor catalog bump 1.0.0 -> 1.1.0 and new SHA-256
	// must be detected via catalog-digests.json.
	mu.Lock()
	curZip = zipV1_1
	curRoom.Version = "1.1.0"
	curRoom.Description = "v1.1"
	curRoom.SHA256 = shaV1_1
	curRoom.Size = int64(len(zipV1_1))
	mu.Unlock()

	snapMinor, err := adapter.Snapshot(ctx, true)
	if err != nil || len(snapMinor.Rooms) != 1 || !snapMinor.Rooms[0].Installed || !snapMinor.Rooms[0].UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=true for 1.0.0 -> 1.1.0 digest change, got %+v (err=%v)", snapMinor.Rooms, err)
	}
	jobMinor, err := adapter.InstallRoom(ctx, corecatalog.OfficialSourceID, "example.testroom")
	if err != nil {
		t.Fatal(err)
	}
	waitReady(jobMinor.ID)

	snapMinorInstalled, err := adapter.Snapshot(ctx, false)
	if err != nil || len(snapMinorInstalled.Rooms) != 1 || !snapMinorInstalled.Rooms[0].Installed || snapMinorInstalled.Rooms[0].UpdateAvailable {
		t.Fatalf("after 1.1.0 install expected UpdateAvailable=false, got %+v (err=%v)", snapMinorInstalled.Rooms, err)
	}

	// Legacy room installed without catalog-digests.json must not guess from version numbers
	// (e.g. calendar-style catalog version "2026.12.0").
	digestsPath := filepath.Join(dir, "rooms", ".installed", roomCatalogDigestsFile)
	if err := os.Remove(digestsPath); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	curZip = zipV2
	curRoom.Version = "2026.12.0"
	curRoom.Description = "calendar"
	curRoom.SHA256 = shaV2
	curRoom.Size = int64(len(zipV2))
	mu.Unlock()

	snapLegacy, err := adapter.Snapshot(ctx, true)
	if err != nil || len(snapLegacy.Rooms) != 1 || !snapLegacy.Rooms[0].Installed || snapLegacy.Rooms[0].UpdateAvailable {
		t.Fatalf("legacy room without catalog-digests.json must not falsely report UpdateAvailable, got %+v (err=%v)", snapLegacy.Rooms, err)
	}

	// Installing updates the digest map so subsequent updates track by SHA-256.
	job2, err := adapter.InstallRoom(ctx, corecatalog.OfficialSourceID, "example.testroom")
	if err != nil {
		t.Fatal(err)
	}
	waitReady(job2.ID)

	snap3, err := adapter.Snapshot(ctx, false)
	if err != nil || len(snap3.Rooms) != 1 || !snap3.Rooms[0].Installed || snap3.Rooms[0].UpdateAvailable {
		t.Fatalf("after v2 install expected UpdateAvailable=false, got %+v (err=%v)", snap3.Rooms, err)
	}
	if _, err := os.Stat(digestsPath); err != nil {
		t.Fatalf("expected catalog-digests.json after v2 install: %v", err)
	}
}

// The target answers 503 for a while after a restart: an install reads its
// capabilities again instead of failing on the first refusal.
func TestRoomsAdapterInstallCoreRetriesCapabilities(t *testing.T) {
	waits := installCapabilityWaits
	installCapabilityWaits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { installCapabilityWaits = waits }()
	calls := 0
	adapter := &RoomsAdapter{Capabilities: func(context.Context) (corecatalog.RuntimeCapabilities, error) {
		calls++
		if calls < 3 {
			return corecatalog.RuntimeCapabilities{}, errors.New("host API 503 MISTER_UNAVAILABLE")
		}
		return corecatalog.RuntimeCapabilities{Platform: "de25_nano"}, nil
	}}
	caps, err := adapter.installCapabilities(context.Background())
	if err != nil || caps.Platform != "de25_nano" || calls != 3 {
		t.Fatalf("caps %+v err %v after %d reads", caps, err, calls)
	}
	calls = -10
	if _, err := adapter.installCapabilities(context.Background()); err == nil || calls != -6 {
		t.Fatalf("a target that stays down: err %v after %d reads", err, calls+10)
	}
}

func TestRoomsAdapterNamesTheCoresFamily(t *testing.T) {
	ts1000 := corecatalog.CoreV2{CoreID: "fes.ts1000", Label: "Timex Sinclair 1000", Presentation: &corecatalog.PresentationV2{FamilyLabel: "Sinclair ZX81"}}
	if got := familyLabel(ts1000); got != "Sinclair ZX81" {
		t.Fatalf("family label = %q", got)
	}
	if got := familyLabel(corecatalog.CoreV2{CoreID: "mister.nes", Label: "NES"}); got != "" {
		t.Fatalf("family label without a presentation = %q", got)
	}
}
