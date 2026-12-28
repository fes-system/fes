//go:build sdl3

// SPDX-License-Identifier: GPL-3.0-or-later
package tenfoot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/remoteinput"
)

// Exercise the mapped buttons through the real paired Stop path. The
// guest can be stopped and a failed save retried even with no picture.
func TestSDLNDSStopRetry(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !initSDLGamepadSubsystem() {
		if os.Getenv("FOGCAST_REQUIRE_SDL3") == "1" {
			t.Fatal(sdlError())
		}
		t.Skip(sdlError())
	}
	defer quitSDLGamepadSubsystem()
	a := ndsInputFixture(t, nil)
	expected := a.session.CorePackage
	var stops atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/session/stop" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var body struct {
			Retain bool `json:"retain_lease"`
			Play   struct {
				ID         string `json:"id"`
				Package    string `json:"package_id"`
				Generation uint64 `json:"generation"`
			} `json:"expected_session"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || !body.Retain || body.Play.ID != "play" || body.Play.Package != expected.PackageID || body.Play.Generation != expected.Generation {
			t.Errorf("unbound Stop %+v (%v)", body, err)
		}
		if stops.Add(1) == 1 {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"state":"active","error":{"code":"SAVE_FAILED","message":"retry"}}`)
			return
		}
		fmt.Fprint(w, `{"state":"idle"}`)
	}))
	defer server.Close()
	a.client = NewClient(server.URL, launcherHTTPClient("test", "paired"))
	a.nds = nil
	pads := newSDLPadSet()
	defer pads.close()
	id, remove, err := attachVirtualSDLPadForTest(a, pads)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	sdlPadForTest(pads, id).settingsCombo = true
	held := map[Command]bool{}
	poll := func() {
		t.Helper()
		if pollGamepads(a, pads, held, nil, time.Now()) || len(held) != 0 {
			t.Fatal("pad escaped DS controls", held)
		}
	}
	button := func(b remoteinput.Code, down bool) {
		t.Helper()
		if err := setVirtualSDLButtonForTest(pads, id, b, down); err != nil {
			t.Fatal(err)
		}
		poll()
	}
	guide := func(down bool) {
		t.Helper()
		if err := setVirtualSDLGuideForTest(pads, id, down); err != nil {
			t.Fatal(err)
		}
		poll()
	}
	check := func(want int32, retry bool) {
		t.Helper()
		a.mu.Lock()
		done := a.stopWait
		a.mu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				t.Fatal("Stop did not complete")
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if stops.Load() != want || a.retryStopLock != retry {
			t.Fatalf("stops=%d retry=%v phase=%s %s", stops.Load(), a.retryStopLock, a.stopPhase, a.stopMessage)
		}
	}
	guide(true) // Already held at handoff.
	guide(false)
	for _, b := range []remoteinput.Code{remoteinput.ButtonStart, remoteinput.ButtonSelect} {
		button(b, true)
		button(b, false)
	}
	check(0, false)
	guide(true)
	check(1, true)
	poll() // Holding Guide cannot auto-retry.
	guide(false)
	button(remoteinput.ButtonSelect, true)
	check(1, true)
	button(remoteinput.ButtonStart, true)
	check(2, false)
	if a.session.State != "idle" {
		t.Fatal(a.session.State)
	}
	button(remoteinput.ButtonSelect, false)
	button(remoteinput.ButtonStart, false)
}
