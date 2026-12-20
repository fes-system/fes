package agent_test

import (
	"context"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeDisplayFrameRuntime struct {
	fakeRuntime
	source string
	frame  protocol.CapturedFrame
	apiErr *protocol.APIError
}

func (f *fakeDisplayFrameRuntime) CaptureFrame(_ context.Context, source string) (protocol.CapturedFrame, *protocol.APIError) {
	f.source = source
	return f.frame, f.apiErr
}

func TestCoordinatorCaptureFrameReadOnly(t *testing.T) {
	want := protocol.CapturedFrame{
		Meta: protocol.DisplayFrameMetadata{
			Source:      protocol.DisplayFrameSourceRaw,
			PixelFormat: protocol.DisplayFramePixelFormatRGB24,
			Width:       2,
			Height:      1,
			Stride:      6,
			Sequence:    4,
		},
		Data: []byte{1, 2, 3, 4, 5, 6},
	}
	rt := &fakeDisplayFrameRuntime{
		fakeRuntime: fakeRuntime{reconciled: protocol.Status{State: protocol.StateIdle}},
		frame:       want,
	}
	coord := agent.New(rt, time.Second, time.Second)
	coord.Initialize(context.Background())

	got, apiErr := coord.CaptureFrame(context.Background(), "")
	if apiErr != nil {
		t.Fatalf("unexpected error: %v", apiErr)
	}
	if rt.source != protocol.DisplayFrameSourceAuto || got.Meta.Width != 2 || got.Meta.Sequence != 4 {
		t.Fatalf("unexpected result: source=%q frame=%+v", rt.source, got.Meta)
	}
	if _, apiErr := coord.CaptureFrame(context.Background(), "invalid"); apiErr == nil {
		t.Fatal("expected invalid source error")
	}
}
