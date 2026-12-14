// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/serial"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestLogsHTTPAuthIncrementalAndText(t *testing.T) {
	var ring serial.LogRing
	for _, b := range []byte("boot line 1\nboot line 2\n") {
		ring.AppendByte(b)
	}

	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux := newLogsMux(fallback, &ring, "secret-token", false)

	// 1. Unauthenticated rejected with protocol.ErrorEnvelope.
	unauthReq := httptest.NewRequest(http.MethodGet, "/v1/logs", nil)
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", unauthRec.Code)
	}
	var errEnv protocol.ErrorEnvelope
	if err := json.Unmarshal(unauthRec.Body.Bytes(), &errEnv); err != nil || errEnv.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("unauth error envelope = %s err=%v", unauthRec.Body.String(), err)
	}

	// 2. Full JSON read + incremental since + limit.
	req1 := httptest.NewRequest(http.MethodGet, "/v1/logs?since=0&limit=12", nil)
	req1.Header.Set("Authorization", "Bearer secret-token")
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("logs since=0 limit=12 status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var resp1 ConsoleLogResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode resp1: %v", err)
	}
	if resp1.StartOffset != 0 || resp1.NextOffset != 12 || resp1.Text != "boot line 1\n" || resp1.Truncated {
		t.Fatalf("unexpected resp1: %+v", resp1)
	}

	// 3. Plain text via format=text & Accept header.
	req2 := httptest.NewRequest(http.MethodGet, "/v1/logs?since=12&format=text", nil)
	req2.Header.Set("Authorization", "Bearer secret-token")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.HasPrefix(rec2.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("logs text status=%d ct=%q", rec2.Code, rec2.Header().Get("Content-Type"))
	}
	if rec2.Body.String() != "boot line 2\n" || rec2.Header().Get("X-FES-Log-Next-Offset") != "24" {
		t.Fatalf("logs text body=%q next=%q", rec2.Body.String(), rec2.Header().Get("X-FES-Log-Next-Offset"))
	}

	// 4. Tail query.
	req3 := httptest.NewRequest(http.MethodGet, "/v1/logs?tail=6", nil)
	req3.Header.Set("Authorization", "Bearer secret-token")
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	var resp3 ConsoleLogResponse
	if err := json.Unmarshal(rec3.Body.Bytes(), &resp3); err != nil || resp3.Text != "ine 2\n" || resp3.StartOffset != 18 {
		t.Fatalf("tail=6 got %+v err=%v", resp3, err)
	}

	// 5. Query validation errors.
	for _, bad := range []string{
		"/v1/logs?since=0&tail=10",
		"/v1/logs?tail=10&limit=5",
		"/v1/logs?since=abc",
		"/v1/logs?tail=0",
		"/v1/logs?format=xml",
		"/v1/logs?bogus=1",
	} {
		req := httptest.NewRequest(http.MethodGet, bad, nil)
		req.Header.Set("Authorization", "Bearer secret-token")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s -> status %d, want 400", bad, rec.Code)
		}
	}
}
