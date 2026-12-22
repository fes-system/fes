//go:build linux

package misterruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

func TestCaptureAudioMemfdScmRights(t *testing.T) {
	var base map[string]any
	if err := json.Unmarshal([]byte(de25Pc386Status(t, "fes.pc386")), &base); err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte{0x34, 0x12, 0xcc, 0xed}, 8)
	reply := make(map[string]any, len(base)+1)
	for k, v := range base {
		reply[k] = v
	}
	reply["audio_capture"] = map[string]any{
		"source":         "pcm1",
		"sample_rate":    48000,
		"channels":       2,
		"sample_format":  "s16le",
		"frames":         8,
		"byte_count":     len(payload),
		"first_sequence": 8,
		"sequence":       11,
		"monotonic_ns":   99,
	}

	fd := makeCaptureMemfd(t, payload, true)
	defer unix.Close(fd)
	sock := startCaptureFrameServer(t, reply, fd, true)
	rt := NewRuntime(NewClient(sock), "", 0, 0)
	chunk, apiErr := rt.CaptureAudio(context.Background(), 0)
	if apiErr != nil {
		t.Fatalf("CaptureAudio failed: %+v", apiErr)
	}
	if !bytes.Equal(chunk.Data, payload) {
		t.Fatalf("payload mismatch: got %x want %x", chunk.Data, payload)
	}
	if chunk.Meta.Source != "pcm1" || chunk.Meta.SampleRate != 48000 || chunk.Meta.Channels != 2 ||
		chunk.Meta.FirstSequence != 8 || chunk.Meta.Sequence != 11 || chunk.Meta.CoreID != "fes.pc386" {
		t.Fatalf("unexpected metadata: %+v", chunk.Meta)
	}

	unsealedFD := makeCaptureMemfd(t, payload, false)
	defer unix.Close(unsealedFD)
	unsealedSock := startCaptureFrameServer(t, reply, unsealedFD, true)
	if _, err := NewClient(unsealedSock).CaptureAudio(context.Background(), 0); !errors.Is(err, errInvalidRuntimeResponse) {
		t.Fatalf("expected invalid response for unsealed fd, got %v", err)
	}

	reply["audio_capture"] = map[string]any{
		"source":         "fpga_fifo",
		"sample_rate":    48000,
		"channels":       2,
		"sample_format":  "s16le",
		"frames":         8,
		"byte_count":     len(payload),
		"first_sequence": 12,
		"sequence":       12,
		"monotonic_ns":   199,
	}
	fifoFD := makeCaptureMemfd(t, payload, true)
	defer unix.Close(fifoFD)
	fifoSock := startCaptureFrameServer(t, reply, fifoFD, true)
	fifoChunk, apiErr := NewRuntime(NewClient(fifoSock), "", 0, 0).CaptureAudio(context.Background(), 11)
	if apiErr != nil || fifoChunk.Meta.Source != "fpga_fifo" || fifoChunk.Meta.Sequence != 12 {
		t.Fatalf("unexpected fpga_fifo capture: meta=%+v err=%+v", fifoChunk.Meta, apiErr)
	}

	// One capture carries up to a second of blocks, and no more.
	for _, tc := range []struct {
		frames int
		ok     bool
	}{{protocol.AudioSampleRate, true}, {protocol.AudioSampleRate + 1, false}} {
		big := bytes.Repeat([]byte{1, 2, 3, 4}, tc.frames)
		reply["audio_capture"] = map[string]any{
			"source":         "pcm1",
			"sample_rate":    48000,
			"channels":       2,
			"sample_format":  "s16le",
			"frames":         tc.frames,
			"byte_count":     len(big),
			"first_sequence": 13,
			"sequence":       200,
			"monotonic_ns":   299,
		}
		bigFD := makeCaptureMemfd(t, big, true)
		defer unix.Close(bigFD)
		got, err := NewClient(startCaptureFrameServer(t, reply, bigFD, true)).CaptureAudio(context.Background(), 12)
		if tc.ok && (err != nil || !bytes.Equal(got.Data, big)) {
			t.Fatalf("%d frames: got %d bytes, err %v", tc.frames, len(got.Data), err)
		}
		if !tc.ok && !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("%d frames: expected invalid response, got %v", tc.frames, err)
		}
	}
}
