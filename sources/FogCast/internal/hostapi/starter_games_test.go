package hostapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/objectarchive"
	"github.com/fes-system/fes/sources/software/internal/startergame"
)

func starterArchive(t *testing.T, id, system, file string, data []byte) []byte {
	t.Helper()
	pin := startergame.Location{URL: "https://example.invalid/g.zip", SHA256: strings.Repeat("e", 64)}
	m := startergame.Manifest{
		Format: startergame.Format, ID: id, Name: "Game", Version: "1", System: system, Author: "Someone",
		File: file, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
		Licence: "GPL-3.0-or-later", LicenceName: "GPL v3+", LicenceFile: "COPYING", Notice: "(c) Someone",
		Origins: []startergame.Location{pin}, Sources: []startergame.Location{pin},
	}
	raw, _ := json.Marshal(m)
	packed, err := objectarchive.Pack([]objectarchive.File{{Name: startergame.ManifestName, Data: raw}, {Name: file, Data: data}, {Name: "COPYING", Data: []byte("GPL")}})
	if err != nil {
		t.Fatal(err)
	}
	return packed
}

func putStarterGame(t *testing.T, server *httptest.Server, id string, body []byte) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, server.URL+"/api/v1/library/starter-games/"+id, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestStarterGameInstallsIntoTheSystemsStarterFolder(t *testing.T) {
	page, fake, _, games := contentPageFixture(t)
	mux := http.NewServeMux()
	mux.Handle("PUT /api/v1/library/starter-games/{id}", page.StarterGameHandler())
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	archive := starterArchive(t, "thwaite", "nes", "thwaite.nes", []byte("NES\x1a game"))
	if resp := putStarterGame(t, server, "thwaite", archive); resp.StatusCode != http.StatusOK {
		t.Fatalf("install = %d", resp.StatusCode)
	}
	folder := filepath.Join(games, "nes", StarterGamesFolder)
	if data, err := os.ReadFile(filepath.Join(folder, "thwaite.nes")); err != nil || string(data) != "NES\x1a game" {
		t.Fatalf("game %q %v", data, err)
	}
	if text, err := os.ReadFile(filepath.Join(folder, ".licences", "thwaite", "COPYING")); err != nil || string(text) != "GPL" {
		t.Fatalf("licence %q %v", text, err)
	}
	if libraries := fake.LibrarySettings().Libraries; len(libraries) != 1 || libraries[0].System != "nes" || libraries[0].Path != filepath.Join(games, "nes") {
		t.Fatalf("libraries %+v", libraries)
	}
	// The same game again is a no-op; a different file under its name is not.
	if resp := putStarterGame(t, server, "thwaite", archive); resp.StatusCode != http.StatusOK {
		t.Fatalf("reinstall = %d", resp.StatusCode)
	}
	other := starterArchive(t, "thwaite2", "nes", "thwaite.nes", []byte("NES\x1a other"))
	if resp := putStarterGame(t, server, "thwaite2", other); resp.StatusCode != http.StatusConflict {
		t.Fatalf("clashing install = %d", resp.StatusCode)
	}
}

func TestStarterGameRefusesBadArchives(t *testing.T) {
	page, _, _, games := contentPageFixture(t)
	mux := http.NewServeMux()
	mux.Handle("PUT /api/v1/library/starter-games/{id}", page.StarterGameHandler())
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	good := starterArchive(t, "thwaite", "nes", "thwaite.nes", []byte("game"))
	corrupt := append([]byte(nil), good...)
	corrupt[bytes.LastIndex(corrupt, []byte("game"))] ^= 0xff
	cases := map[string]struct {
		id   string
		body []byte
		want int
	}{
		"id differs from manifest": {"other", good, http.StatusBadRequest},
		"corrupt":                  {"thwaite", corrupt, http.StatusBadRequest},
		"wrong extension":          {"thwaite", starterArchive(t, "thwaite", "nes", "thwaite.exe", []byte("game")), http.StatusBadRequest},
		"unknown system":           {"thwaite", starterArchive(t, "thwaite", "vectrex9", "thwaite.nes", []byte("game")), http.StatusBadRequest},
		"bad id":                   {"Thwaite", good, http.StatusBadRequest},
	}
	for name, c := range cases {
		if resp := putStarterGame(t, server, c.id, c.body); resp.StatusCode != c.want {
			t.Errorf("%s = %d, want %d", name, resp.StatusCode, c.want)
		}
	}
	if entries, _ := os.ReadDir(games); len(entries) != 0 {
		t.Fatalf("games folder holds %v after refused installs", entries)
	}
}
