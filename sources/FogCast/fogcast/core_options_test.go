package fogcast

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

type coreOptionsServiceClient struct {
	fakeServiceClient
	calls int
	last  protocol.CoreOptionsRequest
	err   error
}

func (c *coreOptionsServiceClient) CoreOptions(_ context.Context, req protocol.CoreOptionsRequest, _ protocol.DevelopmentMediaBinding) (protocol.CoreOptions, error) {
	c.calls++
	c.last = req
	if c.err != nil {
		return protocol.CoreOptions{}, c.err
	}
	return protocol.CoreOptions{Options: []protocol.CoreOption{{ID: 70, Label: "Region", Values: []string{"NTSC", "PAL"}, Value: 1}}}, nil
}

func TestCoreOptionsServiceStaysOnCapturedTargetAndChecksIdentity(t *testing.T) {
	id := strings.Repeat("e", 64)
	status := protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{
		PackageID: id, Generation: 9, ProgrammingProfile: protocol.MisterShellProfile,
	}}
	a := &coreOptionsServiceClient{fakeServiceClient: fakeServiceClient{statusResult: status}}
	other := &coreOptionsServiceClient{fakeServiceClient: fakeServiceClient{statusResult: status}}
	s := &Service{
		uploadTimeout: time.Second, selectedTarget: "kit-b", activeTarget: "kit-b", activeExecution: ExecutionFPGANative,
		targets:       []TargetConfig{{Name: "kit-a", TargetID: "target-a", Enabled: true}, {Name: "kit-b", TargetID: "target-b", Enabled: true}},
		targetClients: map[string]serviceClient{"kit-a": a, "kit-b": other},
		plays:         map[string]targetPlay{"kit-a": {execution: ExecutionFPGADevelopment, gameID: "game", system: "nes", packageID: id, packageGeneration: 9}},
	}
	b := protocol.DevelopmentMediaBinding{PackageID: id, Generation: 9, Target: "kit-a", TargetID: "target-a"}
	req := protocol.CoreOptionsRequest{Set: &protocol.CoreOptionChange{ID: 70, Value: 1}}
	got, err := s.CoreOptions(context.Background(), req, b)
	if err != nil || len(got.Options) != 1 || a.calls != 1 || other.calls != 0 || s.activeTarget != "kit-b" {
		t.Fatalf("got=%+v err=%v a.calls=%d other.calls=%d", got, err, a.calls, other.calls)
	}
	stale := b
	stale.Generation++
	if _, err := s.CoreOptions(context.Background(), protocol.CoreOptionsRequest{}, stale); err == nil || a.calls != 1 {
		t.Fatalf("stale generation reached target: err=%v calls=%d", err, a.calls)
	}
}
