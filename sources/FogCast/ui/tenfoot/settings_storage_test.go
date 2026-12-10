package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func storageRow(app *App, id string) string {
	for _, row := range app.Snapshot().Settings.Rows {
		if row.ID == id {
			return row.Value
		}
	}
	return ""
}

// Storage reads the host's usage when it opens and removes unused media only
// on a second A.
func TestSettingsStorageShowsUsageAndRemovesUnusedMediaAfterConfirm(t *testing.T) {
	var cleanups atomic.Int32
	usage := map[string]any{
		"media_objects": 12, "media_bytes": 300 << 20,
		"unused_objects": 3, "unused_bytes": 40 << 20,
		"catalog_bytes": 310 << 20, "free_bytes": 0,
		"disk_free_bytes": int64(2) << 30, "disk_total_bytes": int64(28) << 30,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "dev", "targets": []map[string]any{{"name": "dev"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(usage)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/storage/unused-media/cleanup":
			cleanups.Add(1)
			after := map[string]any{}
			for k, v := range usage {
				after[k] = v
			}
			after["media_objects"], after["media_bytes"] = 9, 260<<20
			after["unused_objects"], after["unused_bytes"] = 0, 0
			_ = json.NewEncoder(w).Encode(map[string]any{"deleted_objects": 3, "deleted_bytes": 40 << 20, "storage": after})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 0)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "storage-unused", now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-unused") == "3 items  ·  40.0 MiB" })
	if got := storageRow(app, "storage-space"); got != "2.0 GiB free of 28.0 GiB" {
		t.Fatalf("card space = %q", got)
	}
	if got := storageRow(app, "storage-media"); got != "12 items  ·  300 MiB" {
		t.Fatalf("library media = %q", got)
	}
	app.HandleCommand(CmdSelect, now)
	if got := storageRow(app, "storage-unused"); !strings.Contains(got, "A again") || cleanups.Load() != 0 {
		t.Fatalf("first A: %q cleanups=%d", got, cleanups.Load())
	}
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool { return strings.HasPrefix(snap.Settings.Status, "Removed 3 items (40.0 MiB)") })
	if cleanups.Load() != 1 || storageRow(app, "storage-unused") != "nothing to remove" || storageRow(app, "storage-media") != "9 items  ·  260 MiB" {
		t.Fatalf("after cleanup: %d %#v", cleanups.Load(), app.Snapshot().Settings.Rows)
	}
	app.HandleCommand(CmdSelect, now)
	if cleanups.Load() != 1 {
		t.Fatal("removed with nothing unused")
	}
}

func TestFormatStorageSize(t *testing.T) {
	for size, want := range map[int64]string{512: "512 bytes", 1536: "1.5 KiB", 300 << 20: "300 MiB", 2 << 30: "2.0 GiB"} {
		if got := formatStorageSize(size); got != want {
			t.Errorf("formatStorageSize(%d) = %q, want %q", size, got, want)
		}
	}
}

// On the kit, Storage shows the LAN games page's address and PIN when the
// host serves one, and no row when it answers 404.
func TestSettingsStorageShowsTheKitGamesPage(t *testing.T) {
	previous := kitWiredStatus
	kitWiredStatus = func() string { return "Connected  ·  192.0.2.7" }
	t.Cleanup(func() { kitWiredStatus = previous })
	for _, serves := range []bool{true, false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/library/settings":
				_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "dev", "targets": []map[string]any{{"name": "dev"}}})
			case "/api/v1/library/storage":
				_ = json.NewEncoder(w).Encode(map[string]any{"media_objects": 1, "disk_total_bytes": 1 << 20})
			case "/api/v1/content-page":
				if serves {
					_ = json.NewEncoder(w).Encode(map[string]any{"port": 8080, "pin": "042517"})
					return
				}
				http.NotFound(w, r)
			default:
				http.NotFound(w, r)
			}
		}))
		app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720, 0)
		app.SetKitDisplay("fes-kit-test")
		now := time.Now()
		app.HandleCommand(CmdSettings, now)
		focusSettingsRow(t, app, "storage-space", now)
		waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-media") == "1 item  ·  0 bytes" })
		got := storageRow(app, "storage-page")
		if serves && got != "http://192.0.2.7:8080  ·  PIN 042517" {
			t.Fatalf("games page row = %q", got)
		}
		if !serves && got != "" {
			t.Fatalf("games page row without a page = %q", got)
		}
		server.Close()
	}
}
