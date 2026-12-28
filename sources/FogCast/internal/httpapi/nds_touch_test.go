package httpapi

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/internal/input"
	"github.com/fes-system/fes/sources/software/protocol"
)

type touchController struct {
	inputAgentStatusInput
	lease chan input.Spec
}

func (c touchController) Attach(_ context.Context, s input.Spec) error { c.lease <- s; return nil }

func TestNDSTouchOnAuthenticatedAttach(t *testing.T) {
	c := touchController{lease: make(chan input.Spec, 2)}
	server := httptest.NewServer(New(inputAgentStatusController{}, "token", "test", nil, WithInput(c)))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	target := protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("3", 32), PackageID: strings.Repeat("a", 64), Generation: 1<<53 + 1}
	spec := host.BridgeSpec{Session: 8, Token: make([]byte, 16), Core: protocol.NDSCore, NDSTouch: &target}
	for _, token := range []string{"wrong", "token"} {
		starter, err := host.NewHTTPBridgeStarter(host.HTTPBridgeStarterConfig{BaseURL: base, Token: token})
		if err != nil {
			t.Fatal(err)
		}
		handle, err := starter.Start(t.Context(), spec)
		if token == "wrong" {
			if err == nil || len(c.lease) != 0 {
				t.Fatal("untrusted request reached input")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		got := <-c.lease
		if got.NDSTouch == nil || *got.NDSTouch != target || got.Core != spec.Core || got.Session != spec.Session {
			t.Fatalf("attach lost identity %+v", got)
		}
		if err := handle.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}
