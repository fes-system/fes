package tenfoot

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestLoadCatalogSourcesSeedsOfficialAndMergesCustom(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "missing.json")
	sources, err := loadCatalogSources(missingPath, "experimental")
	if err != nil {
		t.Fatalf("loadCatalogSources(missing): %v", err)
	}
	if len(sources) != 2 || sources[0].ID != corecatalog.OfficialSourceID || !sources[0].Official || sources[0].Channel != "experimental" ||
		sources[1].ID != corecatalog.ExperimentalSourceID || sources[1].Enabled || sources[1].Official {
		t.Fatalf("unexpected seeded sources: %+v", sources)
	}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	customPath := filepath.Join(t.TempDir(), "catalog-sources.json")
	customEntries := []catalogSourceFileEntry{{
		ID:           "community.arcade",
		Label:        "Community Arcade",
		BaseURL:      "https://example.invalid/catalog",
		Channel:      "stable",
		PublicKeyHex: hex.EncodeToString(pub),
		Official:     false,
		Enabled:      true,
	}}
	rawCustom, _ := json.Marshal(customEntries)
	if err := writeTestFile(customPath, rawCustom); err != nil {
		t.Fatal(err)
	}
	sources, err = loadCatalogSources(customPath, "nightly")
	if err != nil || len(sources) != 3 || sources[0].ID != corecatalog.OfficialSourceID || sources[1].ID != "community.arcade" {
		t.Fatalf("expected official preserved ahead of custom source, got %+v (err=%v)", sources, err)
	}
}

func TestCatalogWiringLiveDE25CapabilitiesSelectionAndVideoParts(t *testing.T) {
	pkgOld := strings.Repeat("1", 64)
	pkgSel := strings.Repeat("2", 64)
	var statusCode atomic.Int32
	statusCode.Store(http.StatusOK)

	var capsPayload atomic.Value
	capsPayload.Store(protocol.TargetCapabilities{
		Platform:            "de25_nano",
		ProgrammingProfiles: []string{"de25-linux-menu-v1", "de25-linux-computer-v1"},
		ABIs: []protocol.RuntimeABI{{
			ID:         "fes.computer",
			Major:      1,
			Minor:      1,
			Interfaces: []protocol.RuntimeInterface{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}},
		}},
	})

	var gotMultipart, gotSelected atomic.Bool
	var pongSelected atomic.Bool
	var pongInstalled atomic.Bool
	pongSelected.Store(true)
	pongInstalled.Store(true)
	var deleteMode atomic.Int32 // 0=ok, 1=in_use, 2=not_found
	var deletedPkg atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := statusCode.Load(); code != http.StatusOK && r.URL.Path == "/api/v1/target/capabilities" {
			http.Error(w, "unavailable", int(code))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/target/capabilities":
			_ = json.NewEncoder(w).Encode(capsPayload.Load())
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/core-packages":
			_ = json.NewEncoder(w).Encode(map[string]any{"packages": []map[string]any{
				{"package_id": pkgOld, "descriptor": map[string]any{"core": map[string]any{"id": "fes.pong"}}},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/core-entries":
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/target/core-packages":
			pkgs := []corepackage.Inspection{}
			if pongInstalled.Load() {
				pkgs = append(pkgs, corepackage.Inspection{
					PackageID:  pkgSel,
					Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.pong"}},
				})
			}
			sels := []protocol.KitCoreSelection{}
			if pongSelected.Load() {
				sels = append(sels, protocol.KitCoreSelection{CoreID: "fes.pong", PackageID: pkgSel})
			}
			_ = json.NewEncoder(w).Encode(protocol.KitCorePackages{Packages: pkgs, Selections: sels})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/target/core-selections":
			sels := []protocol.KitCoreSelection{}
			if pongSelected.Load() {
				sels = append(sels, protocol.KitCoreSelection{CoreID: "fes.pong", PackageID: pkgSel})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"selections": sels})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/target/core-selections/fes.pong":
			var req protocol.KitCoreDeselectRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.ExpectedPackageID != pkgSel || !pongSelected.Swap(false) {
				http.Error(w, "conflict", http.StatusConflict)
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.KitCoreDeselectResult{CoreID: "fes.pong", Removed: true})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/target/core-packages/"+pkgSel:
			switch deleteMode.Load() {
			case 1:
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{
					"code":    string(protocol.CodeCorePackageInUse),
					"message": "core package is currently in use",
				}})
			case 2:
				pongInstalled.Store(false)
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{
					"code":    string(protocol.CodeCorePackageNotFound),
					"message": "core package is not installed",
				}})
			default:
				pongInstalled.Store(false)
				deletedPkg.Store(true)
				w.WriteHeader(http.StatusNoContent)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/core-packages/with-video-parts":
			_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil {
				t.Fatalf("Content-Type: %v", err)
			}
			mr := multipart.NewReader(r.Body, params["boundary"])
			parts := map[string]string{}
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(p)
				parts[p.FormName()] = string(b)
				_ = p.Close()
			}
			if parts["core"] != "core-bytes" || parts["video_part:direct"] != "vp-bytes" {
				t.Fatalf("unexpected parts: %+v", parts)
			}
			gotMultipart.Store(true)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(corepackage.Inspection{
				PackageID:  pkgSel,
				Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.coleco"}},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/target/core-selections/fes.coleco":
			var req map[string]string
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["package_id"] != pkgSel {
				t.Fatalf("selected package = %q, want %q", req["package_id"], pkgSel)
			}
			gotSelected.Store(true)
			_ = json.NewEncoder(w).Encode(protocol.KitCoreSelection{CoreID: "fes.coleco", PackageID: pkgSel})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	app, err := configuredTestApp(Options{
		APIBase:      srv.URL,
		PrefsPath:    filepath.Join(t.TempDir(), "tenfoot.json"),
		ThemesDir:    filepath.Join(t.TempDir(), "themes"),
		RoomsDir:     filepath.Join(t.TempDir(), "rooms"),
		NoAttract:    true,
		NoAttractSet: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Stop()

	// Verify installer sends both video parts and target selection.
	hc := hostclient.NewClient(srv.URL, srv.Client())
	installer := hostCoreInstaller{client: hc}
	err = installer.InstallAndSelect(context.Background(), "fes.coleco", []byte("core-bytes"), corepackage.Inspection{PackageID: pkgSel}, []corepackage.FactoryVideoPart{{
		Reference: corepackage.FactoryVideoReference{Profile: "direct"},
		Archive:   []byte("vp-bytes"),
		Asset:     expansion.Asset{},
	}})
	if err != nil {
		t.Fatalf("InstallAndSelect: %v", err)
	}
	if !gotMultipart.Load() || !gotSelected.Load() {
		t.Fatalf("expected multipart upload and target selection (multipart=%v selected=%v)", gotMultipart.Load(), gotSelected.Load())
	}

	// Verify DE25 live capabilities filter out DE10-only cores and omit cores when target is unreachable.
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	idx := corecatalog.IndexV2{
		SchemaVersion: corecatalog.SchemaVersionV2,
		PublisherID:   corecatalog.OfficialSourceID,
		Channel:       "stable",
		PublishedAt:   "2026-11-30T00:00:00Z",
		Cores: []corecatalog.CoreV2{
			{
				CoreID: "fes.zx81", System: "zx81", FamilyID: "zx81", Label: "ZX81 DE25",
				CoreClass: corecatalog.ClassComputer, Origin: corecatalog.OriginFESNative, Standing: corecatalog.StandingTier1,
				Version: "1.0.0", License: "MIT",
				Compatibility: corecatalog.CompatibilityV2{
					Platform: "de25_nano", ProgrammingProfile: "de25-linux-computer-v1",
					ABI:                corecatalog.ABIContract{ID: "fes.computer", Major: 1, Minor: 1},
					RequiredInterfaces: []corecatalog.InterfaceContract{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}},
				},
				Artifact: corecatalog.ArtifactV2{
					Kind: corecatalog.ArtifactFCore, URL: "zx81.fcore",
					SHA256: strings.Repeat("a", 64), Size: 64, PackageID: strings.Repeat("b", 64),
				},
			},
			{
				CoreID: "fes.pong", System: "pong", FamilyID: "pong", Label: "Pong DE10",
				CoreClass: corecatalog.ClassConsole, Origin: corecatalog.OriginFESNative, Standing: corecatalog.StandingTier1,
				Version: "1.0.0", License: "MIT",
				Compatibility: corecatalog.CompatibilityV2{
					Platform: "de10_nano", ProgrammingProfile: "fes-gp-v1",
					ABI: corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
				},
				Artifact: corecatalog.ArtifactV2{
					Kind: corecatalog.ArtifactFCore, URL: "pong.fcore",
					SHA256: strings.Repeat("c", 64), Size: 64, PackageID: pkgSel,
				},
			},
			{
				CoreID: "fes.cross-iface", System: "cross", FamilyID: "cross", Label: "Cross ABI DE10",
				CoreClass: corecatalog.ClassConsole, Origin: corecatalog.OriginFESNative, Standing: corecatalog.StandingTier1,
				Version: "1.0.0", License: "MIT",
				Compatibility: corecatalog.CompatibilityV2{
					Platform: "de10_nano", ProgrammingProfile: "fes-gp-v1",
					ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
					RequiredInterfaces: []corecatalog.InterfaceContract{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}},
				},
				Artifact: corecatalog.ArtifactV2{
					Kind: corecatalog.ArtifactFCore, URL: "cross.fcore",
					SHA256: strings.Repeat("d", 64), Size: 64, PackageID: strings.Repeat("e", 64),
				},
			},
			{
				CoreID: "fes.bad-iface-ver", System: "badver", FamilyID: "badver", Label: "Gamepad v2 DE10",
				CoreClass: corecatalog.ClassConsole, Origin: corecatalog.OriginFESNative, Standing: corecatalog.StandingTier1,
				Version: "1.0.0", License: "MIT",
				Compatibility: corecatalog.CompatibilityV2{
					Platform: "de10_nano", ProgrammingProfile: "fes-gp-v1",
					ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
					RequiredInterfaces: []corecatalog.InterfaceContract{{ID: "fes.gamepad", Major: 2, Minor: 0}},
				},
				Artifact: corecatalog.ArtifactV2{
					Kind: corecatalog.ArtifactFCore, URL: "badver.fcore",
					SHA256: strings.Repeat("f", 64), Size: 64, PackageID: strings.Repeat("0", 64),
				},
			},
		},
	}
	rawIdx, _ := json.Marshal(idx)
	sig, _ := corecatalog.SignIndexV2(rawIdx, priv)
	feedDir := t.TempDir()
	_ = writeTestFile(filepath.Join(feedDir, "index.json"), rawIdx)
	_ = writeTestFile(filepath.Join(feedDir, "index.json.sig"), []byte(sig))
	srcJSON, _ := json.Marshal([]catalogSourceFileEntry{{
		ID: corecatalog.OfficialSourceID, Label: "FES Official", BaseURL: feedDir,
		Channel: "stable", PublicKeyHex: hex.EncodeToString(pub), Official: true, Enabled: true,
	}})
	sourcesFile := filepath.Join(t.TempDir(), "sources.json")
	_ = writeTestFile(sourcesFile, srcJSON)

	app2, err := configuredTestApp(Options{
		APIBase:            srv.URL,
		PrefsPath:          filepath.Join(t.TempDir(), "tenfoot.json"),
		CatalogSourcesPath: sourcesFile,
		ThemesDir:          filepath.Join(t.TempDir(), "themes"),
		RoomsDir:           filepath.Join(t.TempDir(), "rooms"),
		NoAttract:          true,
		NoAttractSet:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app2.Stop()

	snap, err := app2.catalogSvc.Snapshot(context.Background(), true)
	if err != nil {
		t.Fatalf("Snapshot(de25): %v", err)
	}
	if len(snap.Cores) != 1 || snap.Cores[0].CoreID != "fes.zx81" {
		t.Fatalf("expected only DE25 core fes.zx81, got %+v", snap.Cores)
	}

	// Switching target capabilities to DE10 exposes fes.pong and InstalledCores prefers TargetCoreSelections (pkgSel).
	capsPayload.Store(protocol.TargetCapabilities{
		Platform:            "de10_nano",
		ProgrammingProfiles: []string{"fes-gp-v1"},
		ABIs: []protocol.RuntimeABI{
			{ID: "fes.application", Major: 1, Minor: 0, Interfaces: []protocol.RuntimeInterface{{ID: "fes.gamepad", Major: 1, Minor: 0}}},
			{ID: "fes.computer", Major: 1, Minor: 1, Interfaces: []protocol.RuntimeInterface{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}}},
		},
	})
	snapDE10, err := app2.catalogSvc.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("Snapshot(de10): %v", err)
	}
	if len(snapDE10.Cores) != 3 {
		t.Fatalf("expected 3 DE10 cores (pong + cross-abi + bad-iface-ver), got %+v", snapDE10.Cores)
	}
	de10ByID := map[string]string{}
	installedByID := map[string]bool{}
	updateByID := map[string]bool{}
	for _, c := range snapDE10.Cores {
		de10ByID[c.CoreID] = c.Status
		installedByID[c.CoreID] = c.Installed
		updateByID[c.CoreID] = c.UpdateAvailable
	}
	if de10ByID["fes.pong"] != string(corecatalog.CompatReady) || !installedByID["fes.pong"] || updateByID["fes.pong"] {
		t.Fatalf("expected DE10 fes.pong ready+installed without update, got %+v", snapDE10.Cores)
	}
	if de10ByID["fes.cross-iface"] != string(corecatalog.CompatIncompatibleRuntime) {
		t.Fatalf("expected cross-ABI interface requirement to stay incompatible, got %q", de10ByID["fes.cross-iface"])
	}
	if de10ByID["fes.bad-iface-ver"] != string(corecatalog.CompatIncompatibleRuntime) {
		t.Fatalf("expected interface version 2.0 vs 1.0 mismatch to be incompatible, got %q", de10ByID["fes.bad-iface-ver"])
	}
	if !snapDE10.CanRemoveCore {
		t.Fatal("expected CanRemoveCore == true on Tenfoot catalog adapter")
	}

	// Failed removal (CORE_PACKAGE_IN_USE) leaves durable package visible so user can stop core and retry without reselecting.
	deleteMode.Store(1)
	if err := app2.catalogSvc.RemoveCore(context.Background(), "fes.pong"); err == nil || !strings.Contains(err.Error(), "stop the running core") {
		t.Fatalf("expected actionable CORE_PACKAGE_IN_USE error, got %v", err)
	}
	snapRetryable, err := app2.catalogSvc.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("Snapshot after failed remove: %v", err)
	}
	foundRetryable := false
	for _, c := range snapRetryable.Cores {
		if c.CoreID == "fes.pong" {
			foundRetryable = c.Installed && snapRetryable.CanRemoveCore
		}
	}
	if !foundRetryable {
		t.Fatalf("expected fes.pong to stay Installed=true for retry after CORE_PACKAGE_IN_USE, got %+v", snapRetryable.Cores)
	}

	// Retrying after stopping the core deletes pkgSel without requiring reselection, and clears Installed even while host retains pkgOld.
	deleteMode.Store(0)
	if err := app2.catalogSvc.RemoveCore(context.Background(), "fes.pong"); err != nil {
		t.Fatalf("retry RemoveCore(fes.pong): %v", err)
	}
	if !deletedPkg.Load() {
		t.Fatal("expected DeleteTargetCorePackage RPC to execute on retry")
	}
	snapAfterRemove, err := app2.catalogSvc.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("Snapshot after remove: %v", err)
	}
	for _, c := range snapAfterRemove.Cores {
		if c.CoreID == "fes.pong" && c.Installed {
			t.Fatalf("expected fes.pong Installed=false after target removal even with host pkgOld, got %+v", c)
		}
	}

	// Verify CORE_PACKAGE_NOT_FOUND succeeds idempotently.
	pongSelected.Store(true)
	pongInstalled.Store(true)
	deleteMode.Store(2)
	if err := app2.catalogSvc.RemoveCore(context.Background(), "fes.pong"); err != nil {
		t.Fatalf("expected CORE_PACKAGE_NOT_FOUND to be idempotent, got %v", err)
	}

	statusCode.Store(http.StatusServiceUnavailable)
	snapUnavailable, err := app2.catalogSvc.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("Snapshot when target capabilities are unavailable: %v", err)
	}
	if len(snapUnavailable.Cores) != 0 {
		t.Fatalf("expected no cores when target capabilities are unavailable, got %+v", snapUnavailable.Cores)
	}
}

func writeTestFile(path string, data []byte) error {
	return os.WriteFile(path, data, 0o644)
}
