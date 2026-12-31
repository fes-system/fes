package fogcast

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestWindowListsAnArcadeCoresOwnGames(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	library := t.TempDir()
	write := func(name, core string, modified time.Time) {
		t.Helper()
		path := filepath.Join(library, name)
		data := `<x><rbf>` + core + `</rbf><rom index="0"><part>01 02</part></rom></x>`
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Unix(1_700_000_000, 0)
	write("Arkanoid.mra", "Arkanoid", start)
	write("Time Pilot.mra", "TimePilot", start)
	root := catalog.Root{ID: "arcade", System: protocol.ArcadePlatform, Path: library}
	s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, Paths{}, store,
		&fakeServiceScanner{}, &fakeServicePreparer{}, &fakeServiceClient{})
	s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
	scan := func() {
		t.Helper()
		if _, err := (catalog.Scanner{Store: store}).Scan(ctx, []catalog.Root{root}); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(platforms []protocol.System, core string, titles ...string) {
		t.Helper()
		page, err := s.QueryWindow(ctx, catalog.WindowQuery{Query: catalog.Query{Platforms: platforms, CoreIDs: []string{core}, Limit: 10}})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != len(titles) || len(page.Games) != len(titles) {
			t.Fatalf("%s: %d games %+v, want %v", core, page.Total, page.Games, titles)
		}
		for i, title := range titles {
			if page.Games[i].Title != title {
				t.Fatalf("%s lists %q, want %q", core, page.Games[i].Title, title)
			}
		}
	}
	scan()
	arcade := []protocol.System{protocol.ArcadePlatform}
	expect(arcade, "mister.timepilot", "Time Pilot")
	expect(arcade, "mister.arkanoid", "Arkanoid")
	expect(arcade, "mister.pengo")
	expect(nil, "mister.timepilot", "Time Pilot") // Home's Arcade filter names no system.
	expect([]protocol.System{catalog.CorePlatform}, "mister.timepilot")
	// Each game names its own core, for Play on.
	coreOf := func(title string) string {
		t.Helper()
		page, err := store.QueryGames(ctx, catalog.Query{Platforms: arcade, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		for _, game := range page.Games {
			if game.Title == title {
				return s.ArcadeCoreOf(game.ID)
			}
		}
		t.Fatalf("no game %q", title)
		return ""
	}
	if got := coreOf("Arkanoid"); got != "mister.arkanoid" {
		t.Fatalf("Arkanoid's core %q", got)
	}
	if got := coreOf("Time Pilot"); got != "mister.timepilot" {
		t.Fatalf("Time Pilot's core %q", got)
	}

	// A changed MRA is read again.
	write("Arkanoid.mra", "Pengo", start.Add(time.Minute))
	scan()
	expect(arcade, "mister.arkanoid")
	expect(arcade, "mister.pengo", "Arkanoid")
	if got := coreOf("Arkanoid"); got != "mister.pengo" {
		t.Fatalf("Arkanoid's core after its MRA changed %q", got)
	}
}

// The host starts while an arcade library is offline: its games stay with
// their cores, from the saved file or, for a built-in game's zip, by name.
func TestWindowKeepsAnOfflineArcadeLibrarysCoresOverARestart(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.OpenContext(ctx, filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	paths := Paths{LibrarySettings: filepath.Join(t.TempDir(), "library-settings.json")}
	library := filepath.Join(t.TempDir(), "arcade")
	if err := os.Mkdir(library, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"Arkanoid.mra": `<x><rbf>Arkanoid</rbf><rom index="0"><part>01 02</part></rom></x>`,
		"timeplt.zip":  "PK",
	} {
		if err := os.WriteFile(filepath.Join(library, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root := catalog.Root{ID: "arcade", System: protocol.ArcadePlatform, Path: library}
	start := func() *Service {
		s := newService(Config{RequestTimeout: time.Second, UploadTimeout: time.Second}, paths, store,
			&catalog.Scanner{Store: store}, &fakeServicePreparer{}, &fakeServiceClient{})
		s.roots, s.rootsByID = []catalog.Root{root}, map[string]catalog.Root{root.ID: root}
		return s
	}
	if _, err := start().Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(library, library+"-away"); err != nil {
		t.Fatal(err)
	}
	expect := func(s *Service, core string, titles ...string) {
		t.Helper()
		page, err := s.QueryWindow(ctx, catalog.WindowQuery{Query: catalog.Query{Platforms: []protocol.System{protocol.ArcadePlatform}, CoreIDs: []string{core}, Limit: 10}})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, game := range page.Games {
			if game.RootOnline {
				t.Errorf("%s is online", game.Title)
			}
			got = append(got, game.Title)
		}
		if !slices.Equal(got, titles) {
			t.Errorf("%s lists %q, want %q", core, got, titles)
		}
	}
	restarted := start()
	if _, err := restarted.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	expect(restarted, "mister.arkanoid", "Arkanoid")
	expect(restarted, "mister.timepilot", "Time Pilot")

	// Without the file only the built-in game's core is known.
	if err := os.Remove(filepath.Join(filepath.Dir(paths.LibrarySettings), "arcade-cores.json")); err != nil {
		t.Fatal(err)
	}
	expect(start(), "mister.arkanoid")
	expect(start(), "mister.timepilot", "Time Pilot")
}
