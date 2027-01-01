package hostapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type loadKeysService struct {
	fakeService
	resolve chan struct{} // when set, the plan waits for it
	plan    fogcast.LoadKeys
	planned chan string
}

func (s *loadKeysService) LoadKeys(_ context.Context, gameID string) (fogcast.LoadKeys, error) {
	s.planned <- gameID
	if s.resolve != nil {
		<-s.resolve
	}
	return s.plan, nil
}

// The menu's launch has the computer's load command typed. Any other launch,
// and a player who types first, leave the keyboard to the player.
func TestLaunchTypesTheLoadCommandForTheMenu(t *testing.T) {
	const keyPress = `{"event":{"Device":0,"Kind":0,"Action":1,"Code":4100,"Value":0}}`
	for _, tc := range []struct {
		name, field string
		boot        time.Duration
		playerTypes bool
		planned     bool
		want        []string
	}{
		{"menu", `,"load":true`, time.Millisecond, false, true, []string{"100d+0", "1013+2", "1013+2", "1028+0"}},
		{"menu on the kit", `,"load":true`, time.Millisecond, false, true, []string{"100d+0", "1013+2", "1013+2", "1028+0"}},
		{"tool", ``, time.Millisecond, false, false, nil},
		{"player types first", `,"load":true`, 300 * time.Millisecond, true, true, []string{"1004+0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newStreamRig(t)
			game, status := "zx81-maze", tapHIDStatus()
			status.GameID = &game
			service := &loadKeysService{planned: make(chan string, 1), fakeService: fakeService{status: status,
				game: catalog.Game{ID: game, Kind: catalog.SourceKindCorePackage}, launch: protocol.CachedLaunchResponse{Status: status},
				connection: fogcast.TargetConnection{State: "active"}},
				plan: fogcast.LoadKeys{Boot: tc.boot, Keys: []fogcast.LoadKey{{Usage: 0x0d}, {Usage: 0x13, Modifiers: 2}, {Usage: 0x13, Modifiers: 2}, {Usage: 0x28}}}}
			// The kit's own host has no remote input, only a bridge for loads.
			kit, option := tc.name == "menu on the kit", hostapi.WithRemoteInput(rig.input)
			if kit {
				option = hostapi.WithLoadInput(func(string) (host.RemoteInputController, error) { return rig.input, nil })
			}
			handler := hostapi.New(service, option)
			post := func(path, body string) {
				t.Helper()
				request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				request.Host = "127.0.0.1"
				request.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != http.StatusOK {
					t.Fatalf("%s: %d %s", path, response.Code, response.Body)
				}
			}
			post("/api/v1/session/launch", `{"game_id":"`+game+`"`+tc.field+`}`)
			select {
			case <-service.planned:
				if !tc.planned {
					t.Fatal("a launch that did not ask had its load command looked up")
				}
			case <-time.After(100 * time.Millisecond):
				if tc.planned {
					t.Fatal("the load command was not looked up")
				}
			}
			if tc.playerTypes {
				post("/api/v1/session/input/event", keyPress)
			}
			presses := func() (out []string) {
				rig.sink.mu.Lock()
				defer rig.sink.mu.Unlock()
				for _, event := range rig.sink.events {
					if event.Action != 0 {
						out = append(out, fmt.Sprintf("%x+%d", event.Code, event.Reserved))
					}
				}
				return out
			}
			deadline := time.Now().Add(5 * time.Second)
			for len(presses()) < len(tc.want) && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if tc.playerTypes {
				time.Sleep(tc.boot + 100*time.Millisecond)
			}
			if got := presses(); fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("typed %v, want %v", got, tc.want)
			}
			for kit && rig.input.Status().State != host.RemoteInputDetached {
				if time.Now().After(deadline) {
					t.Fatalf("the load's input stayed %s", rig.input.Status().State)
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
}

// A game started while the load command is looked up gets none of its keys.
func TestLoadCommandStaysWithItsLaunch(t *testing.T) {
	rig := newStreamRig(t)
	game, status := "zx81-maze", tapHIDStatus()
	status.GameID = &game
	service := &loadKeysService{planned: make(chan string, 1), resolve: make(chan struct{}), fakeService: fakeService{status: status,
		game: catalog.Game{ID: game, Kind: catalog.SourceKindCorePackage}, launch: protocol.CachedLaunchResponse{Status: status},
		connection: fogcast.TargetConnection{State: "active"}},
		plan: fogcast.LoadKeys{Keys: []fogcast.LoadKey{{Usage: 0x0d}}}}
	handler := hostapi.New(service, hostapi.WithRemoteInput(rig.input))
	for _, load := range []string{`,"load":true`, ``} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/session/launch", strings.NewReader(`{"game_id":"`+game+`"`+load+`}`))
		request.Host = "127.0.0.1"
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("launch: %d %s", response.Code, response.Body)
		}
		if load != "" {
			<-service.planned
		}
	}
	close(service.resolve)
	time.Sleep(100 * time.Millisecond)
	rig.sink.mu.Lock()
	defer rig.sink.mu.Unlock()
	for _, event := range rig.sink.events {
		if event.Action != 0 {
			t.Fatalf("the second launch was typed %x", event.Code)
		}
	}
}
