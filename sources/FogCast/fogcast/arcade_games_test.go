package fogcast

import (
	"context"
	"os"
	"path/filepath"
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

	// A changed MRA is read again.
	write("Arkanoid.mra", "Pengo", start.Add(time.Minute))
	scan()
	expect(arcade, "mister.arkanoid")
	expect(arcade, "mister.pengo", "Arkanoid")
}
