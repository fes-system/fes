// SPDX-License-Identifier: GPL-3.0-or-later

package protocol

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWrapReadOnlyMonitorCORS(t *testing.T) {
	called := 0
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		if r.URL.Path == "/v1/display/frame" && r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	handler := WrapReadOnlyMonitorCORS(inner)

	expectedExposed := []string{
		DisplayFrameSourceHeader,
		DisplayFrameWidthHeader,
		DisplayFrameHeightHeader,
		DisplayFramePixelFormatHeader,
		DisplayFrameSequenceHeader,
		DisplayFrameCaptureFormatHeader,
		DisplayFrameCoreIDHeader,
		DisplayFramePackageIDHeader,
		DisplayFrameGenerationHeader,
		AudioStreamSourceHeader,
		AudioStreamSampleRateHeader,
		AudioStreamChannelsHeader,
		AudioStreamSampleFormatHeader,
		AudioStreamSequenceHeader,
	}

	for _, path := range []string{"/v1/status", "/v1/display/frame", "/v1/display/stream", "/v1/audio/stream"} {
		// OPTIONS preflight succeeds without calling inner handler (no auth required).
		before := called
		reqOpt := httptest.NewRequest(http.MethodOptions, path, nil)
		reqOpt.Header.Set("Origin", "http://127.0.0.1:8788")
		reqOpt.Header.Set("Access-Control-Request-Method", http.MethodGet)
		reqOpt.Header.Set("Access-Control-Request-Headers", "Authorization")
		wOpt := httptest.NewRecorder()
		handler.ServeHTTP(wOpt, reqOpt)
		if wOpt.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS %s = %d, want 204", path, wOpt.Code)
		}
		if called != before {
			t.Fatalf("OPTIONS %s invoked inner handler", path)
		}
		if got := wOpt.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("OPTIONS %s Allow-Origin = %q, want *", path, got)
		}
		if got := wOpt.Header().Get("Access-Control-Allow-Headers"); got != "Authorization" {
			t.Fatalf("OPTIONS %s Allow-Headers = %q, want Authorization", path, got)
		}
		if got := wOpt.Header().Get("Access-Control-Allow-Methods"); got != "GET, OPTIONS" {
			t.Fatalf("OPTIONS %s Allow-Methods = %q, want GET, OPTIONS", path, got)
		}
		exposed := wOpt.Header().Get("Access-Control-Expose-Headers")
		for _, hdr := range expectedExposed {
			if !strings.Contains(exposed, hdr) {
				t.Fatalf("OPTIONS %s Expose-Headers missing %q: %q", path, hdr, exposed)
			}
		}

		// GET responses (including 401 errors) include CORS origin and expose headers.
		reqGet := httptest.NewRequest(http.MethodGet, path, nil)
		wGet := httptest.NewRecorder()
		handler.ServeHTTP(wGet, reqGet)
		if got := wGet.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("GET %s Allow-Origin = %q, want *", path, got)
		}
		exposedGet := wGet.Header().Get("Access-Control-Expose-Headers")
		for _, hdr := range expectedExposed {
			if !strings.Contains(exposedGet, hdr) {
				t.Fatalf("GET %s Expose-Headers missing %q: %q", path, hdr, exposedGet)
			}
		}
	}

	for _, path := range []string{"/v1/stop", "/v1/launch", "/v1/kit/lease", "/v1/core-packages"} {
		before := called
		reqOpt := httptest.NewRequest(http.MethodOptions, path, nil)
		wOpt := httptest.NewRecorder()
		handler.ServeHTTP(wOpt, reqOpt)
		if called != before+1 {
			t.Fatalf("OPTIONS %s should pass through to inner handler", path)
		}
		if got := wOpt.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("OPTIONS %s unexpectedly set Allow-Origin=%q", path, got)
		}
	}
}
