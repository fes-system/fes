// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

// SessionDisplayController serves POST /v1/session/display for active core sessions.
type SessionDisplayController interface {
	SetSessionDisplay(ctx context.Context, display protocol.SessionDisplay, binding protocol.DevelopmentMediaBinding) (protocol.Status, *protocol.APIError)
}

func newSessionDisplayMux(
	fallback http.Handler,
	dev DevelopmentController,
	readOnly bool,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	if dev == nil || readOnly {
		return fallback
	}
	auth := newBearerAuth(token, allowUnauthenticated)
	mux := http.NewServeMux()
	mux.Handle("POST /v1/session/display", auth.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		binding, valid := protocol.DevelopmentMediaHeaders(r.Header)
		var req protocol.SessionDisplayRequest
		var requested protocol.SessionDisplay
		var displayValid bool
		if valid && decodeStrictJSONRequest(w, r, 128, &req) {
			requested, displayValid = req.Display()
		}
		if !displayValid {
			writeProtocolError(w, http.StatusBadRequest, protocol.SessionDisplayRequestError())
			return
		}
		ctrl, ok := dev.(SessionDisplayController)
		if !ok {
			writeProtocolUnsupported(w)
			return
		}
		status, apiErr := ctrl.SetSessionDisplay(r.Context(), requested, binding)
		if apiErr != nil {
			writeProtocolError(w, statusForProtocolError(apiErr), apiErr)
			return
		}
		writeJSON(w, http.StatusOK, status)
	})))
	mux.Handle("/", fallback)
	return mux
}
