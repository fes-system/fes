package hostapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

type stalledAVService struct {
	Service
	target      fogcast.TargetConfig
	openDisplay func(context.Context, string, protocol.DisplayStreamOptions) (*http.Response, error)
	openAudio   func(context.Context, string, protocol.AudioStreamOptions) (*http.Response, error)
}

func (s *stalledAVService) TargetConfigForName(name string) fogcast.TargetConfig {
	if name == s.target.Name {
		return s.target
	}
	return fogcast.TargetConfig{}
}

func (s *stalledAVService) CaptureFrame(context.Context, string, protocol.DisplayFrameOptions) (protocol.CapturedFrame, error) {
	return protocol.CapturedFrame{}, nil
}

func (s *stalledAVService) OpenDisplayStream(ctx context.Context, target string, opts protocol.DisplayStreamOptions) (*http.Response, error) {
	return s.openDisplay(ctx, target, opts)
}

func (s *stalledAVService) OpenAudioStream(ctx context.Context, target string, opts protocol.AudioStreamOptions) (*http.Response, error) {
	return s.openAudio(ctx, target, opts)
}

type closeFlagBody struct {
	closed atomic.Bool
}

func (c *closeFlagBody) Read([]byte) (int, error) { return 0, io.EOF }
func (c *closeFlagBody) Close() error             { c.closed.Store(true); return nil }

func TestAVStreamStartupTimeoutBoundsUpstreamOpen(t *testing.T) {
	old := avStreamStartupTimeout
	avStreamStartupTimeout = 50 * time.Millisecond
	t.Cleanup(func() { avStreamStartupTimeout = old })

	target := fogcast.TargetConfig{Name: "kit-a", Enabled: true}
	for _, tc := range []struct {
		name       string
		stallVideo bool
	}{
		{"stalled display open", true},
		{"stalled audio open", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var videoClosed atomic.Bool
			var body *closeFlagBody
			svc := &stalledAVService{
				target: target,
				openDisplay: func(ctx context.Context, _ string, _ protocol.DisplayStreamOptions) (*http.Response, error) {
					if tc.stallVideo {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					body = &closeFlagBody{}
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body}, nil
				},
				openAudio: func(ctx context.Context, _ string, _ protocol.AudioStreamOptions) (*http.Response, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				},
			}
			mux := http.NewServeMux()
			registerAVStreamRoutes(mux, svc)

			// Exhaust all 4 slots sequentially only if slots are released on timeout.
			for i := 0; i < maxConcurrentAVStreams+1; i++ {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/session/av/stream?target=kit-a", nil)
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusServiceUnavailable {
					t.Fatalf("attempt %d status = %d, want 503", i, rec.Code)
				}
				if body != nil && body.closed.Load() {
					videoClosed.Store(true)
				}
			}
			if !tc.stallVideo && !videoClosed.Load() {
				t.Fatal("stalled audio open did not close video upstream body")
			}
		})
	}
}
