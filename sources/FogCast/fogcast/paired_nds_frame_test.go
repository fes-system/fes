// SPDX-License-Identifier: GPL-3.0-or-later
package fogcast

import (
	"context"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/ndsframe"
	"github.com/fes-system/fes/sources/software/protocol"
)

type pairedFrameTarget struct {
	fakeDisplayFrameServiceClient
	observed bool
}

func (p *pairedFrameTarget) Status(context.Context) (protocol.Status, error) {
	p.observed = true
	return protocol.Status{State: protocol.StateIdle}, nil
}

func TestNDSFrameUsesSamePairedClient(t *testing.T) {
	paired, other := &pairedFrameTarget{}, &pairedFrameTarget{}
	s := &Service{
		selectedTarget: "kit", activeTarget: "kit",
		pairedTargetConfigs: []TargetConfig{{Name: "kit", TargetID: "id", Enabled: true}},
		pairedTargetClients: map[string]serviceClient{"kit": paired},
		// The name-only route could resolve to a new device during a settings change.
		targets:       []TargetConfig{{Name: "kit", TargetID: "other", Enabled: true}},
		targetClients: map[string]serviceClient{"kit": other},
	}
	b := ndsframe.Binding{Target: "kit", TargetID: "id", Session: "play", Input: "123", Runtime: protocol.RuntimeInputIdentity{
		Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: strings.Repeat("b", 64), Generation: 1}}
	ctx := WithPairedTarget(t.Context(), "id")
	if _, _, err := s.PairedNDSFrame(t.Context(), b); err == nil {
		t.Fatal("unpaired capture succeeded")
	}
	wrong := b
	wrong.Target = "renamed"
	if _, _, err := s.PairedNDSFrame(ctx, wrong); err == nil {
		t.Fatal("renamed target accepted")
	}
	if paired.observed || paired.frameOpts.Source != "" {
		t.Fatal("unbound observation")
	}
	_, st, err := s.PairedNDSFrame(ctx, b)
	if err != nil || st.State != protocol.StateIdle || !paired.observed || paired.frameOpts.Source != "auto" || paired.frameOpts.Format != "raw" || other.observed || other.frameOpts.Source != "" || s.activeTarget != "kit" {
		t.Fatalf("wrong target, missing observation or adopted idle: %v %+v", err, st)
	}
}
