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
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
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
		app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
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

func TestSettingsStorageExpandsDataPartitionAfterConfirm(t *testing.T) {
	var expands atomic.Int32
	usage := map[string]any{
		"media_objects": 4, "media_bytes": 100 << 20,
		"disk_free_bytes": int64(2) << 30, "disk_total_bytes": int64(8) << 30,
		"data_partition": map[string]any{
			"available":        true,
			"action":           "expand",
			"can_expand":       true,
			"partition_index":  3,
			"current_bytes":    uint64(8) << 30,
			"target_bytes":     uint64(64) << 30,
			"disk_bytes":       uint64(64) << 30,
			"expandable_bytes": uint64(56) << 30,
			"disk_free_bytes":  uint64(2) << 30,
			"disk_total_bytes": uint64(8) << 30,
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "dev", "targets": []map[string]any{{"name": "dev"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(usage)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/storage/expand":
			expands.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"action":          "expand",
				"reboot_required": false,
				"storage": map[string]any{
					"media_objects": 4, "media_bytes": 100 << 20,
					"disk_free_bytes": int64(58) << 30, "disk_total_bytes": int64(64) << 30,
					"data_partition": map[string]any{
						"available": true,
						"action":    "none",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "storage-space", now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-expand") == "8.0 GiB -> 64.0 GiB" })
	focusSettingsRow(t, app, "storage-expand", now)

	app.HandleCommand(CmdSelect, now)
	if got := storageRow(app, "storage-expand"); !strings.Contains(got, "A again to confirm") || expands.Load() != 0 {
		t.Fatalf("first A: %q expands=%d", got, expands.Load())
	}

	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Status == "Data partition expanded to 64.0 GiB."
	})
	if expands.Load() != 1 {
		t.Fatalf("expands = %d, want 1", expands.Load())
	}
	if got := storageRow(app, "storage-space"); got != "58.0 GiB free of 64.0 GiB" {
		t.Fatalf("card space after expand = %q", got)
	}
	if got := storageRow(app, "storage-expand"); got != "" {
		t.Fatalf("storage-expand still shown after completion: %q", got)
	}
}

func TestSettingsStorageCreatesDataPartitionAndReportsReboot(t *testing.T) {
	var expands atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "dev", "targets": []map[string]any{{"name": "dev"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data_partition": map[string]any{
					"available":        true,
					"action":           "create",
					"can_expand":       true,
					"partition_index":  3,
					"target_bytes":     uint64(56) << 30,
					"disk_bytes":       uint64(64) << 30,
					"expandable_bytes": uint64(56) << 30,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/storage/expand":
			expands.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"action":          "create",
				"reboot_required": true,
				"storage": map[string]any{
					"data_partition": map[string]any{
						"available":      true,
						"action":         "none",
						"blocked_reason": "reboot_required",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "storage-space", now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-expand") == "create 56.0 GiB" })
	if got := storageRow(app, "storage-space"); got != "no data partition" {
		t.Fatalf("card space before create = %q", got)
	}
	focusSettingsRow(t, app, "storage-expand", now)
	app.HandleCommand(CmdSelect, now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool {
		return snap.Settings.Status == "Data partition created. Reboot to use it for library storage."
	})
	if expands.Load() != 1 || storageRow(app, "storage-expand") != "blocked (reboot_required)" {
		t.Fatalf("after create: expands=%d row=%q", expands.Load(), storageRow(app, "storage-expand"))
	}
	app.HandleCommand(CmdSelect, now)
	if expands.Load() != 1 {
		t.Fatal("expanded while blocked")
	}
}

func TestSettingsKitHooksDriveWiredNameAndStoragePage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "dev", "targets": []map[string]any{{"name": "dev"}}})
		case "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_objects": 2, "disk_total_bytes": 1 << 20})
		case "/api/v1/content-page":
			_ = json.NewEncoder(w).Encode(map[string]any{"port": 8080, "pin": "123456"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-native")
	app.SetKitDefaultName(func() string { return "Kit A1B2" })
	app.SetKitWiredStatus(func() string { return "Connected  ·  192.168.10.3" })

	app.mu.Lock()
	shown := app.shownKitName()
	app.mu.Unlock()
	if shown != "Kit A1B2" {
		t.Fatalf("shownKitName = %q, want %q", shown, "Kit A1B2")
	}

	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "section-network", now)
	app.HandleCommand(CmdSelect, now)
	snap := app.Snapshot()
	var wiredVal string
	for _, row := range snap.Settings.Rows {
		if row.ID == "wired" {
			wiredVal = row.Value
		}
	}
	if wiredVal != "Connected  ·  192.168.10.3" {
		t.Fatalf("wired row = %q, want Connected · 192.168.10.3", wiredVal)
	}
	app.HandleCommand(CmdBack, now)

	focusSettingsRow(t, app, "section-about", now)
	app.HandleCommand(CmdSelect, now)
	snap = app.Snapshot()
	var kitNameVal string
	for _, row := range snap.Settings.Rows {
		if row.ID == "kit-name" {
			kitNameVal = row.Value
		}
	}
	if kitNameVal != "Kit A1B2 (default)" {
		t.Fatalf("kit-name row = %q, want Kit A1B2 (default)", kitNameVal)
	}
	app.HandleCommand(CmdBack, now)

	focusSettingsRow(t, app, "storage-space", now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-media") == "2 items  ·  0 bytes" })
	if got := storageRow(app, "storage-page"); got != "http://192.168.10.3:8080  ·  PIN 123456" {
		t.Fatalf("storage-page row = %q, want http://192.168.10.3:8080  ·  PIN 123456", got)
	}
}

func TestSettingsStorageTurnsTheGamesPagePINOff(t *testing.T) {
	var required atomic.Bool
	required.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_objects": 2, "disk_total_bytes": 1 << 20})
		case "/api/v1/content-page":
			if r.Method == http.MethodPut {
				var body struct {
					PINRequired bool `json:"pin_required"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				required.Store(body.PINRequired)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"port": 8080, "pin": "123456", "pin_required": required.Load()})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-native")
	app.SetKitWiredStatus(func() string { return "Connected  ·  192.168.10.3" })
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "storage-space", now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-page-pin") == "On" })
	focusSettingsRow(t, app, "storage-page-pin", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool { return strings.HasPrefix(storageRow(app, "storage-page-pin"), "Off") })
	if required.Load() {
		t.Fatal("the host was not told to turn the PIN off")
	}
	if got := storageRow(app, "storage-page"); got != "http://192.168.10.3:8080  ·  no PIN" {
		t.Fatalf("storage-page row = %q", got)
	}
	app.mu.Lock()
	st := app.setupStatusLocked()
	app.mu.Unlock()
	if st.GamesPage != "http://192.168.10.3:8080" || st.GamesPagePIN != "" {
		t.Fatalf("setup status games page = %q pin %q", st.GamesPage, st.GamesPagePIN)
	}
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-page-pin") == "On" })
	app.mu.Lock()
	st = app.setupStatusLocked()
	app.mu.Unlock()
	if st.GamesPagePIN != "123456" {
		t.Fatalf("setup status PIN = %q", st.GamesPagePIN)
	}
}

// A host whose page can't turn its PIN off offers no switch.
func TestSettingsStorageHidesThePINSwitchOnOlderHosts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_objects": 2, "disk_total_bytes": 1 << 20})
		case "/api/v1/content-page":
			_ = json.NewEncoder(w).Encode(map[string]any{"port": 8080, "pin": "123456"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-native")
	app.SetKitWiredStatus(func() string { return "Connected  ·  192.168.10.3" })
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "storage-space", now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-page") != "" })
	if got := storageRow(app, "storage-page-pin"); got != "" {
		t.Fatalf("PIN switch shown on a host without one: %q", got)
	}
}

func TestSettingsStorageTurnsFavoriteCopiesOff(t *testing.T) {
	var enabled atomic.Bool
	enabled.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(map[string]any{"media_objects": 2, "disk_total_bytes": 1 << 20})
		case "/api/v1/library/favorite-copies":
			if r.Method == http.MethodPut {
				var body struct {
					Enabled bool `json:"enabled"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				enabled.Store(body.Enabled)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": enabled.Load(), "games": 3, "bytes": 2048,
				"problems": []map[string]string{{"game_id": "a", "title": "A", "reason": "no_space"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	app.SetKitDisplay("fes-kit-native")
	now := time.Now()
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "storage-space", now)
	want := "  ·  3 games, " + formatStorageSize(2048) + "  ·  no room for 1"
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-favorite-copies") == "On"+want })
	focusSettingsRow(t, app, "storage-favorite-copies", now)
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, "storage-favorite-copies") == "Off"+want })
	if enabled.Load() {
		t.Fatal("the host was not told")
	}
}
