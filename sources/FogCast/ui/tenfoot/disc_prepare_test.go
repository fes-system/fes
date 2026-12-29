package tenfoot

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

func TestADiscIsPreparedWhileTheMenuStillDraws(t *testing.T) {
	for _, fail := range []bool{false, true} {
		prepare, prepared := make(chan struct{}), make(chan struct{})
		client := &http.Client{Transport: kitHostSessionTransport(func(r *http.Request) (*http.Response, error) {
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v1/session/disc":
				return kitHostResponse(r, http.StatusOK, `{"game_id":"psx-disc","done_bytes":42,"total_bytes":100}`), nil
			case "POST /api/v1/session/disc":
				close(prepare)
				<-prepared
				if fail {
					return kitHostResponse(r, http.StatusBadRequest, `{"error":{"code":"BAD_REQUEST","message":"the card is full"}}`), nil
				}
				return kitHostResponse(r, http.StatusNoContent, ``), nil
			}
			return kitHostResponse(r, http.StatusServiceUnavailable, `{"error":{"code":"TARGET_UNAVAILABLE"}}`), nil
		})}
		app := newTestApp(NewClient("http://kit-host.invalid", client), 1280, 720)
		app.kitHost, app.menuDisplay = true, &gfx.MenuDisplay{}
		app.mu.Lock()
		app.startLaunchGameLocked(hostclient.Game{ID: "psx-disc", Title: "Disc", System: "psx", State: "available", RootOnline: true, Launchable: true})
		launch := app.launch
		app.mu.Unlock()
		select {
		case <-prepare:
		case <-time.After(5 * time.Second):
			t.Fatalf("the disc was not prepared: %+v", launch)
		}
		wait := func(what string, done func() bool) {
			t.Helper()
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				app.mu.Lock()
				ok, launch := done(), app.launch
				app.mu.Unlock()
				if ok {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("%s: %+v", what, launch)
				}
			}
		}
		wait("no percentage", func() bool { return strings.Contains(app.launch.Message, "42%") })
		app.mu.Lock()
		if app.hostPresentsPaused || app.hostLaunchPending != nil || app.launch.Phase != "launching" {
			t.Fatalf("the menu stopped before the disc was ready: %+v", app.launch)
		}
		app.mu.Unlock()
		close(prepared)
		if fail {
			wait("no error", func() bool {
				return app.launch.Phase == "error" && strings.Contains(app.launch.Message, "the card is full") && !app.hostPresentsPaused
			})
			// The box shows the host's words, without "host API 400 CODE: ",
			// as a PlayStation without its BIOS does.
			app.mu.Lock()
			reason := app.launch.ErrorMessage
			app.mu.Unlock()
			if reason != "the card is full" {
				t.Fatalf("reason %q, want the host's words", reason)
			}
		} else {
			wait("no launch", func() bool { return app.hostPresentsPaused && app.hostLaunchPending != nil })
		}
		app.Stop()
	}
}
