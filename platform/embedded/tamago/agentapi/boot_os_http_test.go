// SPDX-License-Identifier: GPL-3.0-or-later
package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/bootconfig"
)

type stubBootSwitcher struct {
	status BootOSStatus
	err    error
	last   BootOSRequest
	calls  int
}

func (s *stubBootSwitcher) BootOSStatus(context.Context) (BootOSStatus, error) {
	if s.err != nil {
		return BootOSStatus{}, s.err
	}
	return s.status, nil
}

func (s *stubBootSwitcher) SelectBootOS(_ context.Context, req BootOSRequest) (BootOSResult, error) {
	s.calls++
	s.last = req
	if s.err != nil {
		return BootOSResult{}, s.err
	}
	if !bootconfig.ValidTarget(req.Target) {
		return BootOSResult{}, bootconfig.ErrInvalidTarget
	}
	next := s.status
	if req.Persist {
		next.Default = req.Target
		next.Next = ""
	} else {
		next.Next = req.Target
	}
	next.Source = "file"
	s.status = next
	return BootOSResult{
		BootOSStatus: next,
		Selected:     req.Target,
		Persist:      req.Persist,
	}, nil
}

func TestBootOSHTTPAuthAndSelection(t *testing.T) {
	fallbackCalled := 0
	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalled++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("fallback:" + r.URL.Path))
	})
	sw := &stubBootSwitcher{
		status: BootOSStatus{
			Active:  bootconfig.OSTamago,
			Default: bootconfig.OSLinux,
			Source:  "file",
		},
	}
	rebooted := make([]string, 0, 2)
	var mux http.Handler
	var h *httptest.ResponseRecorder

	mux = newBootOSMux(fallback, sw, func() {
		if h == nil || h.Code != http.StatusOK || h.Body.Len() == 0 {
			t.Fatal("onReboot fired before HTTP response was written")
		}
		rebooted = append(rebooted, "reboot")
	}, "secret-token", false)

	// Unauthenticated GET and POST are rejected.
	for _, tc := range []struct {
		method string
		body   string
	}{
		{"GET", ""},
		{"POST", `{"target":"linux"}`},
	} {
		req := httptest.NewRequest(tc.method, "/v1/boot/os", strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s unauthenticated = %d, want 401", tc.method, rec.Code)
		}
	}

	// Wrong token rejected.
	req := httptest.NewRequest("GET", "/v1/boot/os", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong bearer = %d, want 401", rec.Code)
	}

	// Authorized GET returns current status.
	req = httptest.NewRequest("GET", "/v1/boot/os", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body.String())
	}
	var st BootOSStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Active != bootconfig.OSTamago || st.Default != bootconfig.OSLinux || st.Next != "" {
		t.Fatalf("unexpected GET status: %+v", st)
	}

	// Invalid POST payloads fail closed with 400 / 413 without mutating state.
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"empty", "", http.StatusBadRequest},
		{"bad-target", `{"target":"freebsd"}`, http.StatusBadRequest},
		{"unknown-field", `{"target":"linux","extra":1}`, http.StatusBadRequest},
		{"oversized", `{"target":"linux","pad":"` + strings.Repeat("a", maxBootOSBodyBytes+10) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		req := httptest.NewRequest("POST", "/v1/boot/os", strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer secret-token")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.status)
		}
	}
	if sw.calls != 0 || len(rebooted) != 0 {
		t.Fatalf("invalid POSTs mutated switcher or rebooted: calls=%d rebooted=%v", sw.calls, rebooted)
	}

	// One-shot POST without reboot.
	req = httptest.NewRequest("POST", "/v1/boot/os", bytes.NewBufferString(`{"target":"linux"}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST one-shot = %d %s", rec.Code, rec.Body.String())
	}
	var res BootOSResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Selected != "linux" || res.Default != "linux" || res.Next != "linux" || res.Persist || res.Rebooting || len(rebooted) != 0 {
		t.Fatalf("unexpected one-shot result: %+v", res)
	}

	// Persistent POST with reboot=true writes response first, then fires onReboot.
	req = httptest.NewRequest("POST", "/v1/boot/os", bytes.NewBufferString(`{"target":"tamago","persist":true,"reboot":true}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	h = httptest.NewRecorder()
	mux.ServeHTTP(h, req)
	if h.Code != http.StatusOK {
		t.Fatalf("POST reboot = %d %s", h.Code, h.Body.String())
	}
	if err := json.Unmarshal(h.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Selected != "tamago" || res.Default != "tamago" || res.Next != "" || !res.Persist || !res.Rebooting || len(rebooted) != 1 {
		t.Fatalf("unexpected reboot result: %+v rebooted=%v", res, rebooted)
	}

	// Switcher error surfaces cleanly as 500 without reboot.
	sw.err = errors.New("disk I/O failed")
	req = httptest.NewRequest("POST", "/v1/boot/os", bytes.NewBufferString(`{"target":"linux","reboot":true}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || len(rebooted) != 1 {
		t.Fatalf("switcher failure code=%d rebooted=%v", rec.Code, rebooted)
	}

	// Other routes fall through to fallback handler.
	req = httptest.NewRequest("GET", "/v1/health", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || fallbackCalled != 1 || rec.Body.String() != "fallback:/v1/health" {
		t.Fatalf("fallback mismatch: code=%d called=%d body=%q", rec.Code, fallbackCalled, rec.Body.String())
	}
}
