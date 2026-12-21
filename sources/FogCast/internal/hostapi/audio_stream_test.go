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

type audioStreamTestService struct {
	displayHostService
	gotTarget string
	opts      protocol.AudioStreamOptions
	body      []byte
}

func (s *audioStreamTestService) TargetConfigForName(name string) fogcast.TargetConfig {
	for _, cfg := range s.settings.Targets {
		if cfg.Name == name {
			return cfg
		}
	}
	return fogcast.TargetConfig{}
}

func (s *audioStreamTestService) OpenAudioStream(_ context.Context, target string, opts protocol.AudioStreamOptions) (*http.Response, error) {
	s.gotTarget = target
	s.opts = opts
	header := make(http.Header)
	header.Set("Content-Type", "audio/wav")
	header.Set(protocol.AudioStreamSampleRateHeader, "48000")
	header.Set(protocol.AudioStreamChannelsHeader, "2")
	header.Set(protocol.AudioStreamSampleFormatHeader, "s16le")
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(s.body)),
	}, nil
}

func TestHostAPIAudioStreamRoute(t *testing.T) {
	svc := &audioStreamTestService{
		displayHostService: displayHostService{
			settings: fogcast.LibraryConfig{Targets: []fogcast.TargetConfig{
				{Name: "kit-a", TargetID: launcherID, Enabled: true},
			}},
		},
		body: []byte("RIFF....WAVEfmt "),
	}
	handler := hostapi.New(svc)

	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/session/audio/stream?target=unknown", nil)
	badReq.Host = "127.0.0.1"
	wBad := httptest.NewRecorder()
	handler.ServeHTTP(wBad, badReq)
	if wBad.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown target, got %d", wBad.Code)
	}

	srv := httptest.NewServer(handler)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/v1/session/audio/stream?target=kit-a&format=wav")
	if err != nil {
		t.Fatalf("stream request failed: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(data, svc.body) {
		t.Fatalf("unexpected stream response: status=%d err=%v data=%x", resp.StatusCode, err, data)
	}
	if svc.gotTarget != "kit-a" || svc.opts.Format != "wav" {
		t.Fatalf("unexpected stream dispatch: target=%q opts=%+v", svc.gotTarget, svc.opts)
	}
	if resp.Header.Get("Content-Type") != "audio/wav" || resp.Header.Get(protocol.AudioStreamSampleRateHeader) != "48000" {
		t.Fatalf("missing forwarded audio headers: %v", resp.Header)
	}
}
