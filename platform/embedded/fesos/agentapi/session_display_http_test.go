// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type stubSessionDisplayDevController struct {
	*stubDevController
	calls       int
	lastDisplay protocol.SessionDisplay
	lastBinding protocol.DevelopmentMediaBinding
	apiErr      *protocol.APIError
}

func (s *stubSessionDisplayDevController) SetSessionDisplay(_ context.Context, display protocol.SessionDisplay, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError) {
	s.calls++
	s.lastDisplay = display
	s.lastBinding = binding
	if s.apiErr != nil {
		return s.activeStatus, s.apiErr
	}
	return s.activeStatus, nil
}

func TestSessionDisplayHTTPHandler(t *testing.T) {
	t.Parallel()

	fallback := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	pkgID := strings.Repeat("a", 64)
	coreID := "fes.spectrum"
	validBinding := protocol.DevelopmentMediaBinding{
		PackageID:  pkgID,
		Generation: 3,
		Target:     "de25-nano",
		TargetID:   "de25-test",
	}

	makeReq := func(body string, contentType string, binding *protocol.DevelopmentMediaBinding, token string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/v1/session/display", bytes.NewBufferString(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if binding != nil {
			binding.SetHeaders(req.Header)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req
	}

	// ReadOnly passes through to fallback.
	ctrl := &stubSessionDisplayDevController{
		stubDevController: &stubDevController{
			activeStatus: protocol.Status{
				State:        protocol.StateActive,
				Development:  true,
				ObservedCore: &coreID,
			},
		},
	}
	roMux := newSessionDisplayMux(fallback, ctrl, true, "secret", false)
	rec := httptest.NewRecorder()
	roMux.ServeHTTP(rec, makeReq(`{"visible":true,"focus":"launcher"}`, "application/json", &validBinding, "secret"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("readOnly status = %d, want 404 fallback", rec.Code)
	}

	mux := newSessionDisplayMux(fallback, ctrl, false, "secret", false)

	// Unauthenticated -> 401.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, makeReq(`{"visible":true,"focus":"launcher"}`, "application/json", &validBinding, "wrong"))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", rec.Code)
	}

	// Missing binding headers, wrong content type, unknown fields, >128 bytes, invalid display -> 400 SessionDisplayRequestError.
	badCases := []struct {
		name string
		req  *http.Request
	}{
		{"missing headers", makeReq(`{"visible":true,"focus":"launcher"}`, "application/json", nil, "secret")},
		{"zero generation", makeReq(`{"visible":true,"focus":"launcher"}`, "application/json", &protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: 0, Target: "de25-nano", TargetID: "de25-test"}, "secret")},
		{"invalid package id", makeReq(`{"visible":true,"focus":"launcher"}`, "application/json", &protocol.DevelopmentMediaBinding{PackageID: "bad", Generation: 3, Target: "de25-nano", TargetID: "de25-test"}, "secret")},
		{"wrong content type", makeReq(`{"visible":true,"focus":"launcher"}`, "text/plain", &validBinding, "secret")},
		{"unknown field", makeReq(`{"visible":true,"focus":"launcher","extra":1}`, "application/json", &validBinding, "secret")},
		{"oversized body", makeReq(`{"visible":true,"focus":"launcher","pad":"`+strings.Repeat("x", 150)+`"}`, "application/json", &validBinding, "secret")},
		{"invalid focus combo", makeReq(`{"visible":false,"focus":"launcher"}`, "application/json", &validBinding, "secret")},
	}
	for _, tc := range badCases {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, tc.req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400 (%s)", tc.name, rec.Code, rec.Body.String())
		}
		var env protocol.ErrorEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Code != protocol.CodeBadRequest {
			t.Fatalf("%s: decoded err = (%+v, %v)", tc.name, env, err)
		}
	}

	// Unsupported DevelopmentController (no SessionDisplayController) -> 400 unsupported_operation.
	plainMux := newSessionDisplayMux(fallback, &stubDevController{}, false, "", true)
	rec = httptest.NewRecorder()
	plainMux.ServeHTTP(rec, makeReq(`{"visible":true,"focus":"launcher"}`, "application/json", &validBinding, ""))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unsupported controller status = %d, want 400", rec.Code)
	}
	var unsupportedEnv protocol.ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &unsupportedEnv); err != nil || unsupportedEnv.Error.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("unsupported controller err = (%+v, %v)", unsupportedEnv, err)
	}

	// Controller returning CodeConflict -> 409.
	ctrl.apiErr = protocol.SessionDisplayIdentityError()
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, makeReq(`{"visible":true,"focus":"launcher"}`, "application/json", &validBinding, "secret"))
	if rec.Code != http.StatusConflict {
		t.Fatalf("identity conflict status = %d, want 409", rec.Code)
	}
	ctrl.apiErr = nil

	// Valid request -> 200 with protocol.Status and parsed binding/display.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, makeReq(`{"visible":true,"focus":"launcher"}`, "application/json", &validBinding, "secret"))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid session display status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var st protocol.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st.State != protocol.StateActive || !st.Development {
		t.Fatalf("decoded status = (%+v, %v)", st, err)
	}
	if ctrl.calls != 2 || ctrl.lastDisplay != protocol.SessionDisplayFocused || ctrl.lastBinding != validBinding {
		t.Fatalf("unexpected controller invocation: calls=%d display=%+v binding=%+v", ctrl.calls, ctrl.lastDisplay, ctrl.lastBinding)
	}
}
