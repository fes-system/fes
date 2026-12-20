package agent_test

import (
	"context"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeAudioStreamRuntime struct {
	fakeRuntime
	after uint32
	chunk protocol.CapturedAudio
}

func (f *fakeAudioStreamRuntime) CaptureAudio(_ context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	f.after = afterSeq
	return f.chunk, nil
}

func TestCoordinatorCaptureAudioReadOnly(t *testing.T) {
	want := protocol.CapturedAudio{
		Meta: protocol.AudioChunkMetadata{
			Source:       "silence",
			SampleRate:   48000,
			Channels:     2,
			SampleFormat: "s16le",
			Frames:       4,
			Sequence:     3,
		},
		Data: []byte{1, 0, 2, 0, 3, 0, 4, 0, 5, 0, 6, 0, 7, 0, 8, 0},
	}
	rt := &fakeAudioStreamRuntime{
		fakeRuntime: fakeRuntime{reconciled: protocol.Status{State: protocol.StateIdle}},
		chunk:       want,
	}
	coord := agent.New(rt, time.Second, time.Second)
	coord.Initialize(context.Background())

	got, apiErr := coord.CaptureAudio(context.Background(), 2)
	if apiErr != nil {
		t.Fatalf("unexpected error: %v", apiErr)
	}
	if rt.after != 2 || got.Meta.Sequence != 3 {
		t.Fatalf("unexpected result: after=%d chunk=%+v", rt.after, got.Meta)
	}
}
