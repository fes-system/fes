package tenfoot

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// On a kit, an installed core's games come from what the host found in the
// games places; a folder the player took out of the library is offered.
func TestPlacedCoreFolders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/library/places" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"offers":[],"places":[
			{"path":"/media/fat/games","state":"ready","systems":[{"system":"gb","path":"GB","files":2,"root_id":""},{"system":"nes","path":"NES","files":9,"root_id":"n"}]},
			{"path":"/run/fogcast/shares/a","state":"ready","systems":[{"system":"gb","path":"Games/Gameboy","files":412,"root_id":"g"}]}]}`)
	}))
	defer srv.Close()
	app := &App{client: &Client{Client: hostclient.NewClient(srv.URL, srv.Client())}}
	got, err := app.placedCoreFolders(context.Background(), "gb")
	want := []rooms.CatalogFolderMatch{
		{Path: "/run/fogcast/shares/a/Games/Gameboy", Label: "Network share › Games › Gameboy", System: "gb", GameCount: 412, AlreadyAdded: true},
		{Path: "/media/fat/games/GB", Label: "This FES's card › GB", System: "gb", GameCount: 2},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("folders = %+v (%v), want %+v", got, err, want)
	}
}
