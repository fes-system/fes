package hostapi_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestExplicitInputAttachPreservesOnlyReadyMatchingBinding(t *testing.T) {
	for _, change := range []string{"none", "generation", "package", "core", "keyboard", "hid", "gamepad", "keypad", "mouse", "not_ready"} {
		t.Run(change, func(t *testing.T) {
			core := "fes.c64"
			status := protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &core,
				CorePackage: &protocol.CorePackageStatus{
					PackageID: strings.Repeat("a", 64), Generation: 7, Gamepad: true,
					ABI:              protocol.RuntimeContract{ID: "fes.computer", Major: 1},
					ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.keyboard.hid", Major: 1}, {ID: "fes.gamepad.ports", Major: 1}},
				}}
			service := &fakeService{status: status}
			input := &fakeRemoteInput{status: host.RemoteInputStatus{State: host.RemoteInputDetached}}
			handler := hostapi.New(service, hostapi.WithRemoteInput(input))
			// This follows the same automatic binding path as a library launch.
			initial := serve(t, handler, http.MethodGet, "/api/v1/session")
			if initial.Code != http.StatusOK || len(input.attach) != 1 {
				t.Fatalf("initial=%d %s attachments=%v", initial.Code, initial.Body.String(), input.attach)
			}
			input.status.SessionID = "existing-stream"
			switch change {
			case "generation":
				service.status.CorePackage.Generation++
			case "package":
				service.status.CorePackage.PackageID = strings.Repeat("b", 64)
			case "core":
				other := "fes.apple2"
				service.status.ObservedCore = &other
			case "keyboard":
				service.status.CorePackage.ActiveInterfaces = append(service.status.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: "fes.keyboard", Major: 1})
			case "hid":
				service.status.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{{ID: "fes.gamepad.ports", Major: 1}}
			case "gamepad":
				service.status.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{{ID: "fes.keyboard.hid", Major: 1}}
			case "keypad":
				service.status.CorePackage.ActiveInterfaces = append(service.status.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: "fes.keypad.ports", Major: 1})
			case "mouse":
				service.status.CorePackage.ActiveInterfaces = append(service.status.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: "fes.mouse.relative", Major: 1})
			case "not_ready":
				input.status.Ready = false
			}
			response := serve(t, handler, http.MethodPost, "/api/v1/session/input/attach")
			if change == "none" {
				if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "existing-stream") {
					t.Fatalf("duplicate attach=%d %s", response.Code, response.Body.String())
				}
			} else if response.Code == http.StatusOK {
				t.Fatalf("stale/unready binding accepted: %s", response.Body.String())
			}
			if len(input.attach) != 1 || len(input.detach) != 0 || input.status.SessionID != "existing-stream" {
				t.Fatalf("duplicate attach mutated stream: %+v", input)
			}
		})
	}
}

func TestInputResponsesPreserveActiveExecutionButNotAfterExternalStop(t *testing.T) {
	for _, tc := range []struct{ name, abi, execution string }{
		{"native", "fes.computer", "fpga_native"},
		{"development", "unknown.development", "fpga_development"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := "fes.c64"
			service := &fakeService{status: protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &core,
				CorePackage: &protocol.CorePackageStatus{PackageID: strings.Repeat("a", 64), Generation: 7, Gamepad: true,
					ABI: protocol.RuntimeContract{ID: tc.abi, Major: 1}, ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.keyboard.hid", Major: 1}}}}}
			input := &fakeRemoteInput{status: host.RemoteInputStatus{State: host.RemoteInputDetached}}
			handler := hostapi.New(service, hostapi.WithRemoteInput(input))
			initial := serve(t, handler, http.MethodGet, "/api/v1/session")
			if initial.Code != http.StatusOK || !strings.Contains(initial.Body.String(), `"execution":"`+tc.execution+`"`) {
				t.Fatalf("initial session: %d %s", initial.Code, initial.Body)
			}
			for _, path := range []string{"/api/v1/session/input/attach", "/api/v1/session/input/detach", "/api/v1/session/input/attach"} {
				response := serve(t, handler, http.MethodPost, path)
				if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"execution":"`+tc.execution+`"`) {
					t.Fatalf("%s: %d %s", path, response.Code, response.Body)
				}
			}
			service.status = protocol.Status{State: protocol.StateIdle}
			response := serve(t, handler, http.MethodPost, "/api/v1/session/input/detach")
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"state":"idle"`) || strings.Contains(response.Body.String(), `"execution"`) {
				t.Fatalf("detach after external stop: %d %s", response.Code, response.Body)
			}
		})
	}
}

func TestInputDetachDoesNotApplyOldExecutionToExternalReplacement(t *testing.T) {
	for _, tc := range []struct {
		name         string
		packageID    string
		generation   uint64
		dropIdentity bool
	}{
		{"different package", strings.Repeat("b", 64), 7, false},
		{"same package, new generation", strings.Repeat("a", 64), 8, false},
		{"same package and generation, lost library association", strings.Repeat("a", 64), 7, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := "fes.c64"
			game, system := "c64-game", protocol.System("c64")
			service := &fakeService{status: protocol.Status{State: protocol.StateActive, Development: true, ObservedCore: &core,
				GameID: &game, System: &system,
				CorePackage: &protocol.CorePackageStatus{PackageID: strings.Repeat("a", 64), Generation: 7, Gamepad: true,
					ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1}, ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.keyboard.hid", Major: 1}}}}}
			input := &fakeRemoteInput{status: host.RemoteInputStatus{State: host.RemoteInputDetached}}
			handler := hostapi.New(service, hostapi.WithRemoteInput(input))
			initial := serve(t, handler, http.MethodGet, "/api/v1/session")
			if initial.Code != http.StatusOK || !strings.Contains(initial.Body.String(), `"execution":"fpga_native"`) {
				t.Fatalf("initial session: %d %s", initial.Code, initial.Body)
			}
			// Simulate an external development load with no intervening session
			// read to reconcile the coordinator's previously owned execution.
			service.status.CorePackage = &protocol.CorePackageStatus{PackageID: tc.packageID, Generation: tc.generation,
				ABI: protocol.RuntimeContract{ID: "unknown.development", Major: 1}}
			if tc.dropIdentity {
				service.status.GameID, service.status.System = nil, nil
			}
			response := serve(t, handler, http.MethodPost, "/api/v1/session/input/detach")
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"execution":"fpga_development"`) {
				t.Fatalf("detach after external replacement: %d %s", response.Code, response.Body)
			}
			observed := serve(t, handler, http.MethodGet, "/api/v1/session")
			if observed.Code != http.StatusOK || !strings.Contains(observed.Body.String(), `"execution":"fpga_development"`) {
				t.Fatalf("status after external replacement: %d %s", observed.Code, observed.Body)
			}
		})
	}
}

// A host without [remote_input] enabled has no input bridge. Every input
// mutation must say so, rather than blame the target (MISTER_UNAVAILABLE) or a
// dropped stream. The DE25 HIL private host hit exactly this (fes#2262).
func TestInputRoutesReportRemoteInputDisabled(t *testing.T) {
	// The disabled host wins over every lease or connection state, including
	// a disconnected target and a foreign lease owner.
	for _, connection := range []fogcast.TargetConnection{{State: "active"}, {State: "disconnected"}, {State: "busy", Owner: "other-host"}} {
		t.Run(connection.State+"/"+connection.Owner, func(t *testing.T) {
			testInputRoutesReportRemoteInputDisabled(t, connection)
		})
	}
}

func testInputRoutesReportRemoteInputDisabled(t *testing.T, connection fogcast.TargetConnection) {
	service := &fakeService{status: tapHIDStatus(), connection: connection}
	handler := hostapi.New(service)
	tap := `{"session_id":"any","event":{"Device":0,"Kind":0,"Action":1,"Code":4115,"Value":0}}`
	event := `{"event":{"Device":0,"Kind":0,"Action":1,"Code":4115,"Value":0}}`
	for _, tc := range []struct{ path, body string }{
		{"/api/v1/session/input/attach", ""},
		{"/api/v1/session/input/detach", ""},
		{"/api/v1/session/input/tap", tap},
		{"/api/v1/session/input/event", event},
	} {
		response := serveBody(t, handler, http.MethodPost, tc.path, tc.body)
		var body struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: %d %s", tc.path, response.Code, response.Body)
		}
		if response.Code != http.StatusServiceUnavailable || body.Error.Code != "INPUT_UNAVAILABLE" ||
			!strings.Contains(body.Error.Message, "not enabled in this host's configuration") {
			t.Fatalf("%s: %d %s", tc.path, response.Code, response.Body)
		}
	}
}

// bridgeFailService routes unscoped input requests to one named target.
type bridgeFailService struct {
	*fakeService
	target string
}

func (s bridgeFailService) SessionTargetName() string { return s.target }

func TestInputRoutesReportTargetBridgeBuildFailure(t *testing.T) {
	// Remote input is enabled (a factory exists) but this target's bridge
	// could not be built. The routes must surface that failure, not claim
	// the host has remote input disabled.
	cause := errors.New("bridge starter: remote input request is invalid")
	service := bridgeFailService{&fakeService{status: tapHIDStatus(), connection: fogcast.TargetConnection{State: "active"}}, "kit-b"}
	handler := hostapi.New(service, hostapi.WithRemoteInputFactory(func(target string) (host.RemoteInputController, error) {
		if target != "kit-b" {
			t.Fatalf("factory target = %q", target)
		}
		return nil, cause
	}))
	tap := `{"session_id":"any","event":{"Device":0,"Kind":0,"Action":1,"Code":4115,"Value":0}}`
	event := `{"event":{"Device":0,"Kind":0,"Action":1,"Code":4115,"Value":0}}`
	for _, tc := range []struct{ path, body string }{
		{"/api/v1/session/input/attach", ""},
		{"/api/v1/session/input/detach", ""},
		{"/api/v1/session/input/tap", tap},
		{"/api/v1/session/input/event", event},
	} {
		response := serveBody(t, handler, http.MethodPost, tc.path, tc.body)
		var body struct {
			Error struct{ Code, Message string } `json:"error"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: %d %s", tc.path, response.Code, response.Body)
		}
		if response.Code != http.StatusServiceUnavailable || body.Error.Code != "INPUT_BRIDGE_FAILED" ||
			!strings.Contains(body.Error.Message, `target "kit-b"`) || !strings.Contains(body.Error.Message, cause.Error()) ||
			strings.Contains(body.Error.Message, "not enabled") {
			t.Fatalf("%s: %d %s", tc.path, response.Code, response.Body)
		}
	}
}
