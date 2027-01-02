package rooms

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

type releaseFakeServices struct {
	windowedFakeServices
	releases map[string][]hostclient.Game
}

func (f *releaseFakeServices) GameReleases(_ context.Context, key string) ([]hostclient.Game, error) {
	return f.releases[key], nil
}

func playOnPresentations() []corecatalog.CoreV2 {
	var out []corecatalog.CoreV2
	for _, c := range coreinfotest.Cores() {
		switch c.CoreID {
		case "fes.spectrum", "fes.c64":
			out = append(out, c)
		case "fes.sms":
			c.Presentation = &corecatalog.PresentationV2{FamilyLabel: "Master System"}
			out = append(out, c)
			port := c
			port.CoreID = "mister.sms"
			port.Origin, port.Source = corecatalog.OriginMiSTerPort, portSource("MiSTer-devel/SMS_MiSTer")
			port.Presentation = &corecatalog.PresentationV2{FamilyLabel: "Master System", Model: "MiSTer port"}
			out = append(out, port)
		}
	}
	return out
}

// gameBoyPresentations is one Game Boy core that takes Game Boy Color files.
func gameBoyPresentations() []corecatalog.CoreV2 {
	return []corecatalog.CoreV2{{
		CoreID: "mister.gameboy", FamilyID: "mister-gameboy", Label: "Game Boy", System: "gb",
		CoreClass: corecatalog.ClassHandheld, Origin: corecatalog.OriginMiSTerPort, Source: portSource("MiSTer-devel/Gameboy_MiSTer"),
		MediaProfile: corecatalog.MediaProfileV2{Extensions: []string{".gbc", ".gb"}, RequiresMedia: true},
		Presentation: &corecatalog.PresentationV2{FamilyLabel: "Game Boy", Media: "Cartridge"},
	}}
}

func TestPlayOnPairsReleasesWithCoresAndRemembersPick(t *testing.T) {
	svc := &releaseFakeServices{
		windowedFakeServices: windowedFakeServices{fakeServices: fakeServices{games: []hostclient.Game{
			{ID: "fpga-elite-spectrum", Title: "Elite", System: "fpga", GameKey: "elite", Launchable: true, RootOnline: true, State: "available"},
		}}},
		releases: map[string][]hostclient.Game{"elite": {
			{ID: "fpga-elite-spectrum", Title: "Elite", System: "fpga", CoreID: "fes.spectrum", GameKey: "elite", Launchable: true, RootOnline: true, State: "available"},
			{ID: "fpga-elite-c64", Title: "Elite", System: "fpga", CoreID: "fes.c64", GameKey: "elite", RootOnline: true, State: "available"},
			{ID: "sms-elite", Title: "Elite", System: "sms", GameKey: "elite", Launchable: true, RootOnline: true, State: "available"},
		}},
	}
	script := `
		local play_on = require "play_on"
		function load()
			library.window({ limit = 24, by_game = true }, function(page, err)
				assert(not err, err)
				assert(page.games[1].game_key == "elite", "window row has no game_key")
				play_on.load("elite", function(rows, err2)
					assert(not err2, err2)
					local seen = {}
					for i, row in ipairs(rows) do
						seen[i] = row.core_id .. ":" .. row.system .. ":" .. row.word .. ":" .. tostring(row.port) .. ":" .. row.origin_name
					end
					local first = play_on.default(rows).core_id
					-- A remembered core for a system not picked last stays
					-- behind the first Ready row while it is Unavailable.
					store.set("play_on", { by_system = { c64 = "fes.c64" }, last_system = "spectrum" })
					local skipped = play_on.default(rows).core_id
					play_on.pick(rows[2])
					store.set("done", { rows = table.concat(seen, ","), first = first, skipped = skipped, picked = play_on.default(rows).core_id })
				end)
			end)
		end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`
	pack := memPack(t, "test.play-on", script, nil)
	r := newRoom(t, pack, Options{Services: svc, Width: 640, Height: 480, CorePresentations: playOnPresentations})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.store.values["done"] != nil || r.Err() != nil })
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	got := r.store.values["done"].(map[string]any)
	want := "fes.c64:c64:Unavailable:false:FES,fes.sms:sms:Ready:false:FES,fes.spectrum:spectrum:Ready:false:FES,mister.sms:sms:Ready:true:MiSTer"
	if got["rows"] != want {
		t.Fatalf("rows = %v\nwant   %v", got["rows"], want)
	}
	if got["first"] != "fes.sms" || got["skipped"] != "fes.sms" || got["picked"] != "fes.sms" {
		t.Fatalf("default = %v, with unavailable remembered = %v, after pick = %v", got["first"], got["skipped"], got["picked"])
	}
	svc.muWin.Lock()
	byGame := len(svc.winQueries) == 1 && svc.winQueries[0].ByGame
	svc.muWin.Unlock()
	if !byGame {
		t.Fatalf("window queries = %+v", svc.winQueries)
	}
	r.Step(time.Now())
}

// A core whose catalog entry takes a second system's file types plays that
// system's releases as well.
func TestPlayOnPairsASecondSystemsReleases(t *testing.T) {
	svc := &releaseFakeServices{releases: map[string][]hostclient.Game{"links": {
		{ID: "gb-links", Title: "Links", System: "gb", GameKey: "links", Launchable: true, RootOnline: true, State: "available"},
		{ID: "gbc-links", Title: "Links DX", System: "gbc", GameKey: "links", Launchable: true, RootOnline: true, State: "available"},
		{ID: "gba-links", Title: "Links Advance", System: "gba", GameKey: "links", Launchable: true, RootOnline: true, State: "available"},
	}}}
	script := `
		local play_on = require "play_on"
		function load()
			play_on.load("links", function(rows, err)
				assert(not err, err)
				local seen = {}
				for i, row in ipairs(rows) do seen[i] = row.game.id .. ">" .. row.core_id .. ":" .. row.system end
				table.sort(seen)
				store.set("done", { rows = table.concat(seen, ",") })
			end)
		end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`
	r := newRoom(t, memPack(t, "test.play-on-two", script, nil), Options{Services: svc, Width: 640, Height: 480, CorePresentations: gameBoyPresentations})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.store.values["done"] != nil || r.Err() != nil })
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	want := "gb-links>mister.gameboy:gb,gba-links>:gba,gbc-links>mister.gameboy:gbc"
	if got := r.store.values["done"].(map[string]any)["rows"]; got != want {
		t.Fatalf("rows = %v\nwant   %v", got, want)
	}
}

// A game no installed core is known for shows its system's name, not its id.
func TestPlayOnNamesASystemWithoutACore(t *testing.T) {
	svc := &releaseFakeServices{releases: map[string][]hostclient.Game{"mixed": {
		{ID: "disc", Title: "Disc", System: "pcecd", GameKey: "mixed", Launchable: true, RootOnline: true, State: "available"},
		{ID: "set", Title: "Set", System: "model3", GameKey: "mixed", Launchable: true, RootOnline: true, State: "available"},
		{ID: "odd", Title: "Odd", System: "unheard-of", GameKey: "mixed", Launchable: true, RootOnline: true, State: "available"},
	}}}
	script := `
		local play_on = require "play_on"
		function load()
			play_on.load("mixed", function(rows, err)
				assert(not err, err)
				local seen = {}
				for i, row in ipairs(rows) do seen[i] = row.game.id .. ":" .. row.label end
				table.sort(seen)
				store.set("done", { rows = table.concat(seen, ",") })
			end)
		end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`
	r := newRoom(t, memPack(t, "test.play-on-names", script, nil), Options{Services: svc, Width: 640, Height: 480, CorePresentations: gameBoyPresentations})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.store.values["done"] != nil || r.Err() != nil })
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	want := "disc:PC Engine CD,odd:unheard-of,set:Sega Model 3"
	if got := r.store.values["done"].(map[string]any)["rows"]; got != want {
		t.Fatalf("rows = %v\nwant   %v", got, want)
	}
}

func TestLibraryReleasesWithoutGroupingReportsError(t *testing.T) {
	script := `
		function load()
			library.releases("elite", function(rows, err)
				store.set("done", { err = err or "" })
			end)
			library.window({ by_game = true }, function(_, err)
				store.set("window", { err = err or "" })
			end)
		end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`
	pack := memPack(t, "test.releases-missing", script, nil)
	r := newRoom(t, pack, Options{Services: &fakeServices{}, Width: 640, Height: 480})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.store.values["done"] != nil && r.store.values["window"] != nil })
	for _, key := range []string{"done", "window"} {
		if got := r.store.values[key].(map[string]any)["err"]; got != errNoGameGrouping.Error() {
			t.Fatalf("%s err = %v", key, got)
		}
	}
}

// A scanned cartridge on a kit is Ready on a core whose package boots a
// cartridge image, and Unavailable on one that does not.
func TestPlayOnCountsKitCartridgesOnlyOnCartridgeCores(t *testing.T) {
	svc := &releaseFakeServices{releases: map[string][]hostclient.Game{"alex": {
		{ID: "sms-alex", Title: "Alex", System: "sms", GameKey: "alex", RootOnline: true, State: "available"},
	}}}
	script := `
		local play_on = require "play_on"
		function load()
			play_on.load("alex", function(rows, err)
				assert(not err, err)
				local seen = {}
				for i, row in ipairs(rows) do seen[i] = row.core_id .. ":" .. row.word end
				store.set("done", { rows = table.concat(seen, ",") })
			end)
		end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`
	local := &fakeLocalCores{cores: []localcores.Core{
		{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true},
		{CoreID: "mister.sms", PackageID: coreZXID},
	}}
	r := newRoom(t, memPack(t, "test.play-on-kit", script, nil), Options{Services: svc, Local: local, Width: 640, Height: 480, CorePresentations: playOnPresentations})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepUntil(t, r, func(Frame) bool { return r.store.values["done"] != nil || r.Err() != nil })
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	if got, want := r.store.values["done"].(map[string]any)["rows"], "fes.sms:Ready,mister.sms:Unavailable"; got != want {
		t.Fatalf("rows = %v, want %v", got, want)
	}
}

// heldLocalCores answers once release is closed.
type heldLocalCores struct {
	fakeLocalCores
	release chan struct{}
	lists   atomic.Int32
}

func (f *heldLocalCores) List(ctx context.Context) ([]localcores.Core, error) {
	select {
	case <-f.release:
		f.lists.Add(1)
		return f.fakeLocalCores.List(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Home loads a page of games at once. Each kit cartridge among them waits for
// the one read of the kit's core list, and a game without one does not.
func TestPlayOnKitCartridgesWaitForTheCoreList(t *testing.T) {
	cartridge := func(key string) []hostclient.Game {
		return []hostclient.Game{{ID: "sms-" + key, Title: key, System: "sms", GameKey: key, RootOnline: true, State: "available"}}
	}
	svc := &releaseFakeServices{releases: map[string][]hostclient.Game{
		"alex": cartridge("alex"), "wonder": cartridge("wonder"), "zool": cartridge("zool"),
		"elite": {{ID: "fpga-elite", Title: "Elite", System: "fpga", CoreID: "fes.spectrum", GameKey: "elite", Launchable: true, RootOnline: true, State: "available"}},
	}}
	script := `
		local play_on = require "play_on"
		function load()
			for _, key in ipairs({ "alex", "wonder", "zool", "elite" }) do
				play_on.load(key, function(rows, err)
					assert(not err, err)
					local seen = {}
					for i, row in ipairs(rows) do seen[i] = row.core_id .. ":" .. row.word end
					store.set(key, { rows = table.concat(seen, ",") })
				end)
			end
		end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`
	for _, tc := range []struct {
		name    string
		listErr error
		want    string
	}{
		{"list read", nil, "fes.sms:Ready,mister.sms:Unavailable"},
		{"list failed", errors.New("no list"), "fes.sms:Unavailable,mister.sms:Unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := &heldLocalCores{release: make(chan struct{}), fakeLocalCores: fakeLocalCores{listErr: tc.listErr, cores: []localcores.Core{
				{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true},
				{CoreID: "mister.sms", PackageID: coreZXID},
			}}}
			r := newRoom(t, memPack(t, "test.play-on-wait", script, nil), Options{Services: svc, Local: local, Width: 640, Height: 480, CorePresentations: playOnPresentations})
			if err := r.Load(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			rows := func(key string) any {
				if done, ok := r.store.values[key].(map[string]any); ok {
					return done["rows"]
				}
				return nil
			}
			stepUntil(t, r, func(Frame) bool { return rows("elite") != nil })
			for _, key := range []string{"alex", "wonder", "zool"} {
				if got := rows(key); got != nil {
					t.Fatalf("%s rows = %v before the core list was read", key, got)
				}
			}
			close(local.release)
			stepUntil(t, r, func(Frame) bool { return rows("alex") != nil && rows("wonder") != nil && rows("zool") != nil })
			for _, key := range []string{"alex", "wonder", "zool"} {
				if got := rows(key); got != tc.want {
					t.Errorf("%s rows = %v, want %v", key, got, tc.want)
				}
			}
			if n := local.lists.Load(); n != 1 {
				t.Errorf("core list read %d times", n)
			}
		})
	}
}
