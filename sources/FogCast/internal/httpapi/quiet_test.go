package httpapi_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestQuietPausesStreams(t *testing.T) {
	var job atomic.Value
	job.Store("")
	controller := &fakeAudioStreamController{fakeController: &fakeController{}}
	server := httptest.NewServer(httpapi.New(controller, "secret", "test", slog.New(slog.DiscardHandler),
		httpapi.WithQuiet(func() string { return job.Load().(string) })))
	defer server.Close()
	get := func(path string) *http.Response {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer secret")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}

	open := get("/v1/audio/stream")
	defer open.Body.Close()
	if open.StatusCode != http.StatusOK {
		t.Fatalf("stream before the test: %d", open.StatusCode)
	}
	job.Store("psx-frames")
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, open.Body)
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("an open stream outlived the start of quiet mode")
	}

	for _, path := range []string{"/v1/audio/stream", "/v1/display/stream"} {
		refused := get(path)
		var body protocol.ErrorEnvelope
		err := json.NewDecoder(refused.Body).Decode(&body)
		refused.Body.Close()
		if err != nil || refused.StatusCode != http.StatusServiceUnavailable || body.Error.Code != protocol.CodeKitQuiet {
			t.Fatalf("%s while quiet: %d %+v %v", path, refused.StatusCode, body, err)
		}
	}
	status := func() (out protocol.Status) {
		t.Helper()
		response := get("/v1/status")
		defer response.Body.Close()
		if err := json.NewDecoder(response.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := status().QuietJob; got != "psx-frames" {
		t.Fatalf("status names %q", got)
	}

	job.Store("")
	again := get("/v1/audio/stream")
	again.Body.Close()
	if again.StatusCode != http.StatusOK || status().QuietJob != "" {
		t.Fatalf("after the test: %d, job %q", again.StatusCode, status().QuietJob)
	}
}
