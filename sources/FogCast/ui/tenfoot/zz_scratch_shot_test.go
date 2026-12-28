package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestZZScratchStorageShot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "kit", "targets": []map[string]any{{"name": "kit"}}})
		case "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_objects": 3, "media_bytes": 5 << 20, "unused_objects": 1, "unused_bytes": 1 << 20,
				"disk_total_bytes": 58 << 30, "disk_free_bytes": 51 << 30,
				"data_partition": map[string]any{"available": true, "action": "expand", "can_expand": false, "blocked_reason": "already uses the whole card"}})
		case "/api/v1/content-page":
			_ = json.NewEncoder(w).Encode(map[string]any{"port": 8080, "pin": "123456", "pin_required": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-native")
	app.SetKitWiredStatus(func() string { return "Connected  ·  192.168.10.120" })
	app.Start(t.Context())
	t.Cleanup(app.Stop)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "section-storage", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-page") != "" })
	saveSettingsShot(t, app.Snapshot(), "storage")
	app.HandleCommand(CmdBack, now)
	focusSettingsRow(t, app, "section-firmware", now)
	app.HandleCommand(CmdSelect, now)
	time.Sleep(300 * time.Millisecond)
	saveSettingsShot(t, app.Snapshot(), "firmware")
}
