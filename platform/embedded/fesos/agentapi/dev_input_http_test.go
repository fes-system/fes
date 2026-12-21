// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

type stubDevInputController struct {
	status      DevInputStatus
	apiErr      *protocol.APIError
	lastKB      DevKeyboardRequest
	lastPad     DevGamepadRequest
	lastMouse   DevMouseRequest
	kbCalls     int
	padCalls    int
	mouseCalls  int
	resetCalls  int
	statusCalls int
}

func (s *stubDevInputController) DevInputStatus(context.Context) (DevInputStatus, *protocol.APIError) {
	s.statusCalls++
	if s.apiErr != nil {
		return DevInputStatus{}, s.apiErr
	}
	return s.status, nil
}

func (s *stubDevInputController) DevInputKeyboard(_ context.Context, req DevKeyboardRequest) (DevInputStatus, *protocol.APIError) {
	s.kbCalls++
	s.lastKB = req
	if s.apiErr != nil {
		return DevInputStatus{}, s.apiErr
	}
	return s.status, nil
}

func (s *stubDevInputController) DevInputGamepad(_ context.Context, req DevGamepadRequest) (DevInputStatus, *protocol.APIError) {
	s.padCalls++
	s.lastPad = req
	if s.apiErr != nil {
		return DevInputStatus{}, s.apiErr
	}
	return s.status, nil
}

func (s *stubDevInputController) DevInputMouse(_ context.Context, req DevMouseRequest) (DevInputStatus, *protocol.APIError) {
	s.mouseCalls++
	s.lastMouse = req
	if s.apiErr != nil {
		return DevInputStatus{}, s.apiErr
	}
	return s.status, nil
}

func (s *stubDevInputController) DevInputReset(context.Context) (DevInputStatus, *protocol.APIError) {
	s.resetCalls++
	if s.apiErr != nil {
		return DevInputStatus{}, s.apiErr
	}
	return s.status, nil
}

func TestDevInputHTTPHandler(t *testing.T) {
	t.Parallel()

	fallback := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	ctrl := &stubDevInputController{
		status: DevInputStatus{
			Available: true,
			Gamepads: []DevVirtualGamepad{{
				ID:     1000,
				Name:   "Virtual SNES",
				Kind:   "hid",
				Player: 1,
			}},
		},
	}

	// ReadOnly hides /v1/development/input* completely.
	roMux := newDevInputMux(fallback, ctrl, true, "secret-token", false)
	roReq := httptest.NewRequest(http.MethodGet, "/v1/development/input", nil)
	roReq.Header.Set("Authorization", "Bearer secret-token")
	roRec := httptest.NewRecorder()
	roMux.ServeHTTP(roRec, roReq)
	if roRec.Code != http.StatusNotFound {
		t.Fatalf("readOnly GET status = %d, want 404", roRec.Code)
	}

	mux := newDevInputMux(fallback, ctrl, false, "secret-token", false)

	// Auth failure without or with wrong bearer token.
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/v1/development/input"},
		{http.MethodPost, "/v1/development/input/keyboard"},
		{http.MethodPost, "/v1/development/input/gamepad"},
		{http.MethodPost, "/v1/development/input/mouse"},
		{http.MethodPost, "/v1/development/input/reset"},
	} {
		req := httptest.NewRequest(route.method, route.path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s unauth = %d, want 401", route.method, route.path, rec.Code)
		}
	}

	// Unknown JSON field rejected with 400.
	badReq := httptest.NewRequest(http.MethodPost, "/v1/development/input/keyboard", bytes.NewBufferString(`{"action":"tap","unknown":1}`))
	badReq.Header.Set("Authorization", "Bearer secret-token")
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", badRec.Code)
	}

	// Valid requests dispatch cleanly.
	getReq := httptest.NewRequest(http.MethodGet, "/v1/development/input", nil)
	getReq.Header.Set("Authorization", "Bearer secret-token")
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200 (%s)", getRec.Code, getRec.Body.String())
	}
	var got DevInputStatus
	if err := json.Unmarshal(getRec.Body.Bytes(), &got); err != nil || !got.Available || len(got.Gamepads) != 1 {
		t.Fatalf("unexpected GET payload: %+v err=%v", got, err)
	}

	kbReq := httptest.NewRequest(http.MethodPost, "/v1/development/input/keyboard", bytes.NewBufferString(`{"action":"tap","key":"enter","hold_ms":50}`))
	kbReq.Header.Set("Authorization", "Bearer secret-token")
	kbRec := httptest.NewRecorder()
	mux.ServeHTTP(kbRec, kbReq)
	if kbRec.Code != http.StatusOK || ctrl.kbCalls != 1 || ctrl.lastKB.Key != "enter" || ctrl.lastKB.HoldMS != 50 {
		t.Fatalf("POST keyboard = %d calls=%d req=%+v", kbRec.Code, ctrl.kbCalls, ctrl.lastKB)
	}

	padReq := httptest.NewRequest(http.MethodPost, "/v1/development/input/gamepad", bytes.NewBufferString(`{"action":"tap","id":1000,"buttons":["select","start"]}`))
	padReq.Header.Set("Authorization", "Bearer secret-token")
	padRec := httptest.NewRecorder()
	mux.ServeHTTP(padRec, padReq)
	if padRec.Code != http.StatusOK || ctrl.padCalls != 1 || ctrl.lastPad.ID != 1000 || len(ctrl.lastPad.Buttons) != 2 {
		t.Fatalf("POST gamepad = %d calls=%d req=%+v", padRec.Code, ctrl.padCalls, ctrl.lastPad)
	}

	mouseReq := httptest.NewRequest(http.MethodPost, "/v1/development/input/mouse", bytes.NewBufferString(`{"action":"move","dx":12,"dy":-8,"buttons":1}`))
	mouseReq.Header.Set("Authorization", "Bearer secret-token")
	mouseRec := httptest.NewRecorder()
	mux.ServeHTTP(mouseRec, mouseReq)
	if mouseRec.Code != http.StatusOK || ctrl.mouseCalls != 1 || ctrl.lastMouse.DX != 12 || ctrl.lastMouse.DY != -8 {
		t.Fatalf("POST mouse = %d calls=%d req=%+v", mouseRec.Code, ctrl.mouseCalls, ctrl.lastMouse)
	}

	// Non-empty non-{} reset body rejected with 400.
	badReset := httptest.NewRequest(http.MethodPost, "/v1/development/input/reset", bytes.NewBufferString(`{"unexpected":true}`))
	badReset.Header.Set("Authorization", "Bearer secret-token")
	badResetRec := httptest.NewRecorder()
	mux.ServeHTTP(badResetRec, badReset)
	if badResetRec.Code != http.StatusBadRequest {
		t.Fatalf("bad reset body status = %d, want 400", badResetRec.Code)
	}

	resetReq := httptest.NewRequest(http.MethodPost, "/v1/development/input/reset", nil)
	resetReq.Header.Set("Authorization", "Bearer secret-token")
	resetRec := httptest.NewRecorder()
	mux.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusOK || ctrl.resetCalls != 1 {
		t.Fatalf("POST reset = %d calls=%d", resetRec.Code, ctrl.resetCalls)
	}
}
