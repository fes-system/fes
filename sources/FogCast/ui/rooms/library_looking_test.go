package rooms

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func (f *revisionServices) setScan(revision int64, scan hostclient.LibraryScanStatus, games ...hostclient.Game) {
	f.setLibrary(revision, games...)
	f.mu.Lock()
	scan.LibraryRevision = revision
	f.scan = scan
	f.mu.Unlock()
}

// scanningServices is a host with hardware, so the core screen keeps its scan.
type scanningServices struct{ revisionServices }

func (*scanningServices) Hardware(context.Context) (hostclient.HardwareSnapshot, error) {
	return hostclient.HardwareSnapshot{}, nil
}

func (*scanningServices) SelectCoreEntryExpansion(context.Context, string, string, string, string) (hostclient.CoreEntryExpansion, error) {
	return hostclient.CoreEntryExpansion{}, nil
}

func smsScan(state string, checked, games int) hostclient.LibraryScanStatus {
	return hostclient.LibraryScanStatus{Generation: 1, Running: state == "scanning", Roots: []hostclient.LibraryScanRoot{
		{RootID: "sms", System: "sms", State: state, Checked: checked, Games: games},
	}}
}

// While FES reads a system's games folder, its screen says so instead of "No
// games yet", shows the first games found and, in the end, all of them.
func TestCoreScreenFollowsTheScanOfItsGamesFolder(t *testing.T) {
	svc := &scanningServices{}
	svc.setScan(1, smsScan("scanning", 1234, 0))
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "fes.sms", Options{Local: local})
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool {
		return frameHas(r.Frame(), "Looking…") && frameHas(r.Frame(), "1,234")
	})
	if f := r.Frame(); frameHas(f, "No games yet") || frameHas(f, "Set it up") {
		t.Fatalf("a scan is running, but the screen says:\n%s", frameText(f))
	}

	svc.setScan(2, smsScan("scanning", 2000, 1), scannedGame("alpha", "sms"))
	stepHomeRetryUntil(t, r, func() bool {
		return frameHas(r.Frame(), "alpha") && frameHas(r.Frame(), "1 in your library, looking for more")
	})

	svc.setScan(3, smsScan("done", 3000, 2), scannedGame("alpha", "sms"), scannedGame("bravo", "sms"))
	stepHomeRetryUntil(t, r, func() bool {
		return frameHas(r.Frame(), "bravo") && frameHas(r.Frame(), "2 in your library") && !frameHas(r.Frame(), "looking for more")
	})
}

func TestCoreScreenSaysNoGamesOnceTheScanFoundNone(t *testing.T) {
	svc := &scanningServices{}
	svc.setScan(1, smsScan("scanning", 5, 0))
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "fes.sms", Options{Local: local})
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "Looking…") })
	svc.setScan(1, smsScan("done", 9, 0))
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "No games yet") })
}

// A folder of files the system can't use says so: "No games yet" would send the
// player back to the folder they already picked.
func TestCoreScreenSaysAFolderHoldsNoGameItCanStart(t *testing.T) {
	svc := &scanningServices{}
	svc.setScan(1, smsScan("done", 14006, 0))
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "fes.sms", Options{Local: local})
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "FES read 14,006 files") })
	if frameHas(r.Frame(), "Set it up to add one") {
		t.Fatalf("the screen says:\n%s", frameText(r.Frame()))
	}
}

// While FES lists a new games place there is no folder to scan yet, but the
// system's folder may still turn up there.
func TestCoreScreenLooksWhileAPlaceIsListed(t *testing.T) {
	svc := &scanningServices{}
	svc.setScan(1, hostclient.LibraryScanStatus{Listing: true, ListingFiles: 5678})
	local := &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true}}}
	r := loadCoreScreen(t, svc, "", "fes.sms", Options{Local: local})
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "Looking…") && frameHas(r.Frame(), "5,678") })
	svc.setScan(1, hostclient.LibraryScanStatus{})
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "No games yet") })
}

// Home lists the games a scan has found while it goes on, and all of them
// once it ends.
func TestHomeShowsGamesWhileAScanRuns(t *testing.T) {
	svc := &revisionServices{}
	svc.setScan(1, smsScan("scanning", 10, 0))
	r := newRoom(t, examplePack(t, "example.home"), Options{
		Width: 1280, Height: 720, Services: svc,
		Local:     &fakeLocalCores{cores: []localcores.Core{{CoreID: "fes.sms", PackageID: coreZXID, Cartridge: true, Launchable: true}}},
		StorePath: filepath.Join(t.TempDir(), "home.state.json"),
	})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "Looking for games") })
	svc.setScan(2, smsScan("scanning", 20, 2), scannedGame("alpha", "sms"), scannedGame("bravo", "sms"))
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 2") })
	svc.setScan(3, smsScan("done", 30, 3), scannedGame("alpha", "sms"), scannedGame("bravo", "sms"), scannedGame("charlie", "sms"))
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "of 3") })
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
}

// Model 3 sets lie in arcade folders, whose scan reports the system "arcade".
// A Model 3 screen that is open follows that scan and shows what it finds.
func TestModel3ScreenFollowsTheScanOfAnArcadeFolder(t *testing.T) {
	arcade := func(state string, checked, games int) hostclient.LibraryScanStatus {
		scan := smsScan(state, checked, games)
		scan.Roots[0].RootID, scan.Roots[0].System = "arcade", "arcade"
		return scan
	}
	svc := &scanningServices{}
	svc.setScan(1, arcade("scanning", 1234, 0))
	opts := model3Options()
	r := loadCoreScreen(t, svc, "", "fes.model3", opts)
	t.Cleanup(r.Close)
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "Looking…") && frameHas(r.Frame(), "1,234") })
	svc.setScan(2, arcade("done", 2000, 1), scannedGame("fighter", "model3"))
	stepHomeRetryUntil(t, r, func() bool { return frameHas(r.Frame(), "fighter") })
}
