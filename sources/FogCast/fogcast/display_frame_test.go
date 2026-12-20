package fogcast

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeDisplayFrameServiceClient struct {
	serviceClient
	frameOpts  protocol.DisplayFrameOptions
	streamOpts protocol.DisplayStreamOptions
	frame      protocol.CapturedFrame
}

func (f *fakeDisplayFrameServiceClient) CaptureFrame(_ context.Context, opts protocol.DisplayFrameOptions) (protocol.CapturedFrame, error) {
	f.frameOpts = opts
	return f.frame, nil
}

func (f *fakeDisplayFrameServiceClient) OpenDisplayStream(_ context.Context, opts protocol.DisplayStreamOptions) (*http.Response, error) {
	f.streamOpts = opts
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
		Body:       io.NopCloser(bytes.NewReader(f.frame.Data)),
	}, nil
}

func TestServiceCaptureFrameAndStreamReadOnly(t *testing.T) {
	client := &fakeDisplayFrameServiceClient{
		frame: protocol.CapturedFrame{
			Meta: protocol.DisplayFrameMetadata{
				Source:      protocol.DisplayFrameSourceRaw,
				PixelFormat: protocol.DisplayFramePixelFormatRGB24,
				Width:       2,
				Height:      1,
				Sequence:    11,
			},
			Data:        []byte{10, 20, 30, 40, 50, 60},
			ContentType: "application/octet-stream",
		},
	}
	svc := &Service{
		selectedTarget: "kit-a",
		targets: []TargetConfig{
			{Name: "kit-a", Enabled: true},
		},
		targetClients: map[string]serviceClient{
			"kit-a": client,
		},
	}

	got, err := svc.CaptureFrame(context.Background(), "", protocol.DisplayFrameOptions{Source: "raw", Format: "raw"})
	if err != nil {
		t.Fatalf("CaptureFrame failed: %v", err)
	}
	if !bytes.Equal(got.Data, client.frame.Data) || client.frameOpts.Source != "raw" {
		t.Fatalf("unexpected frame result: %+v opts=%+v", got, client.frameOpts)
	}

	// Unknown target fails cleanly.
	if _, err := svc.CaptureFrame(context.Background(), "missing", protocol.DisplayFrameOptions{}); err == nil {
		t.Fatal("expected error for unknown target")
	} else {
		var apiErr *protocol.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeTargetNotFound {
			t.Fatalf("expected target_not_found, got %v", err)
		}
	}

	// Stream succeeds without acquiring lifecycle lock.
	release, err := svc.acquireLifecycle(context.Background())
	if err != nil {
		t.Fatalf("acquireLifecycle: %v", err)
	}
	resp, err := svc.OpenDisplayStream(context.Background(), "kit-a", protocol.DisplayStreamOptions{Format: "raw", FPS: 10})
	release()
	if err != nil {
		t.Fatalf("OpenDisplayStream failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(body, client.frame.Data) {
		t.Fatalf("unexpected stream body: err=%v len=%d", err, len(body))
	}
}
