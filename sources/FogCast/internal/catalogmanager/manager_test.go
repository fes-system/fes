package catalogmanager

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/catalogmanager/kitinstaller"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/kitpackages"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

func buildRoomZip(t *testing.T, id, title string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"room.toml": "id = \"" + id + "\"\ntitle = \"" + title + "\"\nauthor = \"FogCast\"\ndescription = \"Test room\"\nversion = 1\nmain = \"main.lua\"\n",
		"main.lua":  "function draw() gfx.clear(\"#101018\") end\n",
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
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

func buildFCoreFixture(t *testing.T, coreID string, payload []byte) ([]byte, corepackage.Inspection, string) {
	t.Helper()
	return buildFCoreFixtureForPlatform(t, coreID, "de10_nano", "5CSEBA6U23I7", "fes-gp-v1", payload)
}

func buildFCoreFixtureForPlatform(t *testing.T, coreID, platform, device, profile string, payload []byte) ([]byte, corepackage.Inspection, string) {
	t.Helper()
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	recipeSum := sha256.Sum256([]byte(coreID))
	desc := corepackage.Descriptor{
		Format: 2,
		Core: corepackage.Core{
			ID:          coreID,
			Name:        "Pong",
			Description: "FES test core",
			Version:     "1.0.0",
			System:      "pong",
		},
		Target: corepackage.Target{
			Platform:           platform,
			Device:             device,
			ProgrammingProfile: profile,
		},
		Payload: corepackage.Payload{File: "core.rbf", Size: int64(len(payload)), SHA256: hexSum},
		ABI:     corepackage.Contract{ID: "fes.application", Major: 1, Minor: 0},
		Interfaces: []corepackage.Interface{
			{ID: "fes.gamepad", Major: 1, Minor: 0, Required: true},
		},
		Build: corepackage.Build{
			ID:           hexSum[:32],
			Repository:   "https://github.com/DeanoC/fes",
			Revision:     "0123456789abcdef0123456789abcdef01234567",
			RecipeSHA256: hex.EncodeToString(recipeSum[:]),
			Toolchain:    "test-toolchain",
		},
	}
	archive, ins, err := corepackage.BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	archSum := sha256.Sum256(archive)
	return archive, ins, hex.EncodeToString(archSum[:])
}

func waitForJob(t *testing.T, m *Manager, id string) JobSnapshot {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := m.Job(id)
		if !ok {
			t.Fatalf("missing job %s", id)
		}
		if snap.Phase == PhaseReady || snap.Phase == PhaseFailed || snap.Phase == PhaseCanceled {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap, _ := m.Job(id)
	t.Fatalf("timed out waiting for job %s (last phase=%s err=%s)", id, snap.Phase, snap.Error)
	return JobSnapshot{}
}

func TestManagerEndToEndCoresRoomsThemesAndCancel(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	fcoreBytes, fcoreIns, fcoreSHA := buildFCoreFixture(t, "fes.pong", []byte("pong-rbf"))
	gbRBF := bytes.Repeat([]byte{0x47, 0x42, 0x11, 0x22}, 256)
	gbSum := sha256.Sum256(gbRBF)
	gbSHA := hex.EncodeToString(gbSum[:])

	roomBytes, roomSHA := buildRoomZip(t, "example.console", "Console Shelf")
	themeBytes := []byte(`{"name":"Paper Light","background":"#f4f0e8","highlight":"#235a46"}`)
	themeSum := sha256.Sum256(themeBytes)
	themeSHA := hex.EncodeToString(themeSum[:])

	slowGate := make(chan struct{})
	var rawIdx []byte
	var sig string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write(rawIdx)
		case "/index.json.sig":
			_, _ = w.Write([]byte(sig))
		case "/blobs/pong.fcore":
			_, _ = w.Write(fcoreBytes)
		case "/upstream/Gameboy.rbf":
			_, _ = w.Write(gbRBF)
		case "/blobs/slow.rbf":
			select {
			case <-slowGate:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write(gbRBF)
		case "/blobs/console.zip":
			_, _ = w.Write(roomBytes)
		case "/blobs/paper-light.json":
			_, _ = w.Write(themeBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL := srv.URL

	idx := corecatalog.IndexV2{
		SchemaVersion: 2,
		PublisherID:   "org.fes.official",
		Channel:       "stable",
		PublishedAt:   "2026-11-29T22:00:00Z",
		Cores: []corecatalog.CoreV2{
			{
				CoreID:    "fes.pong",
				System:    "pong",
				FamilyID:  "pong",
				Label:     "Pong",
				CoreClass: corecatalog.ClassConsole,
				Origin:    corecatalog.OriginFESNative,
				Standing:  corecatalog.StandingTier1,
				Version:   "1.0.0",
				License:   "MIT",
				Compatibility: corecatalog.CompatibilityV2{
					Platform:           "de10_nano",
					ProgrammingProfile: "fes-gp-v1",
					ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
					RequiredInterfaces: []corecatalog.InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
				},
				MediaProfile: corecatalog.MediaProfileV2{RequiresMedia: false},
				Artifact: corecatalog.ArtifactV2{
					Kind:      corecatalog.ArtifactFCore,
					URL:       "blobs/pong.fcore",
					SHA256:    fcoreSHA,
					Size:      int64(len(fcoreBytes)),
					PackageID: fcoreIns.PackageID,
				},
			},
			{
				CoreID:    "mister.gameboy",
				System:    "gb",
				FamilyID:  "gb",
				Label:     "Game Boy",
				CoreClass: corecatalog.ClassHandheld,
				Origin:    corecatalog.OriginMiSTerRBF,
				Standing:  corecatalog.StandingSupported,
				Version:   "2026.6.3",
				License:   "GPL-2.0-or-later",
				Compatibility: corecatalog.CompatibilityV2{
					Platform:           "de10_nano",
					ProgrammingProfile: "mister-gameboy-v1",
					ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
					RequiredInterfaces: []corecatalog.InterfaceContract{{ID: "fes.gamepad", Major: 1, Minor: 0}},
				},
				MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".gb"}, RequiresMedia: true, SupportsSaves: true},
				Artifact: corecatalog.ArtifactV2{
					Kind:            corecatalog.ArtifactMiSTerRBFRecipe,
					UpstreamURL:     srvURL + "/upstream/Gameboy.rbf",
					RBFSHA256:       gbSHA,
					RBFSize:         int64(len(gbRBF)),
					TargetDevice:    "5CSEBA6U23I7",
					BuildRepository: "https://github.com/MiSTer-devel/Gameboy_MiSTer",
					BuildRevision:   "fcc79c8772bb5d29996f6ebf6947b1809acd4732",
					Toolchain:       "upstream published RBF 2026.6.3",
				},
			},
		},
		Rooms: []corecatalog.RoomV2{{
			ID:          "example.console",
			Title:       "Console Shelf",
			Author:      "FogCast",
			Version:     "1.0.0",
			MinUIAPI:    1,
			Description: "Console game shelf",
			URL:         "blobs/console.zip",
			SHA256:      roomSHA,
			Size:        int64(len(roomBytes)),
		}},
		Themes: []corecatalog.ThemeV2{{
			ID:          "paper-light",
			Title:       "Paper Light",
			Author:      "FogCast",
			Version:     "1.0.0",
			MinUIAPI:    1,
			Description: "Warm paper theme",
			URL:         "blobs/paper-light.json?token=test#fragment",
			SHA256:      themeSHA,
			Size:        int64(len(themeBytes)),
		}},
	}
	rawIdx, err = json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	sig, err = corecatalog.SignIndexV2(rawIdx, priv)
	if err != nil {
		t.Fatal(err)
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
	roomsDir := filepath.Join(tmpBase, "rooms")
	themesDir := filepath.Join(tmpBase, "themes")
	coreInfo := coreinfo.New(filepath.Join(tmpBase, "core-info"))

	mgr, err := New(Config{
		Remote: &corecatalog.RemoteClient{
			HTTPClient: srv.Client(),
			CacheDir:   filepath.Join(tmpBase, "cache"),
		},
		Cores:     kitinstaller.KitStoreInstaller{Store: kitStore},
		CoreInfo:  coreInfo,
		RoomsDir:  roomsDir,
		ThemesDir: themesDir,
		Sources: []corecatalog.Source{{
			ID:        "official",
			Label:     "FES Official",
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

	states := mgr.RefreshSources(context.Background())
	if len(states) != 1 || states[0].Error != "" || states[0].Index == nil {
		t.Fatalf("RefreshSources = %+v", states)
	}
	loadedIdx, ok := mgr.IndexFor("official")
	if !ok || len(loadedIdx.Cores) != 2 {
		t.Fatalf("IndexFor(official) = %v", ok)
	}

	// 1. Sealed .fcore install.
	jCore, err := mgr.EnqueueCore("official", loadedIdx.Cores[0], true)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, jCore.ID); snap.Phase != PhaseReady || snap.PackageID != fcoreIns.PackageID {
		t.Fatalf("fcore job = %+v", snap)
	}
	recorded, ok, err := coreInfo.Get(loadedIdx.Cores[0].CoreID)
	if err != nil || !ok || recorded.SourceID != "official" || recorded.PackageID != fcoreIns.PackageID || recorded.Core.Label != loadedIdx.Cores[0].Label {
		t.Fatalf("recorded catalog entry = %+v, %v, %v", recorded, ok, err)
	}

	// 2. Local RBF match -> wrap -> install.
	jLocal, err := mgr.EnqueueLocalRBF("de10_nano", gbRBF)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, jLocal.ID); snap.Phase != PhaseReady || snap.PackageID == "" {
		t.Fatalf("local rbf job = %+v", snap)
	}
	if recorded, ok, err := coreInfo.Get(loadedIdx.Cores[1].CoreID); err != nil || !ok || recorded.PackageID != waitForJob(t, mgr, jLocal.ID).PackageID {
		t.Fatalf("recorded local rbf catalog entry = %+v, %v, %v", recorded, ok, err)
	}

	sels, err := kitStore.Selections(context.Background())
	if err != nil || len(sels) != 2 {
		t.Fatalf("kitStore selections = %#v, %v", sels, err)
	}

	// 3. Room install.
	jRoom, err := mgr.EnqueueRoom("official", loadedIdx.Rooms[0])
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, jRoom.ID); snap.Phase != PhaseReady {
		t.Fatalf("room job = %+v", snap)
	}
	packs, err := rooms.LoadDir(roomsDir)
	if err != nil || len(packs) != 1 || packs[0].ID != "example.console" || !packs[0].Valid() {
		t.Fatalf("rooms.LoadDir = %#v, %v", packs, err)
	}

	// 4. Theme install.
	jTheme, err := mgr.EnqueueTheme("official", loadedIdx.Themes[0])
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, jTheme.ID); snap.Phase != PhaseReady {
		t.Fatalf("theme job = %+v", snap)
	}
	resolved, err := theme.ResolveWithDir(themesDir, "paper-light")
	if err != nil || resolved.Highlight != gfx.RGB(0x23, 0x5a, 0x46) {
		t.Fatalf("ResolveWithDir = %+v, %v", resolved, err)
	}

	// 5. Cancel a slow in-flight download cleanly.
	slowEntry := loadedIdx.Cores[1]
	slowEntry.CoreID = "mister.slowtest"
	slowEntry.Artifact.UpstreamURL = srv.URL + "/blobs/slow.rbf"
	jSlow, err := mgr.EnqueueCore("official", slowEntry, true)
	if err != nil {
		t.Fatal(err)
	}
	if !mgr.Cancel(jSlow.ID) {
		t.Fatal("expected Cancel to return true")
	}
	if snap := waitForJob(t, mgr, jSlow.ID); snap.Phase != PhaseCanceled {
		t.Fatalf("slow job after cancel = %+v, want PhaseCanceled", snap)
	}
	close(slowGate)

	if len(mgr.Jobs()) != 5 || strings.TrimSpace(mgr.Jobs()[0].ID) == "" {
		t.Fatalf("unexpected Jobs() list: %+v", mgr.Jobs())
	}
}

func TestManagerRetryResumesPartialThemeDownload(t *testing.T) {
	themeBytes := []byte(`{"name":"Paper Light","background":"#f4f0e8","highlight":"#235a46"}`)
	sum := sha256.Sum256(themeBytes)
	sha := hex.EncodeToString(sum[:])
	var requests atomic.Int64
	partialSent := make(chan struct{}, 1)
	rangeSeen := make(chan string, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(themeBytes)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(themeBytes[:20])
			w.(http.Flusher).Flush()
			partialSent <- struct{}{}
			<-r.Context().Done()
			return
		}

		rangeHeader := r.Header.Get("Range")
		rangeSeen <- rangeHeader
		var offset int
		if !strings.HasPrefix(rangeHeader, "bytes=") {
			http.Error(w, "retry did not resume", http.StatusBadRequest)
			return
		}
		if _, err := fmt.Sscanf(rangeHeader, "bytes=%d-", &offset); err != nil || offset <= 0 || offset >= len(themeBytes) {
			http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, len(themeBytes)-1, len(themeBytes)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(themeBytes[offset:])
	}))
	defer srv.Close()

	workDir := t.TempDir()
	mgr, err := New(Config{
		Remote:    &corecatalog.RemoteClient{HTTPClient: srv.Client()},
		ThemesDir: filepath.Join(t.TempDir(), "themes"),
		WorkDir:   workDir,
		Sources: []corecatalog.Source{{
			ID: "test", BaseURL: srv.URL, Channel: "stable", Enabled: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	themeEntry := corecatalog.ThemeV2{
		ID: "paper-light", Title: "Paper Light", URL: "paper-light.json",
		SHA256: sha, Size: int64(len(themeBytes)),
	}
	first, err := mgr.EnqueueTheme("test", themeEntry)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-partialSent:
	case <-time.After(5 * time.Second):
		t.Fatal("first download did not reach its partial response")
	}
	progressDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(progressDeadline) {
		if snap, ok := mgr.Job(first.ID); ok && snap.Downloaded >= 20 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if snap, _ := mgr.Job(first.ID); snap.Downloaded < 20 {
		t.Fatalf("first download progress = %d, want at least 20 bytes", snap.Downloaded)
	}
	if !mgr.Cancel(first.ID) {
		t.Fatal("expected partial theme download to cancel")
	}
	if canceled := waitForJob(t, mgr, first.ID); canceled.Phase != PhaseCanceled {
		t.Fatalf("first theme job = %+v, want canceled", canceled)
	}

	retry, err := mgr.EnqueueTheme("test", themeEntry)
	if err != nil {
		t.Fatal(err)
	}
	if ready := waitForJob(t, mgr, retry.ID); ready.Phase != PhaseReady {
		t.Fatalf("retried theme job = %+v, want ready", ready)
	}
	select {
	case got := <-rangeSeen:
		if got != "bytes=20-" {
			t.Fatalf("retry Range = %q, want bytes=20-", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("retry did not issue a range request")
	}
}

func TestManagerSetChannelSwitchesEndpointsAndClearsStaleIndex(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	makeSigned := func(channel, coreID, label string) ([]byte, string) {
		idx := corecatalog.IndexV2{
			SchemaVersion: corecatalog.SchemaVersionV2,
			PublisherID:   "org.fes.official",
			Channel:       channel,
			PublishedAt:   "2026-11-30T00:00:00Z",
			Cores: []corecatalog.CoreV2{{
				CoreID:    coreID,
				System:    "pong",
				FamilyID:  "pong",
				Label:     label,
				CoreClass: corecatalog.ClassConsole,
				Origin:    corecatalog.OriginFESNative,
				Standing:  corecatalog.StandingTier1,
				Version:   "1.0.0",
				License:   "MIT",
				Compatibility: corecatalog.CompatibilityV2{
					Platform:           "de10_nano",
					ProgrammingProfile: "fes-gp-v1",
					ABI:                corecatalog.ABIContract{ID: "fes.application", Major: 1, Minor: 0},
				},
				Artifact: corecatalog.ArtifactV2{
					Kind:      corecatalog.ArtifactFCore,
					URL:       "blobs/pong.fcore",
					SHA256:    strings.Repeat("a", 64),
					Size:      16,
					PackageID: strings.Repeat("b", 64),
				},
			}},
		}
		raw, _ := json.Marshal(idx)
		sig, signErr := corecatalog.SignIndexV2(raw, priv)
		if signErr != nil {
			t.Fatal(signErr)
		}
		return raw, sig
	}

	stableRaw, stableSig := makeSigned("stable", "fes.pong", "Pong Stable")
	nightlyRaw, nightlySig := makeSigned("nightly", "fes.pong", "Pong Nightly")
	serveBetaError := true
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stable/index.json":
			_, _ = w.Write(stableRaw)
		case "/stable/index.json.sig":
			_, _ = w.Write([]byte(stableSig))
		case "/nightly/index.json":
			_, _ = w.Write(nightlyRaw)
		case "/nightly/index.json.sig":
			_, _ = w.Write([]byte(nightlySig))
		case "/experimental/index.json":
			if serveBetaError {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr, err := New(Config{
		Remote: &corecatalog.RemoteClient{HTTPClient: srv.Client(), CacheDir: t.TempDir()},
		Sources: []corecatalog.Source{{
			ID:      "official",
			Label:   "FES",
			BaseURL: srv.URL + "/{channel}",
			ChannelURLs: map[string]string{
				"nightly": srv.URL + "/nightly",
			},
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

	st := mgr.RefreshSources(context.Background())
	if len(st) != 1 || st[0].Index == nil || st[0].Index.Cores[0].Label != "Pong Stable" {
		t.Fatalf("stable refresh = %+v", st)
	}

	mgr.SetChannel("nightly")
	if _, ok := mgr.IndexFor("official"); ok {
		t.Fatal("expected SetChannel to clear cached in-memory index immediately")
	}
	st = mgr.RefreshSources(context.Background())
	if len(st) != 1 || st[0].Index == nil || st[0].Index.Cores[0].Label != "Pong Nightly" {
		t.Fatalf("nightly refresh = %+v", st)
	}

	// Switch to failing channel: old nightly index must not reappear on refresh failure.
	mgr.SetChannel("experimental")
	st = mgr.RefreshSources(context.Background())
	if len(st) != 1 || st[0].Index != nil || st[0].Error == "" {
		t.Fatalf("failing experimental refresh = %+v, want nil Index and Error", st)
	}
}

type recordingVideoInstaller struct {
	calls int
	parts []corepackage.FactoryVideoPart
}

func (r *recordingVideoInstaller) InstallAndSelect(_ context.Context, _ string, _ []byte, _ corepackage.Inspection, videoParts []corepackage.FactoryVideoPart) error {
	r.calls++
	r.parts = append([]corepackage.FactoryVideoPart(nil), videoParts...)
	return nil
}

func TestManagerEnqueueCoreWithVideoPartsAndKitInstallerGuard(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		packed, err := os.ReadFile("../../../misteross/expansion/testdata/rom/" + name + ".gz")
		if err != nil {
			t.Fatal(err)
		}
		gr, err := gzip.NewReader(bytes.NewReader(packed))
		if err != nil {
			t.Fatal(err)
		}
		defer gr.Close()
		data, err := io.ReadAll(gr)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	payload, mapping, firmware := read("blank.rbf"), read("map.json"), read("ramp.rom")
	payloadSum, mapSum := sha256.Sum256(payload), sha256.Sum256(mapping)
	payloadSHA := hex.EncodeToString(payloadSum[:])
	manifest, err := os.ReadFile("../../corepackage/testdata/core-bundle-v3/manifests/valid-basic.toml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer("fes.simple-game", "fes.computer", "fes.pong", "fes.atari-st",
		"version = \"0.1.0\"", "version = \"0.1.0\"\nsystem = \"atari-st\"",
		"source_size = 1024", fmt.Sprintf("source_size = %d", len(firmware)),
		"\nsize = 12\n", fmt.Sprintf("\nsize = %d\n", len(payload)), "e7bbf8fe5ebdebeef7f2e70638a0a3494f22ab977e1506386010705a3d43adf1", payloadSHA,
		"\nsize = 72424\n", fmt.Sprintf("\nsize = %d\n", len(mapping)), "6dee28d88fbd574c21abc83e2b2a24ebc5c4685215cfd363ee122f6f01ba33fe", hex.EncodeToString(mapSum[:]),
	).Replace(string(manifest))
	text += "\n[[interfaces]]\nid = \"fes.expansion.atari-st-bus\"\nmajor = 1\nminor = 0\nrequired = false\n\n[[interfaces]]\nid = \"fes.fabric.video.raster-rgb888\"\nmajor = 1\nminor = 0\nrequired = false\n"

	var tarBuf bytes.Buffer
	for _, item := range []struct {
		name string
		data []byte
	}{{"manifest.toml", []byte(text)}, {"core.rbf", payload}, {"rom-map.json", mapping}} {
		h := make([]byte, 512)
		copy(h, item.name)
		copy(h[100:], "0000644\x00")
		copy(h[108:], "0000000\x00")
		copy(h[116:], "0000000\x00")
		copy(h[124:], fmt.Sprintf("%011o\x00", len(item.data)))
		copy(h[136:], "00000000000\x00")
		copy(h[148:], "        ")
		h[156] = '0'
		copy(h[257:], "ustar\x00")
		copy(h[263:], "00")
		sum := 0
		for _, v := range h {
			sum += int(v)
		}
		copy(h[148:], fmt.Sprintf("%06o\x00 ", sum))
		tarBuf.Write(h)
		tarBuf.Write(item.data)
		tarBuf.Write(make([]byte, (512-len(item.data)%512)%512))
	}
	tarBuf.Write(make([]byte, 1024))
	staged, err := corepackage.StageBytes(context.Background(), t.TempDir(), tarBuf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	fcoreBytes, err := corepackage.CanonicalArchive(staged.Directory)
	if err != nil {
		t.Fatal(err)
	}
	fcoreSum := sha256.Sum256(fcoreBytes)

	asset, err := expansion.NewAsset(expansion.Manifest{
		CartSHA256:     payloadSHA,
		CartSize:       int64(len(payload)),
		Device:         expansion.Device,
		Format:         1,
		Map:            expansion.AtariStVideoMap,
		RecipeSHA256:   strings.Repeat("a", 64),
		Revision:       strings.Repeat("c", 40),
		ShellBuildID:   staged.Descriptor.Build.ID,
		ShellPackageID: staged.PackageID,
		ShellSHA256:    payloadSHA,
		Slot:           expansion.VideoSlot,
		SlotMajor:      1,
	}, payload)
	if err != nil {
		t.Fatal(err)
	}
	var partBuf bytes.Buffer
	if err := asset.Write(&partBuf); err != nil {
		t.Fatal(err)
	}
	partBytes := partBuf.Bytes()
	partSum := sha256.Sum256(partBytes)
	ref := corepackage.FactoryVideoReference{
		Profile:       "direct",
		PartID:        asset.ID,
		ArchivePath:   "video/" + asset.ID + ".tar",
		ArchiveSHA256: hex.EncodeToString(partSum[:]),
		ArchiveSize:   int64(len(partBytes)),
	}

	var failPart bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/core.fcore":
			_, _ = w.Write(fcoreBytes)
		case "/" + ref.ArchivePath:
			if failPart {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(partBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	entry := corecatalog.CoreV2{
		CoreID:    staged.Descriptor.Core.ID,
		System:    "atari-st",
		FamilyID:  "atari-st",
		Label:     "Atari ST",
		CoreClass: corecatalog.ClassConsole,
		Origin:    corecatalog.OriginFESNative,
		Standing:  corecatalog.StandingTier1,
		Version:   staged.Descriptor.Core.Version,
		License:   "MIT",
		Compatibility: corecatalog.CompatibilityV2{
			Platform:           staged.Descriptor.Target.Platform,
			ProgrammingProfile: staged.Descriptor.Target.ProgrammingProfile,
			ABI:                corecatalog.ABIContract{ID: staged.Descriptor.ABI.ID, Major: staged.Descriptor.ABI.Major, Minor: staged.Descriptor.ABI.Minor},
			RequiredInterfaces: []corecatalog.InterfaceContract{
				{ID: "fes.gamepad", Major: 1, Minor: 0},
				{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0},
			},
		},
		Artifact: corecatalog.ArtifactV2{
			Kind:       corecatalog.ArtifactFCore,
			URL:        "core.fcore",
			SHA256:     hex.EncodeToString(fcoreSum[:]),
			Size:       int64(len(fcoreBytes)),
			PackageID:  staged.PackageID,
			VideoParts: []corepackage.FactoryVideoReference{ref},
		},
	}

	installer := &recordingVideoInstaller{}
	mgr, err := New(Config{
		Remote: &corecatalog.RemoteClient{HTTPClient: srv.Client(), CacheDir: t.TempDir()},
		Cores:  installer,
		Sources: []corecatalog.Source{{
			ID:        "official",
			BaseURL:   srv.URL,
			PublicKey: pub,
			Enabled:   true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	failPart = true
	jFail, err := mgr.EnqueueCore("official", entry, true)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, jFail.ID); snap.Phase != PhaseFailed {
		t.Fatalf("failed video part job phase = %s, want failed", snap.Phase)
	}
	if installer.calls != 0 {
		t.Fatalf("expected core installer not to be called when video part fails, got %d", installer.calls)
	}

	failPart = false
	jOK, err := mgr.EnqueueCore("official", entry, true)
	if err != nil {
		t.Fatal(err)
	}
	if snap := waitForJob(t, mgr, jOK.ID); snap.Phase != PhaseReady {
		t.Fatalf("video part job = %+v, want PhaseReady", snap)
	}
	if installer.calls != 1 || len(installer.parts) != 1 || installer.parts[0].Reference.PartID != ref.PartID {
		t.Fatalf("expected 1 video part passed to core installer, got calls=%d parts=%+v", installer.calls, installer.parts)
	}

	if err := (kitinstaller.KitStoreInstaller{}).InstallAndSelect(context.Background(), staged.Descriptor.Core.ID, fcoreBytes, corepackage.Inspection{PackageID: staged.PackageID}, installer.parts); err == nil {
		t.Fatal("expected KitStoreInstaller to reject non-empty video parts")
	}
}

func TestManagerRefreshSourcesDiscardsStaleResultOnConcurrentSetChannel(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idx := corecatalog.IndexV2{
		SchemaVersion: corecatalog.SchemaVersionV2,
		PublisherID:   "org.fes.official",
		Channel:       "stable",
		PublishedAt:   "2026-11-30T00:00:00Z",
	}
	rawIdx, _ := json.Marshal(idx)
	sig, err := corecatalog.SignIndexV2(rawIdx, priv)
	if err != nil {
		t.Fatal(err)
	}

	inFlight := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/stable/index.json":
			close(inFlight)
			<-release
			_, _ = w.Write(rawIdx)
		case "/stable/index.json.sig":
			_, _ = w.Write([]byte(sig))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr, err := New(Config{
		Remote: &corecatalog.RemoteClient{HTTPClient: srv.Client(), CacheDir: t.TempDir()},
		Sources: []corecatalog.Source{{
			ID:        "official",
			BaseURL:   srv.URL + "/{channel}",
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

	done := make(chan []SourceState, 1)
	go func() {
		done <- mgr.RefreshSources(context.Background())
	}()

	<-inFlight
	mgr.SetChannel("nightly")
	close(release)
	<-done

	sources := mgr.Sources()
	if len(sources) != 1 || sources[0].Source.Channel != "nightly" || sources[0].Index != nil {
		t.Fatalf("stale refresh overwrote SetChannel state: %+v", sources)
	}
}

func TestManagerEnqueueRoomRejectsMismatchedManifestID(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	roomsDir := filepath.Join(t.TempDir(), "rooms")
	existingDir := filepath.Join(t.TempDir(), "existing-room")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingDir, "room.toml"), []byte("id = \"other.room\"\ntitle = \"Original Other\"\nmain = \"main.lua\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(existingDir, "main.lua"), []byte("function init() end\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := rooms.Install(roomsDir, existingDir); err != nil {
		t.Fatal(err)
	}

	mismatchedBytes, mismatchedSHA := buildRoomZip(t, "other.room", "Hijacked Other")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/expected.zip":
			_, _ = w.Write(mismatchedBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr, err := New(Config{
		Remote:   &corecatalog.RemoteClient{HTTPClient: srv.Client()},
		RoomsDir: roomsDir,
		Sources:  []corecatalog.Source{{ID: "official", BaseURL: srv.URL, PublicKey: pub, Enabled: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	job, err := mgr.EnqueueRoom("official", corecatalog.RoomV2{
		ID:     "expected.room",
		Title:  "Expected Room",
		URL:    "expected.zip",
		SHA256: mismatchedSHA,
		Size:   int64(len(mismatchedBytes)),
	})
	if err != nil {
		t.Fatal(err)
	}
	done := waitForJob(t, mgr, job.ID)
	if done.Phase != PhaseFailed || !strings.Contains(done.Error, "expected.room") {
		t.Fatalf("mismatched room job = %+v, want PhaseFailed mentioning expected.room", done)
	}

	packs, err := rooms.LoadDir(roomsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) != 1 || packs[0].ID != "other.room" || packs[0].Title != "Original Other" {
		t.Fatalf("unexpected rooms state after rejected install: %+v", packs)
	}
}

func TestManagerAddToggleAndRemoveCustomSources(t *testing.T) {
	officialPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	customPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := New(Config{
		Sources: []corecatalog.Source{{
			ID:        corecatalog.OfficialSourceID,
			Label:     "FES Official",
			BaseURL:   "https://catalog.example.invalid/{channel}",
			Channel:   "stable",
			PublicKey: officialPub,
			Official:  true,
			Enabled:   true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	// Official protection & invalid inputs.
	if err := mgr.RemoveSource(corecatalog.OfficialSourceID); err == nil {
		t.Fatal("expected removing official source to fail")
	}
	if err := mgr.AddSource(corecatalog.Source{ID: corecatalog.OfficialSourceID, BaseURL: "https://evil.example", PublicKey: customPub, Enabled: true}); err == nil {
		t.Fatal("expected replacing official source ID to fail")
	}
	if err := mgr.AddSource(corecatalog.Source{ID: "bad key", BaseURL: "https://custom.example", PublicKey: customPub, Enabled: true}); err == nil {
		t.Fatal("expected invalid source ID to fail")
	}
	if err := mgr.AddSource(corecatalog.Source{ID: "custom.arcade", BaseURL: "https://custom.example", PublicKey: []byte("short"), Enabled: true}); err == nil {
		t.Fatal("expected short Ed25519 key to fail")
	}
	if err := mgr.AddSource(corecatalog.Source{ID: "insecure.arcade", BaseURL: "http://insecure.example/catalog", PublicKey: customPub, Enabled: true}); err == nil {
		t.Fatal("expected http:// source URL to fail")
	}
	if err := mgr.AddSource(corecatalog.Source{ID: "rel.arcade", BaseURL: "./relative/dir", PublicKey: customPub, Enabled: true}); err == nil {
		t.Fatal("expected relative directory source to fail")
	}

	// Custom source forces Official=false even if caller tries to set Official=true.
	if err := mgr.AddSource(corecatalog.Source{
		ID:        "custom.arcade",
		Label:     "Custom Arcade",
		BaseURL:   "https://custom.example/catalog",
		Channel:   "nightly",
		PublicKey: customPub,
		Official:  true,
		Enabled:   true,
	}); err != nil {
		t.Fatalf("AddSource(custom.arcade): %v", err)
	}
	if err := mgr.AddSource(corecatalog.Source{ID: "custom.arcade", BaseURL: "https://custom.example/catalog", PublicKey: customPub, Enabled: true}); err == nil {
		t.Fatal("expected duplicate source ID to fail")
	}
	sources := mgr.Sources()
	if len(sources) != 2 || sources[1].Source.Official || !sources[1].Source.Enabled {
		t.Fatalf("unexpected sources after AddSource: %+v", sources)
	}

	// Toggle enabled state and verify removal.
	if err := mgr.SetSourceEnabled("custom.arcade", false); err != nil {
		t.Fatalf("SetSourceEnabled(false): %v", err)
	}
	if sources := mgr.Sources(); sources[1].Source.Enabled {
		t.Fatalf("expected custom source disabled, got %+v", sources[1])
	}
	if err := mgr.SetSourceEnabled("missing.id", true); err == nil {
		t.Fatal("expected missing source toggle to fail")
	}
	if err := mgr.RemoveSource("custom.arcade"); err != nil {
		t.Fatalf("RemoveSource(custom.arcade): %v", err)
	}
	if sources := mgr.Sources(); len(sources) != 1 || sources[0].Source.ID != corecatalog.OfficialSourceID {
		t.Fatalf("expected only official source remaining, got %+v", sources)
	}
}

func TestManagerDeduplicatesActiveJobs(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	themeBytes := []byte("name = \"Paper\"\nbackground = \"#f4f0e8\"\nhighlight = \"#235a46\"\n")
	sum := sha256.Sum256(themeBytes)

	started := make(chan struct{})
	release := make(chan struct{})
	var downloads atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/paper.toml" {
			if downloads.Add(1) == 1 {
				close(started)
			}
			<-release
			_, _ = w.Write(themeBytes)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	mgr, err := New(Config{
		Remote: &corecatalog.RemoteClient{
			HTTPClient:     srv.Client(),
			BlobHTTPClient: srv.Client(),
			CacheDir:       filepath.Join(t.TempDir(), "cache"),
		},
		ThemesDir: filepath.Join(t.TempDir(), "themes"),
		WorkDir:   filepath.Join(t.TempDir(), "work"),
		Sources: []corecatalog.Source{{
			ID:        "custom.themes",
			Label:     "Custom Themes",
			BaseURL:   srv.URL,
			Channel:   "stable",
			PublicKey: pub,
			Enabled:   true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	th := corecatalog.ThemeV2{
		ID:     "paper",
		Title:  "Paper",
		URL:    "paper.toml",
		SHA256: hex.EncodeToString(sum[:]),
		Size:   int64(len(themeBytes)),
	}
	first, err := mgr.EnqueueTheme("custom.themes", th)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	dup, err := mgr.EnqueueTheme("custom.themes", th)
	if err != nil {
		t.Fatal(err)
	}
	if dup.ID != first.ID {
		t.Fatalf("expected active job deduplication to return %q, got %q", first.ID, dup.ID)
	}
	close(release)
	if ready := waitForJob(t, mgr, first.ID); ready.Phase != PhaseReady {
		t.Fatalf("job = %+v, want ready", ready)
	}
	if downloads.Load() != 1 {
		t.Fatalf("downloads = %d, want 1", downloads.Load())
	}
}
