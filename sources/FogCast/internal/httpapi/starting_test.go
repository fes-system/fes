package httpapi_test

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestStreamsWaitForTheKitToStart(t *testing.T) {
	var starting atomic.Bool
	starting.Store(true)
	server := httptest.NewServer(httpapi.New(&fakeAudioStreamController{fakeController: &fakeController{}}, "secret", "test",
		slog.New(slog.DiscardHandler), httpapi.WithStarting(starting.Load)))
	defer server.Close()
	get := func(path string) (int, protocol.ErrorCode) {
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
		defer response.Body.Close()
		if response.StatusCode == http.StatusOK {
			return response.StatusCode, ""
		}
		var body protocol.ErrorEnvelope
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, body.Error.Code
	}
	for _, path := range []string{"/v1/audio/stream", "/v1/display/stream"} {
		if status, code := get(path); status != http.StatusServiceUnavailable || code != protocol.CodeKitStarting {
			t.Fatalf("%s of a starting kit: %d %s", path, status, code)
		}
	}
	// A picture of a kit that does not start must stay available.
	if _, code := get("/v1/display/frame"); code == protocol.CodeKitStarting {
		t.Fatal("a single frame was refused")
	}
	starting.Store(false)
	if status, code := get("/v1/audio/stream"); status != http.StatusOK {
		t.Fatalf("stream after the start: %d %s", status, code)
	}
}
