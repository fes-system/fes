// SPDX-License-Identifier: GPL-3.0-or-later
package nativecatalog

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

type memFileStore struct {
	mu           sync.Mutex
	files        map[string][]byte
	failWriteSub string
	recordWrites int
}

func newMemFileStore() *memFileStore {
	return &memFileStore{files: map[string][]byte{}}
}

func (m *memFileStore) ReadFile(_ context.Context, rel string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[rel]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return bytes.Clone(b), nil
}

func (m *memFileStore) WriteFile(_ context.Context, rel string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failWriteSub != "" && strings.Contains(rel, m.failWriteSub) {
		return fs.ErrPermission
	}
	if rel == coreRecordsRelPath {
		m.recordWrites++
	}
	m.files[rel] = bytes.Clone(data)
	return nil
}

func (m *memFileStore) RemoveFile(_ context.Context, rel string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, rel)
	return nil
}

func (m *memFileStore) RemoveAll(_ context.Context, relDir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	prefix := strings.TrimSuffix(relDir, "/") + "/"
	for k := range m.files {
		if k == relDir || strings.HasPrefix(k, prefix) {
			delete(m.files, k)
		}
	}
	return nil
}

func (m *memFileStore) Rename(_ context.Context, oldPath, newPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	oldPrefix := strings.TrimSuffix(oldPath, "/") + "/"
	newPrefix := strings.TrimSuffix(newPath, "/") + "/"
	moved := false
	keys := make([]string, 0, len(m.files))
	for k := range m.files {
		if k == oldPath || strings.HasPrefix(k, oldPrefix) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		dst := newPath
		if strings.HasPrefix(k, oldPrefix) {
			dst = newPrefix + strings.TrimPrefix(k, oldPrefix)
		}
		m.files[dst] = m.files[k]
		delete(m.files, k)
		moved = true
	}
	if !moved {
		return fs.ErrNotExist
	}
	return nil
}

type memCoreStore struct {
	mu        sync.Mutex
	installed map[string]string
	removed   []string
	lastArch  map[string][]byte
}

func newMemCoreStore() *memCoreStore {
	return &memCoreStore{
		installed: map[string]string{},
		lastArch:  map[string][]byte{},
	}
}

func (c *memCoreStore) InstalledCores(context.Context) (map[string]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]string, len(c.installed))
	for k, v := range c.installed {
		out[k] = v
	}
	return out, nil
}

func (c *memCoreStore) InstallAndSelect(_ context.Context, coreID string, archive []byte, ins corepackage.Inspection) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.installed[coreID] = ins.PackageID
	c.lastArch[coreID] = bytes.Clone(archive)
	return nil
}

func (c *memCoreStore) RemoveCore(_ context.Context, coreID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.installed, coreID)
	c.removed = append(c.removed, coreID)
	return nil
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func makeRoomZip(t *testing.T, id, title string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		w, err := zw.Create(k)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[k])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = id
	_ = title
	return buf.Bytes()
}

func makeTestFCore(t *testing.T, coreID, label, version, system string) (corecatalog.CoreV2, []byte, corepackage.Inspection) {
	t.Helper()
	rbf := []byte("fake-de25-rbf-" + coreID + "-" + version)
	recipe := corecatalog.CoreV2{
		CoreID:      coreID,
		System:      system,
		FamilyID:    system,
		Label:       label,
		Description: label + " core",
		CoreClass:   corecatalog.ClassComputer,
		Origin:      corecatalog.OriginFESNative,
		Standing:    corecatalog.StandingSupported,
		Version:     version,
		License:     "GPL-3.0-or-later",
		Compatibility: corecatalog.CompatibilityV2{
			Platform:           "de25_nano",
			ProgrammingProfile: "de25-linux-static-computer-v1",
			ABI:                corecatalog.ABIContract{ID: "fes.computer", Major: 1, Minor: 0},
		},
		Artifact: corecatalog.ArtifactV2{
			Kind:         corecatalog.ArtifactMiSTerRBFRecipe,
			TargetDevice: "A5EB013BB23BE4SCS",
			UpstreamURL:  "https://example.invalid/unused.rbf",
			RBFSHA256:    sha256Hex(rbf),
			RBFSize:      int64(len(rbf)),
		},
	}
	archive, ins, err := corecatalog.WrapMiSTerRBF(recipe, rbf)
	if err != nil {
		t.Fatal(err)
	}
	return recipe, archive, ins
}

func serveSignedCatalog(t *testing.T, idx corecatalog.IndexV2, blobs map[string][]byte) (*httptest.Server, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := corecatalog.SignIndexV2(raw, priv)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/catalog/index.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
		case "/catalog/index.json.sig":
			_, _ = w.Write([]byte(sig))
		default:
			b, ok := blobs[strings.TrimPrefix(r.URL.Path, "/catalog/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(b)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, pub
}

func waitJobDone(t *testing.T, svc *Service, jobID string) rooms.CatalogJobItem {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		snap, err := svc.Snapshot(context.Background(), false)
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		for _, j := range snap.Jobs {
			if j.ID == jobID && !isActivePhase(j.Phase) {
				return j
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for job %s", jobID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNativeCatalogSnapshotAndInstalls(t *testing.T) {
	// Build a real .fcore core, a mister-rbf-recipe core, a wrong-board core,
	// a valid room ZIP, and a valid TOML theme.
	recipeForFCore, fcoreBytes, fcoreIns := makeTestFCore(t, "fes.zx81", "ZX81", "1.0.0", "zx81")
	fcoreEntry := recipeForFCore
	fcoreEntry.MediaProfile.Extensions = []string{".p", ".o"}
	fcoreEntry.Artifact = corecatalog.ArtifactV2{
		Kind:      corecatalog.ArtifactFCore,
		URL:       "blobs/zx81.fcore",
		SHA256:    sha256Hex(fcoreBytes),
		Size:      int64(len(fcoreBytes)),
		PackageID: fcoreIns.PackageID,
	}

	rbfBytes := []byte("fake-mister-rbf-payload")
	rbfEntry := corecatalog.CoreV2{
		CoreID:      "fes.c64",
		System:      "c64",
		FamilyID:    "c64",
		Label:       "C64",
		Description: "Commodore 64",
		CoreClass:   corecatalog.ClassComputer,
		Origin:      corecatalog.OriginFESNative,
		Standing:    corecatalog.StandingSupported,
		Version:     "2.0.0",
		License:     "GPL-3.0-or-later",
		Compatibility: corecatalog.CompatibilityV2{
			Platform:           "de25_nano",
			ProgrammingProfile: "de25-linux-static-computer-v1",
			ABI:                corecatalog.ABIContract{ID: "fes.computer", Major: 1, Minor: 0},
		},
		Artifact: corecatalog.ArtifactV2{
			Kind:         corecatalog.ArtifactMiSTerRBFRecipe,
			TargetDevice: "A5EB013BB23BE4SCS",
			UpstreamURL:  "blobs/c64.rbf",
			RBFSHA256:    sha256Hex(rbfBytes),
			RBFSize:      int64(len(rbfBytes)),
		},
	}

	otherBoard := fcoreEntry
	otherBoard.CoreID = "fes.de10only"
	otherBoard.Compatibility.Platform = "de10_nano"

	roomZip := makeRoomZip(t, "community.hello", "Hello Room", map[string]string{
		"room.toml": "id = \"community.hello\"\ntitle = \"Hello Room\"\nauthor = \"Tester\"\nversion = 1\nmain = \"main.lua\"\n",
		"main.lua":  "function draw() end\n",
	})
	badRoomZip := makeRoomZip(t, "community.bad", "Bad Room", map[string]string{
		"room.toml": "id = \"community.other\"\ntitle = \"Wrong ID\"\nauthor = \"Tester\"\nversion = 1\nmain = \"main.lua\"\n",
		"main.lua":  "function draw() end\n",
	})

	themeData := []byte("name = \"Solar\"\nbackground = \"#102030\"\n")

	idx := corecatalog.IndexV2{
		SchemaVersion: 2,
		PublisherID:   "local-test",
		PublishedAt:   "2026-12-19T00:00:00Z",
		Channel:       "stable",
		Cores:         []corecatalog.CoreV2{fcoreEntry, rbfEntry, otherBoard},
		Rooms: []corecatalog.RoomV2{
			{
				ID:          "community.hello",
				Title:       "Hello Room",
				Author:      "Tester",
				Version:     "1.0.0",
				MinUIAPI:    1,
				Description: "Test room",
				URL:         "blobs/hello.zip",
				SHA256:      sha256Hex(roomZip),
				Size:        int64(len(roomZip)),
			},
			{
				ID:          "community.bad",
				Title:       "Bad Room",
				Author:      "Tester",
				Version:     "1.0.0",
				MinUIAPI:    1,
				Description: "Bad room ID",
				URL:         "blobs/bad.zip",
				SHA256:      sha256Hex(badRoomZip),
				Size:        int64(len(badRoomZip)),
			},
		},
		Themes: []corecatalog.ThemeV2{
			{
				ID:          "solar",
				Title:       "Solar",
				Author:      "Tester",
				Version:     "1.0.0",
				MinUIAPI:    1,
				Description: "Solar theme",
				URL:         "blobs/solar.toml",
				SHA256:      sha256Hex(themeData),
				Size:        int64(len(themeData)),
			},
		},
	}
	blobs := map[string][]byte{
		"blobs/zx81.fcore": fcoreBytes,
		"blobs/c64.rbf":    rbfBytes,
		"blobs/hello.zip":  roomZip,
		"blobs/bad.zip":    badRoomZip,
		"blobs/solar.toml": themeData,
	}
	srv, pub := serveSignedCatalog(t, idx, blobs)

	files := newMemFileStore()
	cores := newMemCoreStore()
	var (
		gotRooms   []rooms.Pack
		gotThemes  []theme.InstalledTheme
		gotRecords []corecatalog.CoreRecord
		applied    string
		clockOK    = false
	)
	svc := New(context.Background(), Config{
		Remote: func() (*corecatalog.RemoteClient, error) {
			return &corecatalog.RemoteClient{HTTPClient: srv.Client(), BlobHTTPClient: srv.Client()}, nil
		},
		WallClockReady: func() bool { return clockOK },
		Capabilities: func(context.Context) (corecatalog.RuntimeCapabilities, error) {
			return corecatalog.RuntimeCapabilities{
				Platform:            "de25_nano",
				ProgrammingProfiles: []string{"de25-linux-static-computer-v1"},
				ABIs:                []corecatalog.RuntimeABI{{ID: "fes.computer", Major: 1, Minor: 0}},
			}, nil
		},
		Cores:                cores,
		Files:                files,
		ApplyThemeBySpec:     func(s string) error { applied = s; return nil },
		OnRoomsChanged:       func(p []rooms.Pack) { gotRooms = p },
		OnThemesChanged:      func(th []theme.InstalledTheme) { gotThemes = th },
		OnCoreRecordsChanged: func(r []corecatalog.CoreRecord) { gotRecords = r },
	})
	defer svc.Close()

	// Disable official source (unreachable in unit test) and add our signed test feed.
	if err := svc.SetSourceEnabled(corecatalog.OfficialSourceID, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddSource(tenfoot.CatalogSourceInfo{
		ID:           "local-test",
		Label:        "Local Test",
		BaseURL:      srv.URL + "/catalog",
		Channel:      "stable",
		PublicKeyHex: hex.EncodeToString(pub),
		Enabled:      true,
	}); err != nil {
		t.Fatal(err)
	}

	// Wall clock not synced yet -> clean retryable error.
	snap, err := svc.Snapshot(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	foundClockErr := false
	for _, s := range snap.Sources {
		if s.ID == "local-test" && strings.Contains(s.Error, "wall clock") {
			foundClockErr = true
		}
	}
	if !foundClockErr {
		t.Fatalf("expected wall clock error, got sources=%+v", snap.Sources)
	}

	// Once clock syncs, Snapshot verifies signature and filters to de25_nano cores.
	clockOK = true
	snap, err = svc.Snapshot(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Cores) != 2 {
		t.Fatalf("got %d cores, want 2 (de10_nano filtered out): %+v", len(snap.Cores), snap.Cores)
	}
	// The setup rooms match the games found to a core by its file types.
	for _, c := range snap.Cores {
		if c.CoreID == "fes.zx81" && strings.Join(c.Extensions, " ") != ".p .o" {
			t.Fatalf("ZX81 file types = %q", c.Extensions)
		}
	}

	// Install .fcore core.
	job, err := svc.InstallCore(context.Background(), "local-test", "fes.zx81")
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, svc, job.ID); res.Phase != "done" || res.PackageID != fcoreIns.PackageID {
		t.Fatalf("fcore job = %+v", res)
	}
	if jobs := svc.CatalogJobs(); len(jobs) != 1 || jobs[0].ID != job.ID || jobs[0].Phase != "done" {
		t.Fatalf("jobs for the bottom bar = %+v", jobs)
	}

	cached, err := files.ReadFile(context.Background(), coreRecordsRelPath)
	if err != nil {
		t.Fatal(err)
	}
	if records, err := corecatalog.DecodeCoreRecords(cached); err != nil || len(records) != 1 || records[0].PackageID != fcoreIns.PackageID || !records[0].Installed {
		t.Fatalf("cached install records = %+v, err=%v", records, err)
	}

	// Install mister-rbf-recipe core.
	job, err = svc.InstallCore(context.Background(), "local-test", "fes.c64")
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, svc, job.ID); res.Phase != "done" || res.PackageID == "" {
		t.Fatalf("rbf recipe job = %+v", res)
	}
	if len(gotRecords) != 2 {
		t.Fatalf("OnCoreRecordsChanged len = %d, want 2", len(gotRecords))
	}

	// RemoveCore delegates cleanly.
	if err := svc.RemoveCore(context.Background(), "fes.zx81"); err != nil {
		t.Fatal(err)
	}
	// Only the core that is still installed says so.
	for _, r := range gotRecords {
		if r.Installed != (r.Core.CoreID == "fes.c64") {
			t.Fatalf("after removal, record = %+v", r)
		}
	}

	// Install valid room ZIP -> unpacked, validated, persisted, callback invoked.
	job, err = svc.InstallRoom(context.Background(), "local-test", "community.hello")
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, svc, job.ID); res.Phase != "done" {
		t.Fatalf("room job = %+v", res)
	}
	if len(gotRooms) != 1 || gotRooms[0].ID != "community.hello" {
		t.Fatalf("gotRooms = %+v", gotRooms)
	}
	if _, err := files.ReadFile(context.Background(), "rooms/community.hello/room.toml"); err != nil {
		t.Fatalf("room.toml not persisted: %v", err)
	}

	// Failed room replacement must preserve the previously installed room intact.
	origManifest, err := files.ReadFile(context.Background(), "rooms/community.hello/room.toml")
	if err != nil {
		t.Fatal(err)
	}
	files.mu.Lock()
	files.failWriteSub = ".stage-community.hello-"
	files.mu.Unlock()
	job, err = svc.InstallRoom(context.Background(), "local-test", "community.hello")
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, svc, job.ID); res.Phase != "failed" {
		t.Fatalf("expected failed room replacement, got %+v", res)
	}
	files.mu.Lock()
	files.failWriteSub = ""
	files.mu.Unlock()
	afterManifest, err := files.ReadFile(context.Background(), "rooms/community.hello/room.toml")
	if err != nil || !bytes.Equal(afterManifest, origManifest) {
		t.Fatalf("existing room damaged after failed replacement: err=%v got=%q want=%q", err, afterManifest, origManifest)
	}

	// Wrong-ID room ZIP must fail validation.
	job, err = svc.InstallRoom(context.Background(), "local-test", "community.bad")
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, svc, job.ID); res.Phase != "failed" || !strings.Contains(res.Error, "does not match") {
		t.Fatalf("expected bad room rejection, got %+v", res)
	}

	// Install and apply TOML theme.
	job, err = svc.InstallTheme(context.Background(), "local-test", "solar")
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, svc, job.ID); res.Phase != "done" {
		t.Fatalf("theme job = %+v", res)
	}
	if len(gotThemes) != 1 || gotThemes[0].ID != "solar" {
		t.Fatalf("gotThemes = %+v", gotThemes)
	}
	if err := svc.ApplyTheme(context.Background(), "solar"); err != nil || applied != "solar" {
		t.Fatalf("ApplyTheme err=%v applied=%q", err, applied)
	}
}

func TestNativeCatalogSourcesAndChannelPersistence(t *testing.T) {
	files := newMemFileStore()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(context.Background(), Config{
		Files:   files,
		Channel: func() string { return "stable" },
	})
	defer svc.Close()

	if err := svc.RemoveSource(corecatalog.OfficialSourceID); err == nil {
		t.Fatal("official source should not be removable")
	}
	svc.SetChannel("nightly")
	if err := svc.AddSource(tenfoot.CatalogSourceInfo{
		ID:           "extra",
		Label:        "Extra Feed",
		BaseURL:      "https://catalog.example.invalid/v2",
		Channel:      "stable",
		PublicKeyHex: hex.EncodeToString(pub),
		Enabled:      true,
	}); err != nil {
		t.Fatal(err)
	}
	sources := svc.ListSources()
	if len(sources) != 2 || sources[0].Channel != "nightly" || sources[1].ID != "extra" {
		t.Fatalf("sources = %+v", sources)
	}

	// Reload against the same FileStore and confirm custom source persists.
	svc2 := New(context.Background(), Config{
		Files:   files,
		Channel: func() string { return "nightly" },
	})
	defer svc2.Close()
	if got := svc2.ListSources(); len(got) != 2 || got[1].ID != "extra" {
		t.Fatalf("reloaded sources = %+v", got)
	}
	if err := svc2.RemoveSource("extra"); err != nil {
		t.Fatal(err)
	}
	if got := svc2.ListSources(); len(got) != 1 {
		t.Fatalf("after remove sources = %+v", got)
	}
}

func TestNativeCatalogWithTenfootFirstRun(t *testing.T) {
	app := tenfoot.NewApp(nil, 1280, 720)
	svc := New(context.Background(), Config{
		Channel: app.UpdateChannel,
	})
	defer svc.Close()
	app.SetCatalogService(svc)
	app.SetCatalogSourcesService(svc)
	app.SetCatalogChannelSetter(svc.SetChannel)
	app.SetRooms(rooms.NewIndex(rooms.Examples()), "")
	app.SetFirstRun(true)

	if sources := svc.ListSources(); len(sources) != 1 || sources[0].ID != corecatalog.OfficialSourceID {
		t.Fatalf("unexpected default sources: %+v", sources)
	}
}

func TestCoreOptionsRefreshAndOfflineRestart(t *testing.T) {
	ctx := context.Background()
	files, cores := newMemFileStore(), newMemCoreStore()
	c, archive, ins := makeTestFCore(t, "fes.pcxt-dos", "PC/XT", "1.0.0", "pcxt")
	c.Artifact = corecatalog.ArtifactV2{
		Kind: corecatalog.ArtifactFCore, PackageID: ins.PackageID,
		URL: "blobs/pcxt.fcore", SHA256: sha256Hex(archive), Size: int64(len(archive)),
	}
	c.Compatibility.RequiredInterfaces = []corecatalog.InterfaceContract{{ID: "fes.pcxt.machine", Major: 1}}
	cores.installed[c.CoreID] = ins.PackageID
	staged := []corecatalog.CoreRecord{
		{Core: c, SourceID: "local-test", PackageID: ins.PackageID, Installed: true},
		{Core: corecatalog.CoreV2{CoreID: "fes.zx81"}, SourceID: "builtin"},
	}
	c.Options = &coreoptions.Schema{
		Layout: "fes.pcxt.machine",
		Options: []coreoptions.Option{{
			Key: "video", Label: "Video card", Default: "cga",
			Choices: []coreoptions.Choice{{ID: "cga", Label: "CGA"}, {ID: "mda", Label: "MDA", Value: 1}},
		}},
	}
	srv, pub := serveSignedCatalog(t, corecatalog.IndexV2{
		SchemaVersion: 2, PublisherID: "local-test", PublishedAt: "2026-12-19T00:00:00Z",
		Channel: "stable", Cores: []corecatalog.CoreV2{c},
	}, nil)
	var notifications int
	var records []corecatalog.CoreRecord
	cfg := Config{
		Files: files, Cores: cores, InitialCoreRecords: staged,
		Capabilities: func(context.Context) (corecatalog.RuntimeCapabilities, error) {
			return corecatalog.RuntimeCapabilities{Platform: "de25_nano"}, nil
		},
		Remote: func() (*corecatalog.RemoteClient, error) {
			return &corecatalog.RemoteClient{HTTPClient: srv.Client()}, nil
		},
		OnCoreRecordsChanged: func(next []corecatalog.CoreRecord) {
			records = next
			notifications++
		},
	}
	svc := New(ctx, cfg)
	defer svc.Close()
	if err := svc.SetSourceEnabled(corecatalog.OfficialSourceID, false); err != nil {
		t.Fatal(err)
	}
	if err := svc.AddSource(tenfoot.CatalogSourceInfo{
		ID: "local-test", Label: "Local Test", BaseURL: srv.URL + "/catalog",
		Channel: "stable", PublicKeyHex: hex.EncodeToString(pub), Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		snap, err := svc.Snapshot(ctx, true)
		if err != nil || len(snap.Cores) != 1 {
			t.Fatalf("snapshot: %+v, %v", snap.Sources, err)
		}
	}
	if notifications != 1 || files.recordWrites != 1 || len(records) != 2 || records[0].Core.Options == nil {
		t.Fatalf("metadata refresh: notifications=%d writes=%d records=%+v", notifications, files.recordWrites, records)
	}
	raw, err := files.ReadFile(ctx, coreRecordsRelPath)
	if err != nil {
		t.Fatal(err)
	}
	if cached, err := corecatalog.DecodeCoreRecords(raw); err != nil || len(cached) != 1 || cached[0].PackageID != ins.PackageID {
		t.Fatalf("offline cache should omit builtin records: %+v, %v", cached, err)
	}

	cfg.Remote = nil
	records = nil
	offline := New(ctx, cfg)
	defer offline.Close()
	if len(records) != 2 || records[0].Core.Options == nil || records[0].Core.Options.Options[0].Key != "video" {
		t.Fatalf("offline settings unavailable: %+v", records)
	}

	cores.installed[c.CoreID] = sha256Hex([]byte("other package"))
	records = nil
	replaced := New(ctx, cfg)
	defer replaced.Close()
	if records != nil || replaced.coreRecords[c.CoreID].Core.Options != nil {
		t.Fatal("cached settings for a replaced package displaced staged metadata")
	}
}

// A staged held-back core is listed with no network, cache or matching
// catalog entry: the record is marked from the installed inventory.
func TestInstalledStagedCoresAreMarkedOffline(t *testing.T) {
	cores := newMemCoreStore()
	cores.installed["fes.amiga"] = strings.Repeat("a", 64)
	var records []corecatalog.CoreRecord
	svc := New(context.Background(), Config{
		Cores: cores,
		InitialCoreRecords: []corecatalog.CoreRecord{
			{SourceID: "official", PackageID: strings.Repeat("b", 64), Core: corecatalog.CoreV2{CoreID: "fes.amiga", ReleaseScope: corecatalog.ReleaseHeldBack}},
			{SourceID: "official", Core: corecatalog.CoreV2{CoreID: "fes.amiga-1200", ReleaseScope: corecatalog.ReleaseHeldBack}},
		},
		OnCoreRecordsChanged: func(next []corecatalog.CoreRecord) { records = next },
	})
	defer svc.Close()
	if len(records) != 2 || !records[0].Installed || records[1].Installed {
		t.Fatalf("records = %+v", records)
	}
}
