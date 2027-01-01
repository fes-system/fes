package agent_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
)

type coreOptionsFakeRuntime struct {
	fakeRuntime
	calls int
}

func (r *coreOptionsFakeRuntime) CoreOptions(context.Context, protocol.CoreOptionsRequest, protocol.DevelopmentMediaBinding) (protocol.CoreOptions, *protocol.APIError) {
	r.calls++
	return protocol.CoreOptions{Options: []protocol.CoreOption{}}, nil
}

func TestCoreOptionsCoordinatorNeedsTheCurrentMisterPort(t *testing.T) {
	b := protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("d", 64), Generation: 12}
	for _, tc := range []struct {
		profile    string
		generation uint64
		want       bool
	}{{protocol.MisterShellProfile, 12, true}, {protocol.MisterShellProfile, 13, false}, {"de25-linux-computer-v1", 12, false}} {
		rt := &coreOptionsFakeRuntime{fakeRuntime: fakeRuntime{reconciled: protocol.Status{State: protocol.StateActive, Development: true,
			CorePackage: &protocol.CorePackageStatus{PackageID: b.PackageID, Generation: tc.generation, ProgrammingProfile: tc.profile}}}}
		c := agent.New(rt, time.Second, time.Second)
		c.Initialize(context.Background())
		_, err := c.CoreOptions(context.Background(), protocol.CoreOptionsRequest{}, b)
		if (err == nil) != tc.want || (rt.calls == 1) != tc.want || err != nil && err.Code != protocol.CodeBusy {
			t.Errorf("%+v: err=%v calls=%d", tc, err, rt.calls)
		}
	}
}

// The HTTP handlers find the kept menu through the coordinator's own method.
func TestSavedCoreOptionsReachTheRuntimeThroughTheCoordinator(t *testing.T) {
	rt := misterruntime.NewRuntime(nil, "", 0, 0, misterruntime.WithCoreOptionsRoot(t.TempDir()))
	var controller httpapi.DevelopmentController = agent.New(rt, time.Second, time.Second)
	saved, ok := controller.(interface {
		SavedCoreOptions(context.Context, protocol.SavedCoreOptionsRequest) (protocol.CoreOptions, *protocol.APIError)
	})
	if !ok {
		t.Fatal("the coordinator does not serve kept settings")
	}
	got, apiErr := saved.SavedCoreOptions(context.Background(), protocol.SavedCoreOptionsRequest{CoreID: "mister.pce", GameID: "demo"})
	if apiErr != nil || got.GameID != "demo" || len(got.Options) != 0 {
		t.Fatalf("read: %+v %v", got, apiErr)
	}
	// The runtime, not the coordinator, refuses a setting its menu never had.
	_, apiErr = saved.SavedCoreOptions(context.Background(), protocol.SavedCoreOptionsRequest{CoreID: "mister.pce", Set: &protocol.CoreOptionChange{ID: 70, Value: 1}})
	if apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("change: %v", apiErr)
	}
}
