// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
)

func TestContentPageHTTPHandler(t *testing.T) {
	t.Parallel()

	fallback := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})

	port := 0
	pin := ""
	mux := newContentPageMux(fallback, func() (int, string) {
		return port, pin
	}, "secret-token", false)

	// Unauthenticated request fails 401.
	req := httptest.NewRequest(http.MethodGet, "/v1/content-page", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}

	// Wrong bearer token fails 401.
	req = httptest.NewRequest(http.MethodGet, "/v1/content-page", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", rec.Code)
	}

	// Unavailable (port=0) returns 404.
	req = httptest.NewRequest(http.MethodGet, "/v1/content-page", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unavailable status = %d, want 404", rec.Code)
	}

	// Active provider returns 200 JSON {port, pin}.
	port = 8080
	pin = "654321"
	req = httptest.NewRequest(http.MethodGet, "/v1/content-page", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("active status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var got hostclient.ContentPage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if got.Port != 8080 || got.PIN != "654321" {
		t.Fatalf("got = %+v, want {8080 654321}", got)
	}

	// Unrelated path falls through to fallback without auth interference.
	req = httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusTeapot {
		t.Fatalf("fallback status = %d, want 418", rec.Code)
	}
}
