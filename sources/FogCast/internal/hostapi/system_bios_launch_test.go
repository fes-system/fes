package hostapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A launch refused for a missing BIOS answers with the words that say which
// file to put where, not the general "request is invalid": they are what the
// launch box shows the player.
func TestLaunchWithoutABIOSSaysWhichFileToPutWhere(t *testing.T) {
	for _, spec := range protocol.SystemBIOSes {
		t.Run(string(spec.System), func(t *testing.T) {
			want := fogcast.MissingSystemBIOS(spec.System).(*protocol.APIError).Message
			service := &fakeService{game: catalog.Game{ID: "disc", System: spec.System, Kind: catalog.SourceKindRaw},
				launchErr: fogcast.MissingSystemBIOS(spec.System)}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/session/launch", strings.NewReader(`{"game_id":"disc"}`))
			req.Host = "127.0.0.1"
			req.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			hostapi.New(service).ServeHTTP(response, req)
			var body struct {
				Error struct{ Code, Message, Phase string }
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("%d %s: %v", response.Code, response.Body.String(), err)
			}
			if response.Code != http.StatusBadRequest || body.Error.Code != string(protocol.CodeBadRequest) ||
				body.Error.Phase != "admission" || body.Error.Message != want {
				t.Fatalf("answer %d %+v, want message %q", response.Code, body.Error, want)
			}
			if !strings.Contains(want, "BIOS folder of your "+spec.Name+" games folder") {
				t.Fatalf("message %q doesn't say where", want)
			}
		})
	}

	// Other admission texts stay behind the general answer.
	service := &fakeService{game: catalog.Game{ID: "disc", System: protocol.PsxPlatform, Kind: catalog.SourceKindRaw},
		launchErr: protocol.FirmwareAdmissionError("PlayStation needs /media/fat/private/path")}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/session/launch", strings.NewReader(`{"game_id":"disc"}`))
	req.Host = "127.0.0.1"
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	hostapi.New(service).ServeHTTP(response, req)
	if strings.Contains(response.Body.String(), "/media/fat/private") {
		t.Fatalf("an unlisted admission text reached the answer: %s", response.Body.String())
	}
}
