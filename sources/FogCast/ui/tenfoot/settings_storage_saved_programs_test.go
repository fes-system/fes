package tenfoot

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A saved ZX81 program has its own Storage row; A asks once more, and only
// the second A deletes it.
func TestSettingsStorageDeletesASavedProgramAfterConfirm(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	var mu sync.Mutex
	var deletes []string
	programs := []map[string]any{{"game_id": "g1", "media_id": digest, "name": "Saved program 2026-12-30 10:00", "machine": "ZX81", "size": 1200, "created_at": 7}}
	usage := map[string]any{"media_objects": 1, "media_bytes": 1200, "disk_free_bytes": int64(2) << 30, "disk_total_bytes": int64(28) << 30}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/api/v1/library/settings":
			_ = json.NewEncoder(w).Encode(map[string]any{"selected_target": "dev", "targets": []map[string]any{{"name": "dev"}}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/storage":
			_ = json.NewEncoder(w).Encode(usage)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/storage/zx81-saves":
			_ = json.NewEncoder(w).Encode(map[string]any{"programs": programs})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/library/storage/zx81-saves/g1/"+digest:
			deletes = append(deletes, r.URL.Path)
			programs = nil
			after := map[string]any{"media_objects": 0, "media_bytes": 0, "disk_free_bytes": int64(2) << 30, "disk_total_bytes": int64(28) << 30}
			_ = json.NewEncoder(w).Encode(map[string]any{"deleted_objects": 1, "deleted_bytes": 1200, "storage": after})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	deleteCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(deletes)
	}
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	now := time.Now()
	id := "storage-saved-g1/" + digest
	app.HandleCommand(CmdSettings, now)
	focusSettingsRow(t, app, "storage-unused", now)
	waitSnapshot(t, app, func(Snapshot) bool { return storageRow(app, id) == "ZX81  ·  1.2 KiB" })
	focusSettingsRow(t, app, id, now)
	app.HandleCommand(CmdSelect, now)
	if got := storageRow(app, id); !strings.Contains(got, "A again") || deleteCount() != 0 {
		t.Fatalf("first A: %q deletes=%d", got, deleteCount())
	}
	app.HandleCommand(CmdSelect, now)
	waitSnapshot(t, app, func(snap Snapshot) bool { return snap.Settings.Status == "Deleted Saved program 2026-12-30 10:00." })
	if deleteCount() != 1 || storageRow(app, id) != "" || storageRow(app, "storage-media") != "0 items  ·  0 bytes" {
		t.Fatalf("after delete: %d %#v", deleteCount(), app.Snapshot().Settings.Rows)
	}
}
