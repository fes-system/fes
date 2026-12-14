package tenfoot

import (
	"testing"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo/coreinfotest"
)

func TestSetCoreRecordsGivesATamaGoAppTheStagedEntries(t *testing.T) {
	app := NewApp(nil, 1280, 720, 10)
	app.SetCoreRecords(nil)
	if app.coreInfo != nil || !app.coreReleased("fes.pong") {
		t.Fatal("no staged records must keep listing every core")
	}
	app.SetCoreRecords([]corecatalog.CoreRecord{})
	if app.coreInfo == nil || app.coreReleased("fes.pong") {
		t.Fatal("an empty records file must hold back every core")
	}
	app = NewApp(nil, 1280, 720, 10)
	var records []corecatalog.CoreRecord
	for _, core := range coreinfotest.Cores() {
		records = append(records, corecatalog.CoreRecord{SourceID: corecatalog.OfficialSourceID, Core: core})
	}
	app.SetCoreRecords(records)
	if app.coreInfo == nil || len(app.coreInfo.Presented()) == 0 {
		t.Fatal("staged records not kept")
	}
	if !app.coreReleased("fes.zx81") || app.coreReleased("fes.pong") || app.coreReleased("fes.unrecorded") {
		t.Fatal("release scope does not come from the staged records")
	}
	if got := app.coreInfo.Name("fes.zx81", "fallback"); got == "fallback" {
		t.Fatal("name does not come from the staged records")
	}
}
