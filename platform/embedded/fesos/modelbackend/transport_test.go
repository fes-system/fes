// SPDX-License-Identifier: GPL-3.0-or-later
package modelbackend

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func TestCatalogServesHomeWindowAndReleases(t *testing.T) {
	b := &Backend{entries: []Entry{{ID: "a", Title: "A"}, {ID: "b", Title: "B"}, {ID: "c", Title: "C"}}}
	get := func(path string, out any) {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://model.invalid"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := b.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", path, resp.StatusCode)
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	var page hostclient.GameWindowPage
	get("/api/v1/games/window?grouped=game&offset=1&limit=1&sort=title", &page)
	if page.Total != 3 || page.Offset != 1 || len(page.Games) != 1 || page.Games[0].ID != "b" || page.Games[0].GameKey != "b" || !page.Games[0].Launchable {
		t.Fatalf("window %+v", page)
	}
	get("/api/v1/games/window?offset=9", &page)
	if page.Total != 3 || page.Offset != 3 || len(page.Games) != 0 {
		t.Fatalf("past the end %+v", page)
	}
	var releases struct {
		Key      string            `json:"game_key"`
		Releases []hostclient.Game `json:"releases"`
	}
	get("/api/v1/library/releases?game_key=c", &releases)
	if releases.Key != "c" || len(releases.Releases) != 1 || releases.Releases[0].ID != "c" {
		t.Fatalf("releases %+v", releases)
	}
}
