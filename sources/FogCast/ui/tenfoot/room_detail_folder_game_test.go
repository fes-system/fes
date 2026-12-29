package tenfoot

import (
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

type nopPadFeed struct{}

func (nopPadFeed) Send(remoteinput.Event, time.Time) error { return nil }
func (nopPadFeed) Close()                                    {}

// Y on a game in Game info: a folder game the kit host starts through an
// entry of its own is browse-only to the host, but Details says Ready when a
// core that plays its system is installed, as Confirm does.
func TestRoomDetailsCallsAFolderGameReadyOnTheKit(t *testing.T) {
	app := removeTestApp(t, nil)
	defer app.Stop()
	app.SetCoreRecords([]corecatalog.CoreRecord{
		{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "fes.atari-st", System: "atari-st", Origin: corecatalog.OriginFESNative}},
	})
	game := hostclient.Game{ID: "st-one", Title: "ST One", System: "atari-st", RootOnline: true, State: "available", Launchable: false}
	if game.LaunchBlock() != hostclient.LaunchBrowseOnly || !game.KitHostCartridgeEligible() {
		t.Fatalf("fixture block=%q", game.LaunchBlock())
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	app.roomDetail = game
	if d := app.detailPlayLocked(); d.Availability == rooms.AvailReady {
		t.Fatalf("ready before the kit knows its cores: %+v", d)
	}
	app.kitHost = true
	app.localCores = &fakeLocalCores{}
	app.localFeed = nopPadFeed{}
	app.localInstallKnown = true
	app.localInstalledAt = time.Now()
	pkg := strings.Repeat("a", 64)
	app.localInstalled = map[string]string{"fes.atari-st": pkg}
	app.localCartridges = map[string]string{"fes.atari-st": pkg}
	d := app.detailPlayLocked()
	if d.Availability != rooms.AvailReady || strings.Contains(d.Status, "browse-only") {
		t.Fatalf("details = %s %q", d.Availability, d.Status)
	}
	if c := detailReadiness(d); c.State != loungeStateReady {
		t.Fatalf("readiness = %+v", c)
	}
}
