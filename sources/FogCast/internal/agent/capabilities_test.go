package agent_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/protocol"
)

type capFakeRuntime struct {
	fakeRuntime
	caps   protocol.TargetCapabilities
	capErr *protocol.APIError
}

func (r *capFakeRuntime) Capabilities(context.Context) (protocol.TargetCapabilities, *protocol.APIError) {
	return r.caps, r.capErr
}

func TestCoordinatorCapabilitiesReadHoldAndErrors(t *testing.T) {
	unsupported := agent.New(&fakeRuntime{}, time.Second, time.Second)
	if _, apiErr := unsupported.Capabilities(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected UNSUPPORTED_OPERATION, got %+v", apiErr)
	}

	want := protocol.TargetCapabilities{
		Platform:            "de25_nano",
		ProgrammingProfiles: []string{"de25-linux-menu-v1", "de25-linux-computer-v1"},
		ABIs:                []protocol.RuntimeABI{{ID: "fes.computer", Major: 1, Minor: 1, Interfaces: []protocol.RuntimeInterface{}}},
	}
	rt := &capFakeRuntime{caps: want}
	coord := agent.New(rt, time.Second, time.Second)
	got, apiErr := coord.Capabilities(context.Background())
	if apiErr != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got=%+v apiErr=%+v, want=%+v", got, apiErr, want)
	}

	rt.capErr = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "offline"}
	if _, apiErr := coord.Capabilities(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeMiSTerUnavailable {
		t.Fatalf("expected MISTER_UNAVAILABLE, got %+v", apiErr)
	}
}
