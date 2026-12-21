package fogcast

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeAudioStreamServiceClient struct {
	serviceClient
	opts protocol.AudioStreamOptions
	body []byte
}

func (f *fakeAudioStreamServiceClient) OpenAudioStream(_ context.Context, opts protocol.AudioStreamOptions) (*http.Response, error) {
	f.opts = opts
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"audio/L16; rate=48000; channels=2"}},
		Body:       io.NopCloser(bytes.NewReader(f.body)),
	}, nil
}

func TestServiceOpenAudioStreamReadOnly(t *testing.T) {
	client := &fakeAudioStreamServiceClient{body: []byte{9, 0, 8, 0}}
	svc := &Service{
		selectedTarget: "kit-a",
		targets: []TargetConfig{
			{Name: "kit-a", Enabled: true},
		},
		targetClients: map[string]serviceClient{
			"kit-a": client,
		},
	}
	release, err := svc.acquireLifecycle(context.Background())
	if err != nil {
		t.Fatalf("acquireLifecycle: %v", err)
	}
	resp, err := svc.OpenAudioStream(context.Background(), "kit-a", protocol.AudioStreamOptions{Format: "fesa"})
	release()
	if err != nil {
		t.Fatalf("OpenAudioStream failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(body, client.body) || client.opts.Format != "fesa" {
		t.Fatalf("unexpected stream: err=%v body=%x opts=%+v", err, body, client.opts)
	}
}
