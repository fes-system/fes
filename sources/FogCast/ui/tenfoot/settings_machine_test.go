package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/coreoptions"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
	"github.com/fes-system/fes/sources/software/protocol"
)

// recordModelCore records fes.zx81 as the catalog lists it, with the core's own
// options.
func recordModelCore(t *testing.T, app *App) {
	t.Helper()
	raw, err := os.ReadFile("../../../misteross/cores/fes-zx81/fes/options.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema coreoptions.Schema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	e, ok, err := app.coreInfo.Get("fes.zx81")
	if err != nil || !ok {
		t.Fatalf("no fes.zx81 entry: %v", err)
	}
	e.Core.Options = &schema
	e.Core.Compatibility.RequiredInterfaces = append(e.Core.Compatibility.RequiredInterfaces, corecatalog.InterfaceContract{ID: schema.Layout, Major: 1})
	if err := app.coreInfo.Put(coreinfo.Entry{SourceID: corecatalog.OfficialSourceID, Core: e.Core}); err != nil {
		t.Fatal(err)
	}
}

func TestCoreSettingsChooseATitlesModel(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	var mu sync.Mutex
	stale := false
	saved := map[string]protocol.MachineModelSettings{"zx81": {}, "maze": {Model: 2, Memory: 1}}
	revision := map[string]string{"zx81": protocol.MediaRecordAbsent, "maze": strings.Repeat("1", 64)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/library/core-entries":
			_ = json.NewEncoder(w).Encode(map[string]any{"entries": []hostclient.CoreEntry{
				{GameID: "pong", Title: "Pong", CoreID: "fes.pong", PackageID: pkg},
				{GameID: "zx81", Title: "Sinclair ZX81", CoreID: "fes.zx81", PackageID: pkg},
				{GameID: "maze", Title: "Maze", CoreID: "fes.zx81", PackageID: pkg},
			}})
			return
		case "/api/v1/core-packages":
			_, _ = w.Write([]byte(`{"packages":[]}`))
			return
		}
		game := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/library/core-entries/"), "/settings")
		model, ok := saved[game]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			var body struct {
				ExpectedPackageID string                         `json:"expected_package_id"`
				ExpectedRevision  string                         `json:"expected_revision"`
				MachineModel      *protocol.MachineModelSettings `json:"machine_model"`
			}
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&body); err != nil || body.MachineModel == nil || body.ExpectedPackageID != pkg {
				t.Errorf("update %+v err=%v", body, err)
			}
			if stale || body.ExpectedRevision != revision[game] {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"STALE_REVISION","message":"settings changed"}}`))
				return
			}
			model = *body.MachineModel
			saved[game], revision[game] = model, strings.Repeat("2", 64)
		}
		layout := protocol.MachineModelInterface()
		_ = json.NewEncoder(w).Encode(protocol.CoreData{PackageID: pkg, CoreID: "fes.zx81", Mode: "persistent",
			Layout:   &layout,
			Revision: revision[game], GameID: game, MachineModel: &model})
	}))
	t.Cleanup(server.Close)
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	now := time.Now()
	section := func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.machineSettingsAvailableLocked()
	}
	if section() {
		t.Fatal("Core settings offered with no core that has models")
	}
	recordModelCore(t, app)
	if !section() {
		t.Fatal("Core settings missing with a core that has models")
	}
	app.HandleCommand(CmdSettings, now)
	app.mu.Lock()
	app.openSettingsSectionLocked(settingsSectionCoreOptions)
	app.mu.Unlock()
	want := func(text string) {
		t.Helper()
		waitFor(t, app, text, func(snap Snapshot) bool {
			var out []string
			for _, row := range snap.Settings.Rows {
				out = append(out, row.Label+"="+row.Value)
			}
			return strings.Join(out, " ") == text
		})
	}
	press := func(row string, cmd Command) {
		t.Helper()
		app.mu.Lock()
		app.focusSettingsRowLocked(row)
		app.mu.Unlock()
		app.HandleCommand(cmd, now)
	}
	want("Title=Sinclair ZX81 Model=Sinclair ZX81 Memory=16K")
	press(coreOptionPrefix+"model", CmdRight)
	want("Title=Sinclair ZX81 Model=Sinclair ZX80 Memory=16K")
	press(coreOptionPrefix+"memory", CmdLeft)
	want("Title=Sinclair ZX81 Model=Sinclair ZX80 Memory=As sold")
	press(coreOptionPrefix+"model", CmdSortCycle)
	want("Title=Sinclair ZX81 Model=Sinclair ZX81 Memory=As sold")
	press(coreOptionTitleRow, CmdRight)
	want("Title=Maze Model=Timex Sinclair 1000 Memory=As sold")
	mu.Lock()
	stale = true
	mu.Unlock()
	press(coreOptionPrefix+"model", CmdRight)
	waitFor(t, app, "the refusal", func(snap Snapshot) bool { return strings.Contains(snap.Settings.Status, "not saved") })
	want("Title=Maze Model=Timex Sinclair 1000 Memory=As sold")
	mu.Lock()
	defer mu.Unlock()
	if saved["zx81"] != (protocol.MachineModelSettings{Memory: 1}) || saved["maze"] != (protocol.MachineModelSettings{Model: 2, Memory: 1}) {
		t.Fatalf("kit holds %+v", saved)
	}
}
