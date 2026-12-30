//go:build !wasip1 && !tamago

package tenfoot

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/catalogmanager"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

func encodeSolidTestPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestThumbnailCacheWiredIntoArtworkLoaders(t *testing.T) {
	coverBytes := encodeSolidTestPNG(t, 400, 500, color.RGBA{R: 20, G: 120, B: 220, A: 255})
	shotBytes := encodeSolidTestPNG(t, 800, 450, color.RGBA{R: 200, G: 80, B: 40, A: 255})
	coverHandle := strings.Repeat("a", 64)
	shotHandle := strings.Repeat("b", 64)

	var coverHits, shotHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/presentation/games/game-1":
			_ = json.NewEncoder(w).Encode(hostclient.Presentation{
				GameID: "game-1",
				State:  "ready",
				Presentation: &hostclient.PresentationInfo{
					CoverArtworkID: coverHandle,
				},
			})
		case "/api/v1/presentation/artwork/" + coverHandle:
			coverHits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(coverBytes)
		case "/api/v1/presentation/artwork/" + shotHandle:
			shotHits.Add(1)
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(shotBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := filepath.Join(t.TempDir(), "catalog-cache")
	prefsPath := filepath.Join(t.TempDir(), "tenfoot.json")
	client := &Client{Client: hostclient.NewClient(srv.URL, srv.Client())}

	app1 := &App{client: client}
	app1.configureCatalogService(Options{
		PrefsPath:       prefsPath,
		CatalogCacheDir: cacheDir,
		RoomsDir:        t.TempDir(),
		ThemesDir:       t.TempDir(),
	})
	if app1.catalogClose != nil {
		defer app1.catalogClose()
	}
	if app1.thumbCacheValue() == nil {
		t.Fatal("expected configureCatalogService to wire ThumbnailCache")
	}

	// First cover + screenshot fetch populates the disk thumbnail cache.
	coverRes := app1.doWork(context.Background(), workItem{
		kind:   workArtwork,
		gameID: "game-1",
		handle: coverHandle,
	})
	if coverRes.err != nil || coverRes.image == nil {
		t.Fatalf("workArtwork miss failed: err=%v img=%v", coverRes.err, coverRes.image)
	}
	shotRes := app1.doWork(context.Background(), workItem{
		kind:   workScreenshot,
		gameID: "game-1",
		handle: shotHandle,
	})
	if shotRes.err != nil || shotRes.image == nil {
		t.Fatalf("workScreenshot miss failed: err=%v img=%v", shotRes.err, shotRes.image)
	}
	if coverHits.Load() != 1 || shotHits.Load() != 1 {
		t.Fatalf("expected 1 HTTP fetch per asset on miss, got cover=%d shot=%d", coverHits.Load(), shotHits.Load())
	}

	// A fresh App using the same CatalogCacheDir serves cover, room cover, and screenshot from disk cache with zero HTTP artwork hits.
	app2 := &App{client: client}
	app2.configureCatalogService(Options{
		PrefsPath:       prefsPath,
		CatalogCacheDir: cacheDir,
		RoomsDir:        t.TempDir(),
		ThemesDir:       t.TempDir(),
	})
	if app2.catalogClose != nil {
		defer app2.catalogClose()
	}
	if res := app2.doWork(context.Background(), workItem{kind: workArtwork, gameID: "game-1", handle: coverHandle}); res.err != nil || res.image == nil {
		t.Fatalf("cached workArtwork failed: %v", res.err)
	}
	if res := app2.doWork(context.Background(), workItem{kind: workScreenshot, gameID: "game-1", handle: shotHandle}); res.err != nil || res.image == nil {
		t.Fatalf("cached workScreenshot failed: %v", res.err)
	}
	if roomImg, err := app2.fetchRoomCover(context.Background(), "game-1"); err != nil || roomImg == nil {
		t.Fatalf("cached fetchRoomCover failed: err=%v img=%v", err, roomImg)
	}
	if coverHits.Load() != 1 || shotHits.Load() != 1 {
		t.Fatalf("expected zero extra HTTP artwork hits on warm cache, got cover=%d shot=%d", coverHits.Load(), shotHits.Load())
	}

	// Corrupt cached thumbnail file recovers cleanly by refetching from HTTP and rewriting cache.
	coverThumb := filepath.Join(cacheDir, "thumbnails", fmt.Sprintf("%s_%dx%d.png", coverHandle, shared.CoverMaxWidth, shared.CoverMaxHeight))
	if err := os.WriteFile(coverThumb, []byte("not-a-png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := app2.doWork(context.Background(), workItem{kind: workArtwork, gameID: "game-1", handle: coverHandle}); res.err != nil || res.image == nil {
		t.Fatalf("corrupt cache fallback failed: %v", res.err)
	}
	if coverHits.Load() != 2 {
		t.Fatalf("expected corrupt thumbnail to trigger HTTP refetch (coverHits=2), got %d", coverHits.Load())
	}
}

func TestCatalogFolderOnboardingWiringAndPairedIsolation(t *testing.T) {
	driveRoot := t.TempDir()
	gbNew := filepath.Join(driveRoot, "games", "Gameboy")
	gbExisting := filepath.Join(driveRoot, "gb")
	for _, dir := range []string{gbNew, gbExisting} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(gbNew, "tetris.gb"), []byte("rom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gbNew, "links.gbc"), []byte("rom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gbExisting, "sml.gb"), []byte("rom"), 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	settings := hostclient.LibrarySettings{
		Libraries: []hostclient.LibraryRoot{{ID: "gb", System: "gb", Root: gbExisting}},
	}
	var patchCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/settings":
			mu.Lock()
			_ = json.NewEncoder(w).Encode(settings)
			mu.Unlock()
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/library/settings":
			var patch hostclient.LibrarySettingsPatch
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			if patch.Libraries != nil {
				settings.Libraries = *patch.Libraries
			}
			if patch.AddLibrary != nil {
				if !patch.ScanInBackground {
					http.Error(w, "the answer would wait for the whole scan", http.StatusBadRequest)
					mu.Unlock()
					return
				}
				settings.Libraries = append(settings.Libraries, hostclient.LibraryRoot{
					ID:     fmt.Sprintf("%s-%d", patch.AddLibrary.System, len(settings.Libraries)+1),
					System: patch.AddLibrary.System,
					Root:   patch.AddLibrary.Root,
				})
			}
			updated := settings
			mu.Unlock()
			patchCount.Add(1)
			_ = json.NewEncoder(w).Encode(updated)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/platforms":
			_ = json.NewEncoder(w).Encode(map[string]any{"platforms": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/games":
			_ = json.NewEncoder(w).Encode(map[string]any{"games": []any{}, "total": 0})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idx := corecatalog.IndexV2{
		SchemaVersion: corecatalog.SchemaVersionV2,
		PublisherID:   corecatalog.OfficialSourceID,
		Channel:       "stable",
		PublishedAt:   "2026-12-01T00:00:00Z",
		Cores: []corecatalog.CoreV2{{
			CoreID:    "mister.gameboy",
			System:    "gb",
			FamilyID:  "gb",
			Label:     "Game Boy",
			CoreClass: corecatalog.ClassHandheld,
			Origin:    corecatalog.OriginMiSTerRBF,
			Standing:  corecatalog.StandingSupported,
			Version:   "1.0.0",
			License:   "GPL-2.0",
			Compatibility: corecatalog.CompatibilityV2{
				Platform: "de10_nano", ProgrammingProfile: "fes-gp-v1",
				ABI: corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
			},
			Artifact: corecatalog.ArtifactV2{
				Kind: corecatalog.ArtifactFCore, URL: "gb.fcore",
				SHA256: strings.Repeat("c", 64), Size: 64, PackageID: strings.Repeat("d", 64),
			},
			MediaProfile: corecatalog.MediaProfileV2{
				SuggestedFolders: []string{"games/Gameboy", "games/gb"},
				Extensions:       []string{".gb", ".gbc"},
			},
		}},
	}
	rawIdx, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := corecatalog.SignIndexV2(rawIdx, priv)
	if err != nil {
		t.Fatal(err)
	}
	feedDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(feedDir, "index.json"), rawIdx, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(feedDir, "index.json.sig"), []byte(sig), 0o644); err != nil {
		t.Fatal(err)
	}

	sourcesPath := filepath.Join(t.TempDir(), "catalog-sources.json")
	entries := []catalogSourceFileEntry{{
		ID:           corecatalog.OfficialSourceID,
		Label:        "FES Official",
		BaseURL:      feedDir,
		Channel:      "stable",
		PublicKeyHex: hex.EncodeToString(pub),
		Official:     true,
		Enabled:      true,
	}}
	rawSources, _ := json.Marshal(entries)
	if err := os.WriteFile(sourcesPath, rawSources, 0o644); err != nil {
		t.Fatal(err)
	}

	app := &App{
		client:  &Client{Client: hostclient.NewClient(srv.URL, srv.Client()), paired: false},
		results: make(chan workResult, 8),
	}
	app.configureCatalogService(Options{
		PrefsPath:                filepath.Join(t.TempDir(), "tenfoot.json"),
		CatalogSourcesPath:       sourcesPath,
		CatalogCacheDir:          filepath.Join(t.TempDir(), "cache"),
		RoomsDir:                 t.TempDir(),
		ThemesDir:                t.TempDir(),
		CatalogFolderSearchRoots: []string{driveRoot},
	})
	if app.catalogClose != nil {
		defer app.catalogClose()
	}

	adapter, ok := app.catalogSvc.(*catalogmanager.RoomsAdapter)
	if !ok {
		t.Fatalf("expected *catalogmanager.RoomsAdapter, got %T", app.catalogSvc)
	}
	if _, err := adapter.Snapshot(context.Background(), true); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	folders, err := adapter.DetectCoreFolders(context.Background(), corecatalog.OfficialSourceID, "mister.gameboy")
	if err != nil {
		t.Fatalf("DetectCoreFolders: %v", err)
	}
	if len(folders) != 2 {
		t.Fatalf("expected 2 detected folders (new + already added), got %+v", folders)
	}
	if folders[0].Path != filepath.Clean(gbNew) || folders[0].AlreadyAdded || folders[0].GameCount != 2 {
		t.Fatalf("folders[0] = %+v, want unconfigured %s with count 2", folders[0], gbNew)
	}
	if folders[1].Path != filepath.Clean(gbExisting) || !folders[1].AlreadyAdded || folders[1].GameCount != 1 {
		t.Fatalf("folders[1] = %+v, want already-added %s with count 1", folders[1], gbExisting)
	}

	if err := adapter.AddCoreFolder(context.Background(), "gb", folders[0].Path); err != nil {
		t.Fatalf("AddCoreFolder: %v", err)
	}
	if patchCount.Load() != 1 {
		t.Fatalf("expected PATCH /api/v1/library/settings once, got %d", patchCount.Load())
	}
	mu.Lock()
	libCount := len(settings.Libraries)
	addedID := settings.Libraries[1].ID
	mu.Unlock()
	if libCount != 2 || addedID != "gb-2" {
		t.Fatalf("expected updated libraries len=2 id=gb-2, got len=%d id=%q", libCount, addedID)
	}

	// Verify Rooms interface satisfaction and paired-kit isolation.
	var _ rooms.CatalogFolderOnboarding = adapter
	pairedApp := &App{
		client:  &Client{Client: hostclient.NewClient(srv.URL, srv.Client()), paired: true},
		results: make(chan workResult, 8),
	}
	pairedApp.configureCatalogService(Options{
		PrefsPath:                filepath.Join(t.TempDir(), "tenfoot.json"),
		CatalogSourcesPath:       sourcesPath,
		CatalogCacheDir:          filepath.Join(t.TempDir(), "cache-paired"),
		RoomsDir:                 t.TempDir(),
		ThemesDir:                t.TempDir(),
		CatalogFolderSearchRoots: []string{driveRoot},
	})
	if pairedApp.catalogClose != nil {
		defer pairedApp.catalogClose()
	}
	pairedSnap, err := pairedApp.catalogSvc.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("paired Snapshot: %v", err)
	}
	if pairedSnap.CanOnboardFolders {
		t.Fatal("expected CanOnboardFolders == false in paired-kit mode")
	}
}
