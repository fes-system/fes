package hostapi_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type displayFrameTestService struct {
	displayHostService
	gotTarget  string
	frameOpts  protocol.DisplayFrameOptions
	streamOpts protocol.DisplayStreamOptions
	frame      protocol.CapturedFrame
}

func (s *displayFrameTestService) TargetConfigForName(name string) fogcast.TargetConfig {
	for _, cfg := range s.settings.Targets {
		if cfg.Name == name {
			return cfg
		}
	}
	return fogcast.TargetConfig{}
}

func (s *displayFrameTestService) CaptureFrame(_ context.Context, target string, opts protocol.DisplayFrameOptions) (protocol.CapturedFrame, error) {
	s.gotTarget = target
	s.frameOpts = opts
	return s.frame, nil
}

func (s *displayFrameTestService) OpenDisplayStream(_ context.Context, target string, opts protocol.DisplayStreamOptions) (*http.Response, error) {
	s.gotTarget = target
	s.streamOpts = opts
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
		Body:       io.NopCloser(bytes.NewReader(s.frame.Data)),
	}, nil
}

func TestHostAPIDisplayFrameAndStreamRoutes(t *testing.T) {
	svc := &displayFrameTestService{
		displayHostService: displayHostService{
			settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{
				{Name: "kit-a", TargetID: launcherID, Enabled: true},
				{Name: "kit-b", TargetID: launcherIDB, Enabled: true},
			}},
		},
		frame: protocol.CapturedFrame{
			Meta: protocol.DisplayFrameMetadata{
				Source:        protocol.DisplayFrameSourceRaw,
				CaptureFormat: "fvc1",
				PixelFormat:   protocol.DisplayFramePixelFormatRGB24,
				Width:         2,
				Height:        1,
				Sequence:      23,
			},
			Data:        []byte{1, 2, 3, 4, 5, 6},
			ContentType: "application/octet-stream",
		},
	}
	handler := hostapi.New(svc)

	// Unknown target rejected with 404.
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/session/frame?target=unknown", nil)
	badReq.Host = "127.0.0.1"
	wBad := httptest.NewRecorder()
	handler.ServeHTTP(wBad, badReq)
	if wBad.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown target, got %d", wBad.Code)
	}

	// Single frame.
	frameReq := httptest.NewRequest(http.MethodGet, "/api/v1/session/frame?target=kit-b&source=raw&format=raw", nil)
	frameReq.Host = "127.0.0.1"
	wFrame := httptest.NewRecorder()
	handler.ServeHTTP(wFrame, frameReq)
	if wFrame.Code != http.StatusOK || !bytes.Equal(wFrame.Body.Bytes(), svc.frame.Data) {
		t.Fatalf("unexpected frame response: code=%d body=%x", wFrame.Code, wFrame.Body.Bytes())
	}
	if svc.gotTarget != "kit-b" || svc.frameOpts.Source != "raw" || wFrame.Header().Get(protocol.DisplayFrameSequenceHeader) != "23" {
		t.Fatalf("unexpected frame dispatch: target=%q opts=%+v hdr=%v", svc.gotTarget, svc.frameOpts, wFrame.Header())
	}

	// Stream.
	srv := httptest.NewServer(handler)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/v1/session/stream?target=kit-a&format=raw&fps=12")
	if err != nil {
		t.Fatalf("stream request failed: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(data, svc.frame.Data) {
		t.Fatalf("unexpected stream response: status=%d err=%v data=%x", resp.StatusCode, err, data)
	}
	if svc.gotTarget != "kit-a" || svc.streamOpts.FPS != 12 {
		t.Fatalf("unexpected stream dispatch: target=%q opts=%+v", svc.gotTarget, svc.streamOpts)
	}
}
