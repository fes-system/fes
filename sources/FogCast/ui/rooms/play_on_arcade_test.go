package rooms

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
)

func arcadePresentations() []corecatalog.CoreV2 {
	core := func(id, label string) corecatalog.CoreV2 {
		return corecatalog.CoreV2{
			CoreID: id, FamilyID: id, Label: label, System: "arcade",
			CoreClass: corecatalog.ClassArcade, Origin: corecatalog.OriginMiSTerPort, Source: portSource("MiSTer-devel/Arcade-" + label + "_MiSTer"),
			Presentation: &corecatalog.PresentationV2{FamilyLabel: label},
		}
	}
	return []corecatalog.CoreV2{core("mister.arkanoid", "Arkanoid"), core("mister.pacman", "Pac-Man")}
}

// An arcade game plays on the core its MRA names, so Play on lists that
// core alone, not every installed arcade core. A game whose MRA the host has
// not read yet still lists them all; one whose core is not installed lists
// no core.
func TestPlayOnOffersAnArcadeGameOnlyItsOwnCore(t *testing.T) {
	game := func(id, core string) hostclient.Game {
		return hostclient.Game{ID: id, Title: id, System: "arcade", GameKey: id, ArcadeCore: core, Launchable: true, RootOnline: true, State: "available"}
	}
	svc := &releaseFakeServices{releases: map[string][]hostclient.Game{
		"pacman":  {game("pacman", "mister.pacman")},
		"unread":  {game("unread", "")},
		"missing": {game("missing", "mister.galaga")},
	}}
	script := `
		local play_on = require "play_on"
		local got, left = {}, 3
		local function list(key)
			play_on.load(key, function(rows, err)
				assert(not err, err)
				local seen = {}
				for i, row in ipairs(rows) do seen[i] = row.core_id .. ":" .. row.word end
				got[key] = table.concat(seen, ",")
				left = left - 1
				if left == 0 then store.set("done", got) end
			end)
		end
		function load() list("pacman") list("unread") list("missing") end
		function draw() gfx.paint({{"c", "#000000"}}) end
	`
	r := newRoom(t, memPack(t, "test.play-on-arcade", script, nil), Options{Services: svc, Width: 640, Height: 480, CorePresentations: arcadePresentations})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.store.values["done"] != nil || r.Err() != nil })
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	got := r.store.values["done"].(map[string]any)
	for key, want := range map[string]string{
		"pacman":  "mister.pacman:Ready",
		"unread":  "mister.arkanoid:Ready,mister.pacman:Ready",
		"missing": ":Ready",
	} {
		if got[key] != want {
			t.Errorf("%s: rows %v, want %v", key, got[key], want)
		}
	}
}
