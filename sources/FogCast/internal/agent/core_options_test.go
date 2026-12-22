package agent_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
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
