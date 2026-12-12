package hostapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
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
	page, err := NewContentPage(context.Background(), fake, games)
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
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
	for range contentPINTries {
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
	page, err := NewContentPage(t.Context(), fake, gamesLink)
	if err != nil {
		t.Fatal(err)
	}
	page.SetPort(8080)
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
