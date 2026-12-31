package tenfoot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

func waitCoreLibrary(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(testwait.Timeout)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		busy := a.coreLibrary.Busy
		a.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("library request stalled")
}

func TestInstalledSetupUsesPlainSystemNameWithoutChangingPackageChoice(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	decorated := "FES ZX Spectrum +2A/+3 1.2.3 · " + pkg[:8]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/core-entries":
			json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
		case "/api/v1/core-packages":
			json.NewEncoder(w).Encode(map[string]any{"packages": []any{}})
		case "/api/v1/core-packages/" + pkg:
			json.NewEncoder(w).Encode(map[string]any{"package_id": pkg, "descriptor": map[string]any{
				"core": map[string]string{"id": "fes.spectrum-plus3", "name": "FES ZX Spectrum +2A/+3"},
				"abi":  map[string]any{"id": "fes.computer", "major": 1},
			}})
		case "/api/v1/core-packages/" + pkg + "/media-capabilities":
			json.NewEncoder(w).Encode(map[string]any{"package_id": pkg, "media": []any{}})
		default:
			t.Errorf("setup renamed or mutated an artifact: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	ref := hostclient.CoreReference{CoreID: "fes.spectrum-plus3", PackageID: pkg}
	app.coreLibrary = coreLibraryState{Open: true, Online: true, InstalledSetup: true, FilterCoreID: ref.CoreID,
		Cores: []hostclient.AvailableCore{{CoreReference: ref, Label: decorated, ArtifactState: "installed"}}}
	app.mu.Lock()
	rows := app.coreLibraryRowsLocked()
	if len(rows) != 3 || !strings.Contains(rows[2].Name, decorated) || app.coreLibrarySnapshotLocked().Title != "ZX Spectrum +3" {
		t.Fatalf("version selector or model heading lost identity: rows=%+v title=%q", rows, app.coreLibrarySnapshotLocked().Title)
	}
	app.coreLibrary.Index = 2
	app.handleCoreLibraryLocked(CmdSelect)
	app.mu.Unlock()
	waitCoreLibrary(t, app)
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.coreLibrary.Setup == nil || app.coreLibrary.Ref.PackageID != pkg || app.coreLibrary.Title != "ZX Spectrum +3" || app.coreLibrarySnapshotLocked().Title != "Set up ZX Spectrum +3" {
		t.Fatalf("decorated package label became the setup title: %+v", app.coreLibrary)
	}
}

func TestCoreLibraryBusyActionReportsThatItWasNotStarted(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	var started atomic.Bool
	a.mu.Lock()
	a.coreLibrary.Busy = true
	a.coreLibraryAsyncLocked(func(context.Context) error {
		started.Store(true)
		return nil
	}, func() {})
	status := a.coreLibrary.Status
	a.mu.Unlock()
	if started.Load() || status != "Please wait for the current library action to finish." {
		t.Fatalf("busy action started=%v status=%q", started.Load(), status)
	}
}

func TestCoreLibraryInstallAndOfflineBrowse(t *testing.T) {
	var installed, offline atomic.Bool
	var posts atomic.Int32
	pid := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			http.Error(w, "offline", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/core-catalog":
			state := "available"
			if installed.Load() {
				state = "installed"
			}
			json.NewEncoder(w).Encode(map[string]any{"cores": []any{map[string]any{"source_id": "pub", "library_source_id": "library", "core_id": "fes.sms", "package_id": pid, "label": "SMS", "standing": "supported", "artifact_state": state}}})
		case "/api/v1/core-catalog/install":
			posts.Add(1)
			installed.Store(true)
			json.NewEncoder(w).Encode(map[string]string{"package_id": pid})
		case "/api/v1/core-catalog/fes.sms/setup":
			json.NewEncoder(w).Encode(map[string]any{"source_id": "pub", "library_source_id": "library", "core_id": "fes.sms", "package_id": pid, "roms": []any{map[string]any{"id": "cart", "role": "cartridge", "source_size": 32768, "binding": "entry"}}})
		case "/api/v1/games":
			// The install reloads the catalog: the core's entries are playable now.
			json.NewEncoder(w).Encode(map[string]any{"games": []any{}})
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.Error(w, "unexpected", 500)
		}
	}))
	defer server.Close()
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	// SMS and Coleco are held back from the v1 release.
	a.SetAllCores(true)
	a.mu.Lock()
	a.openCoreLibraryLocked()
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	if !a.coreLibrary.Online || len(a.coreLibrary.Cores) != 1 {
		t.Fatal("catalog missing")
	}
	a.coreLibrary.Index = 1
	a.handleCoreLibraryLocked(CmdSelect)
	a.handleCoreLibraryLocked(CmdSelect)
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	if !installed.Load() || posts.Load() != 1 || a.coreLibrary.Setup == nil {
		t.Fatal("install/setup failed")
	}
	a.mu.Unlock()
	a.HandleCommand(CmdBack, time.Now())
	a.HandleCommand(CmdDown, time.Now())
	a.HandleCommand(CmdSelect, time.Now())
	waitCoreLibrary(t, a)
	a.mu.Lock()
	if a.coreLibrary.Setup == nil {
		t.Fatal("installed system asks for a redundant install")
	}
	a.mu.Unlock()
	offline.Store(true)
	a.mu.Lock()
	a.refreshCoreLibraryLocked()
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.coreLibrary.Online || len(a.coreLibrary.Cores) != 1 {
		t.Fatal("offline browse lost")
	}
	a.handleCoreLibraryLocked(CmdSelect)
	if posts.Load() != 1 {
		t.Fatal("offline write")
	}
}

func TestCoreLibraryVideoInventoryErrorBlocksInstall(t *testing.T) {
	posts := 0
	pid := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/core-catalog":
			json.NewEncoder(w).Encode(map[string]any{"cores": []any{map[string]any{
				"source_id": "pub", "library_source_id": "library", "core_id": "fes.coleco",
				"package_id": pid, "label": "Coleco", "standing": "supported", "artifact_state": "available",
				"video_inventory_error": "video part inventory is unavailable",
			}}})
		case "/api/v1/core-catalog/install":
			posts++
			http.Error(w, "inventory", 500)
		default:
			http.Error(w, "unexpected", 500)
		}
	}))
	defer server.Close()
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	// SMS and Coleco are held back from the v1 release.
	a.SetAllCores(true)
	a.mu.Lock()
	a.openCoreLibraryLocked()
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.coreLibrary.Cores) != 1 || a.coreLibrary.Cores[0].VideoInventoryError == "" {
		t.Fatalf("inventory error dropped: %+v", a.coreLibrary.Cores)
	}
	rows := a.coreLibraryRowsLocked()
	if len(rows) < 2 || !strings.Contains(rows[1].Name, "video part inventory is unavailable") {
		t.Fatalf("row label %q", rows[1].Name)
	}
	a.coreLibrary.Index = 1
	a.handleCoreLibraryLocked(CmdSelect)
	if a.coreLibrary.Ref != nil || posts != 0 || a.coreLibrary.Status != "video part inventory is unavailable" {
		t.Fatalf("install offered ref=%v posts=%d status=%q", a.coreLibrary.Ref, posts, a.coreLibrary.Status)
	}
}

func TestCoreLibraryROMCreationKeepsSourceAndDoesNotLaunch(t *testing.T) {
	const pid = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const mid = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var mu sync.Mutex
	var created hostclient.CoreSetupRequest
	imports := 0
	creates := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/core-media":
			imports++
			if r.ContentLength != 16384 {
				t.Errorf("bad size %d", r.ContentLength)
			}
			io.Copy(io.Discard, r.Body)
			json.NewEncoder(w).Encode(map[string]any{"media_id": mid, "size": 16384})
		case "/api/v1/core-catalog/entries":
			creates++
			json.NewDecoder(r.Body).Decode(&created)
			json.NewEncoder(w).Encode(map[string]any{"source_id": "library", "publication_source_id": "pub", "entry": map[string]any{"game_id": "synthetic-sg", "core_id": "fes.sg1000", "package_id": pid, "title": "Synthetic"}})
		case "/api/v1/games":
			json.NewEncoder(w).Encode(map[string]any{"games": []any{}})
		default:
			t.Errorf("unexpected/lifecycle request %s", r.URL.Path)
			http.Error(w, "unexpected", 500)
		}
	}))
	defer server.Close()
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.ctx = context.Background()
	ref := hostclient.CoreReference{LibrarySourceID: "library", SourceID: "pub", CoreID: "fes.sg1000", PackageID: pid}
	a.coreLibrary = coreLibraryState{Open: true, Online: true, Ref: &ref, Setup: &hostclient.CoreSetup{CoreReference: ref, ROMs: []hostclient.SetupROM{{ID: "cart", Role: "cartridge", SourceSize: 16384, Binding: "entry"}}}, ROMs: map[string]string{}, Title: "Synthetic", PickID: "rom:cart"}
	dir := t.TempDir()
	small := filepath.Join(dir, "small.bin")
	cart := filepath.Join(dir, "cart.sg")
	os.WriteFile(small, make([]byte, 16), 0600)
	os.WriteFile(cart, make([]byte, 16384), 0600)
	a.mu.Lock()
	a.importCoreLibraryFileLocked(small)
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	mu.Lock()
	if imports != 0 {
		t.Fatal("wrong size uploaded")
	}
	mu.Unlock()
	a.mu.Lock()
	a.importCoreLibraryFileLocked(cart)
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	a.mu.Lock()
	if a.coreLibrary.ROMs["cart"] != mid {
		t.Fatal("ROM not selected")
	}
	a.createCoreLibraryGameLocked()
	a.mu.Unlock()
	waitCoreLibrary(t, a)
	mu.Lock()
	defer mu.Unlock()
	if creates != 1 || created.LibrarySourceID != "library" || created.SourceID != "pub" || created.ROMs["cart"] != mid {
		t.Fatalf("lost source/media identity: %+v", created)
	}
}

func TestCoreLibraryRequiresEachNamedROM(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	ref := hostclient.CoreReference{}
	a.coreLibrary = coreLibraryState{Open: true, Online: true, Ref: &ref, Setup: &hostclient.CoreSetup{ROMs: []hostclient.SetupROM{
		{ID: "coleco-bios", Role: "firmware", SourceSize: 8192, Binding: "entry"},
		{ID: "coleco-cart", Role: "cartridge", SourceSize: 16384, Binding: "entry"},
	}}, ROMs: map[string]string{"coleco-bios": "selected"}, Title: "Game"}
	rows := a.coreLibraryRowsLocked()
	if len(rows) < 2 || rows[0].Kind != "rom:coleco-bios" || rows[1].Kind != "rom:coleco-cart" {
		t.Fatalf("named ROM rows: %+v", rows)
	}
	a.createCoreLibraryGameLocked()
	if a.coreLibrary.Busy || a.coreLibrary.Status != "Choose coleco-cart" {
		t.Fatalf("missing cartridge not blocked: %q", a.coreLibrary.Status)
	}
}

func TestCoreLibraryInstalledCreationReportsOnlyTheAddedSetup(t *testing.T) {
	const pkg = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, mediaID := range []string{"", strings.Repeat("b", 64)} {
		name := "without media"
		if mediaID != "" {
			name = "with media"
		}
		t.Run(name, func(t *testing.T) {
			var creates atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/library/core-entries":
					if r.Method == http.MethodGet {
						json.NewEncoder(w).Encode(map[string]any{"entries": []any{}})
						return
					}
					var req struct {
						Title     string                 `json:"title"`
						PackageID string                 `json:"package_id"`
						Media     []hostclient.SlotMedia `json:"media"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					if req.PackageID != pkg || req.Title != "My setup" || (mediaID == "" && len(req.Media) != 0) || (mediaID != "" && (len(req.Media) != 1 || req.Media[0].MediaID != mediaID || req.Media[0].Role == "")) {
						t.Errorf("creation lost selections: %+v", req)
					}
					creates.Add(1)
					entry := hostclient.CoreEntry{GameID: "my-setup", CoreID: "fes.pong", Title: req.Title, PackageID: req.PackageID, Media: req.Media}
					w.WriteHeader(http.StatusCreated)
					json.NewEncoder(w).Encode(entry)
				case "/api/v1/core-packages":
					json.NewEncoder(w).Encode(map[string]any{"packages": []any{}})
				case "/api/v1/games":
					json.NewEncoder(w).Encode(map[string]any{"games": []any{}})
				default:
					t.Errorf("unexpected setup mutation or launch: %s %s", r.Method, r.URL.Path)
					http.Error(w, "unexpected", http.StatusNotFound)
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
			a.ctx = ctx
			ref := hostclient.CoreReference{CoreID: "fes.pong", PackageID: pkg}
			setup := hostclient.CoreSetup{CoreReference: ref, Descriptor: corepackage.Descriptor{ABI: corepackage.Contract{ID: "fes.simple-game", Major: 1}}}
			a.coreLibrary = coreLibraryState{Open: true, Online: true, InstalledSetup: true, Ref: &ref, Setup: &setup, Title: "My setup"}
			if mediaID != "" {
				a.coreLibrary.MediaByUnit = map[uint8]setupSlotSelection{0: {Unit: 0, Role: "blob", MediaID: mediaID}}
			}
			a.mu.Lock()
			a.createCoreLibraryGameLocked()
			a.mu.Unlock()
			waitCoreLibrary(t, a)
			a.mu.Lock()
			defer a.mu.Unlock()
			if creates.Load() != 1 || a.coreLibrary.Status != "Setup added to the library." {
				t.Fatalf("misleading creation result: creates=%d status=%q", creates.Load(), a.coreLibrary.Status)
			}
		})
	}
}

func TestCoreLibraryNavigationOwnsInputAndPointer(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	a.coreLibrary = coreLibraryState{Open: true, Online: true, Cores: []hostclient.AvailableCore{{CoreReference: hostclient.CoreReference{CoreID: "fes.c64"}, Label: "C64"}}}
	a.HandleCommand(CmdDown, time.Now())
	if a.Snapshot().CoreLibrary.Index != 1 {
		t.Fatal("pad did not navigate systems")
	}
	snap := a.Snapshot()
	overlay := snap
	overlay.FirmwarePicker = snap.CoreLibrary
	panel, ok := firmwarePickerPanel(overlay)
	if !ok {
		t.Fatal("overlay not visible")
	}
	hit := HitTest(snap, panel.X+24, panel.rowY(0)+8)
	if hit.Kind != PointerCoreLibrary || hit.Index != 0 {
		t.Fatalf("pointer escaped overlay: %+v", hit)
	}
	a.mu.Lock()
	a.settingsOSKKind = settingsOSKCoreTitle
	a.settingsOSKField.Buffer = "Named"
	a.mu.Unlock()
	a.HandleCommand(CmdTab, time.Now())
	if a.Snapshot().OSK.Open || a.coreLibrary.Title != "Named" {
		t.Fatal("pad OSK did not submit title")
	}
	a.HandleCommand(CmdBack, time.Now())
	if a.Snapshot().CoreLibrary.Open {
		t.Fatal("back did not dismiss systems")
	}
}

func TestCoreLibraryPendingRequestAllowsCancel(t *testing.T) {
	entered := make(chan struct{})
	cancelled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done(); close(cancelled) }))
	defer server.Close()
	a := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	a.mu.Lock()
	a.openCoreLibraryLocked()
	a.mu.Unlock()
	<-entered
	a.HandleCommand(CmdSelect, time.Now())
	if !a.Snapshot().CoreLibrary.Busy {
		t.Fatal("select interrupted pending request")
	}
	a.HandleCommand(CmdBack, time.Now())
	if a.Snapshot().CoreLibrary.Open {
		t.Fatal("Back did not dismiss pending overlay")
	}
	select {
	case <-cancelled:
	case <-time.After(testwait.Timeout):
		t.Fatal("request context not cancelled")
	}
}

func TestCoreLibraryRowsCarryCatalogIdentity(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	a.coreLibrary.Cores = []hostclient.AvailableCore{{CoreReference: hostclient.CoreReference{CoreID: "fes.spectrum", PackageID: "a"}, Label: "same"}, {CoreReference: hostclient.CoreReference{CoreID: "fes.c64", PackageID: "b"}, Label: "same"}}
	rows := a.coreLibraryRowsLocked()
	if rows[1].Core == nil || rows[2].Core == nil || rows[1].Core.CoreID != "fes.spectrum" || rows[2].Core.CoreID != "fes.c64" {
		t.Fatalf("row identities lost: %#v", rows)
	}
}

func TestCoreLibraryRequiresStartupBlob(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	setup := &hostclient.CoreSetup{}
	if err := json.Unmarshal([]byte(`{"abi":{"id":"fes.application","major":1,"minor":0},"interfaces":[{"id":"fes.media.blob","major":1,"minor":0,"required":true}]}`), &setup.Descriptor); err != nil {
		t.Fatal(err)
	}
	a.coreLibrary = coreLibraryState{Open: true, Online: true, Title: "requires blob", Ref: &hostclient.CoreReference{}, Setup: setup}
	a.createCoreLibraryGameLocked()
	if a.coreLibrary.Busy || a.coreLibrary.Status != "Choose required blob media." {
		t.Fatalf("required blob not blocked: %#v", a.coreLibrary)
	}
}

func TestSystemsSettingsHint(t *testing.T) {
	a := newTestApp(nil, 1280, 720)
	a.settingsSection = settingsSectionUpdates
	for i, row := range a.settingsRowsLocked() {
		if row.ID == "systems" {
			a.settingsIndex = i
			if hint := a.settingsHintLocked(); !strings.Contains(hint, "browse systems") {
				t.Fatalf("hint = %q", hint)
			}
			return
		}
	}
	t.Fatal("systems settings row missing")
}

// An FES has no published core list of its own: it offers no page that
// reads one, and points to Get More instead.
func TestKitHostOffersNoPublishedSystems(t *testing.T) {
	for _, kit := range []bool{false, true} {
		a := newTestApp(nil, 1280, 720)
		a.kitHost = kit
		systems := false
		for _, row := range a.settingsUpdatesRowsLocked() {
			systems = systems || row.ID == "systems"
		}
		a.coreLibrary = coreLibraryState{Open: true, Online: true, InstalledSetup: true, FilterCoreID: "fes.atari-st"}
		published := false
		for _, row := range a.coreLibraryRowsLocked() {
			published = published || row.Kind == "published"
		}
		if systems == kit || published == kit {
			t.Errorf("kitHost %v: installed cores row %v, published systems row %v", kit, systems, published)
		}
	}
}

func TestCoreLibraryErrorsReadAsWords(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{hostclient.APIStatusError(400, []byte(`{"error":{"code":"UNSUPPORTED_OPERATION","message":"requested operation is unsupported"}}`)), "This isn't available here."},
		{hostclient.APIStatusError(503, []byte(`{"error":{"code":"CORE_PACKAGE_STORE_UNAVAILABLE","message":"core package storage is unavailable"}}`)), "Core package storage is unavailable"},
		{hostclient.APIStatusError(502, nil), "The library didn't answer. Please retry."},
		{context.DeadlineExceeded, context.DeadlineExceeded.Error()},
	} {
		if got := coreLibraryErrorText(tc.err); got != tc.want {
			t.Errorf("%v = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestNDSSystemsOpensHomeInsteadOfCreatingEmptyGame(t *testing.T) {
	for _, mode := range []string{"install", "installed"} {
		t.Run(mode, func(t *testing.T) {
			var installs atomic.Int32
			pkg := strings.Repeat("a", 64)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/core-catalog/install":
					installs.Add(1)
					json.NewEncoder(w).Encode(map[string]string{"package_id": pkg})
				case "/api/v1/core-catalog/fes.nds/setup":
					json.NewEncoder(w).Encode(map[string]any{
						"source_id": "pub", "library_source_id": "library", "core_id": "fes.nds", "package_id": pkg,
						"descriptor": map[string]any{
							"format": 2,
							"core":   map[string]any{"id": "fes.nds", "name": "Nintendo DS", "version": "1.0"},
							"target": map[string]any{"platform": "de25_nano", "programming_profile": protocol.NDSProfile},
							"abi":    map[string]any{"id": protocol.ComputerABIID, "major": 1, "minor": 0},
							"interfaces": []any{
								map[string]any{"id": protocol.NDSLoaderInterface, "major": 1, "minor": 0, "required": true},
								map[string]any{"id": "fes.memory.hps-ddr", "major": 1, "minor": 0, "required": true},
								map[string]any{"id": "fes.fabric.de25-hps-window", "major": 1, "minor": 0, "required": true},
								map[string]any{"id": "fes.capture.de25-native", "major": 1, "minor": 0, "required": false},
							},
						},
					})
				case "/api/v1/debug/ui-events":
					w.WriteHeader(http.StatusNoContent)
				case "/api/v1/games":
					json.NewEncoder(w).Encode(map[string]any{"games": []any{}})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			client := NewClient(server.URL, server.Client())
			client.paired = mode == "installed"
			a := newTestApp(client, 1280, 720)
			a.SetAllCores(true)
			root := t.TempDir()
			home := installedTestRoom(t, root, "ds-home", "DS home", "function draw() gfx.text('Home',1,1) end")
			a.SetRooms(rooms.NewIndex([]rooms.Pack{home}), root)
			a.SetHomeRoom("ds-home")
			t.Cleanup(func() { a.mu.Lock(); defer a.mu.Unlock(); a.closeAllRoomsLocked() })
			state := "installed"
			if mode == "install" {
				state = "available"
			}
			ref := hostclient.CoreReference{SourceID: "pub", LibrarySourceID: "library", CoreID: "fes.nds", PackageID: pkg}
			a.mu.Lock()
			a.coreLibrary = coreLibraryState{Open: true, Online: true, Index: 1,
				Cores: []hostclient.AvailableCore{{CoreReference: ref, Label: "Nintendo DS", ArtifactState: state}}}
			a.handleCoreLibraryLocked(CmdSelect)
			if mode == "install" {
				a.handleCoreLibraryLocked(CmdSelect)
			}
			a.mu.Unlock()
			waitCoreLibrary(t, a)
			a.mu.Lock()
			defer a.mu.Unlock()
			snap := a.coreLibrarySnapshotLocked()
			hint := "paired launcher"
			if client.paired {
				hint = "Set up DS"
			}
			if len(snap.Rows) != 1 || snap.Rows[0].Name != "Go to Home" || !strings.Contains(snap.Status, hint) ||
				!strings.Contains(snap.Status, ".nds") || a.coreLibrary.Cores[0].ArtifactState != "installed" {
				t.Fatalf("DS setup after %s: %+v", mode, snap)
			}
			if (mode == "install" && installs.Load() != 1) || (mode == "installed" && installs.Load() != 0) {
				t.Fatal("wrong number of installs", installs.Load())
			}
			a.handleCoreLibraryLocked(CmdSelect)
			if a.coreLibrary.Open || a.coreLibrary.Busy || a.room == nil || a.room.ID() != "ds-home" {
				t.Fatalf("expected Home after DS setup, got %q", a.status)
			}
		})
	}
}
