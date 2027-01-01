package tenfoot

import (
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

// Two installed held-back Amigas with no games each have a tile on SYSTEMS,
// and the second one's opens the system view on that model.
func TestSystemsShowsEachInstalledAmiga(t *testing.T) {
	models := []struct{ id, label, model string }{
		{"fes.amiga", "Amiga 500", "A500"}, {"fes.amiga-600", "Amiga 600", "A600"}, {"fes.amiga-1200", "Amiga 1200", "A1200"},
	}
	cores := homeFixtureCores()
	for i, m := range models {
		if m.id != "fes.amiga-600" {
			cores = append(cores, localcores.Core{PackageID: strings.Repeat(string("9ab"[i]), 64), CoreID: m.id, Name: m.label, ABI: "fes.computer",
				Needs: "firmware", Block: "Needs firmware", Inputs: []string{"keyboard", "mouse"}})
		}
	}
	host := newRoomHost(t)
	client := NewClient(host.server.URL, host.server.Client())
	app := newTestApp(client, 1280, 720)
	for i, m := range models {
		if err := app.coreInfo.Put(coreinfo.Entry{SourceID: corecatalog.OfficialSourceID, Installed: m.id != "fes.amiga-600", Core: corecatalog.CoreV2{
			CoreID: m.id, System: "amiga", FamilyID: "fes.amiga", Label: m.label, CoreClass: corecatalog.ClassComputer, ReleaseScope: corecatalog.ReleaseHeldBack,
			Presentation: &corecatalog.PresentationV2{FamilyLabel: "Amiga", Order: 300 + i, Mark: m.model, Model: m.model, Maker: "Commodore"}}}); err != nil {
			t.Fatal(err)
		}
	}
	startHomeLoungeApp(t, app, t.TempDir(), &fakeLocalCores{cores: cores})
	openKitHomeSystems(t, app)
	focusSystemsTile(t, app, "Amiga 500", func(s Snapshot) bool { return s.Room.Destination.CoreID == "fes.amiga" })
	app.HandleCommand(CmdRight, time.Now())
	snap := waitFor(t, app, "Amiga 1200 focused", func(s Snapshot) bool {
		return s.Room.Destination.Label == "Amiga 1200" && s.Room.Destination.CoreID == "fes.amiga-1200" && !roomTextHas(s, "Amiga 600")
	})
	writeHomeScreenshot(t, snap, "systems-amigas")
	app.HandleCommand(CmdSelect, time.Now())
	snap = waitFor(t, app, "system view on the A1200", func(s Snapshot) bool {
		return s.Room.ID == "example.core" && roomTextHas(s, "Amiga 1200")
	})
	writeHomeScreenshot(t, snap, "systems-amiga-1200")

	// The other tile opens its own model, not the one browsed last.
	app.HandleCommand(CmdBack, time.Now())
	waitFor(t, app, "back on the A1200 tile", func(s Snapshot) bool { return s.Room.Destination.Label == "Amiga 1200" })
	app.HandleCommand(CmdLeft, time.Now())
	waitFor(t, app, "Amiga 500 focused", func(s Snapshot) bool { return s.Room.Destination.Label == "Amiga 500" })
	app.HandleCommand(CmdSelect, time.Now())
	waitFor(t, app, "system view on the A500", func(s Snapshot) bool {
		return s.Room.ID == "example.core" && roomTextHas(s, "GAMES FOR THE A500")
	})
}
