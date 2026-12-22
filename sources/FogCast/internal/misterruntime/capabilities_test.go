package misterruntime_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestRuntimeCapabilitiesDE10DE25AndFailClosed(t *testing.T) {
	instance := "123456789abcdef0123456789abcdef0"
	de10Status := misterruntime.Protocol2Response{
		Protocol:        2,
		OK:              true,
		State:           "idle",
		Execution:       "none",
		Version:         "git-test",
		RuntimeInstance: &instance,
		Capabilities: misterruntime.Protocol2Capabilities{
			ProgrammingProfiles: []string{"development-contained-v1", "fes-gp-v1", "mister-gameboy-v1"},
			ABIs: []misterruntime.Protocol2ABI{{
				ID:    "fes.application",
				Major: 1,
				Minor: 0,
				Interfaces: []misterruntime.Protocol2Interface{
					{ID: "fes.gamepad", Major: 1, Minor: 0},
					{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0},
				},
			}},
			ActiveInterfaces: []misterruntime.Protocol2Interface{},
		},
	}

	ctrl := &recordingControl{statuses: []misterruntime.Protocol2Response{de10Status}}
	rt := misterruntime.NewRuntime(ctrl, "", time.Millisecond, time.Second)
	caps, apiErr := rt.Capabilities(context.Background())
	if apiErr != nil {
		t.Fatalf("DE10 Capabilities failed: %+v", apiErr)
	}
	if caps.Platform != "de10_nano" || len(caps.ProgrammingProfiles) != 3 || len(caps.ABIs) != 1 || len(caps.ABIs[0].Interfaces) != 2 {
		t.Fatalf("unexpected DE10 capabilities: %+v", caps)
	}

	de25Status := de10Status
	de25Status.Capabilities = misterruntime.Protocol2Capabilities{
		ProgrammingProfiles: []string{"de25-linux-computer-v1", "de25-linux-menu-v1"},
		ABIs: []misterruntime.Protocol2ABI{{
			ID:         "fes.computer",
			Major:      1,
			Minor:      1,
			Interfaces: []misterruntime.Protocol2Interface{{ID: "fes.video.fixed-720p60", Major: 1, Minor: 0}},
		}},
		ActiveInterfaces: []misterruntime.Protocol2Interface{},
	}
	ctrl.mu.Lock()
	ctrl.statuses = []misterruntime.Protocol2Response{de25Status}
	ctrl.statusN = 0
	ctrl.mu.Unlock()
	caps, apiErr = rt.Capabilities(context.Background())
	if apiErr != nil {
		t.Fatalf("DE25 Capabilities failed: %+v", apiErr)
	}
	if caps.Platform != "de25_nano" || !caps.MediaExtension || len(caps.ProgrammingProfiles) != 2 || caps.ABIs[0].ID != "fes.computer" {
		t.Fatalf("unexpected DE25 capabilities: %+v", caps)
	}

	// Fail closed on empty, unknown, or conflicting mixed board profiles, or transport error.
	for _, profiles := range [][]string{
		{},
		{"development-contained-v1"},
		{"de25-linux-menu-v1", "fes-gp-v1"},
	} {
		bad := de10Status
		bad.Capabilities = misterruntime.Protocol2Capabilities{
			ProgrammingProfiles: profiles,
			ABIs:                []misterruntime.Protocol2ABI{},
			ActiveInterfaces:    []misterruntime.Protocol2Interface{},
		}
		ctrl.mu.Lock()
		ctrl.statuses = []misterruntime.Protocol2Response{bad}
		ctrl.statusN = 0
		ctrl.mu.Unlock()
		if _, apiErr := rt.Capabilities(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeMiSTerUnavailable {
			t.Fatalf("expected fail-closed for profiles %v, got %+v", profiles, apiErr)
		}
	}

	ctrl.mu.Lock()
	ctrl.statusErr = errors.New("socket closed")
	ctrl.mu.Unlock()
	if _, apiErr := rt.Capabilities(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeMiSTerUnavailable {
		t.Fatalf("expected MISTER_UNAVAILABLE on error, got %+v", apiErr)
	}
}
