package tenfoot

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// legacyBlobSession is a running fes.simple-computer package whose only
// cassette unit is the generic fes.media.blob, as both the older ZX81 packages
// and the Quartus SMS package declare.
func legacyBlobSession(coreID string) hostclient.SessionResult {
	s := hardwareBoundSession()
	s.GameID = coreID + "-game"
	s.CorePackage.CoreID = coreID
	s.CorePackage.ABI = hostclient.SessionCoreABI{ID: "fes.simple-computer", Major: 1}
	s.CorePackage.ActiveInterfaces = []hostclient.SessionCoreInterface{{ID: "fes.keyboard", Major: 1}, {ID: "fes.media.blob", Major: 1}, {ID: "fes.media.blob-stream", Major: 1}}
	return s
}

func familyRecordsApp(t *testing.T) *App {
	t.Helper()
	app := newTestApp(nil, 1280, 720, 20)
	var records []corecatalog.CoreRecord
	for _, core := range coreinfotest.Cores() {
		records = append(records, corecatalog.CoreRecord{SourceID: corecatalog.OfficialSourceID, Core: core})
	}
	app.SetCoreRecords(records)
	return app
}

// The generic blob cassette is not a ZX81 tape: a live SMS session (same ABI
// and blob interface as an older ZX81 package) must not open the ZX81
// cassette and expansion workbench on Home or F12.
func TestLiveSMSBlobSessionDoesNotOpenZX81Workbench(t *testing.T) {
	app := familyRecordsApp(t)
	app.mu.Lock()
	defer app.mu.Unlock()
	app.roomsIndex = rooms.NewIndex(rooms.Examples())
	app.session = legacyBlobSession("fes.sms")
	app.rememberPlayingSetupLocked("fes.sms")
	if got := app.playingSetupRoomLocked(); got != systemRoomID {
		t.Fatalf("SMS live session setup room %q, want %q", got, systemRoomID)
	}
	app.openPlayingHardwareRoomLocked()
	if app.room == nil || app.room.ID() != systemRoomID {
		t.Fatalf("SMS live session opened room %v, want the system room", app.room)
	}
	app.closeAllRoomsLocked()
}

// An older fes.simple-computer ZX81-family package whose cassette is the
// generic blob still plays in the hardware room: its catalog family is zx81.
func TestLiveLegacyZX81BlobSessionOpensHardwareRoom(t *testing.T) {
	for _, coreID := range []string{"fes.zx81", "fes.ts1000"} {
		app := familyRecordsApp(t)
		app.mu.Lock()
		app.session = legacyBlobSession(coreID)
		app.rememberPlayingSetupLocked(coreID)
		got := app.playingSetupRoomLocked()
		app.mu.Unlock()
		if got != hardwareRoomID {
			t.Fatalf("%s legacy blob session setup room %q, want %q", coreID, got, hardwareRoomID)
		}
	}
}

// With no catalog store (a TamaGo card staged with no core records) only the
// declared ZX81 tape unit picks the hardware room; a generic blob cassette
// does not, whatever the core id.
func TestLiveSetupRoomWithoutCatalogNeedsTheZX81TapeUnit(t *testing.T) {
	app := NewApp(nil, 1280, 720, 20)
	t.Cleanup(app.Stop)
	if app.coreInfo != nil {
		t.Fatal("NewApp kept a catalog store")
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	for _, coreID := range []string{"fes.sms", "fes.zx81"} {
		app.session = legacyBlobSession(coreID)
		app.rememberPlayingSetupLocked(coreID)
		if got := app.playingSetupRoomLocked(); got != systemRoomID {
			t.Fatalf("%s blob session without catalog setup room %q, want %q", coreID, got, systemRoomID)
		}
	}
	app.session = legacyBlobSession("fes.zx81")
	app.session.CorePackage.ActiveInterfaces = append(app.session.CorePackage.ActiveInterfaces, zx81TapeSessionInterface())
	app.rememberPlayingSetupLocked("fes.zx81")
	if got := app.playingSetupRoomLocked(); got != hardwareRoomID {
		t.Fatalf("ZX81 tape session without catalog setup room %q, want %q", got, hardwareRoomID)
	}
}
