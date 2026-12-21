// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

const maxDevInputRequestBytes = 4 << 10

// DevVirtualGamepad describes one attached virtual gamepad reported by GET /v1/development/input.
type DevVirtualGamepad struct {
	ID         int      `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Vendor     string   `json:"vendor,omitempty"`
	Product    string   `json:"product,omitempty"`
	Bluetooth  bool     `json:"bluetooth"`
	Player     int      `json:"player"`
	Buttons    []string `json:"buttons,omitempty"`
	LeftX      int16    `json:"left_x,omitempty"`
	LeftY      int16    `json:"left_y,omitempty"`
	RawButtons uint32   `json:"raw_buttons,omitempty"`
	RawAxes    [6]int16 `json:"raw_axes,omitempty"`
}

// DevInputStatus summarizes the live synthetic input state for /v1/development/input*.
type DevInputStatus struct {
	Available         bool                `json:"available"`
	KeyboardModifiers uint8               `json:"keyboard_modifiers"`
	KeyboardKeys      []uint8             `json:"keyboard_keys,omitempty"`
	MouseButtons      uint8               `json:"mouse_buttons"`
	Gamepads          []DevVirtualGamepad `json:"gamepads,omitempty"`
}

// DevKeyboardRequest configures virtual keyboard injection on POST /v1/development/input/keyboard.
type DevKeyboardRequest struct {
	Action    string  `json:"action"`
	Key       string  `json:"key,omitempty"`
	Usage     uint8   `json:"usage,omitempty"`
	Modifiers uint8   `json:"modifiers,omitempty"`
	Keys      []uint8 `json:"keys,omitempty"`
	HoldMS    int     `json:"hold_ms,omitempty"`
}

// DevGamepadRequest configures virtual gamepad injection on POST /v1/development/input/gamepad.
type DevGamepadRequest struct {
	Action     string   `json:"action"`
	ID         int      `json:"id,omitempty"`
	Name       string   `json:"name,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	Vendor     uint16   `json:"vendor,omitempty"`
	Product    uint16   `json:"product,omitempty"`
	Version    uint16   `json:"version,omitempty"`
	Bluetooth  bool     `json:"bluetooth,omitempty"`
	Player     int      `json:"player,omitempty"`
	Buttons    []string `json:"buttons,omitempty"`
	LeftX      int16    `json:"left_x,omitempty"`
	LeftY      int16    `json:"left_y,omitempty"`
	RawButtons uint32   `json:"raw_buttons,omitempty"`
	RawAxes    [6]int16 `json:"raw_axes,omitempty"`
	HoldMS     int      `json:"hold_ms,omitempty"`
}

// DevMouseRequest configures virtual relative mouse injection on POST /v1/development/input/mouse.
type DevMouseRequest struct {
	Action  string `json:"action"`
	DX      int8   `json:"dx,omitempty"`
	DY      int8   `json:"dy,omitempty"`
	Buttons uint8  `json:"buttons,omitempty"`
	HoldMS  int    `json:"hold_ms,omitempty"`
}

// DevelopmentInputController serves synthetic keyboard, gamepad, and mouse
// injection routes on /v1/development/input* when ReadOnly is false.
type DevelopmentInputController interface {
	DevInputStatus(ctx context.Context) (DevInputStatus, *protocol.APIError)
	DevInputKeyboard(ctx context.Context, req DevKeyboardRequest) (DevInputStatus, *protocol.APIError)
	DevInputGamepad(ctx context.Context, req DevGamepadRequest) (DevInputStatus, *protocol.APIError)
	DevInputMouse(ctx context.Context, req DevMouseRequest) (DevInputStatus, *protocol.APIError)
	DevInputReset(ctx context.Context) (DevInputStatus, *protocol.APIError)
}

type devInputHandler struct {
	ctrl                 DevelopmentInputController
	allowUnauthenticated bool
	tokenDigest          [32]byte
	hasToken             bool
}

func newDevInputMux(
	fallback http.Handler,
	ctrl DevelopmentInputController,
	readOnly bool,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	if ctrl == nil || readOnly {
		return fallback
	}
	h := &devInputHandler{
		ctrl:                 ctrl,
		allowUnauthenticated: allowUnauthenticated,
		tokenDigest:          sha256.Sum256([]byte(token)),
		hasToken:             token != "",
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/development/input", h.authenticate(http.HandlerFunc(h.handleStatus)))
	mux.Handle("POST /v1/development/input/keyboard", h.authenticate(http.HandlerFunc(h.handleKeyboard)))
	mux.Handle("POST /v1/development/input/gamepad", h.authenticate(http.HandlerFunc(h.handleGamepad)))
	mux.Handle("POST /v1/development/input/mouse", h.authenticate(http.HandlerFunc(h.handleMouse)))
	mux.Handle("POST /v1/development/input/reset", h.authenticate(http.HandlerFunc(h.handleReset)))
	mux.Handle("/", fallback)
	return mux
}

func (h *devInputHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isBearerAuthorized(r, h.allowUnauthenticated, h.hasToken, h.tokenDigest) {
			writeProtocolError(w, http.StatusUnauthorized, &protocol.APIError{
				Code:    protocol.CodeUnauthorized,
				Message: "missing or incorrect bearer token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func decodeDevInputJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxDevInputRequestBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeProtocolBadRequest(w, "invalid development input JSON request")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeProtocolBadRequest(w, "trailing data in development input JSON request")
		return false
	}
	return true
}

func writeDevInputResult(w http.ResponseWriter, status DevInputStatus, apiErr *protocol.APIError) {
	if apiErr != nil {
		writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (h *devInputHandler) handleStatus(w http.ResponseWriter, r *http.Request) {
	status, apiErr := h.ctrl.DevInputStatus(r.Context())
	writeDevInputResult(w, status, apiErr)
}

func (h *devInputHandler) handleKeyboard(w http.ResponseWriter, r *http.Request) {
	var req DevKeyboardRequest
	if !decodeDevInputJSON(w, r, &req) {
		return
	}
	status, apiErr := h.ctrl.DevInputKeyboard(r.Context(), req)
	writeDevInputResult(w, status, apiErr)
}

func (h *devInputHandler) handleGamepad(w http.ResponseWriter, r *http.Request) {
	var req DevGamepadRequest
	if !decodeDevInputJSON(w, r, &req) {
		return
	}
	status, apiErr := h.ctrl.DevInputGamepad(r.Context(), req)
	writeDevInputResult(w, status, apiErr)
}

func (h *devInputHandler) handleMouse(w http.ResponseWriter, r *http.Request) {
	var req DevMouseRequest
	if !decodeDevInputJSON(w, r, &req) {
		return
	}
	status, apiErr := h.ctrl.DevInputMouse(r.Context(), req)
	writeDevInputResult(w, status, apiErr)
}

func (h *devInputHandler) handleReset(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxDevInputRequestBytes)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeProtocolBadRequest(w, "invalid reset request body")
			return
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && string(trimmed) != "{}" {
			writeProtocolBadRequest(w, "reset request body must be empty or {}")
			return
		}
	}
	status, apiErr := h.ctrl.DevInputReset(r.Context())
	writeDevInputResult(w, status, apiErr)
}
