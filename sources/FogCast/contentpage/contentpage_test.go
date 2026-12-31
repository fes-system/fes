// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuthPINRotationAndSessions(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	auth, err := NewAuth(AuthConfig{
		Now:          func() time.Time { return now },
		FailureDelay: func() time.Duration { return 0 },
	})
	if err != nil {
		t.Fatalf("NewAuth: %v", err)
	}
	maint := NewMaintenanceHandler(nil, nil)
	handler := NewHandler(auth, Routes{
		State: func(w http.ResponseWriter, r *http.Request) {
			WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		},
		Maintenance: maint,
	})

	// Missing CSRF header -> 403.
	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing header status = %d, want 403", rec.Code)
	}

	// Missing session -> 401.
	req = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set(Header, "1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing cookie status = %d, want 401", rec.Code)
	}

	// Wrong PIN rotates after PINTries attempts.
	initialPIN := auth.PIN()
	wrongPIN := "000000"
	if initialPIN == wrongPIN {
		wrongPIN = "111111"
	}
	for range PINTries {
		req = httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"pin":"`+wrongPIN+`"}`))
		req.Header.Set(Header, "1")
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong PIN status = %d, want 401", rec.Code)
		}
	}
	if auth.PIN() == initialPIN {
		t.Fatalf("expected PIN rotation after %d wrong attempts", PINTries)
	}

	// Trailing JSON rejected.
	req = httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"pin":"`+auth.PIN()+`"} {}`))
	req.Header.Set(Header, "1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON status = %d, want 400", rec.Code)
	}

	// Valid login sets cookie and authorizes /api/state.
	req = httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"pin":"`+auth.PIN()+`"}`))
	req.Header.Set(Header, "1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("login status = %d cookies = %v", rec.Code, rec.Result().Cookies())
	}
	cookie := rec.Result().Cookies()[0]

	req = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set(Header, "1")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized state status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}

	// Unconfigured maintenance route returns 501.
	req = httptest.NewRequest(http.MethodGet, "/api/maintenance/dmesg", nil)
	req.Header.Set(Header, "1")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("unconfigured maintenance status = %d, want 501", rec.Code)
	}

	// Turning PIN off allows access without cookie; turning it back on clears sessions.
	auth.SetPINRequired(false)
	req = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set(Header, "1")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PIN-off state status = %d, want 200", rec.Code)
	}
	auth.SetPINRequired(true)
	req = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set(Header, "1")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("old cookie after PIN re-enable status = %d, want 401", rec.Code)
	}
}

func TestMaintenanceHandler(t *testing.T) {
	customErr := errors.New("custom bad archive")
	h := NewMaintenanceHandler(&Maintenance{
		Dmesg: func(lines int) string {
			if lines != MaxDmesgLines {
				t.Fatalf("clamped lines = %d, want %d", lines, MaxDmesgLines)
			}
			return "ok\n"
		},
		Backup: func(context.Context) ([]byte, string, error) {
			return []byte("PK"), `../bad"name.zip`, nil
		},
		Restore: func(_ context.Context, raw []byte, dryRun bool) (RestoreSummary, error) {
			if string(raw) == "bad" {
				return RestoreSummary{}, customErr
			}
			return RestoreSummary{DryRun: dryRun, TotalBytes: int64(len(raw))}, nil
		},
	}, func(err error) bool { return errors.Is(err, customErr) })

	caps := h.Caps()
	if caps == nil || caps.Screenshot || !caps.Dmesg || !caps.Backup || !caps.Restore {
		t.Fatalf("unexpected caps: %+v", caps)
	}

	rec := httptest.NewRecorder()
	h.HandleDmesg(rec, httptest.NewRequest(http.MethodGet, "/api/maintenance/dmesg?lines=99999", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("dmesg = %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.HandleBackup(rec, httptest.NewRequest(http.MethodGet, "/api/maintenance/backup", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Disposition") != `attachment; filename="badname.zip"` {
		t.Fatalf("backup = %d %q", rec.Code, rec.Header().Get("Content-Disposition"))
	}

	rec = httptest.NewRecorder()
	h.HandleRestore(rec, httptest.NewRequest(http.MethodPost, "/api/maintenance/restore", bytes.NewReader([]byte("bad"))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("restore custom err = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.HandleRestore(rec, httptest.NewRequest(http.MethodPost, "/api/maintenance/restore?dry_run=1", bytes.NewReader([]byte("PK"))))
	if rec.Code != http.StatusOK {
		t.Fatalf("restore ok = %d, want 200", rec.Code)
	}
	var sum RestoreSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil || !sum.DryRun || sum.Files == nil {
		t.Fatalf("unexpected summary: %+v err=%v", sum, err)
	}
}
