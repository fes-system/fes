package tenfoot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestPcMidiSynthSettingTogglesPersistsAndSyncs(t *testing.T) {
	t.Parallel()
	var last atomic.Int32
	last.Store(-1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/settings/midi" && r.Method == http.MethodPut {
			var req protocol.MidiSettings
			if json.NewDecoder(r.Body).Decode(&req) == nil {
				if req.Enabled {
					last.Store(1)
				} else {
					last.Store(0)
				}
			}
			_ = json.NewEncoder(w).Encode(req)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	prefsPath := filepath.Join(t.TempDir(), "tenfoot.json")
	app := NewApp(NewClient(srv.URL, srv.Client()), 1280, 720, 0)
	app.SetPrefsPath(prefsPath)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app.mu.Lock()
	app.ctx = ctx
	app.cancel = cancel
	app.setPcMidiSynthLocked(false, true)
	app.mu.Unlock()

	raw, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	var prefs tenfootPrefs
	if err := json.Unmarshal(raw, &prefs); err != nil || prefs.PcMidiSynth == nil || *prefs.PcMidiSynth {
		t.Fatalf("persisted prefs = %s err=%v", raw, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && last.Load() != 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if last.Load() != 0 {
		t.Fatalf("expected synced enabled=false, got %d", last.Load())
	}
}
