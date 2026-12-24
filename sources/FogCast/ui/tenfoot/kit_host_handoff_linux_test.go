//go:build linux

package tenfoot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// The runtime refuses menu frames for a moment while it reads the screen or
// checks its health. A game started in that moment still has to start.
func TestKitHostLaunchOutlastsRefusedMenuFrames(t *testing.T) {
	busy := errors.New("menu request rejected: busy menu display is unavailable")
	for _, tc := range []struct {
		name string
		// refused is how many frames the runtime refuses, Home's last one first.
		refused int
	}{{"Home's last frame", 1}, {"the loading frame too", 4}} {
		t.Run(tc.name, func(t *testing.T) {
			launched := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/session/launch" {
					http.NotFound(w, r)
					return
				}
				launched <- struct{}{}
				_, _ = w.Write([]byte(`{"state":"active"}`))
			}))
			defer server.Close()
			app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
			defer app.Stop()
			app.kitHost = true
			menu := &staleFailMenu{}
			dev, err := gfx.NewMenuDisplayWithPresenter(menu)
			if err != nil {
				t.Fatal(err)
			}
			defer dev.Close()
			dev.SetChangeDriven(true)
			app.SetMenuDisplay(dev)

			ctx, cancel := context.WithTimeout(t.Context(), testwait.Timeout)
			defer cancel()
			started, before := false, 0
			err = framebufferLoop(ctx, Options{Smoke: true}, app, dev, func(app *App, _ time.Time) (bool, error) {
				calls := menu.snapshot()
				switch {
				case calls == 0:
					return false, nil
				case before == 0:
					before = calls
					menu.refuse(busy)
					app.mu.Lock()
					app.status = "Preparing Game"
					app.mu.Unlock()
				case !started && calls > before:
					started = true
					app.mu.Lock()
					app.startLaunchGameLocked(hostclient.Game{ID: "game", Title: "Game", State: "available", RootOnline: true, Launchable: true})
					app.mu.Unlock()
				}
				if calls >= before+tc.refused {
					menu.refuse(nil)
				}
				select {
				case <-launched:
					return true, nil
				default:
				}
				if snap := app.Snapshot(); snap.Launch.Phase == "error" {
					return true, errors.New(snap.Launch.Message)
				}
				return false, nil
			}, "menu-display")
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A display that takes no frame at all ends the launch, and Home comes back.
func TestPresentHoldGivesUpOnARefusedLoadingFrame(t *testing.T) {
	menu := &staleFailMenu{fail: errors.New("menu request rejected")}
	dev, err := gfx.NewMenuDisplayWithPresenter(menu)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	dev.SetChangeDriven(true)
	var hold presentHold
	snap := Snapshot{HostPresentsPaused: true}
	for try := 1; try <= 3; try++ {
		if skip, err := hold.skip(t.Context(), dev, snap); skip || err != nil {
			t.Fatalf("loading frame %d: skip=%v err=%v", try, skip, err)
		}
		dev.Present()
		if err := dev.WaitPending(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := menu.snapshot(); got != try {
			t.Fatalf("%d loading frames sent, want %d", got, try)
		}
	}
	hold.retryUntil = time.Now()
	if skip, err := hold.skip(t.Context(), dev, snap); !skip || err == nil || !strings.Contains(err.Error(), "menu request rejected") {
		t.Fatalf("after the wait: skip=%v err=%v", skip, err)
	}
}

// Play on a scanned cartridge starts the entry the kit host prepares for it.
// So does a retry after that launch failed: the scanned file can't start by
// itself, and its refusal would hide the real reason.
func TestKitHostRetryPreparesTheCartridgeAgain(t *testing.T) {
	packageID := strings.Repeat("b", 64)
	requests := make(chan string, 8)
	launches := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/library/local-core-entry":
			requests <- "prepare"
			_ = json.NewEncoder(w).Encode(hostclient.CoreEntry{GameID: "prepared", CoreID: "mister.nes", PackageID: packageID})
		case "/api/v1/games/prepared":
			_ = json.NewEncoder(w).Encode(hostclient.Game{ID: "prepared", Title: "Game", State: "available", RootOnline: true, Launchable: true})
		case "/api/v1/session/launch":
			requests <- "launch"
			if launches++; launches == 1 {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"BUSY","message":"the kit is busy"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"state":"active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	room, err := rooms.New(testRoomPack(t, "cartridge-retry", `function load() destination.set{kind="game",label="Game",matches={{id="cartridge",title="Game",system="nes",state="available",launchable=false}}} end function draw() end`), rooms.Options{Width: 1280, Height: 720})
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	if err := room.Load(); err != nil {
		t.Fatal(err)
	}
	app := newTestApp(NewClient(server.URL, server.Client()), 1280, 720)
	defer app.Stop()
	app.SetCoreRecords([]corecatalog.CoreRecord{{SourceID: corecatalog.OfficialSourceID, Core: corecatalog.CoreV2{CoreID: "mister.nes", System: "nes", Origin: corecatalog.OriginMiSTerPort}}})
	app.SetKitLocal(&fakeLocalCores{cores: []localcores.Core{{CoreID: "mister.nes", PackageID: packageID, Cartridge: true}}}, &fakePadFeed{})
	app.kitHost, app.room = true, room
	for press := 1; press <= 2; press++ {
		app.HandleCommand(CmdSelect, time.Now())
		for _, want := range []string{"prepare", "launch"} {
			select {
			case got := <-requests:
				if got != want {
					t.Fatalf("press %d: got %s, want %s", press, got, want)
				}
			case <-time.After(testwait.Timeout):
				t.Fatalf("press %d: no %s; launch=%+v", press, want, app.Snapshot().Launch)
			}
		}
		want := []string{"", "host", "ok"}[press]
		for deadline := time.Now().Add(testwait.Timeout); app.Snapshot().Launch.Phase != want; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("press %d: launch=%+v, want %s", press, app.Snapshot().Launch, want)
			}
		}
	}
}
