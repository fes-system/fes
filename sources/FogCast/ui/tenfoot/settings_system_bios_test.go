package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/coreinfo"
)

// Someone who just added Neo Geo finds its BIOS under Firmware: which files,
// where they go, and the games page address. Storage says what each row is.
func TestSettingsFirmwareNamesTheNeoGeoBIOSAndWhereItGoes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "kit", "targets": []map[string]any{{"name": "kit"}}})
		case "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_objects": 3, "media_bytes": 5 << 20, "unused_objects": 1, "unused_bytes": 1 << 20,
				"disk_total_bytes": int64(58) << 30, "disk_free_bytes": int64(51) << 30})
		case "/api/v1/content-page":
			_ = json.NewEncoder(w).Encode(map[string]any{"port": 8080, "pin": "123456", "pin_required": true})
		case "/api/v1/library/firmware/bundled":
			_ = json.NewEncoder(w).Encode(map[string]any{"firmware": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-native")
	app.SetKitWiredStatus(func() string { return "Connected  ·  192.168.10.120" })
	app.coreInfo = coreinfo.FromRecords([]corecatalog.CoreRecord{
		{Core: corecatalog.CoreV2{CoreID: "mister.neogeo", System: "neogeo", Label: "Neo Geo", ReleaseScope: corecatalog.ReleaseV2}},
	})
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	waitSnapshot(t, app, func(Snapshot) bool {
		return strings.Contains(settingsRowByID(t, app, settingsSectionRowPrefix+settingsSectionFirmware).Value, "Neo Geo needs your files")
	})
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFirmware, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool {
		return strings.Contains(settingsRowByID(t, app, "system-bios-neogeo").Description, "http://192.168.10.120:8080")
	})
	row := settingsRowByID(t, app, "system-bios-neogeo")
	for _, want := range []string{"BIOS folder of your Neo Geo games folder", "sp-s2.sp1 or neo-epo.sp1", "000-lo.lo", "sfix.sfix", "neogeo.zip"} {
		if !strings.Contains(row.Description, want) {
			t.Fatalf("Neo Geo row %q lacks %q", row.Description, want)
		}
	}
	focusSettingsRow(t, app, "system-bios-neogeo", now)
	saveSettingsShot(t, app.Snapshot(), "settings-firmware-neogeo")

	app.HandleCommand(CmdBack, now)
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionStorage, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-page") != "" })
	for id, label := range map[string]string{"storage-media": "Files FES keeps", "storage-unused": "Files nothing uses", "storage-page": "Games page"} {
		if row := settingsRowByID(t, app, id); row.Label != label || row.Description == "" {
			t.Fatalf("%s = %+v", id, row)
		}
	}
	focusSettingsRow(t, app, "storage-media", now)
	saveSettingsShot(t, app.Snapshot(), "settings-storage")

	// On a kit, Games folders has no separate drives row.
	app.HandleCommand(CmdBack, now)
	focusSettingsRow(t, app, settingsSectionRowPrefix+settingsSectionFolders, now)
	app.HandleCommand(CmdSelect, now)
	for _, row := range app.Snapshot().Settings.Rows {
		if row.ID == "drives" {
			t.Fatal("kit Games folders lists BIOS & media drives")
		}
	}
}
