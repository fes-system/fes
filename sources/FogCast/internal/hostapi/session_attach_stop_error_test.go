// SPDX-License-Identifier: GPL-3.0-or-later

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

func TestInputAttachFailurePreservedWhenRollbackStopTimesOut(t *testing.T) {
	gameID := "actraiser"
	system := protocol.SystemSNES
	core := "SNES"
	stopErr := fogcast.WithStopStage(
		&protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "Target request timed out"},
		"target_stop",
	)
	service := &fakeService{
		launch:  protocol.CachedLaunchResponse{Status: protocol.Status{State: protocol.StateActive, GameID: &gameID, System: &system, ObservedCore: &core}},
		stopErr: stopErr,
	}
	input := &fakeRemoteInput{status: host.RemoteInputStatus{State: host.RemoteInputDetached}, attachErr: errors.New("no live input stream")}
	handler := hostapi.New(service, hostapi.WithRemoteInput(input))

	resp := launchSession(t, handler, gameID)
	if resp.Code == http.StatusOK {
		t.Fatalf("expected failure, got 200: %s", resp.Body.String())
	}
	var body struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			Phase     string `json:"phase"`
			StopStage string `json:"stop_stage"`
		} `json:"error"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal %q: %v", resp.Body.String(), err)
	}
	if !strings.Contains(body.Error.Message, "remote input bridge is unavailable") {
		t.Fatalf("error.message = %q, want remote input cause preserved", body.Error.Message)
	}
	if body.Error.Phase != "input" {
		t.Fatalf("error.phase = %q, want input", body.Error.Phase)
	}
	if body.Error.StopStage != "target_stop" {
		t.Fatalf("error.stop_stage = %q, want target_stop", body.Error.StopStage)
	}
}
