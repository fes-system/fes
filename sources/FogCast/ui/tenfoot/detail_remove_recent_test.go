package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// A played ZX81 core entry can be removed from Home's Continue row without
// entering its workbench, where an unacknowledged firmware card would intercept input.
func TestReleaseHomeRecentRemovesDisplayedCoreEntry(t *testing.T) {
	const targetID, targetTitle = "recent-target-zx81", "A Unique Recent Target"
	const otherID, otherTitle = "keep-other-zx81", "Z Keep Other Title"
	host := newRoomHost(t)
	catalog := []hostclient.Game{
		{ID: targetID, Title: targetTitle, System: "fpga", CoreID: "fes.zx81", PackageID: strings.Repeat("2", 64), State: "available", RootOnline: true, Launchable: true, PlayCount: 1, LastPlayedAt: 123},
		{ID: otherID, Title: otherTitle, System: "fpga", CoreID: "fes.zx81", PackageID: strings.Repeat("2", 64), State: "available", RootOnline: true, Launchable: true},
	}
	host.games = append([]hostclient.Game(nil), catalog...) // the shelf
	var mu sync.Mutex
	var deleted []string
	original, err := url.Parse(host.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(original)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if r.Context().Err() == nil {
			http.Error(w, "fixture host unavailable", http.StatusBadGateway)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/games":
			mu.Lock()
			games := make([]hostclient.Game, 0, len(catalog))
			for _, game := range catalog {
				if r.URL.Query().Get("collection") == "recents" && game.ID != targetID {
					continue
				}
				if platform := r.URL.Query().Get("platform"); platform != "" && game.System != platform {
					continue
				}
				games = append(games, game)
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"games": games})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/platforms":
			_ = json.NewEncoder(w).Encode(map[string]any{"platforms": []hostclient.Platform{{ID: "fpga", Label: "FPGA"}, {ID: "zx81", Label: "ZX81"}}})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/library/core-entries/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v1/library/core-entries/")
			mu.Lock()
			deleted = append(deleted, id)
			for i := range catalog {
				if catalog[i].ID == id {
					catalog = append(catalog[:i], catalog[i+1:]...)
					break
				}
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{"game_id": id})
		default:
			proxy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(server.Close)
	host.server = server
	dir := filepath.Join(t.TempDir(), "launcher")
	prefs := filepath.Join(dir, "tenfoot.json")
	if err := saveTenfootPrefs(prefs, tenfootPrefs{SafeAreaPct: DefaultSafeAreaPct, SetupDone: true}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(prefs)
	if err != nil {
		t.Fatal(err)
	}
	cores := &fakeLocalCores{cores: homeFixtureCores()}
	app := startHomeLoungeOn(t, host, dir, cores, 1280, 720, false)
	// Home opens on the GAMES shelf; Up reaches the Continue row, which
	// leads with the played title.
	waitFor(t, app, "Continue row", func(s Snapshot) bool { return homeFamilySettled(s) && roomHit(s, "continue:1").ID != "" })
	app.HandleCommand(CommandFromKey("up"), time.Now())
	snap := waitFor(t, app, "Continue target", func(s Snapshot) bool {
		return homeFamilySettled(s) && s.Room.Destination.Kind == rooms.KindGame && s.Room.Destination.GameID == targetID && s.Room.Destination.Label == targetTitle
	})
	if snap.FirmwareCard.Open {
		t.Fatal("Home opened the firmware card")
	}
	app.HandleCommand(CommandFromKey("i"), time.Now())
	snap = waitFor(t, app, "target Details", func(s Snapshot) bool { return s.Detail.Open && s.FocusDetail.Title == targetTitle })
	if !snap.Detail.RemoveAvailable || snap.FirmwareCard.Open {
		t.Fatalf("target not removable or firmware card open: %+v", snap.Detail)
	}
	app.HandleCommand(CommandFromKey("x"), time.Now())
	snap = app.Snapshot()
	if !snap.Detail.RemoveConfirm || snap.FocusDetail.Title != targetTitle {
		t.Fatalf("wrong confirmation: %+v", snap.Detail)
	}
	mu.Lock()
	beforeConfirm := len(deleted)
	mu.Unlock()
	if beforeConfirm != 0 {
		t.Fatal("entry removed before confirmation")
	}
	if host.launchCount() != 0 {
		t.Fatal("navigation launched a title")
	}
	app.HandleCommand(CommandFromKey("return"), time.Now())
	waitFor(t, app, "only target removed", func(Snapshot) bool {
		mu.Lock()
		defer mu.Unlock()
		return len(deleted) == 1 && deleted[0] == targetID && len(catalog) == 1 && catalog[0].ID == otherID
	})
	after, err := os.ReadFile(prefs)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("first-use firmware preferences changed")
	}
	if host.launchCount() != 0 {
		t.Fatal("removal launched a title")
	}
}
