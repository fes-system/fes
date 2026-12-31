package hostapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fes-system/fes/sources/software/corepackage"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

var _ ContentPageService = (*fogcast.Service)(nil)

type contentFake struct {
	mu        sync.Mutex
	libraries []catalog.Root
	games     []catalog.Game
	removed   []string
	scans     int
	removeErr error
}

func (f *contentFake) LibrarySettings() fogcast.LibraryConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fogcast.LibraryConfig{Libraries: append([]catalog.Root(nil), f.libraries...)}
}

func (f *contentFake) PatchLibrarySettings(_ context.Context, patch fogcast.LibraryConfigPatch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if patch.Libraries != nil {
		f.libraries = append([]catalog.Root(nil), (*patch.Libraries)...)
	}
	if patch.AddLibrary != nil {
		ids := map[string]bool{}
		for _, root := range f.libraries {
			ids[root.ID] = true
			if patch.AddLibrary.OnlyIfSystemMissing && root.System == patch.AddLibrary.System {
				return nil
			}
		}
		id := string(patch.AddLibrary.System) + "-main"
		for n := 2; ids[id]; n++ {
			id = string(patch.AddLibrary.System) + "-main-" + strconv.Itoa(n)
		}
		f.libraries = append(f.libraries, catalog.Root{ID: id, System: patch.AddLibrary.System, Path: patch.AddLibrary.Path})
	}
	return nil
}

func (f *contentFake) Scan(context.Context) (catalog.ScanReport, error) {
	f.mu.Lock()
	f.scans++
	f.mu.Unlock()
	return catalog.ScanReport{}, nil
}

func (f *contentFake) Games(context.Context) ([]catalog.Game, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]catalog.Game(nil), f.games...), nil
}

func (f *contentFake) Game(_ context.Context, id string) (catalog.Game, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, game := range f.games {
		if game.ID == id {
			return game, nil
		}
	}
	return catalog.Game{}, &protocol.APIError{Code: protocol.CodeROMNotFound}
}

func (f *contentFake) RemoveScannedGame(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removeErr != nil {
		return f.removeErr
	}
	f.removed = append(f.removed, id)
	return nil
}

func (f *contentFake) LibraryStorage(context.Context) (fogcast.LibraryStorage, error) {
	return fogcast.LibraryStorage{DiskFreeBytes: 1 << 30, DiskTotalBytes: 2 << 30}, nil
}

func (f *contentFake) RemoveUnusedMedia(context.Context) (fogcast.UnusedMediaCleanup, error) {
	return fogcast.UnusedMediaCleanup{DeletedObjects: 3, DeletedBytes: 99}, nil
}

type contentClient struct {
	t      *testing.T
	server *httptest.Server
	cookie *http.Cookie
}

func (c *contentClient) do(method, target string, body []byte, header bool) *http.Response {
	c.t.Helper()
	request, err := http.NewRequest(method, c.server.URL+target, bytes.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	if header {
		request.Header.Set(contentHeader, "1")
	}
	if c.cookie != nil {
		request.AddCookie(c.cookie)
	}
	response, err := c.server.Client().Do(request)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { _ = response.Body.Close() })
	return response
}

func contentPageFixture(t *testing.T) (*ContentPage, *contentFake, *contentClient, string) {
	t.Helper()
	previous := contentPageFailureDelay
	contentPageFailureDelay = 0
	t.Cleanup(func() { contentPageFailureDelay = previous })
	games := t.TempDir()
	fake := &contentFake{}
	page, err := NewContentPage(context.Background(), fake, games, filepath.Join(t.TempDir(), "content-page.json"))
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
	page.SetSystems(contentSystems())
	server := httptest.NewServer(page.Handler())
	t.Cleanup(server.Close)
	return page, fake, &contentClient{t: t, server: server}, games
}

func (c *contentClient) login(pin string) int {
	c.t.Helper()
	body, _ := json.Marshal(map[string]string{"pin": pin})
	response := c.do(http.MethodPost, "/api/login", body, true)
	for _, cookie := range response.Cookies() {
		if cookie.Name == contentSessionCookie {
			c.cookie = cookie
		}
	}
	return response.StatusCode
}

func contentPIN(t *testing.T, page *ContentPage) string {
	t.Helper()
	recorder := httptest.NewRecorder()
	page.LoopbackHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/content-page", nil))
	var info ContentPageInfo
	if err := json.Unmarshal(recorder.Body.Bytes(), &info); err != nil || info.Port != 8080 || len(info.PIN) != 6 {
		t.Fatalf("loopback info %q %v", recorder.Body.String(), err)
	}
	return info.PIN
}

func TestContentPageNeedsThePINAndTheHeader(t *testing.T) {
	page, _, client, _ := contentPageFixture(t)
	if response := client.do(http.MethodGet, "/", nil, false); response.StatusCode != http.StatusOK ||
		!strings.Contains(response.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("page = %d %s", response.StatusCode, response.Header.Get("Content-Type"))
	}
	if response := client.do(http.MethodGet, "/api/state", nil, true); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("state without a session = %d", response.StatusCode)
	}
	pin := contentPIN(t, page)
	wrong := "000000"
	if pin == wrong {
		wrong = "111111"
	}
	if code := client.login(wrong); code != http.StatusUnauthorized || client.cookie != nil {
		t.Fatalf("wrong PIN = %d cookie %v", code, client.cookie)
	}
	if code := client.login(pin); code != http.StatusOK || client.cookie == nil ||
		!client.cookie.HttpOnly || client.cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("login = %d cookie %+v", code, client.cookie)
	}
	if response := client.do(http.MethodGet, "/api/state", nil, false); response.StatusCode != http.StatusForbidden {
		t.Fatalf("state without the header = %d", response.StatusCode)
	}
	if response := client.do(http.MethodGet, "/api/state", nil, true); response.StatusCode != http.StatusOK {
		t.Fatalf("state = %d", response.StatusCode)
	}
	if response := client.do(http.MethodPost, "/api/logout", nil, true); response.StatusCode != http.StatusOK {
		t.Fatalf("logout = %d", response.StatusCode)
	}
	if response := client.do(http.MethodGet, "/api/state", nil, true); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("state after logout = %d", response.StatusCode)
	}
}

func TestContentPagePINChangesAfterTenWrongTries(t *testing.T) {
	page, _, client, _ := contentPageFixture(t)
	pin := contentPIN(t, page)
	wrong := "000000"
	if pin == wrong {
		wrong = "111111"
	}
	for range contentpage.PINTries {
		client.login(wrong)
	}
	if next := contentPIN(t, page); next == pin && client.login(pin) == http.StatusOK {
		t.Fatal("PIN survived ten wrong tries")
	}
}

func TestContentPageUploadsIntoANewSystemFolder(t *testing.T) {
	page, fake, client, games := contentPageFixture(t)
	client.login(contentPIN(t, page))
	if response := client.do(http.MethodPut, "/api/upload?system=sms&name=Game.sms", []byte("rom"), true); response.StatusCode != http.StatusOK {
		t.Fatalf("upload = %d", response.StatusCode)
	}
	folder := filepath.Join(games, "sms")
	if data, err := os.ReadFile(filepath.Join(folder, "Game.sms")); err != nil || string(data) != "rom" {
		t.Fatalf("uploaded file %q %v", data, err)
	}
	if libraries := fake.LibrarySettings().Libraries; len(libraries) != 1 || libraries[0].Path != folder ||
		libraries[0].System != "sms" || libraries[0].ID != "sms-main" {
		t.Fatalf("libraries %+v", libraries)
	}
	if response := client.do(http.MethodPut, "/api/upload?system=sms&name=Game.sms", []byte("new"), true); response.StatusCode != http.StatusConflict {
		t.Fatalf("second upload without replace = %d", response.StatusCode)
	}
	if response := client.do(http.MethodPut, "/api/upload?system=sms&name=Game.sms&replace=1", []byte("new"), true); response.StatusCode != http.StatusOK {
		t.Fatalf("replace = %d", response.StatusCode)
	}
	if data, _ := os.ReadFile(filepath.Join(folder, "Game.sms")); string(data) != "new" {
		t.Fatalf("replaced file %q", data)
	}
	entries, _ := os.ReadDir(folder)
	if len(entries) != 1 {
		t.Fatalf("folder holds %v", entries)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		fake.mu.Lock()
		scans := fake.scans
		fake.mu.Unlock()
		if scans > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no scan after the upload")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestContentPageRefusesBadNames(t *testing.T) {
	page, _, client, games := contentPageFixture(t)
	client.login(contentPIN(t, page))
	for _, target := range []string{
		"/api/upload?system=sms&name=..%2Fescape.sms",
		"/api/upload?system=sms&name=.hidden.sms",
		"/api/upload?system=sms&name=notes.txt",
		"/api/upload?system=pong&name=Game.sms",
		"/api/upload?system=nope&name=Game.sms",
	} {
		if response := client.do(http.MethodPut, target, []byte("x"), true); response.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s = %d", target, response.StatusCode)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(games), "escape.sms")); err == nil {
		t.Fatal("a name escaped the games folder")
	}
}

func TestContentPageReplacesAGameInPlace(t *testing.T) {
	page, fake, client, _ := contentPageFixture(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Sub", "Old.sms"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake.libraries = []catalog.Root{{ID: "sms-main", System: "sms", Path: root}}
	fake.games = []catalog.Game{{ID: "g1", Title: "Old", LibraryID: "sms-main", RelativePath: "Sub/Old.sms", System: "sms", Kind: catalog.SourceKindRaw}}
	client.login(contentPIN(t, page))
	if response := client.do(http.MethodPut, "/api/upload?game=g1&name=Other.gg", []byte("x"), true); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("replace with another kind = %d", response.StatusCode)
	}
	if response := client.do(http.MethodPut, "/api/upload?game=g1&name=New.SMS", []byte("fresh"), true); response.StatusCode != http.StatusOK {
		t.Fatalf("replace = %d", response.StatusCode)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "Sub", "Old.sms")); string(data) != "fresh" {
		t.Fatalf("replaced file %q", data)
	}
	response := client.do(http.MethodGet, "/api/state", nil, true)
	var state contentState
	if err := json.NewDecoder(response.Body).Decode(&state); err != nil || len(state.Games) != 1 || state.Games[0].SizeBytes != 5 {
		t.Fatalf("state %+v %v", state.Games, err)
	}
}

func TestContentPageDeleteMapsHostErrors(t *testing.T) {
	page, fake, client, _ := contentPageFixture(t)
	client.login(contentPIN(t, page))
	if response := client.do(http.MethodDelete, "/api/games/g1", nil, true); response.StatusCode != http.StatusOK || len(fake.removed) != 1 {
		t.Fatalf("delete = %d removed %v", response.StatusCode, fake.removed)
	}
	for code, status := range map[protocol.ErrorCode]int{
		protocol.CodeBusy:                 http.StatusConflict,
		protocol.CodeStaleRevision:        http.StatusConflict,
		protocol.CodeUnsupportedOperation: http.StatusBadRequest,
	} {
		fake.removeErr = &protocol.APIError{Code: code}
		if response := client.do(http.MethodDelete, "/api/games/g1", nil, true); response.StatusCode != status {
			t.Fatalf("%s = %d", code, response.StatusCode)
		}
	}
}

// The kit image configures sms-main before the card has its folder.
func TestContentPageMakesAConfiguredFolderInsideTheGamesFolder(t *testing.T) {
	page, fake, client, games := contentPageFixture(t)
	outside := filepath.Join(t.TempDir(), "unmounted")
	fake.libraries = []catalog.Root{
		{ID: "sms-main", System: "sms", Path: filepath.Join(games, "sms")},
		{ID: "gg-main", System: "gg", Path: outside},
	}
	client.login(contentPIN(t, page))
	if response := client.do(http.MethodPut, "/api/upload?system=sms&name=Game.sms", []byte("rom"), true); response.StatusCode != http.StatusOK {
		t.Fatalf("upload into a missing configured folder = %d", response.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(games, "sms", "Game.sms")); err != nil {
		t.Fatal(err)
	}
	if response := client.do(http.MethodPut, "/api/upload?system=gg&name=Game.gg", []byte("rom"), true); response.StatusCode != http.StatusConflict {
		t.Fatal("made a folder outside the games folder")
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("made a folder outside the games folder")
	}
}

// Two sessions adding games for two new systems at once both keep their
// library.
func TestContentPageAddsConcurrentNewSystemsWithoutLosingOne(t *testing.T) {
	page, fake, client, _ := contentPageFixture(t)
	client.login(contentPIN(t, page))
	var wg sync.WaitGroup
	for _, target := range []string{"/api/upload?system=sms&name=A.sms", "/api/upload?system=gg&name=B.gg", "/api/upload?system=nes&name=C.nes"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			request, _ := http.NewRequest(http.MethodPut, client.server.URL+target, bytes.NewReader([]byte("rom")))
			request.Header.Set(contentHeader, "1")
			request.AddCookie(client.cookie)
			if response, err := client.server.Client().Do(request); err == nil {
				_ = response.Body.Close()
			}
		}()
	}
	wg.Wait()
	if libraries := fake.LibrarySettings().Libraries; len(libraries) != 3 {
		t.Fatalf("libraries %+v", libraries)
	}
}

func TestContentPageDoesNotCreateMissingFolderThroughEscapingSymlink(t *testing.T) {
	realGames := t.TempDir()
	outside := t.TempDir()
	gamesLink := filepath.Join(t.TempDir(), "games-link")
	if err := os.Symlink(realGames, gamesLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(realGames, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "dangling-target"), filepath.Join(realGames, "dangling")); err != nil {
		t.Fatal(err)
	}

	fake := &contentFake{}
	page, err := NewContentPage(t.Context(), fake, gamesLink, "")
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
	page.SetSystems(contentSystems())
	server := httptest.NewServer(page.Handler())
	t.Cleanup(server.Close)
	client := &contentClient{t: t, server: server}

	fake.libraries = []catalog.Root{
		{ID: "escape-main", System: "gg", Path: filepath.Join(gamesLink, "escape", "gg")},
		{ID: "dangling-leaf", System: "nes", Path: filepath.Join(gamesLink, "dangling")},
		{ID: "dangling-sub", System: "snes", Path: filepath.Join(gamesLink, "dangling", "sub")},
		{ID: "sms-main", System: "sms", Path: filepath.Join(gamesLink, "sms")},
	}
	client.login(contentPIN(t, page))

	if response := client.do(http.MethodPut, "/api/upload?system=gg&name=Game.gg", []byte("rom"), true); response.StatusCode != http.StatusConflict {
		t.Fatalf("escape symlink upload = %d, want 409", response.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(outside, "gg")); err == nil {
		t.Fatal("created folder through escaping symlink")
	}

	for _, target := range []string{"/api/upload?system=nes&name=Game.nes", "/api/upload?system=snes&name=Game.smc"} {
		if response := client.do(http.MethodPut, target, []byte("rom"), true); response.StatusCode == http.StatusOK {
			t.Fatalf("dangling symlink upload %s unexpectedly succeeded", target)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "dangling-target")); err == nil {
		t.Fatal("created folder through dangling symlink")
	}

	if response := client.do(http.MethodPut, "/api/upload?system=sms&name=Game.sms", []byte("rom"), true); response.StatusCode != http.StatusOK {
		t.Fatalf("legitimate symlinked gamesRoot upload = %d, want 200", response.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(realGames, "sms", "Game.sms")); err != nil {
		t.Fatal(err)
	}
}

func TestContentPageAndLibraryPatchSerializeConcurrentWritesAndRejectStaleRevision(t *testing.T) {
	previous := contentPageFailureDelay
	contentPageFailureDelay = 0
	t.Cleanup(func() { contentPageFailureDelay = previous })

	rootDir := t.TempDir()
	stateDir := filepath.Join(rootDir, "state")
	stagingDir := filepath.Join(rootDir, "staging")
	gamesDir := filepath.Join(rootDir, "games")
	gbDir := filepath.Join(rootDir, "extra", "gb")
	snesDir := filepath.Join(rootDir, "extra", "snes")
	c64Dir := filepath.Join(rootDir, "extra", "c64")
	for _, dir := range []string{stateDir, stagingDir, gamesDir, gbDir, snesDir, c64Dir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(rootDir, "config.toml")
	configText := fmt.Sprintf("base_url = \"http://127.0.0.1:8182\"\ntoken = \"secret\"\nrequest_timeout_seconds = 5\nupload_timeout_seconds = 10\nstate = %q\nstaging = %q\n\n[[libraries]]\nid = \"c64-main\"\nsystem = \"c64\"\nroot = %q\n", stateDir, stagingDir, c64Dir)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := fogcast.Paths{
		Config:          configPath,
		Index:           filepath.Join(stateDir, "library.sqlite3"),
		Staging:         stagingDir,
		MetadataRoot:    filepath.Join(rootDir, "metadata"),
		UserLibrary:     filepath.Join(stateDir, "library-user.sqlite3"),
		LibrarySettings: filepath.Join(stateDir, "library-settings.json"),
		MediaIndex:      filepath.Join(stateDir, "library-media.sqlite3"),
		MediaCache:      filepath.Join(rootDir, "media-cache"),
		CorePackages:    filepath.Join(stateDir, "core-packages"),
	}
	service, err := fogcast.Open(t.Context(), paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })

	page, err := NewContentPage(t.Context(), service, gamesDir, "")
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
	page.SetSystems(contentSystems())
	contentServer := httptest.NewServer(page.Handler())
	t.Cleanup(contentServer.Close)
	apiServer := httptest.NewServer(New(service))
	t.Cleanup(apiServer.Close)

	contentClient := &contentClient{t: t, server: contentServer}
	contentClient.login(contentPIN(t, page))
	hc := hostclient.NewClient(apiServer.URL, apiServer.Client())

	initialSettings, err := hc.LibrarySettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if initialSettings.LibrariesRevision == "" {
		t.Fatal("initial LibrariesRevision is empty")
	}

	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for _, target := range []string{
		"/api/upload?system=sms&name=A.sms",
		"/api/upload?system=gg&name=B.gg",
		"/api/upload?system=nes&name=C.nes",
	} {
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			req, reqErr := http.NewRequest(http.MethodPut, contentServer.URL+target, bytes.NewReader([]byte("rom")))
			if reqErr != nil {
				errs <- reqErr
				return
			}
			req.Header.Set(contentHeader, "1")
			req.AddCookie(contentClient.cookie)
			resp, doErr := contentServer.Client().Do(req)
			if doErr != nil {
				errs <- doErr
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("upload %s status = %d", target, resp.StatusCode)
			}
		}(target)
	}
	for _, addition := range []hostclient.LibraryAddition{
		{System: "gb", Root: gbDir},
		{System: "snes", Root: snesDir},
	} {
		wg.Add(1)
		go func(addition hostclient.LibraryAddition) {
			defer wg.Done()
			if _, patchErr := hc.PatchLibrarySettings(t.Context(), hostclient.LibrarySettingsPatch{
				AddLibrary: &addition,
			}); patchErr != nil {
				errs <- patchErr
			}
		}(addition)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	got, err := hc.LibrarySettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Libraries) != 6 {
		t.Fatalf("libraries len = %d, want 6: %+v", len(got.Libraries), got.Libraries)
	}
	if got.LibrariesRevision == "" || got.LibrariesRevision == initialSettings.LibrariesRevision {
		t.Fatalf("LibrariesRevision = %q, want distinct from %q", got.LibrariesRevision, initialSettings.LibrariesRevision)
	}

	// Reopen the service to verify that the revision identity survives a host
	// restart and still rejects the pre-restart stale snapshot.
	apiServer.Close()
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := fogcast.Open(t.Context(), paths, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	restartedServer := httptest.NewServer(New(restarted))
	t.Cleanup(restartedServer.Close)
	restartedClient := hostclient.NewClient(restartedServer.URL, restartedServer.Client())

	restartedSettings, err := restartedClient.LibrarySettings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if restartedSettings.LibrariesRevision != got.LibrariesRevision {
		t.Fatalf("post-restart LibrariesRevision = %q, want %q", restartedSettings.LibrariesRevision, got.LibrariesRevision)
	}

	// A stale full-list rewrite from an older revision must be refused rather
	// than dropping concurrently registered systems, even across a restart.
	staleRev := initialSettings.LibrariesRevision
	staleLibs := []hostclient.LibraryRoot{{ID: "gb-main", System: "gb", Root: gbDir}}
	_, err = restartedClient.PatchLibrarySettings(t.Context(), hostclient.LibrarySettingsPatch{
		Libraries:                 &staleLibs,
		ExpectedLibrariesRevision: &staleRev,
	})
	var httpErr *hostclient.HTTPStatusError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusConflict || httpErr.Code != string(protocol.CodeStaleRevision) {
		t.Fatalf("stale full-list patch err = %v, want 409 STALE_REVISION", err)
	}
	if afterStale := restarted.LibrarySettings().Libraries; len(afterStale) != 6 {
		t.Fatalf("stale patch modified libraries: %+v", afterStale)
	}

	// A full-list rewrite at the current revision succeeds.
	currentRev := restartedSettings.LibrariesRevision
	updated, err := restartedClient.PatchLibrarySettings(t.Context(), hostclient.LibrarySettingsPatch{
		Libraries:                 &staleLibs,
		ExpectedLibrariesRevision: &currentRev,
	})
	if err != nil {
		t.Fatalf("current-revision full-list patch: %v", err)
	}
	if len(updated.Libraries) != 1 || updated.LibrariesRevision == "" || updated.LibrariesRevision == currentRev {
		t.Fatalf("updated = %+v, want 1 library and updated revision != %q", updated, currentRev)
	}
}

func TestContentPageSaysWhenAnArcadeZipIsNoGame(t *testing.T) {
	page, _, client, _ := contentPageFixture(t)
	client.login(contentPIN(t, page))
	for name, noted := range map[string]bool{"arkanoid.zip": false, "Game.mra": false, "dkong.zip": true} {
		response := client.do(http.MethodPut, "/api/upload?system=arcade&name="+name, []byte("rom"), true)
		var result struct{ Note string }
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&result) != nil {
			t.Fatalf("upload %s = %d", name, response.StatusCode)
		}
		if noted != strings.Contains(result.Note, name) {
			t.Errorf("%s: note %q", name, result.Note)
		}
	}
}

func setContentPIN(t *testing.T, page *ContentPage, required bool) ContentPageInfo {
	t.Helper()
	body := fmt.Sprintf(`{"pin_required":%v}`, required)
	recorder := httptest.NewRecorder()
	page.LoopbackHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/v1/content-page", strings.NewReader(body)))
	var info ContentPageInfo
	if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &info) != nil || info.PINRequired != required {
		t.Fatalf("set pin_required=%v: %d %s", required, recorder.Code, recorder.Body.String())
	}
	return info
}

func TestContentPageWithThePINOff(t *testing.T) {
	page, _, client, _ := contentPageFixture(t)
	setContentPIN(t, page, false)
	if response := client.do(http.MethodGet, "/api/state", nil, false); response.StatusCode != http.StatusForbidden {
		t.Fatalf("state without the header = %d", response.StatusCode)
	}
	response := client.do(http.MethodGet, "/api/state", nil, true)
	var state contentState
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&state) != nil || !state.PINOff {
		t.Fatalf("state with the PIN off = %d %+v", response.StatusCode, state)
	}
	// The choice is saved: a new page on the same file keeps it.
	again, err := NewContentPage(context.Background(), &contentFake{}, t.TempDir(), page.settingsPath)
	if err != nil || again.auth.PINRequired() {
		t.Fatalf("saved choice not read back: %v required=%v", err, again.auth.PINRequired())
	}
	// Back on: the browser needs the PIN again.
	setContentPIN(t, page, true)
	if response := client.do(http.MethodGet, "/api/state", nil, true); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("state after the PIN came back = %d", response.StatusCode)
	}
}

func TestContentPageSessionsEndWhenThePINComesBack(t *testing.T) {
	page, _, client, _ := contentPageFixture(t)
	if code := client.login(contentPIN(t, page)); code != http.StatusOK {
		t.Fatalf("login = %d", code)
	}
	setContentPIN(t, page, false)
	setContentPIN(t, page, true)
	if response := client.do(http.MethodGet, "/api/state", nil, true); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session after the PIN came back = %d", response.StatusCode)
	}
}

func TestContentPageAsksForThePINByDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "content-page.json")
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := NewContentPage(context.Background(), &contentFake{}, t.TempDir(), path)
	if err != nil || !page.auth.PINRequired() {
		t.Fatalf("unreadable choice: %v required=%v", err, page.auth.PINRequired())
	}
}

func contentStateSystems(t *testing.T, client *contentClient) []protocol.System {
	t.Helper()
	response := client.do(http.MethodGet, "/api/state", nil, true)
	var state contentState
	if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&state) != nil {
		t.Fatalf("state = %d", response.StatusCode)
	}
	var ids []protocol.System
	for _, system := range state.Systems {
		ids = append(ids, system.ID)
	}
	return ids
}

func TestContentPageOffersOnlyTheSystemsTheCoresPlay(t *testing.T) {
	page, fake, client, games := contentPageFixture(t)
	if client.login(page.auth.PIN()) != http.StatusOK {
		t.Fatal("login")
	}
	// Until the launcher says, only systems with a games folder show.
	page.mu.Lock()
	page.offered, page.offeredKnown = nil, false
	page.mu.Unlock()
	fake.mu.Lock()
	fake.libraries = []catalog.Root{{ID: "nes", System: protocol.SystemNES, Path: filepath.Join(games, "NES")}}
	fake.mu.Unlock()
	if got := contentStateSystems(t, client); !slices.Equal(got, []protocol.System{protocol.SystemNES}) {
		t.Fatalf("systems before the launcher's list = %v", got)
	}
	// The launcher's list wins; ids the library can't scan are dropped.
	body := `{"systems":["snes","atari-st","pc386","nes"]}`
	recorder := httptest.NewRecorder()
	page.LoopbackHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/v1/content-page", strings.NewReader(body)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("put systems = %d %s", recorder.Code, recorder.Body.String())
	}
	want := []protocol.System{"atari-st", protocol.SystemNES, protocol.SystemSNES}
	if got := contentStateSystems(t, client); !slices.Equal(got, want) {
		t.Fatalf("systems = %v, want %v (label order)", got, want)
	}
	if response := client.do(http.MethodPut, "/api/upload?system=gba&name=A.gba", []byte("x"), true); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("upload for a system no core plays = %d", response.StatusCode)
	}
	// Setting systems leaves the PIN alone.
	if !page.auth.PINRequired() {
		t.Fatal("systems PUT turned the PIN off")
	}
}

type contentBIOSFake struct {
	*contentFake
	packages []fogcast.InstalledCorePackage
	bundled  protocol.BundledFirmwareList
	shared   string // a file in a shared BIOS folder
}

func (f *contentBIOSFake) SystemBIOSFiles(protocol.System, protocol.SystemBIOSPart) []string {
	if f.shared == "" {
		return nil
	}
	return []string{f.shared}
}

func (f *contentBIOSFake) SystemBIOSFolders(protocol.System) []string { return nil }

func (f *contentBIOSFake) CorePackages(context.Context) ([]fogcast.InstalledCorePackage, error) {
	return f.packages, nil
}

func (f *contentBIOSFake) BundledFirmware(context.Context) (protocol.BundledFirmwareList, error) {
	return f.bundled, nil
}

func zipHolding(t *testing.T, name string, size int) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(make([]byte, size)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestContentPageBIOSPartListsAndTakesFirmware(t *testing.T) {
	previous := contentPageFailureDelay
	contentPageFailureDelay = 0
	t.Cleanup(func() { contentPageFailureDelay = previous })
	games := t.TempDir()
	stDir := filepath.Join(games, "atari-st")
	if err := os.MkdirAll(stDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pkg := fogcast.InstalledCorePackage{}
	pkg.Descriptor.Core = corepackage.Core{ID: "fes.atari-st", Name: "Atari ST"}
	pkg.Descriptor.ROM = &corepackage.ROM{ID: "machine-rom", Role: protocol.FirmwareRole, SourceSize: 8192}
	nes := fogcast.InstalledCorePackage{}
	nes.Descriptor.Core = corepackage.Core{ID: "mister.nes", Name: "NES"}
	fake := &contentBIOSFake{
		contentFake: &contentFake{libraries: []catalog.Root{{ID: "st", System: "atari-st", Path: stDir}}},
		packages:    []fogcast.InstalledCorePackage{pkg, nes},
		bundled: protocol.BundledFirmwareList{Firmware: []protocol.BundledFirmware{
			{Name: "EmuTOS", CoreID: "fes.atari-st", ROMID: "machine-rom", Size: 8192, FitsInstalled: true}}},
	}
	page, err := NewContentPage(t.Context(), fake, games, "")
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
	server := httptest.NewServer(page.Handler())
	t.Cleanup(server.Close)
	client := &contentClient{t: t, server: server}
	if client.login(page.auth.PIN()) != http.StatusOK {
		t.Fatal("login")
	}
	body := `{"systems":["atari-st","nes"],"core_systems":{"fes.atari-st":"atari-st","mister.nes":"nes"}}`
	recorder := httptest.NewRecorder()
	page.LoopbackHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/v1/content-page", strings.NewReader(body)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("put = %d", recorder.Code)
	}
	readBIOS := func() []contentpage.BIOSItem {
		response := client.do(http.MethodGet, "/api/state", nil, true)
		var state contentState
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&state) != nil {
			t.Fatalf("state = %d", response.StatusCode)
		}
		return state.BIOS
	}
	bios := readBIOS()
	// The NES port's Famicom Disk System BIOS is a boot ROM the host finds in
	// the BIOS folder by itself.
	if len(bios) != 2 || bios[0].CoreID != "fes.atari-st" || bios[0].BuiltIn != "EmuTOS" || len(bios[0].Files) != 0 ||
		!slices.Equal(bios[0].Sizes, []int64{8192}) || bios[0].Folder != filepath.Join(stDir, "BIOS") ||
		bios[1].CoreID != "mister.nes" || !bios[1].Auto || bios[1].Label != "Famicom Disk System BIOS" || bios[1].ROMID != "nes_fds_bios" {
		t.Fatalf("bios = %+v", bios)
	}
	// Wrong size: refused, nothing kept.
	if response := client.do(http.MethodPut, "/api/bios?core=fes.atari-st&rom=machine-rom&name=tos.img", make([]byte, 100), true); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong size = %d", response.StatusCode)
	}
	// A ZIP without a fitting file: refused after the upload, nothing kept.
	if response := client.do(http.MethodPut, "/api/bios?core=fes.atari-st&rom=machine-rom&name=bad.zip", zipHolding(t, "x.img", 100), true); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad zip = %d", response.StatusCode)
	}
	// A zipped TOS and a plain one both land in BIOS.
	if response := client.do(http.MethodPut, "/api/bios?core=fes.atari-st&rom=machine-rom&name=tos100.zip", zipHolding(t, "tos100.img", 8192), true); response.StatusCode != http.StatusOK {
		t.Fatalf("zip = %d", response.StatusCode)
	}
	if response := client.do(http.MethodPut, "/api/bios?core=fes.atari-st&rom=machine-rom&name=tos206.img", make([]byte, 8192), true); response.StatusCode != http.StatusOK {
		t.Fatalf("plain = %d", response.StatusCode)
	}
	entries, _ := os.ReadDir(filepath.Join(stDir, "BIOS"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"tos100.zip", "tos206.img"}) {
		t.Fatalf("BIOS folder = %v", names)
	}
	if bios := readBIOS(); !slices.Equal(bios[0].Files, []string{"tos100.zip", "tos206.img"}) {
		t.Fatalf("files = %v", bios[0].Files)
	}
	// A core the page doesn't list is refused.
	if response := client.do(http.MethodPut, "/api/bios?core=mister.nes&rom=machine-rom&name=a.img", make([]byte, 8192), true); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("other core = %d", response.StatusCode)
	}
	// The upload starts no library scan: a BIOS is not a game.
	fake.mu.Lock()
	scans := fake.scans
	fake.mu.Unlock()
	if scans != 0 {
		t.Fatalf("scans = %d", scans)
	}
}

func TestContentPageTakesNeoGeoBIOSAsMAMENeogeoZip(t *testing.T) {
	previous := contentPageFailureDelay
	contentPageFailureDelay = 0
	t.Cleanup(func() { contentPageFailureDelay = previous })
	games := t.TempDir()
	neoDir := filepath.Join(games, "neogeo")
	if err := os.MkdirAll(neoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	neo := fogcast.InstalledCorePackage{}
	neo.Descriptor.Core = corepackage.Core{ID: "mister.neogeo", Name: "MiSTer Neo Geo"}
	fake := &contentBIOSFake{
		contentFake: &contentFake{libraries: []catalog.Root{{ID: "neo", System: "neogeo", Path: neoDir}}},
		packages:    []fogcast.InstalledCorePackage{neo},
	}
	page, err := NewContentPage(t.Context(), fake, games, "")
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
	server := httptest.NewServer(page.Handler())
	t.Cleanup(server.Close)
	client := &contentClient{t: t, server: server}
	if client.login(page.auth.PIN()) != http.StatusOK {
		t.Fatal("login")
	}
	recorder := httptest.NewRecorder()
	page.LoopbackHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/v1/content-page",
		strings.NewReader(`{"systems":["neogeo"],"core_systems":{"mister.neogeo":"neogeo"}}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("put = %d", recorder.Code)
	}
	readBIOS := func() []contentpage.BIOSItem {
		response := client.do(http.MethodGet, "/api/state", nil, true)
		var state contentState
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&state) != nil {
			t.Fatalf("state = %d", response.StatusCode)
		}
		return state.BIOS
	}
	bios := readBIOS()
	var parts []string
	for _, need := range bios {
		if need.CoreID != "mister.neogeo" || !need.Auto || len(need.Files) != 0 || need.Core != "Neo Geo" {
			t.Fatalf("need = %+v", need)
		}
		parts = append(parts, need.ROMID+"="+strings.Join(need.Names, "|"))
	}
	if !slices.Equal(parts, []string{"system=sp-s2.sp1|neo-epo.sp1", "lo=000-lo.lo", "sfix=sfix.sfix|sfix.sfx"}) || !strings.Contains(bios[0].Hint, "neogeo.zip") {
		t.Fatalf("parts = %v hint %q", parts, bios[0].Hint)
	}
	// A plain file under another name is refused: the host looks for names.
	if response := client.do(http.MethodPut, "/api/bios?core=mister.neogeo&rom=lo&name=lo.bin", make([]byte, 128<<10), true); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong name = %d", response.StatusCode)
	}
	// MAME's neogeo.zip as it is: the three parts come out of it, by name.
	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	for name, size := range map[string]int{"sp-s2.sp1": 128 << 10, "000-lo.lo": 128 << 10, "SFIX.SFIX": 128 << 10, "sm1.sm1": 128 << 10, "uni-bios_4_0.rom": 128 << 10} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if response := client.do(http.MethodPut, "/api/bios?core=mister.neogeo&rom=system&name=neogeo.zip", zipped.Bytes(), true); response.StatusCode != http.StatusOK {
		t.Fatalf("neogeo.zip = %d", response.StatusCode)
	}
	entries, _ := os.ReadDir(filepath.Join(neoDir, "BIOS"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"000-lo.lo", "sfix.sfix", "sp-s2.sp1"}) {
		t.Fatalf("BIOS folder = %v", names)
	}
	for _, need := range readBIOS() {
		if len(need.Files) != 1 {
			t.Fatalf("after zip: %+v", need)
		}
	}
	// A ZIP with none of them says which files it wanted.
	if response := client.do(http.MethodPut, "/api/bios?core=mister.neogeo&rom=system&name=other.zip", zipHolding(t, "x.bin", 100), true); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("other zip = %d", response.StatusCode)
	}
}

// A PlayStation BIOS uploaded through the package's own firmware row (older
// kit software) sits in the PlayStation folder's BIOS folder: the page lists
// only the part the host reads, and finds that file.
func TestContentPageListsThePlayStationBIOSTheHostReads(t *testing.T) {
	games := t.TempDir()
	psxDir := filepath.Join(games, "psx")
	if err := os.MkdirAll(filepath.Join(psxDir, catalog.BIOSFolder), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(psxDir, catalog.BIOSFolder, "scph1001.bin"), make([]byte, 512<<10), 0o644); err != nil {
		t.Fatal(err)
	}
	psx := fogcast.InstalledCorePackage{}
	psx.Descriptor.Core = corepackage.Core{ID: protocol.MisterPsxCore, Name: "MiSTer PSX"}
	psx.Descriptor.ROM = &corepackage.ROM{ID: "bios", Role: protocol.FirmwareRole, SourceSize: 512 << 10}
	fake := &contentBIOSFake{
		contentFake: &contentFake{libraries: []catalog.Root{{ID: "psx", System: protocol.PsxPlatform, Path: psxDir}}},
		packages:    []fogcast.InstalledCorePackage{psx},
	}
	page, err := NewContentPage(t.Context(), fake, games, "")
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
	recorder := httptest.NewRecorder()
	page.LoopbackHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/v1/content-page",
		strings.NewReader(`{"systems":["psx"],"core_systems":{"`+protocol.MisterPsxCore+`":"psx"}}`)))
	if recorder.Code != http.StatusOK {
		t.Fatalf("put = %d", recorder.Code)
	}
	bios, err := page.biosState(t.Context())
	if err != nil || len(bios) != 1 || !bios[0].Auto || bios[0].ROMID != "bios" || len(bios[0].Files) != 1 {
		t.Fatalf("bios = %+v err=%v", bios, err)
	}

	// With nothing in its own folder, the page names what the host found in
	// a BIOS folder shared by all systems.
	if err := os.RemoveAll(filepath.Join(psxDir, catalog.BIOSFolder)); err != nil {
		t.Fatal(err)
	}
	fake.shared = "/run/fogcast/shares/a/BIOS/PSX/scph5501.bin"
	bios, err = page.biosState(t.Context())
	if err != nil || len(bios) != 1 || !slices.Equal(bios[0].Files, []string{"scph5501.bin"}) {
		t.Fatalf("shared bios = %+v err=%v", bios, err)
	}
}

// Network shares and USB games drives are read-only, so uploads go to the
// card, into a folder made for them when the system has none there.
func TestContentPageUploadsToTheCardWhenASystemIsOnAShare(t *testing.T) {
	games := t.TempDir()
	fake := &contentFake{libraries: []catalog.Root{
		{ID: "nes-nas", System: protocol.SystemNES, Path: catalog.NetworkShareMountDir + "/a/Games/NES"},
		{ID: "nes-usb", System: protocol.SystemNES, Path: catalog.USBGamesMountDir + "/b/NES"},
		{ID: "snes-nas", System: protocol.SystemSNES, Path: catalog.NetworkShareMountDir + "/a/Games/SNES"},
		{ID: "snes-card", System: protocol.SystemSNES, Path: filepath.Join(games, "SNES")},
	}}
	page, err := NewContentPage(t.Context(), fake, games, "")
	if err != nil {
		t.Fatal(err)
	}
	for system, want := range map[protocol.System]string{protocol.SystemNES: "nes", protocol.SystemSNES: "SNES"} {
		for range 2 {
			if folder, err := page.systemFolder(t.Context(), system); err != nil || folder != filepath.Join(games, want) {
				t.Fatalf("%s folder = %q, %v", system, folder, err)
			}
		}
	}
	if len(fake.libraries) != 5 {
		t.Fatalf("libraries = %+v", fake.libraries)
	}
}
